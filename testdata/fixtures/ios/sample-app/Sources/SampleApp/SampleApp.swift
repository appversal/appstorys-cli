import SwiftUI
import AppStorys_iOS

@main
struct SampleApp: App {
    init() {
        // init: static entry point.
        AppStorys.initialize(apiKey: appStorysToken, userID: "dev-anirudh")
    }

    var body: some Scene {
        WindowGroup {
            ContentView()
                // overlay-host: one host on the root view.
                .withAppStorysOverlays()
        }
    }
}

let appStorysToken = ProcessInfo.processInfo.environment["APPSTORYS_API_TOKEN"] ?? ""
