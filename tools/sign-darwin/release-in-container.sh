#!/bin/sh
# The release build, run INSIDE the goreleaser-cross container by release.yml.
#
# Kept here rather than inline in the workflow so it can be read, diffed and
# syntax-checked like any other file, and so the reason for each step sits next
# to it.
#
# Environment. The five signing/notarization values are REQUIRED for a release —
# the script refuses to publish without them (see the check below) — while
# GITHUB_TOKEN/TAP_GITHUB_TOKEN come from the workflow:
#   GITHUB_TOKEN          the release upload token
#   TAP_GITHUB_TOKEN      PAT that can push to appversal/homebrew-tap and -bucket
#   MACOS_SIGN_P12        base64 of the Developer ID Application .p12
#   MACOS_SIGN_PASSWORD   that p12's password
#   APPLE_API_KEY_P8      base64 of the App Store Connect API key (.p8)
#   APPLE_API_KEY_ID      its Key ID
#   APPLE_API_ISSUER_ID   the Issuer ID of the team that owns the key
#   NOTARY_MAX_WAIT_SECONDS  how long notarize.sh waits per submission (default 3600)
#   RELEASE_TAG           the tag being released; named in the pending message
set -eu

APPLE_CODESIGN_VERSION=0.29.0
APPLE_CODESIGN_DIR=/tmp/apple-codesign-${APPLE_CODESIGN_VERSION}-x86_64-unknown-linux-musl

# lld: the darwin link (see the ldflags comment in .goreleaser.yaml — the image's
#      cctools ld64 marks __DATA_CONST SG_READ_ONLY for arm64 only, which made
#      the darwin/amd64 release unloadable on Intel Macs, BE-246).
# zip: Apple accepts .zip/.pkg/.dmg for notarization, not .tar.gz.
apt-get update -qq
apt-get install -y -qq lld zip curl

# apple-codesign (`rcodesign`) does two jobs on Linux: it signs the darwin
# binaries — driven by the build hook in .goreleaser.yaml — and it uploads them
# to Apple's notary service afterwards.
curl -sSL -o /tmp/rc.tar.gz \
	"https://github.com/indygreg/apple-platform-rs/releases/download/apple-codesign%2F${APPLE_CODESIGN_VERSION}/apple-codesign-${APPLE_CODESIGN_VERSION}-x86_64-unknown-linux-musl.tar.gz"
tar xzf /tmp/rc.tar.gz -C /tmp
PATH="$PATH:${APPLE_CODESIGN_DIR}"
export PATH

# The secrets arrive base64-encoded, as single lines. Decode them to files so no
# value can reach the log, and export the paths the scripts read.
if [ -n "${MACOS_SIGN_P12:-}" ]; then
	printf %s "$MACOS_SIGN_P12" | base64 -d > /tmp/developer-id.p12
	MACOS_SIGN_P12_FILE=/tmp/developer-id.p12
	export MACOS_SIGN_P12_FILE
fi
if [ -n "${APPLE_API_KEY_P8:-}" ]; then
	printf %s "$APPLE_API_KEY_P8" | base64 -d > /tmp/appstoreconnect.p8
	APPLE_API_KEY_FILE=/tmp/appstoreconnect.p8
	export APPLE_API_KEY_FILE
fi

# A real release MUST be signed and notarized. Every step below degrades to a
# silent skip when its secret is missing, so a partial configuration would publish
# darwin binaries that Gatekeeper refuses and still report a green build — the
# defect this change exists to remove. Only this script runs on a release
# (snapshot.yml runs the container inline), so the refusal lives here and CI and
# local builds stay green and unsigned. Every credential the release needs is
# checked, so a misconfiguration fails BEFORE anything is published.
missing=
[ -n "${MACOS_SIGN_P12_FILE:-}" ] || missing="$missing MACOS_SIGN_P12"
[ -n "${MACOS_SIGN_PASSWORD:-}" ] || missing="$missing MACOS_SIGN_PASSWORD"
[ -n "${APPLE_API_KEY_FILE:-}" ] || missing="$missing APPLE_API_KEY_P8"
[ -n "${APPLE_API_KEY_ID:-}" ] || missing="$missing APPLE_API_KEY_ID"
[ -n "${APPLE_API_ISSUER_ID:-}" ] || missing="$missing APPLE_API_ISSUER_ID"
if [ -n "$missing" ]; then
	echo "release: refusing to publish — missing secret(s):$missing" >&2
	echo "release: the darwin binaries would ship unsigned or unnotarized; see docs/macos-signing.md" >&2
	exit 1
fi

# Builds, signs (hooks in .goreleaser.yaml), archives, publishes the release, and
# updates the Homebrew cask and the Scoop bucket.
/entrypoint.sh release --clean

# Notarize what was just published. This runs AFTER the release on purpose:
# notarization is a server-side record keyed to the binary's code signature and
# does not change the bytes, so the archives, checksums.txt and the cask's sha256
# stay valid.
#
# A REJECTION fails the job. So does a wait that expires with Apple still
# working, and the two are reported differently because the remedies are
# different: a rejection means a bad binary, while "still in progress" means the
# release is fine and only Apple's ticket is outstanding — a first-time Developer
# ID team's submissions are held for additional analysis for hours or days. The
# job stays red in that case too, because a green release must mean notarized,
# but the message says which one happened and names the workflow that finishes
# it. That workflow takes the PUBLISHED artifacts; re-running this release
# instead would re-sign and change the sha256 the cask already commits to.
bins=$(find dist -type f -name appstorys-cli -path '*darwin*' | sort)
if [ -z "$bins" ]; then
	echo "release: no darwin binaries under dist/ to notarize" >&2
	exit 1
fi
# shellcheck disable=SC2086
set +e
sh tools/sign-darwin/notarize.sh $bins
notary_status=$?
set -e

if [ "$notary_status" -eq 2 ]; then
	echo "release: PUBLISHED and SIGNED, but Apple has not finished notarizing — the submission is still in progress." >&2
	echo "release: this is not a rejection. Finish it with the 'notarize' workflow (workflow_dispatch, tag=${RELEASE_TAG:-<the tag you pushed>})." >&2
	echo "release: do NOT re-run this release — it would re-sign the binaries and change the sha256 the cask already commits to." >&2
fi
exit "$notary_status"
