#!/bin/sh
set -eu

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

[ "$#" -le 1 ] || fail 'Usage: sh install.sh [--user]'
case "${1:-}" in
    '') prefix=/usr/local/bin ;;
    --user) prefix="$HOME/.local/bin" ;;
    *) fail 'Usage: sh install.sh [--user]' ;;
esac

case "$(uname -s)" in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) fail 'This installer supports macOS and Linux.' ;;
esac

machine=$(uname -m)
if [ "$os" = darwin ] && [ "$machine" = x86_64 ]; then
    if [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
        machine=arm64
    fi
fi
case "$machine" in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) fail "Unsupported CPU architecture: $machine" ;;
esac

run_install() {
    if [ "$prefix" != /usr/local/bin ] || [ "$(id -u)" -eq 0 ] || [ -w "$prefix" ]; then
        "$@"
    elif command -v sudo >/dev/null 2>&1; then
        sudo "$@"
    else
        fail 'Installing to /usr/local/bin requires sudo. Run with --user to install to ~/.local/bin.'
    fi
}

asset="agate-$os-$arch"
url="https://github.com/Skurik-SA/AcheronGateCLI/releases/latest/download/$asset"
download=$(mktemp "${TMPDIR:-/tmp}/agate-download.XXXXXX")
staged=
cleanup() {
    rm -f "$download"
    if [ -n "$staged" ]; then
        run_install rm -f "$staged"
    fi
}
trap cleanup 0
trap 'exit 1' HUP INT TERM

curl -fsSL --proto '=https' --proto-redir '=https' -o "$download" "$url" ||
    fail "Could not download $asset. Check the latest release: https://github.com/Skurik-SA/AcheronGateCLI/releases/latest"
run_install mkdir -p "$prefix"
[ ! -d "$prefix/agate" ] || fail "$prefix/agate is a directory."
staged=$(run_install mktemp "$prefix/.agate.XXXXXX")
run_install install -m 755 "$download" "$staged"
run_install mv -f "$staged" "$prefix/agate"
staged=

printf 'Installed %s\n' "$prefix/agate"
case ":${PATH:-}:" in
    *":$prefix:"*) printf 'Run agate --help\n' ;;
    *) printf 'Run "%s/agate" --help\n' "$prefix" ;;
esac
