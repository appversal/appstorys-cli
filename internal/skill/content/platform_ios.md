## iOS is supported

`appstorys-cli` detects an iOS project and runs `scan`, `lint`, `validate`, `doctor`, `init`, `integrate` and `status` on it. Symbols come from the released xcframework's `.swiftinterface` (the SDK is binary-only, so there is no Swift source to read), which is why the call shapes below are exact.

Three gaps to know about:

- **SwiftUI destinations aren't discovered.** `doctor` finds screens from `UIViewController` subclasses. `NavigationLink`, `.navigationDestination`, `TabView` and `.sheet` destinations aren't seen, so a SwiftUI app gets the init, overlay-host and lint checks but no per-screen rows. Say so rather than implying the app was fully checked.
- **Screens are only discovered in the app target.** The CLI reads `project.pbxproj` — the sources each target compiles, or the folders an Xcode 16 project synchronises into it — and skips the Swift files that belong only to another target: an app extension, a framework, a test bundle. An app-extension view controller is not a screen of the app, and the extension cannot import the SDK, so a tracking call suggested there would not compile. `status` says how many files it skipped; a file no target claims, and one a synchronised folder's exception names, are still checked.
- **`init` writes the init call with the `import AppStorys_iOS` it needs** (after the file's own imports, unless one is already there), **and the SDK package into `project.pbxproj`** — the package reference, the project's reference list, the app target's product dependency, a build file in the target's frameworks phase (creating the phase when the target has none), all as insertions. It does nothing when every application target already links the SDK — a build file for the product in the frameworks phase, from a package reference that resolves; a local-path package counts when its folder exists and its manifest declares the product — and completes the wiring when the package is referenced but nothing the app compiles links it. **`Info.plist` is never edited**, and mapping the API key build setting stays manual — print that step.

## SDK facts (SwiftUI and UIKit)

- **Install:** Swift Package Manager product `AppStorys_iOS`, from `https://github.com/appversal/Appstorys_iOS`. Deployment target iOS 15 or newer. `init` adds the package itself; if a developer adds it by hand in Xcode (File > Add Packages) the product must be set to **Embed & Sign** — without it the app builds and then crashes at launch with `dyld: Library not loaded: @rpath/AppStorys_iOS.framework`.
- **Init:** `AppStorys.initialize(apiKey:userID:)`, once, from the `@main` App's `init` or from `application(_:didFinishLaunchingWithOptions:)`. `AppStorys.shared.appstorys(apiKey:userID:)` is the async form, and a `.task {}` on the root view is a documented SwiftUI placement. Not from a destination view or view controller. **The credential is an API key, not an account/app id pair** — the account/app id shape was SDK 5.0.0, and the public docs page still shows it; read the released `.swiftinterface`, not the docs page, when the two disagree.
- **API key:** read a build-time value, for example `Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String`, mapped from an `.xcconfig` build setting to that Info.plist key. The SDK reads no plist key itself — the app passes the value in — so never put a key in source, and `init.token_expr` overrides the expression.
- **Overlay host:** `.withAppStorysOverlays()` once on the root view (SwiftUI); `attachOverlaysToKeyWindow()` or the same modifier on the root view (UIKit).
- **Screens:** `.trackAppStorysScreen("Name")` on each destination view (SwiftUI). In UIKit, `trackAppStorysScreen("Name")` in `viewDidAppear` and `untrackAppStorysScreen("Name")` (or `hideAllCampaignsForDisappearingScreen`) in `viewDidDisappear`.
- **Events:** `triggerEvent("Name", metadata: [...])`, with campaign-ID, async and instance variants.
- **Placements and tags:** `AppStorys.Stories`, `Widget(position:)`, `Widgets`, `Milestone(position:)`; tag an element with `.captureAppStorysTag("id")` or `UIView.appStorysTag`. iOS has no Reels placement.
- **Names:** screen names and widget positions are exact-match targeting keys. Never rename existing ones.

Ask the developer to confirm every screen name before you add it, and hand over the list of edits you made.
