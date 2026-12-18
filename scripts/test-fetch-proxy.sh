#!/bin/bash
# Test the checksum verification in scripts/fetch-proxy.sh against a local
# release directory served over file:// (and through a stub aws CLI).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
SCRATCH="$(mktemp -d "${TMPDIR:-/tmp}/kei-fetch-proxy-test.XXXXXX")"
trap 'rm -rf "$SCRATCH"' EXIT

VERSION="9.8.7"
CHECKSUMS="kei-proxy_${VERSION}_checksums.txt"
# The first archive fetch-proxy.sh downloads, so a failure stops it there.
TARGET="kei-proxy_${VERSION}_macOS_x86_64.tar.gz"

unset AWS_S3_RELEASES_BUCKET AWS_S3_RELEASES_URL_BASE
export KEI_PROXY_VERSION="v$VERSION"

failures=0
fail() { echo "FAIL: $*" >&2; failures=$((failures + 1)); }

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

# new_case NAME: build a good release under $SCRATCH/NAME.
new_case() {
  CASE="$SCRATCH/$1"
  RELEASE="$CASE/releases/kei-proxy/$VERSION"
  mkdir -p "$RELEASE" "$CASE/source"
  printf '#!/bin/sh\necho kei-proxy %s\n' "$VERSION" > "$CASE/source/kei-proxy"
  for platform in macOS_x86_64 macOS_arm64 Linux_x86_64 Linux_arm64; do
    tar -czf "$RELEASE/kei-proxy_${VERSION}_${platform}.tar.gz" -C "$CASE/source" kei-proxy
  done
  (cd "$RELEASE" && sha256 ./*.tar.gz | sed 's|\./||' > "$CHECKSUMS")
}

# fetch [VAR=VALUE...]: run fetch-proxy.sh for the current case.
fetch() {
  status=0
  output="$(env KEI_PROXY_OUTPUT_DIR="$CASE/out" "$@" bash "$SCRIPT_DIR/fetch-proxy.sh" 2>&1)" || status=$?
}

expect_pass() {
  if [ "$status" -ne 0 ]; then fail "$1: exit $status: $output"; return; fi
  for platform in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64; do
    [ -x "$CASE/out/$platform/kei-proxy" ] || fail "$1: $platform binary missing"
  done
  echo "ok: $1"
}

# expect_fail NAME MESSAGE: must exit non-zero, say MESSAGE, extract nothing.
expect_fail() {
  if [ "$status" -eq 0 ]; then fail "$1: fetch succeeded, want failure"; return; fi
  case "$output" in *"$2"*) ;; *) fail "$1: output lacks '$2': $output"; return ;; esac
  if [ -n "$(find "$CASE/out" -name kei-proxy -type f)" ]; then fail "$1: binary was extracted"; return; fi
  echo "ok: $1"
}

new_case good
fetch AWS_S3_RELEASES_URL_BASE="file://$CASE/releases"
expect_pass "good archives pass"

new_case tampered
echo 'echo tampered' >> "$CASE/source/kei-proxy"
tar -czf "$RELEASE/$TARGET" -C "$CASE/source" kei-proxy
fetch AWS_S3_RELEASES_URL_BASE="file://$CASE/releases"
expect_fail "tampered archive fails" "checksum mismatch for $TARGET"

# Keep a near-match so only an exact filename comparison rejects it.
new_case missing-line
sed "s|${TARGET}\$|${TARGET}.sig|" "$RELEASE/$CHECKSUMS" > "$CASE/checksums"
mv "$CASE/checksums" "$RELEASE/$CHECKSUMS"
fetch AWS_S3_RELEASES_URL_BASE="file://$CASE/releases"
expect_fail "missing checksum line fails" "no checksum for $TARGET in $CHECKSUMS"

new_case missing-file
rm "$RELEASE/$CHECKSUMS"
fetch AWS_S3_RELEASES_URL_BASE="file://$CASE/releases"
expect_fail "missing checksums file fails" "could not download $CHECKSUMS"

# Releases use the aws s3 cp path; the stub maps s3://bucket/ to the fixture.
new_case s3
mkdir "$CASE/bin"
cat > "$CASE/bin/aws" <<'STUB'
#!/bin/sh
[ "$1 $2" = "s3 cp" ] || exit 2
cp "$FIXTURES/${3#s3://bucket/}" "$4"
STUB
chmod +x "$CASE/bin/aws"
fetch PATH="$CASE/bin:$PATH" FIXTURES="$CASE/releases" AWS_S3_RELEASES_BUCKET=bucket
expect_pass "good archives pass over s3"
rm -rf "$CASE/out"
echo 'echo tampered' >> "$CASE/source/kei-proxy"
tar -czf "$RELEASE/$TARGET" -C "$CASE/source" kei-proxy
fetch PATH="$CASE/bin:$PATH" FIXTURES="$CASE/releases" AWS_S3_RELEASES_BUCKET=bucket
expect_fail "tampered archive fails over s3" "checksum mismatch for $TARGET"

if [ "$failures" -ne 0 ]; then
  echo "FAILED: $failures case(s)" >&2
  exit 1
fi
echo "PASS: fetch-proxy.sh checksum verification"
