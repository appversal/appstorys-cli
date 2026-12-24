package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/lang/ts"
	"github.com/appversal/appstorys-cli/internal/suggest"
	"github.com/appversal/appstorys-cli/internal/symbols"
)

// planInitReactNative proposes the AppStorys.initialize(...) call where the app
// starts (see findRoot), and the imports it needs. In a component it runs once
// on mount: in its mount-only useEffect or a new one, or a class's
// componentDidMount. In a react-native-navigation app it goes in the
// app-launched listener.
//
// The call's shape follows the SDK version the app resolves, and its values are
// read the way the app already reads its environment (rnEnvExpr). Dependency
// wiring (the npm package and its peers, the Babel plugin, the root providers)
// is left as documented manual steps.
func planInitReactNative(app *App, sites []extract.CallSite) ([]suggest.Suggestion, error) {
	for _, s := range sites {
		if s.Kind == "init" {
			return nil, nil // won't move an existing (possibly misplaced) call, same policy as Android
		}
	}
	inv, err := reactNativeInventory(app)
	if err != nil {
		return nil, err
	}
	defer inv.close()
	if inv.RootErr != nil {
		return nil, inv.RootErr
	}
	root, m := inv.Root, inv.Root.Mod

	call, imports, requires, err := reactNativeInitCall(app, inv.Index, m)
	if err != nil {
		return nil, err
	}
	useEffect, effectImport := useEffectName(m)

	var plan ts.InitPlan
	ok := false
	if after := app.Config.Init.After; after != "" {
		if plan, ok = ts.PlanInitAfter(root.node(), m.Src, call, after); !ok {
			return nil, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("init.after: no statement in %s (%s) contains %q", root.Name, m.File, after)}
		}
	} else if root.Component != nil {
		plan, ok = ts.PlanComponentInit(root.Component.Node, m.Src, call, useEffect)
	} else {
		plan, ok = ts.PlanFunctionInit(root.Func, m.Src, call)
	}
	if !ok {
		return nil, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("%s (%s) has no body the init call can go in: add it by hand", root.Name, m.File)}
	}
	if plan.NewEffect && effectImport != nil {
		imports = append(imports, *effectImport)
	}
	if ins, present := m.NamedImport(reactNativePackage, "AppStorys"); !present {
		imports = append([]ts.Insertion{ins}, imports...)
	}

	// One edit in several places: shown and applied together.
	id := suggest.StableID("init", m.File, "init-call")
	reason := fmt.Sprintf("Add the AppStorys init call to %s, in %s, with the imports it needs", root.Name, plan.Where)
	var out []suggest.Suggestion
	for _, e := range append(imports, plan.Edits...) {
		out = append(out, suggest.Suggestion{
			ID: id, Kind: "init", File: m.File, InsertAt: e.At, Snippet: e.Text, Reason: reason, Confidence: 0.85,
		})
	}
	out[0].Requires = requires
	return out, nil
}

// useEffectName is how m refers to React's useEffect, and the import to add when
// it doesn't yet.
func useEffectName(m *ts.Module) (string, *ts.Insertion) {
	whole := ""
	for local, ref := range m.Imports {
		if ref.Spec != "react" || ref.Type {
			continue
		}
		if ref.Name == "useEffect" {
			return local, nil
		}
		if ref.Name == "default" || ref.Name == "*" {
			whole = local
		}
	}
	if whole != "" {
		return whole + ".useEffect", nil
	}
	ins, _ := m.NamedImport("react", "useEffect")
	return "useEffect", &ins
}

