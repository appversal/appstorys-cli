import SwiftUI
import AppStorys_iOS

@main
struct Appversal_demoApp: App {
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
