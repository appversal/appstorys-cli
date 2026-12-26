package cli

import (
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/project"
)

func TestPlacementSnippetPerPlatform(t *testing.T) {
	tests := []struct {
		platform       project.Platform
		kind, position string
		want           string
		wantErr        bool
	}{
		{project.Android, "widget", "w1", `Widget(position = "w1")`, false},
		{project.Android, "milestone", "m1", `Milestone(position = "m1")`, false},
		{project.Android, "stories", "", `Stories()`, false},
		{project.Android, "reels", "", `Reels()`, false},
		{project.ReactNative, "widget", "w1", `<AppStorys.Widgets position="w1" />`, false},
		{project.ReactNative, "stories", "", `<AppStorys.Stories />`, false},
		{project.Flutter, "widget", "w1", `AppStorys.widgets(position: "w1"),`, false},
		{project.Flutter, "stories", "", `AppStorys.stories(),`, false},
		{project.Android, "widget", "", "", true},      // position required
		{project.ReactNative, "reels", "", "", true},   // android-only kind
		{project.Flutter, "milestone", "m1", "", true}, // android-only kind
		{project.IOS, "widget", "w1", "", true},        // unsupported platform
		{project.Android, "banner", "", "", true},      // unknown kind
	}
	for _, tt := range tests {
		got, err := placementSnippet(tt.platform, tt.kind, tt.position)
		if (err != nil) != tt.wantErr {
			t.Errorf("placementSnippet(%s, %s, %q) error = %v, wantErr %v", tt.platform, tt.kind, tt.position, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("placementSnippet(%s, %s, %q) = %q, want %q", tt.platform, tt.kind, tt.position, got, tt.want)
		}
	}
}

const (
	flutterPage = "import 'package:flutter/widgets.dart';\n\nWidget p() => Column(children: [\n      const Text('a'),\n      const Text('b'),\n    ]);\n"
	rnPage      = "import { Text, View } from 'react-native';\n\nexport const P = () => (\n  <View>\n    <Text>a</Text>\n  </View>\n);\n"
	ktPage      = "package com.app\n\nimport androidx.compose.runtime.Composable\n\n@Composable\nfun P() {\n    Column {\n        Text(\"a\")\n    }\n}\n"
)

// placeTwice runs the same placement command twice, committing in between, and
// returns the file after each run and the second run's output.
func placeTwice(t *testing.T, files map[string]string, file string, args ...string) (first, second, out string) {
	t.Helper()
	dir := writeFiles(t, files)
	gitInitCommit(t, dir)
	args = append([]string{"integrate", "placement", "--apply"}, args...)
	runRootCmd(t, dir, args...)
	first = readRootFile(t, dir, file)
	gitCommitAll(t, dir)
	out = runRootCmd(t, dir, args...)
	return first, readRootFile(t, dir, file), out
}

func TestPlacementIsNotRepeatedAndImportsTheSDK(t *testing.T) {
	pubspec := "name: shop\nenvironment:\n  flutter: '>=3.0.0'\ndependencies:\n  appstorys_sdk_3_0: ^5.0.2\n"
	tests := []struct {
		name, file, src string
		files           map[string]string
		at              string
		args            []string
		want, imports   string
	}{
		{"flutter widget", "lib/p.dart", flutterPage, map[string]string{"pubspec.yaml": pubspec}, "lib/p.dart:4",
			[]string{"--kind", "widget", "--position", "top"}, `AppStorys.widgets(position: "top"),`, "import 'package:appstorys_sdk_3_0/appstorys.dart';"},
		{"flutter stories", "lib/p.dart", flutterPage, map[string]string{"pubspec.yaml": pubspec}, "./lib/p.dart:4",
			[]string{"--kind", "stories"}, `AppStorys.stories(),`, "import 'package:appstorys_sdk_3_0/appstorys.dart';"},
		{"react native widget", "src/P.tsx", rnPage, map[string]string{"package.json": `{"dependencies":{"react-native":"0.74.0"}}`}, "src/P.tsx:5",
			[]string{"--kind", "widget", "--position", "top"}, `<AppStorys.Widgets position="top" />`, "import { AppStorys } from '@appstorys/appstorys-react-native';"},
		{"react native stories", "src/P.tsx", rnPage, map[string]string{"package.json": `{"dependencies":{"react-native":"0.74.0"}}`}, "src/P.tsx:5",
			[]string{"--kind", "stories"}, `<AppStorys.Stories />`, "import { AppStorys } from '@appstorys/appstorys-react-native';"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.files[tt.file] = tt.src
			first, second, out := placeTwice(t, tt.files, tt.file, append(tt.args, "--at", tt.at)...)
			for _, want := range []string{tt.want, tt.imports} {
				if strings.Count(first, want) != 1 {
					t.Errorf("after one run, want %q once in:\n%s", want, first)
				}
			}
			if second != first {
				t.Errorf("the second run changed the file:\n%s", second)
			}
			if !strings.Contains(out, "already in "+tt.file) {
				t.Errorf("the second run doesn't say the placement is there: %s", out)
			}
		})
	}
}

