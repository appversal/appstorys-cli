package dart

import (
	"reflect"
	"testing"
)

func TestStringConstants(t *testing.T) {
	src := `const kLogin = 'login';
const String kTyped = "typed";
final kFinal = 'final_value';
const kNotString = 3;
const kInterp = 'a_$x';
class ShopEvents {
  static const checkout = 'checkout_started';
  static const String share = 'shared_cart';
  static final later = 'later_value';
  final instance = 'not_static';
}`
	got := StringConstants(parse(t, src), []byte(src))
	want := map[string]string{
		"kLogin": "login", "kTyped": "typed", "kFinal": "final_value",
		"ShopEvents.checkout": "checkout_started", "ShopEvents.share": "shared_cart", "ShopEvents.later": "later_value",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("StringConstants() = %v, want %v", got, want)
	}
}

func TestFunctionParams(t *testing.T) {
	src := `void logEvent(String name, Map<String, dynamic> p) {}
class Analytics {
  static void log(String name, [Map<String, dynamic>? props]) {}
  void track({required String event, Map<String, dynamic>? data}) {}
}`
	got := FunctionParams(parse(t, src), []byte(src))
	want := map[string][]Param{
		"logEvent":        {{Name: "name"}, {Name: "p"}},
		"Analytics.log":   {{Name: "name"}, {Name: "props"}},
		"Analytics.track": {{Name: "event", Named: true}, {Name: "data", Named: true}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FunctionParams() = %+v, want %+v", got, want)
	}
}
