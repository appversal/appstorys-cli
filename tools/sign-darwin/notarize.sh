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
#   APPLE_API_KEY_FILE       path to the App Store Connect API key (.p8)
#   APPLE_API_KEY_ID         that key's Key ID
#   APPLE_API_ISSUER_ID      the Issuer ID of the issuing team
#   NOTARY_MAX_WAIT_SECONDS  how long to wait per submission (default 3600)
#
# Exit status — the caller MUST tell 2 from 1:
#   0  every Mach-O argument is notarized, or nothing was submitted (no key)
#   1  a real failure: a preflight problem, or a submission Apple did not accept
#      (rejected, invalid, or a state that could not be read back)
#   2  Apple has NOT finished — the submission is still in progress in its
#      queue. This is not a rejection and not a defect in the binary. Finish it
#      with .github/workflows/notarize.yml, which notarizes an already-published
#      release; never by re-running the release, which re-signs the binaries and
#      changes the sha256 the Homebrew cask already commits to.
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

# A first-time Developer ID team's submissions are held for "additional
# analysis" and can sit in progress for hours or days, so the wait has to be
# long enough to be worth waiting at all — and a wait that expires is reported
# as PENDING, never as a rejection (see the loop below).
max_wait=${NOTARY_MAX_WAIT_SECONDS:-3600}
case "$max_wait" in
	'' | *[!0-9]*)
		echo "notarize: NOTARY_MAX_WAIT_SECONDS must be a whole number of seconds (got '$max_wait')" >&2
		exit 1
		;;
esac

key_json=/tmp/appstore-connect-api-key.json
rcodesign encode-app-store-connect-api-key \
	"$APPLE_API_ISSUER_ID" \
	"$APPLE_API_KEY_ID" \
	"$APPLE_API_KEY_FILE" \
	--output-path "$key_json"

hard_failure=0
pending=0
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
			hard_failure=1
			continue
			;;
	esac
	if ! printf %s "$info" | grep -q 'CMS Signature'; then
		echo "notarize: $bin has no certificate chain (no CMS signature slot) — notarization would be rejected" >&2
		hard_failure=1
		continue
	fi

	archive="/tmp/$(basename "$(dirname "$bin")").zip"
	rm -f "$archive"
	zip -j "$archive" "$bin" >/dev/null

	echo "notarize: submitting $bin (waiting up to ${max_wait}s)"
	# Keep rcodesign's output AND print it: it reports
	# "created submission ID: <uuid>" before it starts waiting, and that id is
	# what tells a rejection apart from a slow Apple afterwards.
	submit_log=/tmp/notarize-submit.log
	if rcodesign notary-submit \
		--api-key-file "$key_json" \
		--wait \
		--max-wait-seconds "$max_wait" \
		"$archive" >"$submit_log" 2>&1; then
		cat "$submit_log"
		echo "notarize: $bin notarized"
		continue
	fi
	cat "$submit_log"

	# rcodesign reports an expired wait limit with the same non-zero exit status
	# as a rejection, so its exit code cannot decide this. Ask the notary service
	# what the submission is actually doing before calling it a failure.
	submission=$(sed -n 's/.*created submission ID: *//p' "$submit_log" | tail -1 | tr -d '\r ')
	if [ -z "$submission" ]; then
		echo "notarize: $bin FAILED and no submission id was reported — read the output above" >&2
		hard_failure=1
		continue
	fi
	row=$(rcodesign notary-list --api-key-file "$key_json" 2>/dev/null | grep -F "$submission" | head -1 || true)
	# Match the state case-insensitively: rcodesign 0.29.0 prints it lowercased
	# ('in progress', 'accepted', 'rejected', 'invalid'), while the notary API's
	# own spelling is title-case, so a version bump could surface either.
	row_state=$(printf '%s' "$row" | tr 'A-Z' 'a-z')
	case "$row_state" in
		*"in progress"*)
			echo "notarize: $bin is STILL IN PROGRESS after ${max_wait}s — Apple has not finished with submission $submission" >&2
			echo "notarize: that is NOT a rejection. Notarize the published artifacts with the 'notarize' workflow (workflow_dispatch), which takes the release tag; do not re-run the release, which re-signs the binaries and breaks the cask's sha256" >&2
			pending=1
			;;
		*accepted*)
			# The wait expired, but Apple finished in the gap before this
			# read-back. That is a success, not a rejection.
			echo "notarize: $bin notarized — Apple accepted submission $submission after the wait limit expired"
			;;
		'')
			echo "notarize: $bin FAILED and submission $submission could not be read back — notary-list returned nothing for it, so read the output above" >&2
			hard_failure=1
			;;
		*)
			# Anything else is a terminal failure, but do not assert WHICH
			# state Apple reported: `rejected` and `invalid` are different
			# answers, and the row carries the real one.
			echo "notarize: $bin was NOT ACCEPTED by Apple — $row" >&2
			echo "notarize: the full log is 'rcodesign notary-log --api-key-file $key_json $submission'" >&2
			hard_failure=1
			;;
	esac
done

# A rejection anywhere outranks a pending submission: the caller must not report
# "waiting on Apple" for a release that has a genuinely bad binary in it.
if [ "$hard_failure" -eq 1 ]; then
	exit 1
fi
if [ "$pending" -eq 1 ]; then
	exit 2
fi
exit 0
