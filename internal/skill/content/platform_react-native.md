## Where things go

- **Import:** `import { AppStorys } from '@appstorys/appstorys-react-native'`. It is a named export; there is no default export.
- **Init:** one `AppStorys.initialize(...)` call where the app starts, run once: a mount-only `useEffect(() => { ... }, [])` (or `componentDidMount`) of the root component, which is Expo Router's root `_layout`, or the component given to `AppRegistry.registerComponent` or `registerRootComponent`. With react-native-navigation, the `registerAppLaunchedListener` callback. Not in a screen, the render body, or a share extension.
- **Arguments:** SDKs before 5.0.4 take `initialize(appId, accountId, userId?)`; 5.0.4 and later take `initialize(apiKey, userId?)`. The CLI generates the form the installed version takes.
- **Values:** the generated call reads `Config.APPSTORYS_*` when the app has react-native-config, `process.env.EXPO_PUBLIC_APPSTORYS_*` with Expo's Babel preset, else `process.env.APPSTORYS_*`, which a bare app has to fill in itself. The CLI never opens `.env` files. `init.app_id_expr`, `init.account_id_expr`, `init.token_expr` and `init.user_id_expr` override the expressions.
- **Screens and overlay host:** wrap what the screen returns in `<AppStorys.Screen name="...">`. That one wrapper tracks the screen and is its overlay host; it adds no view, so layout doesn't change. The alternative is `<AppStorys.Container>` plus an `AppStorys.trackScreen(name)` call.
- **Inline placements:** `<AppStorys.Stories />` and `<AppStorys.Widgets position="..." />` only work inside a `Screen` or `Container`; outside one they throw at runtime.
- **Tags:** an `appstorys="id"` prop on any JSX element (needs the SDK's Babel plugin).
- **Events:** `AppStorys.trackEvent('Name', undefined, { key: value })`. The arguments are event, campaign ID, metadata; note it is `trackEvent`, singular (`lint` reports `trackEvents` and properties passed second).
- **Names:** screen names and widget positions are exact-match targeting keys. Never rename existing ones.

## What the CLI does

- Follows imports, re-exports, tsconfig paths, workspace packages, `lazy()`, `memo` and other higher-order components to find each component, and constants and enums to find each name. Tests (a root `tests/` folder included), mocks, stories and `.web` files are skipped.
- `init`: adds the call, and the imports it needs, where the app starts. `init.entry` names another component or function, and `init.after` a statement to put it after.
- `doctor`: checks init is there, that `AppStorys` is imported in every file using it, that init's arguments fit the SDK version, and each screen's tracking and overlay host. Screens come from `<X.Screen>` (`component`, `getComponent`, render-prop child), `createXNavigator({ screens })` and React Navigation 4's `createXNavigator({ Home: HomeScreen })`, objects whose every value is `{ screen: X }`, Expo Router files, react-native-navigation registrations, and `screens.route_helpers`, `screens.route_tables` and `screens.extra` in the config. A navigator is not a screen. Screens registered in files nothing the app loads imports are left out, in one `unused-screens` row; add one to `screens.extra` if the app does use it.
- Expo Router screens are named by URL: `/`, `/settings`, `/feed/[id]`. `screens.names` sets another name.
- `integrate`: wraps every return of an untracked screen (other than `null`) and imports the SDK, one ID per screen.

- `status`: `screens.unread` warns when the app registers screens in a way the CLI can't read (its own route table or wrapper), so the list of screens is short. Add the settings it prints to `.appstorys-cli.yaml` and run it again before integrating.
- A page that shows tabs next to content of its own (a search box above result tabs) is listed with overlay `inner` and a warning. Don't wrap it: its tabs host the overlays, and a second `AppStorys.Screen` around them shows campaigns twice. Call `AppStorys.trackScreen(name)` if campaigns target the page, or list it under `screens.ignore`.
- `events list` follows the app's own analytics helpers (functions, classes, hooks, components with an event prop) to the names their callers pass, so call the SDK once inside the existing helper instead of at every call. `status`: `events.unread` warns when a helper's calls can't be tied to it, or names are in a package that isn't installed. Check that the calls it names are the helper's, add the `wrappers` entry it prints, and run it again.
- `status`: `sdk.requirements` fails when the app is on React Native below 0.70 or React below 18. Upgrade first; don't integrate around it.
- At a monorepo's root every command stops and names the apps inside: run it again with `--root <app>`.

## What sweep leads turn out to be

Use this to know what to look for, not to decide: open the files each time. The shares come from reading 40 leads in real apps, of four kinds: `screen-elsewhere`, `screen-unregistered`, `registration-unread` and `event-helper`. The other lines only say what the kind is.

- `screen-elsewhere`: about one in four was a screen worth targeting, such as a "please update" or "account deactivated" page shown by a guard, or a step of a full-screen flow. The rest were parts, wrappers and hosts kept in a screens folder (a sheet's title, a banner, a component that wraps the whole app), or launch spinners and error pages. Never add one that wraps the app: its overlays would cover every screen.
- `screen-unregistered`: more than half were real, often onboarding or login steps registered from a list, a loop or a condition the CLI couldn't follow. The rest were base classes, button rows and "not found" pages.
- `registration-unread`: usually real. Read which screens it registers, and compare them with the `screen.tracked:` checks of `status`.
- `tracker`: real when the component passes its prop on unchanged and the screens that use it pass the names campaigns should target. None turned up in the apps measured.
- `event-helper`: usually the app's own way into Segment, Firebase or its backend; one AppStorys call inside it covers its callers, and sends AppStorys every property they pass. False when it only refreshes the app's own data.
- `event-direct`: real calls to another analytics library, outside any helper. Which of them AppStorys should get is the developer's choice. Dismiss the lead with their reason once the chosen ones are in; it opens again when there are more calls.
- `helper-unread`: the same finding as `events.unread` in `status`. Check that the calls it names are the helper's, then add the `wrappers` entry it prints. If it says the entry doesn't show the events' properties, look through the calls for personal data yourself: `lint` can't.

## What stays manual

- The npm dependency and its 14 peer dependencies, using the project's package manager.
- The SDK Babel plugin in `babel.config.js`, `GestureHandlerRootView` and `SafeAreaProvider` above the screens, and `appstorys.d.ts` in the `tsconfig.json` include. React Native 0.70 or newer and React 18 or newer are required.
- A component registered under several names (a shared "connect device" step): one name in its source would be wrong for the others. Pass the route's own name, `<AppStorys.Screen name={route.name}>`, or choose one under `screens.names`. `status` lists these.
- A screen whose name or component is computed at runtime, or whose source is in another package: `status` says which, and why.
- The generated wrapper is not reformatted; run the project's formatter on the changed files (`eslint --fix` or Prettier): indentation and import order are the only lint findings the edits cause.
