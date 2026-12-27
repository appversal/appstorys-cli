#!/bin/sh
# Install appstorys-cli.
#
#   curl -fsSL https://get.appstorys.com/install.sh | sh
#
# Environment:
#   APPSTORYS_CLI_VERSION      version to install, e.g. 1.0.0
#                              (default: the latest published release)
#   APPSTORYS_CLI_INSTALL_DIR  directory to install into
#                              (default: /usr/local/bin, or ~/.local/bin when that
#                              is not writable and sudo is unavailable)
#
# The download is verified against the release's checksums.txt before anything is
# installed, and nothing is installed if the checksum does not match.
#
# curl is used on purpose: it does not set com.apple.quarantine, so a binary
# installed this way never triggers Gatekeeper's "Apple could not verify" prompt —
# including while a notarization ticket is still pending on Apple's side.
set -eu

REPO=appversal/appstorys-cli
BASE=https://github.com/$REPO

say() { printf '%s\n' "$*"; }
die() { printf 'install: %s\n' "$*" >&2; exit 1; }

# --- platform ---------------------------------------------------------------
case "$(uname -s)" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) die "unsupported OS '$(uname -s)' — on Windows run: scoop install appversal/appstorys-cli" ;;
esac
case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) die "unsupported architecture '$(uname -m)'" ;;
esac

# --- version ----------------------------------------------------------------
version=${APPSTORYS_CLI_VERSION:-}
version=${version#v} # accept v1.0.0 as well as 1.0.0
if [ -z "$version" ]; then
	# /releases/latest redirects to /releases/tag/vX.Y.Z, which names the newest
	# release without spending the unauthenticated API's rate limit.
	url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$BASE/releases/latest") ||
		die "could not reach $BASE/releases/latest"
	version=${url##*/}
	version=${version#v}
fi
[ -n "$version" ] || die "could not work out which version to install"

asset="appstorys-cli_${version}_${os}_${arch}.tar.gz"

# --- download ---------------------------------------------------------------
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

say "install: $asset (version $version)"
curl -fsSL -o "$tmp/$asset" "$BASE/releases/download/v$version/$asset" ||
	die "release v$version has no $asset"
curl -fsSL -o "$tmp/checksums.txt" "$BASE/releases/download/v$version/checksums.txt" ||
	die "release v$version has no checksums.txt"

# --- verify -----------------------------------------------------------------
if command -v shasum >/dev/null 2>&1; then
	check_sha() { shasum -a 256 -c -; }
elif command -v sha256sum >/dev/null 2>&1; then
	check_sha() { sha256sum -c -; }
else
	die "neither shasum nor sha256sum is on PATH, so the download cannot be verified"
fi

line=$(grep " $asset\$" "$tmp/checksums.txt" | head -1 || true)
[ -n "$line" ] || die "checksums.txt for v$version has no entry for $asset"
if ! printf '%s\n' "$line" | (cd "$tmp" && check_sha) >/dev/null 2>&1; then
	die "checksum mismatch for $asset — refusing to install it"
fi

tar -xzf "$tmp/$asset" -C "$tmp" appstorys-cli || die "could not unpack $asset"

# --- install ----------------------------------------------------------------
if [ -n "${APPSTORYS_CLI_INSTALL_DIR:-}" ]; then
	dir=$APPSTORYS_CLI_INSTALL_DIR
	sudo=
elif [ -w /usr/local/bin ]; then
	dir=/usr/local/bin
	sudo=
elif command -v sudo >/dev/null 2>&1; then
	dir=/usr/local/bin
	sudo=sudo
else
	dir=$HOME/.local/bin
	sudo=
	mkdir -p "$dir"
fi

# $sudo here, not a bare mkdir: a Mac that has never had Homebrew has no
# /usr/local/bin, and install(1) does not create parent directories — an
# unsudoed mkdir would fail silently and the install would then die claiming the
# directory is unwritable, which misdiagnoses a missing directory.
$sudo mkdir -p "$dir" 2>/dev/null || true
$sudo install -m 0755 "$tmp/appstorys-cli" "$dir/appstorys-cli" ||
	die "could not write to $dir — if it needs root, check that sudo works; otherwise set APPSTORYS_CLI_INSTALL_DIR to a directory you can write"

say "install: $dir/appstorys-cli"
"$dir/appstorys-cli" version

case ":$PATH:" in
	*":$dir:"*) ;;
	*) say "install: $dir is not on your PATH — add: export PATH=\"$dir:\$PATH\"" ;;
esac
