## iOS is supported

`appstorys-cli` detects an iOS project and runs `scan`, `lint`, `validate`, `doctor`, `init`, `integrate` and `status` on it. Symbols come from the released xcframework's `.swiftinterface` (the SDK is binary-only, so there is no Swift source to read), which is why the call shapes below are exact.

Three gaps to know about:

- **SwiftUI destinations aren't discovered.** `doctor` finds screens from `UIViewController` subclasses. `NavigationLink`, `.navigationDestination`, `TabView` and `.sheet` destinations aren't seen, so a SwiftUI app gets the init, overlay-host and lint checks but no per-screen rows. Say so rather than implying the app was fully checked.
- **Screens are only discovered in the app target.** The CLI reads `project.pbxproj` — the sources each target compiles, or the folders an Xcode 16 project synchronises into it — and skips the Swift files that belong only to another target: an app extension, a framework, a test bundle. An app-extension view controller is not a screen of the app, and the extension cannot import the SDK, so a tracking call suggested there would not compile. `status` says how many files it skipped; a file no target claims, and one a synchronised folder's exception names, are still checked.
- **`project.pbxproj` and `Info.plist` are never edited.** Adding the SPM package and mapping the token build setting stay manual — print the steps.

## SDK facts (SwiftUI and UIKit)

- **Install:** Swift Package Manager product `AppStorys_iOS`. Deployment target iOS 15 or newer. **Never edit `project.pbxproj`**: print the manual Xcode steps (add the package, link the product) and let the developer do them.
- **Init:** `AppStorys.shared.appstorys(...)` (async) or `AppStorys.initialize(...)`, once, from the `@main` App's `init` (`Task { await AppStorys.shared.appstorys(...) }`) or from `application(_:didFinishLaunchingWithOptions:)`. Not from a destination view or view controller.
- **Token:** read a build-time value, for example `Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String`, mapped from an `.xcconfig` build setting to that Info.plist key. Never put a token in source.
- **Overlay host:** `.withAppStorysOverlays()` once on the root view (SwiftUI); `attachOverlaysToKeyWindow()` or the same modifier on the root view (UIKit).
- **Screens:** `.trackAppStorysScreen("Name")` on each destination view (SwiftUI). In UIKit, `trackAppStorysScreen("Name")` in `viewDidAppear` and `untrackAppStorysScreen("Name")` (or `hideAllCampaignsForDisappearingScreen`) in `viewDidDisappear`.
- **Events:** `triggerEvent("Name", metadata: [...])`, with campaign-ID, async and instance variants.
- **Placements and tags:** `AppStorys.Stories`, `Widget(position:)`, `Widgets`, `Milestone(position:)`; tag an element with `.captureAppStorysTag("id")` or `UIView.appStorysTag`. iOS has no Reels placement.
- **Names:** screen names and widget positions are exact-match targeting keys. Never rename existing ones.

Ask the developer to confirm every screen name before you add it, and hand over the list of edits you made.
