import SwiftUI
import AppStorys_iOS

struct ContentView: View {
    var body: some View {
        NavigationStack {
            VStack {
                // placement: widget with a position key.
                AppStorys.Widget(position: "home-banner")
                // placement: stories strip.
                AppStorys.Stories()
            }
            .navigationTitle("Home")
        }
        // screen: SwiftUI view modifier.
        .trackAppStorysScreen("Home")
    }
}

struct ProductDetailView: View {
    let sku: String

    var body: some View {
        Text(sku)
            // tag: capture tag on a view.
            .captureAppStorysTag("product-detail")
            .trackAppStorysScreen("ProductDetail")
    }
}