// reactNativeInitCall returns the init call for the SDK version the app
// resolves, the imports its arguments need, and what's left to the developer:
//
//	before 5.0.4: initialize(appId, accountId, userId?)
//	5.0.4+:       initialize(apiKey, userId?)
//
// The values are never written into source: init.*_expr, else rnEnvExpr.
func reactNativeInitCall(app *App, x *rnIndex, m *ts.Module) (call string, imports []ts.Insertion, requires []string, err error) {
	version, depends, err := reactNativeSDKVersion(app.Root)
	if err != nil {
		return "", nil, nil, err
	}
	if c := reactNativeRequirements(app.Root); c.Status == CheckFail {
		requires = append(requires, "upgrade first: "+c.Reason)
	}
	if !depends {
		requires = append(requires, dependencyHowTo("react-native", version))
	}
	requires = append(requires, "install the SDK's peer dependencies, add its Babel plugin, and have GestureHandlerRootView and SafeAreaProvider at the root (not yet automated)")

	ic := app.Config.Init
	var keys []string
	value := func(expr, key string) string {
		if expr != "" {
			return expr
		}
		e, imp, name := rnEnvExpr(x, m, key)
		if imp != nil && len(keys) == 0 {
			imports = append(imports, *imp)
		}
		keys = append(keys, name)
		return e
	}
	var args string
	if apiKeyInit(version) {
		args = value(ic.TokenExpr, "APPSTORYS_API_TOKEN")
	} else {
		args = value(ic.AppIDExpr, "APPSTORYS_APP_ID") + ", " + value(ic.AccountIDExpr, "APPSTORYS_ACCOUNT_ID")
	}
	if ic.UserIDExpr != "" {
		args += ", " + ic.UserIDExpr
	} else {
		requires = append(requires, "pass the signed-in user's id as the last argument once you have it (or set init.user_id_expr)")
	}
	for _, k := range keys {
		requires = append(requires, "define "+k+" in the app's environment (the CLI never chooses, reads or stores it)")
	}
	if len(keys) > 0 && !x.expoEnv() && !x.depends("react-native-config") {
		requires = append(requires, "React Native doesn't fill in process.env by itself: use react-native-config or a Babel env plugin, or point init.app_id_expr, init.account_id_expr or init.token_expr at where the app keeps its keys")
	}
	return "AppStorys.initialize(" + args + ");", imports, requires, nil
}

// rnEnvExpr reads key the way the app reads its environment: react-native-config
// when it's installed, else process.env, with the prefix Expo needs to expose a
// variable to the app.
func rnEnvExpr(x *rnIndex, m *ts.Module, key string) (expr string, imp *ts.Insertion, name string) {
	const pkg = "react-native-config"
	if x.depends(pkg) {
		for l, ref := range m.Imports {
			if ref.Spec == pkg && !ref.Type && (ref.Name == "default" || ref.Name == "Config") {
				return l + "." + key + " ?? ''", nil, key
			}
		}
		local := "Config"
		if _, taken := m.Decls[local]; taken || m.Imports[local].Spec != "" {
			local = "NativeConfig"
		}
		ins, _ := m.DefaultImport(pkg, local)
		return local + "." + key + " ?? ''", &ins, key
	}
	if x.expoEnv() {
		key = "EXPO_PUBLIC_" + key
	}
	return "process.env." + key + " ?? ''", nil, key
}

// expoEnv reports whether Expo fills in EXPO_PUBLIC_ variables at build time: its
// Babel preset does, which a bare app that only uses Expo's modules may not have.
func (x *rnIndex) expoEnv() bool {
	if !x.depends("expo") {
		return false
	}
	for _, f := range []string{"babel.config.js", "babel.config.cjs", ".babelrc", ".babelrc.js", "babel.config.json"} {
		if data, err := os.ReadFile(filepath.Join(x.root, f)); err == nil {
			return strings.Contains(string(data), "babel-preset-expo")
		}
	}
	return true // Expo's default when there's no Babel config
}

// reactNativeSDKVersion is the SDK version the app resolves, or the version the
// CLI pins when it can't be read or the app doesn't depend on the SDK yet.
func reactNativeSDKVersion(root string) (version string, depends bool, err error) {
	dep, err := reactNativeSDKDependency(root)
	if err != nil {
		return "", false, err
	}
	if dep.Found && dep.Version != "" {
		return dep.Version, true, nil
	}
	m, err := symbols.LoadPlatform("react-native")
	if err != nil {
		return "", false, err
	}
	return m.SDKVersion, dep.Found, nil
}
