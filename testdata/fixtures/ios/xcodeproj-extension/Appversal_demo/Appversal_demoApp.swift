import SwiftUI
import AppStorys_iOS

@main
struct Appversal_demoApp: App {
    init() {
        // init: static entry point.
        AppStorys.initialize(apiKey: (Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String) ?? "", userID: "dev")
    }

    var body: some Scene {
        WindowGroup {
            ContentView()
                // overlay-host: one host on the root view.
                .withAppStorysOverlays()
        }
    }
}

struct ContentView: View {
    var body: some View { Text("Home") }
}
