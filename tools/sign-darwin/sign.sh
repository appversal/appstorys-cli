#!/bin/sh
# Sign one darwin binary with the Developer ID Application certificate.
#
# Why this exists: the darwin binaries this repo ships are ad-hoc signed at
# best — Go's linker signs arm64, and the external link through ld64.lld leaves
# darwin/amd64 with no LC_CODE_SIGNATURE at all (measured on v0.3.6: arm64 has
# flags 0x20002 = ADHOC|LINKER_SIGNED, identifier "a.out", no team; amd64 has no
# signature). A Homebrew cask sets the quarantine attribute on what it installs,
# and Gatekeeper refuses an ad-hoc or unsigned binary there, so `brew install
# --cask appversal/tap/appstorys-cli` fails on every Mac that is not the
# developer's. `--for-notarization` adds the hardened runtime and a secure
# timestamp, which notarization requires.
#
# Usage: sign.sh <binary>
#
# Environment:
#   MACOS_SIGN_P12_FILE   path to the Developer ID Application .p12
#   MACOS_SIGN_PASSWORD   that p12's export password
#
# Exits 0 without signing when the file is not a Mach-O, or when no certificate
# is configured — that is the case for a fork, a local `goreleaser build`, and
# every snapshot run, none of which carry the secret.
set -eu

bin=${1:?usage: sign.sh <binary>}

# Mach-O only. Little-endian 64-bit thin and universal (fat) magics.
magic=$(head -c 4 "$bin" | od -An -tx1 | tr -d ' \n')
case "$magic" in
	cffaedfe | cafebabe) ;;
	*)
		echo "sign-darwin: $bin is not a Mach-O (magic $magic) — nothing to sign"
		exit 0
		;;
esac

if [ -z "${MACOS_SIGN_P12_FILE:-}" ] || [ ! -f "$MACOS_SIGN_P12_FILE" ]; then
	echo "sign-darwin: no Developer ID certificate configured (MACOS_SIGN_P12_FILE) — $bin stays unsigned"
	echo "sign-darwin: Gatekeeper will refuse it on a quarantined install (a Homebrew cask)"
	exit 0
fi

if [ -z "${MACOS_SIGN_PASSWORD:-}" ]; then
	echo "sign-darwin: MACOS_SIGN_P12_FILE is set but MACOS_SIGN_PASSWORD is not" >&2
	exit 1
fi

if ! command -v rcodesign >/dev/null 2>&1; then
	echo "sign-darwin: rcodesign is not on PATH (install apple-codesign)" >&2
	exit 1
fi

# The password goes through a file rather than argv: `--p12-password` would put
# it in the process table for as long as the signature takes.
pwfile=$(mktemp)
trap 'rm -f "$pwfile"' EXIT HUP INT TERM
printf %s "$MACOS_SIGN_PASSWORD" > "$pwfile"
chmod 600 "$pwfile"

echo "sign-darwin: signing $bin"
rcodesign sign \
	--binary-identifier appstorys-cli \
	--p12-file "$MACOS_SIGN_P12_FILE" \
	--p12-password-file "$pwfile" \
	--for-notarization \
	"$bin"

# Prove the signature landed, instead of trusting the exit code: an ad-hoc
# signature would still run on the build machine and still fail on a quarantined
# install, which is the whole defect this step removes.
info=$(rcodesign print-signature-info "$bin")
case "$info" in
	*ADHOC*)
		echo "sign-darwin: $bin is still ad-hoc signed — the certificate did not apply" >&2
		exit 1
		;;
esac
case "$info" in
	*"CMS Signature"*) ;;
	*)
		echo "sign-darwin: $bin carries no CMS signature (no certificate chain)" >&2
		exit 1
		;;
esac

echo "sign-darwin: $bin signed"
