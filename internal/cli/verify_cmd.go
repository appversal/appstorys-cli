package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/api"
	"github.com/appversal/appstorys-cli/internal/output"
)

// verifyPollInterval is how often verify re-reads the dashboard's screens.
var verifyPollInterval = 3 * time.Second

func newVerifyCmd() *cobra.Command {
	var (
		userID      string
		userName    string
		wait        time.Duration
		keepCapture bool
		format      string
		push        bool
		actor       string
	)

	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Prove the integration works on a device, using the SDK's Capture screen button",
		Long: "Turns on screen capture for a test user, so the app shows the SDK's \"Capture screen\" button. " +
			"As you open each screen and tap it, verify checks the captured screen name against the names in " +
			"the code. A capture proves the SDK initialized, tracking ran, and the name the app really sends. " +
			"After waiting, screen capture is turned back off. A one-shot snapshot (--wait 0, the default with " +
			"--format json) leaves it on so you can check again; --keep-capture=false ends it. Needs `appstorys-cli link`.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())
			if format != "table" && format != "json" {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("unknown --format %q", format)}
			}
			if actor != "human" && actor != "agent" {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("--actor must be human or agent, got %q", actor)}
			}
			if !cmd.Flags().Changed("wait") && format == "json" {
				wait = 0 // agents get a snapshot unless they ask to wait
			}

			report, sitesBy, err := buildStatusWithSites(app)
			if err != nil {
				return err
			}
			if blockers := verifyBlockers(report); len(blockers) > 0 {
				return &CLIError{Code: ExitFindings, Err: fmt.Errorf(
					"fix these before verifying on a device (run `appstorys-cli status`): %s", strings.Join(blockers, ", "))}
			}
			cs := screensInCode(sitesBy)
			if len(cs.names) == 0 {
				return &CLIError{Code: ExitFindings, Err: errors.New(
					"the code has no screen calls with literal names, so there is nothing to compare captures against; add screen tracking first (`appstorys-cli status` shows how)")}
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()

			client, err := linkedClient(ctx, app)
			if err != nil {
				return asCLIError(err)
			}
			user, err := pickTestUser(ctx, app, client, userID, userName)
			if err != nil {
				return asCLIError(err)
			}

			if !cmd.Flags().Changed("keep-capture") {
				// One-shot snapshots (agents) need the button to stay on between
				// calls; a waiting run cleans up after itself.
				keepCapture = wait == 0
			}
			appID := app.Config.Link.AppID

			screens, err := client.ListScreens(ctx)
			if err != nil {
				return asCLIError(err)
			}
			current := cs.snapshot(screens)
			var baseline snapshot
			if sess := loadVerifySession(appID, string(user.ID)); sess != nil {
				baseline = sess.baseline()
			} else {
				baseline = current
				images := map[string]string{}
				for k, sc := range current {
					images[k] = sc.Image
				}
				if err := saveVerifySession(verifySession{AppID: appID, UserID: string(user.ID), StartedAt: time.Now(), Images: images}); err != nil {
					fmt.Fprintf(app.ErrOut, "warning: couldn't save the verify session, so captures will be judged per run: %v\n", err)
				}
			}

			enabledNow := false
			if !user.ScreenCaptureEnabled {
				if err := client.SetScreenCapture(ctx, string(user.ID), true); err != nil {
					return asCLIError(fmt.Errorf("turning on screen capture: %w", err))
				}
				enabledNow = true
			}
			// Turn capture off on exit when this run turned it on, or when
			// asked explicitly with --keep-capture=false.
			if !keepCapture && (enabledNow || cmd.Flags().Changed("keep-capture")) {
				defer func() {
					// The run's context may be cancelled (Ctrl-C); cleanup still has to happen.
					cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
					defer cancel()
					if err := client.SetScreenCapture(cctx, string(user.ID), false); err != nil {
						fmt.Fprintf(app.ErrOut, "warning: couldn't turn screen capture off for %s; turn it off in the dashboard: %v\n", user.ID, err)
						return
					}
					endVerifySession(appID)
					fmt.Fprintf(app.ErrOut, "Screen capture turned off for %s.\n", user.ID)
				}()
			} else if wait == 0 {
				fmt.Fprintf(app.ErrOut, "Screen capture is on for test user %s: capture the screens in the app, re-run this to see progress, and finish with `appstorys-cli verify --keep-capture=false`.\n", user.ID)
			}

			now := current
			if wait > 0 {
				now = waitForCaptures(ctx, app, client, cs, baseline, user, wait)
			}
			// After waiting, read the final state, even after Ctrl-C.
			fctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if wait > 0 {
				if latest, err := client.ListScreens(fctx); err == nil {
					now = cs.snapshot(latest)
				}
			}

			report.Checks = append(report.Checks, runtimeChecks(cs, now, baseline)...)
			summarize(&report)

			if format == "json" {
				if err := output.WriteJSON(app.Out, report); err != nil {
					return err
				}
			} else if err := writeVerifyTable(app, report); err != nil {
				return err
			}
			if push {
				if err := pushStatus(fctx, app, report, actor); err != nil {
					return err
				}
			}
			for _, c := range report.Checks {
				if strings.HasPrefix(c.ID, "runtime.") && c.Status == CheckFail {
					return &CLIError{Code: ExitFindings, Err: errors.New("verify found screen names that don't match the code")}
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&userID, "user", "", "the user id the debug build signs in as; made a test user if it isn't one")
	cmd.Flags().StringVar(&userName, "name", "appstorys-cli verify", "display name when --user has to be added as a test user")
	cmd.Flags().DurationVar(&wait, "wait", 10*time.Minute, "how long to wait for captures (0: take one snapshot; the default with --format json)")
	cmd.Flags().BoolVar(&keepCapture, "keep-capture", false, "leave screen capture on when verify exits (default: on for snapshots, off after --wait); --keep-capture=false always turns it off")
	cmd.Flags().StringVar(&format, "format", "table", "output format: table|json")
	cmd.Flags().BoolVar(&push, "push", false, "also upload the code and device checks to the dashboard")
	cmd.Flags().StringVar(&actor, "actor", "human", "who is running this, shown on the dashboard: human|agent")
	return cmd
}

// verifyBlockers lists failing checks that make a device check pointless.
func verifyBlockers(report StatusReport) []string {
	var out []string
	for _, c := range report.Checks {
		switch c.ID {
		case "sdk.dependency", "init.present", "init.single":
			if c.Status == CheckFail {
				out = append(out, c.ID)
			}
		}
	}
	return out
}

func asCLIError(err error) error {
	var cliErr *CLIError
	if errors.As(err, &cliErr) {
		return err
	}
	return &CLIError{Code: ExitUsageOrConfig, Err: err}
}

// pickTestUser resolves which test user to capture as. With --user it
// uses (or adds) that user; without, it uses the only test user, and
// otherwise asks for --user rather than guessing.
func pickTestUser(ctx context.Context, app *App, client *api.Client, userID, userName string) (api.TestUser, error) {
	users, err := client.ListTestUsers(ctx)
	if err != nil {
		return api.TestUser{}, fmt.Errorf("listing test users: %w", err)
	}
	if userID != "" {
		for _, u := range users {
			if string(u.ID) == userID {
				return u, nil
			}
		}
		if err := client.AddTestUser(ctx, userID, userName); err != nil {
			return api.TestUser{}, fmt.Errorf("adding %s as a test user: %w", userID, err)
		}
		fmt.Fprintf(app.ErrOut, "Added %s as a test user.\n", userID)
		return api.TestUser{ID: api.FlexString(userID), Name: userName}, nil
	}
	switch len(users) {
	case 0:
		return api.TestUser{}, &CLIError{Code: ExitUsageOrConfig, Err: errors.New(
			"this account has no test users; pass --user <the user id your debug build signs in as>")}
	case 1:
		return users[0], nil
	default:
		ids := make([]string, len(users))
		for i, u := range users {
			ids[i] = string(u.ID)
			if u.Name != "" {
				ids[i] += " (" + u.Name + ")"
			}
		}
		return api.TestUser{}, &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf(
			"this account has %d test users; pass --user with the one your debug build signs in as: %s", len(users), strings.Join(ids, ", "))}
	}
}

