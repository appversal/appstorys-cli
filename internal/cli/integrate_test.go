package cli

import (
	"strings"
	"testing"
)

func TestDeriveScreenName(t *testing.T) {
	cases := map[string]string{
		"HomeActivity":           "Home",
		"SettingsActivity":       "Settings",
		"CheckoutViewController": "Checkout",
		"home":                   "Home",
		"settings":               "Settings",
		"user_profile":           "User Profile",
		"order-history":          "Order History",
		"promo/details":          "Promo Details",
		"PromoSheet":             "Promo Sheet",
	}
	for in, want := range cases {
		if got := deriveScreenName(in); got != want {
			t.Errorf("deriveScreenName(%q) = %q, want %q", in, got, want)
		}
	}
}

// integrate --diff prints diffs and writes nothing, so it has to say how to
// write them: the same gap that had a developer answering a diff with "y".
func TestIntegrateDiffSaysHowToApply(t *testing.T) {
	out := runRootCmd(t, "../../testdata/fixtures/ios/integrate-missing", "integrate", "--diff")
	if !strings.Contains(out, "integrate --apply") {
		t.Errorf("integrate --diff does not say how to write the change:\n%s", out)
	}
	if !strings.Contains(out, "Nothing was written") {
		t.Errorf("integrate --diff does not say nothing was written:\n%s", out)
	}
}
