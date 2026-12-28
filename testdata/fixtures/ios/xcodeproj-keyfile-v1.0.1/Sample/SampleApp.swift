import SwiftUI
import AppStorys_iOS

@main
struct SampleApp: App {
    init() {
        AppStorys.initialize(apiKey: (Bundle.main.object(forInfoDictionaryKey: "AppStorysAPIToken") as? String) ?? "", userID: "")
    }

    var body: some Scene {
        WindowGroup {
            Text("Hello")
        }
    }
}
