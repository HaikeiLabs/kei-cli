#!/bin/sh
set -eu

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
SCRATCH="$(mktemp -d "${TMPDIR:-/tmp}/kei-install-test.XXXXXX")"
trap 'rm -rf "$SCRATCH"' EXIT
mkdir -p "$SCRATCH/mock" "$SCRATCH/artifacts" "$SCRATCH/source" "$SCRATCH/home"
printf '#!/bin/sh\necho kei-test\n' > "$SCRATCH/source/kei"
cp "$SCRATCH/source/kei" "$SCRATCH/source/kei-proxy"
chmod +x "$SCRATCH/source/kei" "$SCRATCH/source/kei-proxy"
tar -czf "$SCRATCH/artifacts/archive.tar.gz" -C "$SCRATCH/source" kei kei-proxy
cat > "$SCRATCH/mock/curl" <<'MOCK'
#!/bin/sh
url=""
out=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    --connect-timeout|--retry) shift 2 ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
case "$url" in
  *.tar.gz) cp "$FIXTURES/archive.tar.gz" "$out" ;;
  *checksums.txt) (cd "$FIXTURES" && shasum -a 256 archive.tar.gz | sed "s|archive.tar.gz|${ARCHIVE_NAME}|") > "$out" ;;
  *) exit 1 ;;
esac
MOCK
chmod +x "$SCRATCH/mock/curl"
OS=$(uname -s); [ "$OS" != Darwin ] || OS=macOS
ARCH=$(uname -m); case "$ARCH" in arm64|aarch64) ARCH=arm64 ;; amd64|x86_64) ARCH=x86_64 ;; esac
export ARCHIVE_NAME="kei-cli_1.0_${OS}_${ARCH}.tar.gz" FIXTURES="$SCRATCH/artifacts"
export PATH="$SCRATCH/mock:$PATH" HOME="$SCRATCH/home" SHELL=/bin/zsh
export KEI_INSTALL_DEFAULT_DIR="$SCRATCH/missing/forbidden/bin"

fail() { echo "FAIL: $*" >&2; exit 1; }
echo 'Testing missing default directory fallback'
output=$(sh "$SCRIPT_DIR/install.sh" -v 1.0 2>&1) || fail "fallback install failed: $output"
[ -x "$HOME/.local/bin/kei" ] || fail 'fallback binary missing'
[ -f "$HOME/.local/bin/.kei-install-manifest" ] || fail 'fallback manifest missing'
case "$output" in *'.zshrc'*'export PATH='*) ;; *) fail "missing zsh PATH instruction: $output" ;; esac
sh "$SCRIPT_DIR/install.sh" --uninstall > /dev/null 2>&1 || fail 'fallback uninstall failed'
[ ! -e "$HOME/.local/bin/kei" ] && [ ! -e "$HOME/.local/bin/.kei-install-manifest" ] || fail 'fallback uninstall left files'
echo 'Testing explicit directory'
sh "$SCRIPT_DIR/install.sh" -v 1.0 -d "$SCRATCH/custom/bin" > /dev/null 2>&1 || fail 'explicit directory install failed'
[ -x "$SCRATCH/custom/bin/kei" ] || fail 'explicit directory binary missing'
sh "$SCRIPT_DIR/install.sh" --uninstall -d "$SCRATCH/custom/bin" > /dev/null 2>&1 || fail 'explicit uninstall failed'
echo 'Testing writable default and bash PATH hint'
mkdir -p "$SCRATCH/writable"
KEI_INSTALL_DEFAULT_DIR="$SCRATCH/writable" sh "$SCRIPT_DIR/install.sh" -v 1.0 > /dev/null 2>&1 || fail 'writable default install failed'
[ -x "$SCRATCH/writable/kei" ] || fail 'writable default binary missing'
KEI_INSTALL_DEFAULT_DIR="$SCRATCH/writable" sh "$SCRIPT_DIR/install.sh" --uninstall > /dev/null 2>&1 || fail 'default uninstall failed'
output=$(SHELL=/bin/bash sh "$SCRIPT_DIR/install.sh" -v 1.0 2>&1) || fail "bash fallback failed: $output"
case "$output" in *'.bashrc'*'export PATH='*) ;; *) fail "missing bash PATH instruction: $output" ;; esac
sh "$SCRIPT_DIR/install.sh" --uninstall > /dev/null 2>&1 || fail 'bash fallback uninstall failed'
echo 'PASS: fallback, shell PATH hints, uninstall, explicit and writable default directories'
