import UIKit
import AppStorys_iOS

final class HomeViewController: UIViewController {
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        // screen: UIKit view-controller method.
        trackAppStorysScreen("Home")
    }
}
