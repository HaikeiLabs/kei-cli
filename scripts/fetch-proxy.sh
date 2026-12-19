#!/bin/bash
set -euo pipefail

# Fetch the pinned kei-proxy release inputs used by the kei-cli archives.
#
# The shared release contract is currently assumed to publish one archive per
# platform at:
#   kei-proxy/<version>/kei-proxy_<version>_<OS>_<ARCH>.tar.gz
# where OS is macOS/Linux and ARCH is x86_64/arm64, matching the CLI archive
# naming convention.
# KEI_PROXY_VERSION may be written with a leading v (for example, v0.1.0)
# for readability; S3 paths and filenames use the unprefixed version.
# Each archive must contain an executable named kei-proxy. The filename is
# derived from the release contract below so a malformed environment value
# cannot append a second platform suffix or an unmatched template delimiter.
#
# Every archive is verified against its SHA-256 in
#   kei-proxy/<version>/kei-proxy_<version>_checksums.txt
# before it is extracted. A missing checksums file, a missing line or a
# mismatch fails the fetch.
#
# The version is read from the KEI_PROXY_VERSION file at the repo root.
# Override with the KEI_PROXY_VERSION environment variable if needed.

PROJECT="kei-proxy"

if [ -n "${KEI_PROXY_VERSION:-}" ]; then
  PIN="$KEI_PROXY_VERSION"
else
  PIN_FILE="KEI_PROXY_VERSION"
  if [ ! -f "$PIN_FILE" ]; then
    echo "Error: KEI_PROXY_VERSION not set and $PIN_FILE not found at repo root." >&2
    exit 1
  fi
  PIN=$(cat "$PIN_FILE" | tr -d '[:space:]')
fi

if ! echo "$PIN" | grep -qE '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'; then
  echo "Error: KEI_PROXY_VERSION '$PIN' is not a valid semver tag (vX.Y.Z)." >&2
  exit 1
fi

VERSION="${PIN#v}"
OUTPUT_DIR="${KEI_PROXY_OUTPUT_DIR:-tmp/kei-proxy}"

if [ -z "${AWS_S3_RELEASES_BUCKET:-}" ] && [ -z "${AWS_S3_RELEASES_URL_BASE:-}" ]; then
  echo "Error: set AWS_S3_RELEASES_BUCKET or AWS_S3_RELEASES_URL_BASE to fetch kei-proxy." >&2
  exit 1
fi

if command -v sha256sum >/dev/null 2>&1; then
  SHA256=(sha256sum)
elif command -v shasum >/dev/null 2>&1; then
  SHA256=(shasum -a 256)
else
  echo "Error: no SHA-256 tool found (tried sha256sum, shasum)." >&2
  exit 1
fi

# download FILE DESTINATION: fetch one file from the pinned release directory.
download() {
  local artifact="$1" destination="$2"
  if [ -n "${AWS_S3_RELEASES_BUCKET:-}" ]; then
    aws s3 cp \
      "s3://${AWS_S3_RELEASES_BUCKET}/${PROJECT}/${VERSION}/${artifact}" \
      "$destination" \
      --region "${AWS_S3_RELEASES_REGION:-${AWS_REGION:-us-east-1}}"
  else
    curl -fsSL --connect-timeout 15 --retry 3 \
      "${AWS_S3_RELEASES_URL_BASE%/}/${PROJECT}/${VERSION}/${artifact}" \
      -o "$destination"
  fi
}

# verify_checksum ARCHIVE FILENAME: compare with the line naming exactly FILENAME.
verify_checksum() {
  local archive="$1" artifact="$2" expected actual
  expected="$(awk -v name="$artifact" '$2 == name || $2 == "*" name { print $1 }' "$checksums")"
  if [ -z "$expected" ]; then
    echo "Error: no checksum for $artifact in $checksums_name." >&2
    return 1
  fi
  actual="$("${SHA256[@]}" < "$archive" | awk '{ print $1 }')"
  if [ "$actual" != "$expected" ]; then
    echo "Error: checksum mismatch for $artifact: expected $expected, got $actual." >&2
    return 1
  fi
  echo "Verified $artifact (sha256 $actual)"
}

mkdir -p "$OUTPUT_DIR"

checksums_name="kei-proxy_${VERSION}_checksums.txt"
checksums="$OUTPUT_DIR/$checksums_name"
trap 'rm -f "$checksums"' EXIT
if ! download "$checksums_name" "$checksums"; then
  echo "Error: could not download $checksums_name; refusing to use unverified archives." >&2
  exit 1
fi

for os in darwin linux; do
  for arch in amd64 arm64; do
    case "$os" in
      darwin) archive_os="macOS" ;;
      linux) archive_os="Linux" ;;
    esac
    case "$arch" in
      amd64) archive_arch="x86_64" ;;
      arm64) archive_arch="arm64" ;;
    esac

    artifact="kei-proxy_${VERSION}_${archive_os}_${archive_arch}.tar.gz"
    destination="$OUTPUT_DIR/$os/$arch"
    archive="$destination/$artifact"
    mkdir -p "$destination"

    download "$artifact" "$archive"
    if ! verify_checksum "$archive" "$artifact"; then
      rm -f "$archive"
      exit 1
    fi

    tar -xzf "$archive" -C "$destination"
    proxy="$destination/kei-proxy"
    if [ ! -f "$proxy" ]; then
      echo "Error: $artifact does not contain a kei-proxy binary." >&2
      exit 1
    fi
    chmod 0755 "$proxy"
    rm -f "$archive"
  done
done
