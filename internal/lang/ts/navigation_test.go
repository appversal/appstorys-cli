package ts

import (
	"sort"
	"strings"
	"testing"
)

// routes renders Routes as "name -> component" lines, the name's source in
// braces when it isn't a literal.
func routes(m *Module, helpers []RouteHelper, tables []RouteTable) string {
	var out []string
	for _, r := range Routes(m, helpers, tables) {
		name := r.Name
		if name == "" && r.NameNode != nil {
			name = "{" + m.Text(r.NameNode) + "}"
		}
		out = append(out, name+" -> "+m.Text(Unwrap(r.Component)))
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func TestRoutes(t *testing.T) {
	two, zero := 2, 0
	for name, tc := range map[string]struct {
		src     string
		helpers []RouteHelper
		tables  []RouteTable
		want    string
	}{
		"JSX": {
			src: `const N = () => (<Stack.Navigator>
  <Stack.Screen name="Home" component={HomeScreen} />
  <Stack.Screen name={ScreenName.Settings} component={SettingsScreen} />
</Stack.Navigator>);`,
			want: "Home -> HomeScreen\n{ScreenName.Settings} -> SettingsScreen",
		},
		"getComponent": { // bluesky
			src:  `const n = <Stack.Screen name="Lists" getComponent={() => ListsScreen} options={{}} />;`,
			want: "Lists -> ListsScreen",
		},
		"static": {
			src: `const S = createNativeStackNavigator({ screens: {
  Home: HomeScreen,
  'Quoted': QuotedScreen,
  Settings: { screen: SettingsScreen, options: { title: 'Settings' } },
  ProfileView,
} });`,
			want: "Home -> HomeScreen\nProfileView -> ProfileView\nQuoted -> QuotedScreen\nSettings -> SettingsScreen",
		},
		"static with a screen factory": { // rocketchat
			src:  `const S = createNativeStackNavigator({ screens: { Room: createNativeStackScreen({ screen: RoomView, options: {} }) } });`,
			want: "Room -> RoomView",
		},
		"other calls with screens": {
			src:  `const c = buildSomething({ screens: { Home: HomeScreen } });`,
			want: "",
		},
		"route table": { // eigen
			src:    `export const routeScreens = { Home: { Component: HomeContainer, options: {} }, About: { Component: About } };`,
			tables: []RouteTable{{Object: "routeScreens", ComponentKey: "Component"}},
			want:   "About -> About\nHome -> HomeContainer",
		},
		"route helper": {
			src:     `addScreen("Home", {}, HomeScreen);`,
			helpers: []RouteHelper{{Call: "addScreen", Name: ArgPointer{Pos: &zero}, Component: ArgPointer{Pos: &two}}},
			want:    "Home -> HomeScreen",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := routes(module(t, tc.src), tc.helpers, tc.tables); got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestRoutesWix(t *testing.T) { // mattermost v2.32
	m := module(t, `
Navigation.setLazyComponentRegistrator((screenName) => {
  let screen;
  switch (screenName) {
    case Screens.ABOUT:
      screen = withServerDatabase(require('@screens/about').default);
      break;
  }
});
Navigation.registerComponent(Screens.HOME, () => HomeScreen);
`)
	got := routes(m, nil, nil)
	for _, want := range []string{"{Screens.ABOUT} -> ", "{Screens.HOME} -> "} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestRegistrations(t *testing.T) {
	for src, want := range map[string]string{
		`AppRegistry.registerComponent('MyApp', () => App);`: "App",
		`AppRegistry.registerComponent('MyApp', App);`:       "App",
		`registerRootComponent(App);`:                        "App",
		`function App() { return null; }`:                    "",
	} {
		m := module(t, src)
		got := ""
		for _, r := range Registrations(m) {
			got = m.Text(LazyValue(r.Component, m.Src))
		}
		if got != want {
			t.Errorf("%s registers %q, want %q", src, got, want)
		}
	}
}
