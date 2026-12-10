import SwiftUI
import AppStorys_iOS

@main
struct MissingApp: App {
    init() {
        AppStorys.initialize(apiKey: appStorysToken, userID: "dev-anirudh")
    }

    var body: some Scene {
        WindowGroup {
            ContentView()
        }
    }
}

let appStorysToken = ProcessInfo.processInfo.environment["APPSTORYS_API_TOKEN"] ?? ""