// waitForCaptures polls until every code screen is captured, the wait
// runs out, or the developer presses Ctrl-C, printing each capture as it
// arrives.
func waitForCaptures(ctx context.Context, app *App, client *api.Client, cs codeScreens, baseline snapshot, user api.TestUser, wait time.Duration) snapshot {
	label := string(user.ID)
	if user.Name != "" && user.Name != label {
		label += " (" + user.Name + ")"
	}
	fmt.Fprintf(app.ErrOut, "Screen capture is on for test user %s.\n", label)
	fmt.Fprintf(app.ErrOut, "In the app, signed in as that user, open each screen below and tap \"Capture screen\".\n")
	fmt.Fprintf(app.ErrOut, "The button appears after the next screen change (or relaunch the app). Ctrl-C to finish early.\n\n")
	for _, n := range cs.names {
		fmt.Fprintf(app.ErrOut, "  - %s\n", n)
	}
	fmt.Fprintln(app.ErrOut)

	deadline := time.Now().Add(wait)
	now := baseline
	reported := map[string]bool{}
	ticker := time.NewTicker(verifyPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return now
		case <-ticker.C:
		}
		screens, err := client.ListScreens(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return now
			}
			fmt.Fprintf(app.ErrOut, "warning: couldn't read screens, retrying: %v\n", err)
			continue
		}
		now = cs.snapshot(screens)
		inCode := map[string]bool{}
		for _, n := range cs.names {
			inCode[cs.key(n)] = true
		}
		for k, sc := range now {
			if reported[k] || !capturedSince(k, now, baseline) {
				continue
			}
			reported[k] = true
			if inCode[k] {
				fmt.Fprintf(app.ErrOut, "  ✓ %s captured\n", sc.Name)
			} else {
				fmt.Fprintf(app.ErrOut, "  ✗ %s captured, but no screen call in the code uses that name\n", sc.Name)
			}
		}
		if cs.allCapturedThisRun(now, baseline) {
			fmt.Fprintln(app.ErrOut, "\nEvery screen in the code has been captured.")
			return now
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(app.ErrOut, "\nStopped waiting after %s.\n", wait)
			return now
		}
	}
}

func writeVerifyTable(app *App, report StatusReport) error {
	var rows [][]string
	var static StatusSummary
	for _, c := range report.Checks {
		if !strings.HasPrefix(c.ID, "runtime.") {
			switch c.Status {
			case CheckPass:
				static.Pass++
			case CheckFail:
				static.Fail++
			}
			continue
		}
		detail := c.Reason
		if c.Manual != "" && c.Status != CheckPass {
			detail += " → " + c.Manual
		}
		rows = append(rows, []string{c.Status, c.ID, detail})
	}
	fmt.Fprintln(app.Out)
	if err := output.WriteTable(app.Out, []string{"status", "check", "detail"}, rows); err != nil {
		return err
	}
	fmt.Fprintf(app.Out, "\nCode checks: %s passed, %s failed (`appstorys-cli status` has the details).\n",
		strconv.Itoa(static.Pass), strconv.Itoa(static.Fail))
	return nil
}
