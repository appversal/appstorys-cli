package cli

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/appversal/appstorys-cli/internal/config"
	"github.com/appversal/appstorys-cli/internal/extract"
	"github.com/appversal/appstorys-cli/internal/project"
)

// nativeCase is one way an Android or iOS app sends events, and what events list
// should say about it. A file's name without a folder is one of the app's.
type nativeCase struct {
	name, want string
	src        string            // the app's first file, after the SDK import
	files      map[string]string // more files, written as they are
	config     string
}

func nativeApp(t *testing.T, p project.Platform, tc nativeCase) *App {
	t.Helper()
	dir, ext, head := "app/src/main/java/com/app/", ".kt", "package com.app\nimport com.appversal.appstorys.AppStorys\n"
	files := map[string]string{"settings.gradle.kts": "", "build.gradle.kts": ""}
	if p == project.IOS {
		dir, ext, head = "Sources/App/", ".swift", "import AppStorys_iOS\n"
		files = map[string]string{"Package.swift": "// swift-tools-version:5.9\nlet sdk = \"https://github.com/appversal/Appstorys_iOS\"\n"}
	}
	if tc.src != "" {
		files[dir+"A"+ext] = head + tc.src
	}
	for name, text := range tc.files {
		if !strings.Contains(name, "/") {
			name = dir + name
		}
		files[name] = text
	}
	if tc.config != "" {
		files[".appstorys-cli.yaml"] = "version: 1\nwrappers:\n" + tc.config
	}
	root := t.TempDir()
	for name, text := range files {
		writeFile(t, root, filepath.FromSlash(name), text)
	}
	cfg, err := config.Load(config.LoadOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	return &App{Root: root, Config: cfg}
}

func nativeEvents(t *testing.T, p project.Platform, app *App) []extract.CallSite {
	t.Helper()
	sites, _, err := scanProject(app, []project.Platform{p})
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(sites, func(s extract.CallSite) bool { return s.Kind != "event" })
}

func runNative(t *testing.T, p project.Platform, cases []nativeCase, render func([]extract.CallSite) string) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := render(nativeEvents(t, p, nativeApp(t, p, tc))); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// eventLines renders events as "x A.kt:4": where the name is given.
func eventLines(sites []extract.CallSite) string {
	var out []string
	for _, s := range sites {
		n := s.Name
		if s.Dynamic {
			n = "?"
		}
		out = append(out, fmt.Sprintf("%s %s:%d", n, filepath.Base(s.File), s.Line))
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

func nativeLint(t *testing.T, p project.Platform, app *App) string {
	t.Helper()
	fs, err := lintProject(app, []project.Platform{p})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range fs {
		if f.RuleID != "init-missing" {
			out = append(out, fmt.Sprintf("%s %s:%d %s", f.RuleID, filepath.Base(f.Site.File), f.Site.Line, f.Message))
		}
	}
	return strings.Join(out, "\n")
}

type nativeWarning struct {
	name string
	app  nativeCase
	want []string // each in lint's output; none means no findings
}

func runNativeWarnings(t *testing.T, p project.Platform, cases []nativeWarning) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := nativeLint(t, p, nativeApp(t, p, tc.app))
			if len(tc.want) == 0 && got != "" {
				t.Errorf("got %s", got)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("no %q in:\n%s", w, got)
				}
			}
		})
	}
}

func eventsUnread(t *testing.T, app *App) StatusCheck {
	t.Helper()
	report, err := buildStatus(app)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range report.Checks {
		if c.ID == "events.unread" {
			return c
		}
	}
	t.Fatal("no events.unread check")
	return StatusCheck{}
}

// with returns files and what adds to it.
func with(files map[string]string, more map[string]string) map[string]string {
	out := maps.Clone(files)
	maps.Copy(out, more)
	return out
}
