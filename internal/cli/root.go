package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/config"
)

// NewRootCmd builds the appstorys-cli root command with its global flags
// and subcommands.
func NewRootCmd() *cobra.Command {
	var (
		root    string
		cfgPath string
		noColor bool
		quiet   bool
		verbose bool
	)

	root = "."

	cmd := &cobra.Command{
		Use:           "appstorys-cli",
		Short:         "Inventory, validate, register and suggest AppStorys SDK instrumentation",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			root := followLink(root)
			cfg, err := config.Load(config.LoadOptions{
				Root:         root,
				ExplicitPath: cfgPath,
				Env:          environMap(),
			})
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}
			app := &App{
				Config:     cfg,
				ConfigPath: cfgPath,
				Root:       root,
				Out:        cmd.OutOrStdout(),
				ErrOut:     cmd.ErrOrStderr(),
				NoColor:    noColor,
				Quiet:      quiet,
				Verbose:    verbose,

				UpdateNotice: startUpdateCheck(quiet),
			}
			cmd.SetContext(withApp(cmd.Context(), app))
			return nil
		},
	}

	cmd.PersistentFlags().StringVar(&root, "root", root, "project root to operate on")
	cmd.PersistentFlags().StringVar(&cfgPath, "config", "", "path to .appstorys-cli.yaml (default: <root>/.appstorys-cli.yaml)")
	cmd.PersistentFlags().BoolVar(&noColor, "no-color", false, "disable colored output")
	cmd.PersistentFlags().BoolVar(&quiet, "quiet", false, "suppress non-essential output")
	cmd.PersistentFlags().BoolVar(&verbose, "verbose", false, "print additional diagnostic detail")

	cmd.AddCommand(newVersionCmd())
	cmd.AddCommand(newConfigCmd())
	cmd.AddCommand(newScanCmd())
	cmd.AddCommand(newLintCmd())
	cmd.AddCommand(newValidateCmd())
	cmd.AddCommand(newEventsCmd())
	cmd.AddCommand(newDoctorCmd())
	cmd.AddCommand(newStatusCmd())
	cmd.AddCommand(newSweepCmd())
	cmd.AddCommand(newLinkCmd())
	cmd.AddCommand(newUnlinkCmd())
	cmd.AddCommand(newTokenCmd())
	cmd.AddCommand(newVerifyCmd())
	cmd.AddCommand(newSetupCmd())
	cmd.AddCommand(newInitCmd())
	cmd.AddCommand(newIntegrateCmd())
	cmd.AddCommand(newSkillCmd())

	return cmd
}

// followLink is the folder root points to when it is itself a symlink: walking
// the link finds no files, so unchecked code would look clean. A broken link is
// left to fail as it is.
func followLink(root string) string {
	if info, err := os.Lstat(root); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return root
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return root
	}
	return real
}

// Execute runs the root command and returns the process exit code.
func Execute() int { return executeArgs(os.Args[1:], os.Stdout, os.Stderr) }

func executeArgs(args []string, stdout, stderr io.Writer) int {
	root := NewRootCmd()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	cmd, err := root.ExecuteC()
	code := exitCode(err, stderr)
	// Last, so it isn't lost above the command's own output, and on stderr, so
	// what a script reads doesn't change. version prints it itself.
	if ctx := cmd.Context(); ctx != nil && cmd.Name() != "version" {
		if app, ok := ctx.Value(appContextKey{}).(*App); ok {
			if notice := app.updateNotice(); notice != "" {
				fmt.Fprintln(stderr, "\n"+notice)
			}
		}
	}
	return code
}

// exitCode says what went wrong, if anything, and returns the exit code for it.
func exitCode(err error, stderr io.Writer) int {
	if err == nil {
		return ExitOK
	}
	var cliErr *CLIError
	if errors.As(err, &cliErr) {
		// ExitFindings means the command already printed its findings;
		// repeating a generic "found errors" line would just be noise.
		// Every other failure would otherwise be a bare exit code with no
		// explanation, which is useless to a developer or an agent.
		if cliErr.Code != ExitFindings {
			fmt.Fprintf(stderr, "error: %v\n", cliErr.Err)
		}
		return cliErr.Code
	}
	fmt.Fprintf(stderr, "error: %v\n", err)
	return ExitUsageOrConfig
}

func environMap() map[string]string {
	out := make(map[string]string)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "APPSTORYS_CLI_") {
			continue
		}
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 {
			out[parts[0]] = parts[1]
		}
	}
	return out
}
