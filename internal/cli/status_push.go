package cli

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/appversal/appstorys-cli/internal/api"
	"github.com/appversal/appstorys-cli/internal/patch"
)

// PushPayload is exactly what `status --push` sends. File paths and the
// branch name are HMAC-hashed with the repo's link.path_key, which never
// leaves the machine. Screen, event and position names are sent as they
// are: they're the dashboard's targeting keys. No source code, no
// absolute paths, no Next/Manual commands (they contain the local root).
type PushPayload struct {
	SchemaVersion int         `json:"schemaVersion"`
	CLIVersion    string      `json:"cliVersion"`
	AppID         string      `json:"appId"`
	Actor         string      `json:"actor"` // human | agent
	Git           PushGit     `json:"git"`
	Platforms     []string    `json:"platforms"`
	Complete      bool        `json:"complete"`
	Summary       PushSummary `json:"summary"`
	Checks        []PushCheck `json:"checks"`
}

// PushGit identifies the code the report describes.
type PushGit struct {
	Commit          string `json:"commit,omitempty"`
	BranchHash      string `json:"branchHash,omitempty"`
	IsDefaultBranch bool   `json:"isDefaultBranch"`
	Dirty           bool   `json:"dirty"`
}

// PushSummary counts checks by status.
type PushSummary struct {
	Pass    int `json:"pass"`
	Fail    int `json:"fail"`
	Warn    int `json:"warn"`
	Unknown int `json:"unknown"`
	Skip    int `json:"skip"`
}

// PushCheck is a StatusCheck with its location hashed.
type PushCheck struct {
	ID       string `json:"id"`
	Platform string `json:"platform"`
	Status   string `json:"status"`
	Title    string `json:"title"`
	Reason   string `json:"reason,omitempty"`
	FileHash string `json:"fileHash,omitempty"`
	Line     int    `json:"line,omitempty"`
	HasFix   bool   `json:"hasFix"` // the CLI has a command that fixes it
}

// pathish matches a relative source or build file path inside a
// free-text reason, so it can be hashed too. packagePath is a folder in one.
var (
	pathish     = regexp.MustCompile("[^\\s,;:'\"`]+\\.(?:kt|kts|java|dart|tsx|ts|jsx|js|mjs|cjs|xml|gradle|yaml|yml|json|lock|toml|swift|plist|pbxproj|xcodeproj|xcworkspace|resolved|xcconfig|storyboard|xib|entitlements|properties)\\b")
	packagePath = regexp.MustCompile(`(the local package at )(.+?)(, wh)`)
)

// hidePaths gives each path in reason to hash. isFile tells one with a space in
// it, or in brackets, from the words before it.
func hidePaths(reason string, isFile func(string) bool, hash func(string) string) string {
	reason = packagePath.ReplaceAllStringFunc(reason, func(s string) string {
		m := packagePath.FindStringSubmatch(s)
		return m[1] + hash(m[2]) + m[3]
	})
	var out strings.Builder
	at := 0
	for _, m := range pathish.FindAllStringIndex(reason, -1) {
		if m[0] < at {
			continue
		}
		start := -1
		for i := at; i < m[1]; i++ {
			if (i == at || strings.IndexByte(" ('\"`", reason[i-1]) >= 0) && isFile(reason[i:m[1]]) {
				start = i
				break
			}
		}
		if start < 0 {
			start = m[0]
			for p := reason[start:m[1]]; p[0] == '(' && strings.Count(p, "(") > strings.Count(p, ")"); p = p[1:] {
				start++
			}
		}
		path := reason[start:m[1]]
		if path != "Info.plist" { // every iOS app has one
			path = hash(path)
		}
		out.WriteString(reason[at:start] + path)
		at = m[1]
	}
	return out.String() + reason[at:]
}

func buildPushPayload(report StatusReport, appID, pathKey, actor string, git PushGit) PushPayload {
	h := func(kind, s string) string {
		m := hmac.New(sha256.New, []byte(pathKey))
		m.Write([]byte(kind + ":" + s))
		return hex.EncodeToString(m.Sum(nil))[:16]
	}
	p := PushPayload{
		SchemaVersion: 1,
		CLIVersion:    report.CLIVersion,
		AppID:         appID,
		Actor:         actor,
		Git:           git,
		Platforms:     report.Platforms,
		Complete:      report.Complete,
		Summary:       PushSummary(report.Summary),
	}
	if p.Git.BranchHash != "" {
		p.Git.BranchHash = h("branch", p.Git.BranchHash)
	}
	files := map[string]bool{}
	for _, c := range report.Checks {
		files[c.File] = c.File != ""
	}
	isFile := func(path string) bool {
		if files[path] || report.root == "" {
			return files[path]
		}
		_, err := os.Stat(filepath.Join(report.root, filepath.FromSlash(path)))
		return err == nil
	}
	for _, c := range report.Checks {
		pc := PushCheck{
			ID: c.ID, Platform: c.Platform, Status: c.Status, Title: c.Title, Line: c.Line,
			HasFix: c.Next != "",
			Reason: hidePaths(c.Reason, isFile, func(path string) string { return "file:" + h("path", path) }),
		}
		if c.File != "" {
			pc.FileHash = h("path", c.File)
		}
		p.Checks = append(p.Checks, pc)
	}
	return p
}

