package cli

import (
	"strings"
	"testing"
)

// SDK 5.0.5 sends these itself and drops an app's event of that name from the
// events campaigns can trigger on.
func TestFlutterReservesTheEventsOfSDK505(t *testing.T) {
	for _, name := range []string{"dismissed", "spin_completed"} {
		dir := flutterInitApp(t, flutterImport+"\n\nvoid main() {\n  AppStorys.initialize('k');\n  AppStorys.trackEvents(event: '"+name+"');\n  runApp(App());\n}\n", "5.0.5")
		if out := runRootCmdAllowFail(t, dir, "lint"); !strings.Contains(out, "reserved-event-name") {
			t.Errorf("lint accepts the reserved event %q:\n%s", name, out)
		}
	}
}
