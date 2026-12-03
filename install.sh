#!/bin/sh
# install.sh - install or uninstall webdx on Linux and macOS.
#
#   curl -fsSL https://raw.githubusercontent.com/wazp/webdx/main/install.sh | sh
#   sh install.sh --version v0.3.0 --dir "$HOME/bin"
#   sh install.sh --uninstall
#
# Downloads a release archive from GitHub, verifies its SHA-256 checksum and
# copies the binary into ~/.local/bin (or --dir). Never uses sudo, never edits
# shell profiles or PATH, and never overwrites a file that is not webdx unless
# --force is given.
set -eu

REPO="wazp/webdx"
BIN="webdx"
DIR="${HOME}/.local/bin"
VERSION=""
FORCE=0
UNINSTALL=0
# For testing against a local mirror of release assets (requires --version).
BASE="${WEBDX_DOWNLOAD_BASE:-}"

usage() {
	cat <<'EOF'
Usage: install.sh [--version vX.Y.Z] [--dir DIR] [--force] [--uninstall]

  --version   release tag to install (default: latest)
  --dir       installation directory (default: ~/.local/bin)
  --force     replace an existing file that is not webdx
  --uninstall remove webdx from --dir (only if it is webdx)
EOF
}

say() { printf '%s\n' "$*"; }
die() {
	printf 'install.sh: %s\n' "$*" >&2
	exit 1
}

while [ $# -gt 0 ]; do
	case "$1" in
	--version)
		[ $# -ge 2 ] || die "--version needs a value"
		VERSION="$2"
		shift 2
		;;
	--dir)
		[ $# -ge 2 ] || die "--dir needs a value"
		DIR="$2"
		shift 2
		;;
	--force)
		FORCE=1
		shift
		;;
	--uninstall)
		UNINSTALL=1
		shift
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		usage >&2
		die "unknown option: $1"
		;;
	esac
done

TARGET="${DIR}/${BIN}"

# is_webdx PATH: succeeds when PATH is an executable that reports itself as webdx.
is_webdx() {
	[ -x "$1" ] || return 1
	case "$("$1" version 2>/dev/null || true)" in
	webdx\ *) return 0 ;;
	esac
	return 1
}

if [ "$UNINSTALL" -eq 1 ]; then
	if [ ! -e "$TARGET" ] && [ ! -L "$TARGET" ]; then
		say "Nothing to remove: ${TARGET} does not exist."
		exit 0
	fi
	if ! is_webdx "$TARGET"; then
		die "${TARGET} is not webdx; refusing to remove it"
	fi
	rm -f "$TARGET"
	say "Removed ${TARGET}."
	exit 0
fi

need() { command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"; }
need uname
need tar
need mktemp

if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL --proto '=https,http' -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -q -O "$2" "$1"; }
else
	die "curl or wget is required"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | awk '{print $1}'; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | awk '{print $1}'; }
else
	die "sha256sum or shasum is required to verify the download"
fi

case "$(uname -s)" in
Linux) OS=linux ;;
Darwin) OS=darwin ;;
*) die "unsupported OS: $(uname -s) (use install.ps1 on Windows)" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*) die "unsupported architecture: $(uname -m)" ;;
esac

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT INT TERM

if [ -z "$VERSION" ]; then
	[ -z "$BASE" ] || die "--version is required with WEBDX_DOWNLOAD_BASE"
	fetch "https://api.github.com/repos/${REPO}/releases/latest" "$TMP/latest.json" ||
		die "could not query the latest release (is one published?)"
	VERSION="$(sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$TMP/latest.json" | head -n 1)"
	[ -n "$VERSION" ] || die "could not determine the latest release tag"
fi
case "$VERSION" in
v*) ;;
*) VERSION="v${VERSION}" ;;
esac
NUM="${VERSION#v}"
ARCHIVE="${BIN}_${NUM}_${OS}_${ARCH}.tar.gz"
if [ -z "$BASE" ]; then
	BASE="https://github.com/${REPO}/releases/download/${VERSION}"
fi

say "Downloading ${BIN} ${VERSION} (${OS}/${ARCH})..."
fetch "${BASE}/${ARCHIVE}" "$TMP/$ARCHIVE" || die "download failed: ${BASE}/${ARCHIVE}"
fetch "${BASE}/checksums.txt" "$TMP/checksums.txt" || die "download failed: ${BASE}/checksums.txt"

EXPECTED="$(awk -v f="$ARCHIVE" '$2 == f || $2 == "*" f {print $1}' "$TMP/checksums.txt")"
[ -n "$EXPECTED" ] || die "no checksum listed for ${ARCHIVE}"
ACTUAL="$(sha256 "$TMP/$ARCHIVE")"
[ "$EXPECTED" = "$ACTUAL" ] || die "checksum mismatch for ${ARCHIVE}"

tar -xzf "$TMP/$ARCHIVE" -C "$TMP" "$BIN" || die "could not extract ${BIN} from ${ARCHIVE}"
is_webdx "$TMP/$BIN" || die "downloaded binary did not run on this system"

if [ -e "$TARGET" ] || [ -L "$TARGET" ]; then
	if ! is_webdx "$TARGET" && [ "$FORCE" -ne 1 ]; then
		die "${TARGET} exists and is not webdx; rerun with --force to replace it"
	fi
fi

mkdir -p "$DIR"
# Copy next to the target, then rename, so a running webdx is never half-written.
cp "$TMP/$BIN" "${TARGET}.tmp.$$"
chmod 0755 "${TARGET}.tmp.$$"
mv -f "${TARGET}.tmp.$$" "$TARGET"
say "Installed $("$TARGET" version) to ${TARGET}"

case ":${PATH}:" in
*":${DIR}:"*) ;;
*)
	say ""
	say "Note: ${DIR} is not on your PATH. Add it to your shell profile, for example:"
	say "  export PATH=\"${DIR}:\$PATH\""
	;;
esac
