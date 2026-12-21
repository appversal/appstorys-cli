import UserNotifications
import UserNotificationsUI

// This file belongs to the AppStoryNotificationExt target, not the app's. It
// cannot import AppStorys_iOS, so the CLI must not treat it as a screen of the
// app nor suggest a tracking call here.
final class NotificationViewController: UIViewController, UNNotificationContentExtension {
    override func viewDidLoad() {
        super.viewDidLoad()
    }

    func didReceive(_ notification: UNNotification) {}
}
