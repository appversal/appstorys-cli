import UIKit
import AppStorys_iOS

final class CheckoutViewController: UIViewController {
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        // screen: UIKit view-controller method.
        trackAppStorysScreen("Checkout")

        // event: instance form, with metadata.
        AppStorys.shared.triggerEvent("checkout_started", metadata: [
            "sku": "ABC-1",
            "quantity": 2,
            "express": true,
            "email": "buyer@example.com",
        ])

        // event: a reserved SDK event name — lint should flag this.
        AppStorys.shared.triggerEvent("viewed", metadata: ["step": "payment"])
    }

    override func viewDidDisappear(_ animated: Bool) {
        super.viewDidDisappear(animated)
        // screen: UIKit untrack on leave.
        untrackAppStorysScreen("Checkout")
    }

    @IBAction func buyNow(_ sender: UIButton) {
        // tag: UIKit view tag.
        sender.appStorysTag("buy-now")

        // event: async variant.
        Task {
            await AppStorys.triggerEventAsync("purchase_completed", metadata: ["sku": "ABC-1"])
        }

        // event: the newer instance API.
        Task {
            await AppStorys.shared.trackEvents(eventType: "purchase_confirmed", campaignId: "c1", metadata: ["sku": "ABC-1"])
        }
    }
}
