# Signing and notarizing the macOS binaries

The Homebrew cask (`brew install --cask appversal/tap/appstorys-cli`) installs a **downloaded
binary**, and a cask sets the quarantine attribute on what it installs. Gatekeeper refuses a
quarantined binary that is not signed by an identified developer and notarized, so without the
steps below the install works only on the machine that built it.

## What the released binaries looked like before this (v0.3.6, measured)

| Artifact | Code signature |
|---|---|
| `appstorys-cli_0.3.6_darwin_arm64` | ad-hoc (`flags 0x20002` = `ADHOC|LINKER_SIGNED`), identifier `a.out`, no team, no CMS certificate |
| `appstorys-cli_0.3.6_darwin_amd64` | **no `LC_CODE_SIGNATURE` at all** — completely unsigned |

Go's linker signs the arm64 binary ad-hoc; the darwin link goes through `ld64.lld` (cgo, see the
`ldflags` comment in `.goreleaser.yaml`) and the amd64 binary comes out with no signature. Neither is
notarizable: notarization needs a Developer ID signature with the hardened runtime and a secure
timestamp.

To check any artifact:

```sh
rcodesign print-signature-info appstorys-cli        # after signing: a CMS Signature slot, no ADHOC
```

## What has to exist on the Apple side (account holder / admin)

1. **Apple Developer Program membership** for the organisation — a Developer ID certificate can only
   be issued to a paying team.
2. **A Developer ID Application certificate**, exported as `.p12`:
   Xcode → Settings → Accounts → *Manage Certificates* → **+** → *Developer ID Application*, then
   export it from Keychain Access as a `.p12` with a password.
   (Or the developer portal: Certificates → **+** → *Developer ID Application*.)
3. **An App Store Connect API key** for notarization: App Store Connect → *Users and Access* →
   *Integrations* → **App Store Connect API** → *Team Keys* → **+**, role *Developer*. Download the
   `.p8` — Apple shows it once — and note the **Key ID** and the **Issuer ID**.

## The repository secrets (add these; nobody needs to see the values)

| Secret | Value |
|---|---|
| `MACOS_SIGN_P12` | the `.p12`, base64-encoded on one line |
| `MACOS_SIGN_PASSWORD` | the `.p12`'s export password |
| `APPLE_API_KEY_P8` | the `.p8`, base64-encoded on one line |
| `APPLE_API_KEY_ID` | the key's Key ID |
| `APPLE_API_ISSUER_ID` | the Issuer ID of the team that owns the key |

```sh
# macOS
base64 -i DeveloperIDApplication.p12 | pbcopy
base64 -i AuthKey_ABC123DEFG.p8     | pbcopy
# Linux
base64 -w0 DeveloperIDApplication.p12
```

The secrets are optional for the `snapshot` workflow and for a local build — the signing hook prints
that it is skipping — but a **release requires all five**: `release-in-container.sh` refuses to publish
without them, so a green release always means signed and notarized.

## How the pipeline signs now

1. **During the build** — the `hooks.post` in `.goreleaser.yaml` runs `tools/sign-darwin/sign.sh` on
   every artifact, which signs only Mach-O files and only when `MACOS_SIGN_P12_FILE` is set.
   `rcodesign sign --for-notarization` applies the Developer ID signature, the hardened runtime and a
   secure timestamp from Apple's TSA, and sets the identifier to `appstorys-cli` (it was `a.out`).
   **This runs before archiving on purpose**: the tarball, `checksums.txt` and the cask's `sha256`
   must all cover the signed bytes, or `brew install` fails its checksum check.
2. **After publishing** — `tools/sign-darwin/release-in-container.sh` runs
   `tools/sign-darwin/notarize.sh` over the darwin binaries in `dist/`. Notarization is a server-side
   record keyed to the code signature and does **not** change the bytes, so it can safely run after
   the release and leaves the checksums valid. Apple accepts `.zip`/`.pkg`/`.dmg`, so each binary is
   zipped for the upload. A rejection fails the job.

Both run inside the same `goreleaser-cross` container on Linux — `rcodesign` (apple-codesign) does
the signing and the notarization upload, so no macOS runner is needed.

**A release refuses to start without all five credentials.** `release-in-container.sh` stops with a
named error listing whatever is missing, rather than publishing darwin binaries that Gatekeeper then
refuses — a green release must mean signed and notarized. The `snapshot` workflow runs the container
inline instead of that script, so CI and local builds stay green and unsigned.

## Verifying a release

```sh
gh release download vX.Y.Z -p '*darwin*' -D /tmp/rel
cd /tmp/rel && tar xzf appstorys-cli_X.Y.Z_darwin_arm64.tar.gz
rcodesign print-signature-info appstorys-cli | grep -iE 'identifier|slot: CMS|flags: Code|apple_team_id'
# expect:
#   - slot: CMS Signature (65536)
#   flags: CodeSignatureFlags(RUNTIME)
#   identifier: appstorys-cli
#   apple_team_id: B4VTV8VXZ9
# and NO "ADHOC" anywhere. The fields are lowercase (`identifier`, `cms`), hence `grep -i`.
# For contrast, an unsigned binary prints `signature: null`; an ad-hoc one prints
# `flags: CodeSignatureFlags(ADHOC | LINKER_SIGNED)`, `identifier: a.out`, `cms: null`.
```

On a Mac that has never seen the tool:

```sh
brew install --cask appversal/tap/appstorys-cli   # no --no-quarantine
appstorys-cli version
codesign --verify --deep --strict -v "$(which appstorys-cli)"
spctl -a -vvv -t execute "$(which appstorys-cli)"   # "accepted, source=Notarized Developer ID"
```

## When it fails

- **`--for-notarization requires use of an Apple-issued signing certificate`** — the `.p12` is
  self-signed or is not a *Developer ID Application* certificate. Check the profile when creating it.
- **Notarization rejected** — Apple prints the reason and a submission id; the full log is
  `rcodesign notary-submit … --wait` output or the `notarytool log <id>` on a Mac. The usual causes:
  no hardened runtime, no secure timestamp, or a signature applied after archiving.
- **Notarization fails *after* the release published** — the release and the cask are already out,
  pointing at signed-but-not-yet-notarized binaries. Nothing is lost: notarization does not change the
  bytes, so the artifacts and their `sha256` stay valid, and the fix is a re-submission rather than a
  re-release — run `sh tools/sign-darwin/notarize.sh <the darwin binaries in dist/>` on a runner holding
  the API key, or re-dispatch the release workflow once the cause is fixed. Until Apple accepts them, a
  quarantined `brew install` is refused.
- **`brew` reports a checksum mismatch** — the artifacts were re-signed or re-packed after
  `goreleaser` archived them. Signing must stay in the build hook.
- **`zsh: killed` on first run** — the binary is unsigned or ad-hoc *and* quarantined. That is the
  defect this document removes; confirm the signature with `rcodesign print-signature-info`.