// gitState reads the commit, branch (unhashed; buildPushPayload hashes
// it) and whether the tree is dirty. Outside a git repo it's all empty.
func gitState(root string) PushGit {
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	g := PushGit{Commit: run("rev-parse", "HEAD")}
	if g.Commit == "" {
		return PushGit{}
	}
	branch := run("rev-parse", "--abbrev-ref", "HEAD")
	if branch != "HEAD" { // detached
		g.BranchHash = branch
	}
	def := strings.TrimPrefix(run("symbolic-ref", "--short", "refs/remotes/origin/HEAD"), "origin/")
	if def == "" {
		def = "main"
		if run("rev-parse", "--verify", "--quiet", "refs/heads/main") == "" && run("rev-parse", "--verify", "--quiet", "refs/heads/master") != "" {
			def = "master"
		}
	}
	g.IsDefaultBranch = branch == def
	clean, err := patch.GitClean(root)
	g.Dirty = err == nil && !clean
	return g
}

// pushStatus uploads report. Problems the developer must fix (not linked,
// wrong account, expired login) are returned as errors; a backend or
// network failure only prints a warning, so it never changes what
// `status` itself exits with.
func pushStatus(ctx context.Context, app *App, report StatusReport, actor string) error {
	client, err := linkedClient(ctx, app)
	var cliErr *CLIError
	if errors.As(err, &cliErr) {
		return err
	}
	if err != nil {
		return pushFailure(app, err)
	}
	link := app.Config.Link

	payload := buildPushPayload(report, link.AppID, link.PathKey, actor, gitState(app.Root))
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	// One key per push, reused across its retries, so a retried upload
	// replays the same report instead of creating a second one.
	res, err := client.PushReport(ctx, body, newUUID())
	if err != nil {
		return pushFailure(app, err)
	}
	if res.DashboardURL != "" {
		fmt.Fprintf(app.ErrOut, "Pushed integration report: %s\n", res.DashboardURL)
	} else {
		fmt.Fprintln(app.ErrOut, "Pushed integration report.")
	}
	return nil
}

// linkedClient returns a client for the repo's linked app. Problems the
// developer must fix (not linked, expired login, another account's app)
// come back as *CLIError; a network or backend failure as a plain error.
func linkedClient(ctx context.Context, app *App) (*api.Client, error) {
	link := app.Config.Link
	if link.AppID == "" || link.PathKey == "" {
		return nil, &CLIError{Code: ExitUsageOrConfig, Err: errors.New("this repo isn't linked: run `appstorys-cli link` first")}
	}
	e, err := endpoints(app)
	if err != nil {
		return nil, err
	}
	client, err := api.NewClient(ctx, e, api.NewTokenStore(e.AuthURL))
	if err != nil {
		return nil, &CLIError{Code: ExitUsageOrConfig, Err: err}
	}
	id, err := client.WhoAmI(ctx)
	if err != nil {
		if isAuthError(err) {
			return nil, &CLIError{Code: ExitUsageOrConfig, Err: err}
		}
		return nil, err // a network or backend problem; the caller decides how loud to be
	}
	if id.AppID != link.AppID {
		return nil, &CLIError{Code: ExitRefused, Err: fmt.Errorf(
			"this repo is linked to app %s (%s) but you're logged in to the account for app %s (%s)",
			link.AppName, link.AppID, id.AppName, id.AppID)}
	}
	return client, nil
}

func isAuthError(err error) bool {
	var herr *api.HTTPError
	return errors.Is(err, api.ErrLoginExpired) || (errors.As(err, &herr) && (herr.Status == 401 || herr.Status == 403))
}

func pushFailure(app *App, err error) error {
	if isAuthError(err) {
		return &CLIError{Code: ExitUsageOrConfig, Err: err}
	}
	fmt.Fprintf(app.ErrOut, "warning: couldn't push the integration report (the checks above are unaffected): %v\n", err)
	return nil
}

// newUUID returns a random (version 4) UUID, the backend's Idempotency-Key
// format.
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand doesn't fail on supported platforms
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
