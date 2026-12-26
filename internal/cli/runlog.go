package cli

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// runState is what a run on the simulator showed. The zero value is that it
// showed nothing: only the SDK's own word that it authenticated is a success.
type runState int

const (
	runUnknown runState = iota
	runOK
	runFailed
)

// runResult is the outcome of running the app on the iOS Simulator.
type runResult struct {
	State     runState
	Skipped   bool   // no run was tried
	Reason    string // why it isn't a success
	Screens   []string
	Simulator string
	Booted    bool // the CLI started the simulator
}

// What SDK 5.x writes to its log. "SDK auto-initialization complete" is no sign
// of success: it follows a failure too.
const (
	sdkAuthenticated = "Authentication successful"
	sdkInitFailed    = "Failed to initialize AppStorys SDK"
	sdkEmptyKey      = "AppStorys.initialize was given an empty API key"
	sdkTracked       = "Tracking screen (V2):"
)

// judgeRun reads what the SDK wrote while the app ran, oldest first. stopped is
// whether the app was gone before the CLI ended it.
func judgeRun(messages []string, stopped bool) runResult {
	r := runResult{Reason: "the SDK wrote nothing to its log; if the app initializes it later (after a login, say), this run ended before that"}
	if len(messages) > 0 {
		r.Reason = "the SDK started but didn't say whether it authenticated"
	}
	for _, m := range messages {
		m = strings.TrimSpace(m)
		switch {
		case strings.HasPrefix(m, sdkAuthenticated):
			r.State, r.Reason = runOK, ""
		case strings.HasPrefix(m, sdkInitFailed):
			r.State, r.Reason = runFailed, hideSecrets(m)
		case strings.HasPrefix(m, sdkEmptyKey):
			r.State, r.Reason = runFailed, "the init call was given an empty API key: paste the key where init reads it"
		case strings.HasPrefix(m, sdkTracked):
			name, _, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(m, sdkTracked)), "\n")
			if name != "" && !slices.Contains(r.Screens, name) {
				r.Screens = append(r.Screens, name)
			}
		}
	}
	if stopped {
		if r.State == runFailed {
			r.Reason += "; then the app stopped"
		} else {
			r.State, r.Reason = runFailed, "the app stopped soon after it was launched: run it from Xcode to see why"
		}
	}
	return r
}

var (
	afterSecretWord = regexp.MustCompile(`(?i)\b(\w*(?:app|account)[ _-]?id|key|token|bearer|secret|password|authorization|api_?key)\b(["'\s:=\\]+)([^\s,;)"']+)`)
	plainWord       = regexp.MustCompile(`^([a-z]+[.!?]?|—|-)$`)
	secretWord      = regexp.MustCompile(`[A-Za-z0-9_+=-]{10,}`)
	keySetting      = regexp.MustCompile(`(` + iosKeySetting + `\s*\\?=\s*)("[^"\n]*"|[^\s;]*)`)
)

// hideSecrets makes an error safe to show: its first line, without what follows
// a word such as "key", and without anything long enough to be a key or an id.
func hideSecrets(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	s = afterSecretWord.ReplaceAllStringFunc(s, func(m string) string {
		p := afterSecretWord.FindStringSubmatch(m)
		if strings.TrimSpace(p[2]) == "" && plainWord.MatchString(p[3]) {
			return m // "the key is missing"
		}
		return p[1] + p[2] + "<hidden>"
	})
	s = secretWord.ReplaceAllStringFunc(s, func(w string) string {
		if len(w) >= 20 || strings.ContainsAny(w, "0123456789") {
			return "<hidden>"
		}
		return w
	})
	if r := []rune(s); len(r) > 240 {
		s = string(r[:240]) + "…"
	}
	return s
}

// hideKey takes the API key's value out of xcodebuild's output, which prints
// every build setting to a script phase's environment.
func hideKey(s string) string { return keySetting.ReplaceAllString(s, "$1<hidden>") }

// line is the result in one line.
func (r runResult) line() string {
	on := ""
	if r.Simulator != "" {
		on = " (" + r.Simulator + ")"
	}
	switch {
	case r.Skipped:
		return "not run: " + r.Reason
	case r.State == runOK:
		return "passed — AppStorys started and authenticated" + on
	case r.State == runFailed:
		return "FAILED" + on + " — " + r.Reason
	}
	return "could not tell" + on + ": " + r.Reason
}

func (r runResult) write(w io.Writer) {
	fmt.Fprintf(w, "  Run          %s\n", r.line())
	if r.Skipped {
		return
	}
	if len(r.Screens) > 0 {
		quoted := make([]string, len(r.Screens))
		for i, s := range r.Screens {
			quoted[i] = fmt.Sprintf("%q", s)
		}
		fmt.Fprintf(w, "                 screens tracked while it ran: %s\n", strings.Join(quoted, ", "))
	} else if r.State == runOK {
		fmt.Fprintln(w, "                 no screen was tracked while it ran")
	}
	if r.Booted {
		fmt.Fprintln(w, "                 started the simulator for this; it is still on")
	}
	if r.State == runOK {
		fmt.Fprintln(w, "                 this is about the Debug build; whether every configuration has what the init call reads is yours to confirm")
	}
}

// doctorRow is the run as one of doctor's checks. One that showed nothing is a
// warning that still fails doctor: it isn't known to work.
func (r runResult) doctorRow() DoctorResult {
	row := DoctorResult{Check: "run", Screen: "-", File: "-", TrackedAs: "-", Overlay: "-", Status: "pass"}
	if len(r.Screens) > 0 {
		row.TrackedAs = strings.Join(r.Screens, ", ")
	}
	switch r.State {
	case runFailed:
		row.Status = "fail: " + r.Reason
	case runUnknown:
		row.Status = "warn: run: could not tell whether AppStorys starts: " + r.Reason
	}
	return row
}

// err is what a run that isn't a success ends the command with.
func (r runResult) err() error {
	switch r.State {
	case runOK:
		return nil
	case runFailed:
		return &CLIError{Code: ExitFindings, Err: fmt.Errorf("AppStorys did not start in the app: %s", r.Reason)}
	}
	return &CLIError{Code: ExitFindings, Err: fmt.Errorf("could not tell whether AppStorys starts in the app: %s", r.Reason)}
}