// Another position, or a name in a comment, isn't the same placement.
func TestPlacementElsewhereDoesNotBlock(t *testing.T) {
	src := "import 'package:appstorys_sdk_3_0/appstorys.dart';\n// AppStorys.widgets(position: \"top\"),\nWidget p() => Column(children: [\n      AppStorys.widgets(position: 'bottom'),\n    ]);\n"
	dir := writeFiles(t, map[string]string{"pubspec.yaml": "name: shop\nenvironment:\n  flutter: '>=3.0.0'\n", "lib/p.dart": src})
	out := runRootCmd(t, dir, "integrate", "placement", "--kind", "widget", "--position", "top", "--at", "lib/p.dart:4")
	if !strings.Contains(out, `+    AppStorys.widgets(position: "top"),`) {
		t.Errorf("no placement proposed:\n%s", out)
	}
	if strings.Contains(out, "+import") {
		t.Errorf("the SDK is imported already:\n%s", out)
	}
}

// A Dart part file can't hold imports: they go in its library.
func TestPlacementInADartPartFile(t *testing.T) {
	files := map[string]string{
		"pubspec.yaml": "name: shop\nenvironment:\n  flutter: '>=3.0.0'\n",
		"lib/lib.dart": "import 'package:flutter/widgets.dart';\n\npart 'p.dart';\n",
		"lib/p.dart":   "part of 'lib.dart';\n\nWidget p() => Column(children: [\n      const Text('a'),\n    ]);\n",
	}
	dir := writeFiles(t, files)
	gitInitCommit(t, dir)
	runRootCmd(t, dir, "integrate", "placement", "--kind", "stories", "--at", "lib/p.dart:4", "--apply")
	if got := readRootFile(t, dir, "lib/p.dart"); strings.Contains(got, "import") || !strings.Contains(got, "AppStorys.stories(),") {
		t.Errorf("part file:\n%s", got)
	}
	if got := readRootFile(t, dir, "lib/lib.dart"); !strings.Contains(got, "import 'package:appstorys_sdk_3_0/appstorys.dart';\n\npart") {
		t.Errorf("the library doesn't import the SDK before its part:\n%s", got)
	}
}

// The CLI doesn't know which package the Compose placements are in: it copies the
// import another file has, and says so when there is none.
func TestAndroidPlacementImport(t *testing.T) {
	files := map[string]string{"settings.gradle.kts": "", "build.gradle.kts": "", "app/P.kt": ktPage}
	args := []string{"--kind", "widget", "--position", "top", "--at", "app/P.kt:8"}

	first, second, _ := placeTwice(t, files, "app/P.kt", args...)
	if first != second || strings.Count(first, `Widget(position = "top")`) != 1 {
		t.Errorf("first:\n%s\nsecond:\n%s", first, second)
	}
	dir := writeFiles(t, files)
	if out := runRootCmd(t, dir, append([]string{"integrate", "placement"}, args...)...); !strings.Contains(out, "Still needed manually") || !strings.Contains(out, "import Widget") {
		t.Errorf("no word of the import:\n%s", out)
	}

	files["app/Q.kt"] = "package com.app.q\n\nimport com.appversal.appstorys.ui.Widget\n\nfun q() { Widget(position = \"bottom\") }\n"
	first, _, _ = placeTwice(t, files, "app/P.kt", args...)
	if !strings.Contains(first, "import androidx.compose.runtime.Composable\nimport com.appversal.appstorys.ui.Widget\n") {
		t.Errorf("the import the app uses elsewhere wasn't added:\n%s", first)
	}
}
