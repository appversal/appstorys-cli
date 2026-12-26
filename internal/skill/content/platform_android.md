## Where things go

- **Init:** one `AppStorys.initialize(...)` call in `onCreate` of the `Application` subclass named by `android:name` on `<application>` in `AndroidManifest.xml`. Not in an Activity, Fragment or composable.
- **Token:** the generated call passes `BuildConfig.APPSTORYS_API_TOKEN`, fed by a `buildConfigField` that reads the `APPSTORYS_API_TOKEN` environment variable at build time. `init.token_expr` overrides the expression.
- **Older calls:** a call that passes an app id and an account id gets a warning on `init.arguments`: it looks like an older SDK's, and the current one takes a single API key. The CLI doesn't know which version changed it, and can't recognise ids under names that don't say so. `init` leaves the call as it is and adds none beside it. Show it to the developer; replacing it is theirs to decide, and the key comes from their dashboard. Never put an id where the key goes. `init` beside one says what to pass now, and wires the key's Gradle lines only once the call takes it.
- **Java, and Application classes the CLI can't write to:** the CLI reads Kotlin. When the init call is in Java, `init` adds none and `init.present` is `unknown`, with the place (`lint` gives a warning): check that call with the developer. When the manifest's Application class is in Java, in a library or a subclass of the app's own base class, `init` prints the class to add the call to, and adds neither a class nor an `android:name`.
- **User id:** the generated call passes none, because the CLI doesn't know that parameter's name. Ask the developer to add the signed-in user's id as the SDK's documentation shows; `init.user_id_expr` isn't used here.
- **Import:** `init` and `integrate` add `import com.appversal.appstorys.AppStorys` to the files that get a call, and `integrate` adds the one for `LaunchedEffect`. It copies the import of `overlayElements` from another file of the app; with none, it can't tell the package and prints the import as a step (also in the suggestion's `Requires`). Do that step, or the app doesn't compile.
- **Overlay host:** `overlayElements()` once. With Compose Navigation that is the composable enclosing the `NavHost`; with Activities it is inside `setContent { ... }`. XML layouts use `OverlayLayoutView` as the layout root instead.
- **Screens:** `AppStorys.getScreenCampaigns("Name")`. For a Compose `NavHost` destination it goes in `LaunchedEffect(Unit) { ... }`; for an Activity, in `onResume`.
- **Events:** `AppStorys.trackEvents(event = "Name", metadata = mapOf("key" to value))`. When called positionally the event name is the second argument.
- **Names:** screen names and widget positions are exact-match targeting keys (Android compares case-insensitively). Never rename existing ones.

## What the CLI does

- `init`: creates an `Application` subclass if none exists, registers it in the manifest, inserts the init call into `onCreate` (creating `onCreate` if missing), and edits Gradle Kotlin DSL: the JitPack repository in `settings.gradle.kts`, and the SDK dependency, `buildFeatures { buildConfig = true }` and the `buildConfigField` in the app module's `build.gradle.kts`. When the manifest has no `package` attribute it reads `namespace` from the app module's `android { }` block.
- `doctor`: checks the init call sits in the manifest's `Application` class `onCreate`, and for every Activity declared in the manifest whether its own source file tracks a screen and has an overlay host (matched per file, so the result is a heuristic).
- `integrate`: for a Compose `NavHost`, adds the overlay host to the enclosing composable and a tracked `LaunchedEffect` to each untracked destination whose route is a string literal. For manifest Activities it adds `getScreenCampaigns` to `onResume` (creating it if missing) and, when a `setContent { }` block exists anywhere in the Activity's class body — directly in `onCreate` or in a helper method it calls — the overlay host inside it. An Activity that hosts a `NavHost` is skipped, because its destinations are the screens.

- `events list` follows the app's own analytics helpers (functions, classes, extensions, a coroutine channel or flow) to the names their callers pass, so call the SDK once inside the existing helper instead of at every call. `status`: `events.unread` warns when a helper's calls can't be tied to it. Check that the calls it names are the helper's, add the `wrappers` entry it prints, and run it again. `lint` reports another platform's method (`trackEvent`, `triggerEvent`) as `unknown-sdk-method`.
- A call that sends one of several events is listed once per name. Names in a compiled library stay unresolved; tests and `@Preview` functions are skipped; Java is only partly followed.

## What stays manual

- Groovy `build.gradle` / `settings.gradle` files: the CLI only edits the `.kts` forms and leaves Groovy alone.
- A `navigateToScreen` lambda: it is required by the SDK and an unset one crashes on the first deep-link click. The CLI does not add it; tell the developer.
- An init call in the wrong place: `init` will not move it.
- `doctor` does not list Compose `NavHost` destinations (only manifest Activities); use `integrate` and `scan` to see those.
- An Activity with no `setContent { }` anywhere in its own class body — a base class's `onCreate`, or XML layouts instead — gets no overlay-host suggestion.
- Missing SDK version pinning, `minSdk` and push (Firebase) setup are not checked.
- The SDK repository's own version strings disagree (tag 5.0.2, POM 3.7.2, runtime 5.0.1). The CLI treats 5.0.2 as the supported version, and that is unconfirmed: if the app pins a nearby version, mention this to the developer rather than calling it a mismatch outright.
