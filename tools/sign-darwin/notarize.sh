#!/bin/sh
# Notarize the darwin binaries of a release, after it has been published.
#
# Notarization is a server-side record keyed to the binary's code signature: it
# does not change the bytes, so it runs AFTER `goreleaser release` and leaves the
# archives, `checksums.txt` and the cask's sha256 valid. Apple only accepts
# .zip/.pkg/.dmg for submission, so each binary is zipped for the upload; the
# ticket is looked up online on first run (a bare Mach-O cannot be stapled).
#
# Usage: notarize.sh <binary> [<binary> ...]
#
# Environment:
#   APPLE_API_KEY_FILE     path to the App Store Connect API key (.p8)
#   APPLE_API_KEY_ID       that key's Key ID
#   APPLE_API_ISSUER_ID    the Issuer ID of the issuing team
#
# Exits 0 without submitting when the key is not configured, so a direct local
# invocation is a no-op. A release never reaches that branch: release-in-container.sh
# refuses to start without the key.
set -eu

if [ -z "${APPLE_API_KEY_FILE:-}" ] || [ ! -f "$APPLE_API_KEY_FILE" ]; then
	echo "notarize: no App Store Connect API key configured (APPLE_API_KEY_FILE) — skipping"
	exit 0
fi
if [ -z "${APPLE_API_KEY_ID:-}" ] || [ -z "${APPLE_API_ISSUER_ID:-}" ]; then
	echo "notarize: APPLE_API_KEY_FILE is set but APPLE_API_KEY_ID / APPLE_API_ISSUER_ID is not" >&2
	exit 1
fi
if ! command -v rcodesign >/dev/null 2>&1; then
	echo "notarize: rcodesign is not on PATH (install apple-codesign)" >&2
	exit 1
fi
if ! command -v zip >/dev/null 2>&1; then
	echo "notarize: zip is not on PATH (Apple accepts .zip/.pkg/.dmg for notarization)" >&2
	exit 1
fi

key_json=/tmp/appstore-connect-api-key.json
rcodesign encode-app-store-connect-api-key \
	"$APPLE_API_ISSUER_ID" \
	"$APPLE_API_KEY_ID" \
	"$APPLE_API_KEY_FILE" \
	--output-path "$key_json"

status=0
for bin in "$@"; do
	[ -f "$bin" ] || continue
	case "$(head -c 4 "$bin" | od -An -tx1 | tr -d ' \n')" in
		cffaedfe | cafebabe) ;;
		*) continue ;;
	esac

	# A signature that was never applied, or one that is ad-hoc, cannot be
	# notarized. Name the binary and the reason rather than letting Apple answer
	# with a vague rejection. rcodesign prints these fields lowercase: an unsigned
	# binary has `signature: null`, an ad-hoc one has ADHOC in its flags and
	# `cms: null`, and a signed one carries a `CMS Signature` slot.
	info=$(rcodesign print-signature-info "$bin")
	case "$info" in
		*"signature: null"* | *ADHOC*)
			echo "notarize: $bin carries no Developer ID signature (unsigned or ad-hoc) — notarization would be rejected" >&2
			status=1
			continue
			;;
	esac
	if ! printf %s "$info" | grep -q 'CMS Signature'; then
		echo "notarize: $bin has no certificate chain (no CMS signature slot) — notarization would be rejected" >&2
		status=1
		continue
	fi

	archive="/tmp/$(basename "$(dirname "$bin")").zip"
	rm -f "$archive"
	zip -j "$archive" "$bin" >/dev/null

	echo "notarize: submitting $bin"
	if ! rcodesign notary-submit \
		--api-key-file "$key_json" \
		--wait \
		--max-wait-seconds 1800 \
		"$archive"; then
		echo "notarize: $bin was rejected — read the log Apple printed above" >&2
		status=1
		continue
	fi
	echo "notarize: $bin notarized"
done

exit $status
