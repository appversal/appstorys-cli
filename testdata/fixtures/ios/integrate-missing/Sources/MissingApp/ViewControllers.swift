import UIKit
import AppStorys_iOS

// No screen tracking and no overlay host anywhere: doctor should fail
// both, and integrate should propose the edits.
final class SettingsViewController: UIViewController {
    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground
    }
}

// Has viewDidAppear already, so integrate inserts into it rather than
// creating one.
final class CartViewController: UIViewController {
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        refreshCart()
    }

    func refreshCart() {}
}
