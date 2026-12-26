package cli

import (
	"strings"
	"testing"
)

func TestDeriveScreenNameWords(t *testing.T) {
	for in, want := range map[string]string{
		"ArticleURLListViewController": "Article URL List",
		"AIAssistantScreen":            "AI Assistant",
		"QRCodeViewController":         "QR Code",
		"HTMLPage":                     "HTML Page",
		"KYCInfo":                      "KYC Info",
		"ShareAFactViewController":     "Share A Fact",
		"OAuthActivity":                "OAuth",
		"MyOAuthActivity":              "My OAuth",
		"SavedURLsActivity":            "Saved URLs",
		"SavedURLsListActivity":        "Saved URLs List",
		"UserIDActivity":               "User ID",
		"Step2DetailsActivity":         "Step2 Details",
		"order_history":                "Order History",
		"RecenTagsSetting":             "Recen Tags Setting", // the app's own spelling
	} {
		if got := deriveScreenName(in); got != want {
			t.Errorf("deriveScreenName(%q) = %q, want %q", in, got, want)
		}
	}
}

// A view controller's own suffix goes, whichever way it is spelled, and doctor
// and integrate say what made each type a screen.
func TestSwiftScreensSayWhy(t *testing.T) {
	root := writeFiles(t, withFiles(legacyIOS("5.0.6", iosSDKImport, `AppStorys.initialize(apiKey: k, userID: "u")`),
		"Sources/A/Route.swift", "import UIKit\nclass QRScannerController: UIViewController {\n}\n",
		"Sources/A/About.swift", "import SwiftUI\nstruct AboutView: View {\n  var body: some View {\n    List { }\n      .navigationTitle(\"x\")\n  }\n}\n",
		"Sources/A/Row.swift", "import SwiftUI\n// Goes in a NavigationStack.\nstruct Row: View {\n  var body: some View {\n    // in a NavigationStack\n    Text(\"x\")\n  }\n}\n",
	))
	for _, c := range []string{"doctor", "integrate"} {
		for _, format := range []string{"table", "json"} {
			out, _ := cliRun(t, root, c, "--format", format)
			for _, want := range []string{"its body sets .navigationTitle (line 5)", "it is a UIViewController subclass"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s %s doesn't say %q:\n%s", c, format, want, out)
				}
			}
			if strings.Contains(out, "Row") {
				t.Errorf("%s %s takes a row for a screen:\n%s", c, format, out)
			}
			if c == "integrate" && !strings.Contains(strings.ReplaceAll(out, `\"`, `"`), `"QR Scanner"`) {
				t.Errorf("no \"QR Scanner\":\n%s", out)
			}
		}
	}
	if out, _ := cliRun(t, root, "status", "--format", "json"); !strings.Contains(out, "its body sets .navigationTitle") {
		t.Errorf("status doesn't say why:\n%s", out)
	}
}
