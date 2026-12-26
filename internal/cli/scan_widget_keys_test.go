package cli

import (
	"strings"
	"testing"
)

// The SDK finds elements by any ValueKey<String>, and nothing in the code tells
// a campaign's target from a key the app has for itself: scan doesn't list them
// as AppStorys tags, and says how to see them.
func TestScanFlutterWidgetKeys(t *testing.T) {
	root := writeFiles(t, withFiles(legacyFlutter("appstorys_sdk_3_0: ^5.0.2", flutterURI, "AppStorys.initialize('a', 'b', 'u');"),
		"lib/keys.dart", "import 'package:flutter/widgets.dart';\n"+
			"final a = Text('x', key: ValueKey('buy_button'));\n"+
			"final b = Text('x', key: const ValueKey<String>('row_$i'));\n"+
			"final c = Text('x', key: ValueKey<String>(id));\n"+
			"final d = Text('x', key: ValueKey(42));\n"+
			"final e = Text('x', key: ValueKey<int>(n));\n"+
			"final f = Text('x', key: ValueKey(item));\n"))

	out, err := cliRun(t, root, "scan")
	if err != nil || strings.Contains(out, "buy_button") || strings.Contains(out, "tag") && !strings.Contains(out, "target") {
		t.Errorf("scan lists widget keys (%v):\n%s", err, out)
	}
	if !strings.Contains(out, "3 ValueKey<String>") || !strings.Contains(out, "--kind widget-key") {
		t.Errorf("scan doesn't say how to see them:\n%s", out)
	}
	if out, _ := cliRun(t, root, "scan", "--format", "json"); strings.Contains(out, "keys.dart") {
		t.Errorf("the JSON has them:\n%s", out)
	}
	out, _ = cliRun(t, root, "scan", "--kind", "widget-key")
	if strings.Count(out, "widget-key ") != 3 || !strings.Contains(out, "buy_button") {
		t.Errorf("--kind widget-key:\n%s", out)
	}
	if out, _ := cliRun(t, root, "scan", "--kind", "event"); strings.Contains(out, "ValueKey") {
		t.Errorf("a scan for events mentions keys:\n%s", out)
	}
}
