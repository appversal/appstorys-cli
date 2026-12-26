package cli

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"golang.org/x/oauth2"

	"github.com/appversal/appstorys-cli/internal/api"
	"github.com/appversal/appstorys-cli/internal/config"
)

func newLinkCmd() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "link",
		Short: "Log in to AppStorys and link this repo to your app",
		Long: "Logs in with a one-time code you approve in the AppStorys dashboard, stores the CLI login " +
			"in the OS keychain, and writes a `link:` section to .appstorys-cli.yaml naming the app and a " +
			"locally generated key for hashing file paths. Nothing is sent to AppStorys except by " +
			"`status --push` after this. The login belongs to this machine; the link section belongs to the repo.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())
			ctx := cmd.Context()

			e, err := endpoints(app)
			if err != nil {
				return err
			}
			path := config.Path(app.Root, app.ConfigPath)
			if err := config.CheckEditable(path, "link"); err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}

			tok, err := api.DeviceLogin(ctx, e, func(da *oauth2.DeviceAuthResponse) {
				url := da.VerificationURIComplete
				if url == "" {
					url = da.VerificationURI
				}
				fmt.Fprintf(app.ErrOut, "To link this repo, open %s\nand enter the code: %s\n\nWaiting for approval in the browser...\n", url, da.UserCode)
			})
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}

			store := api.NewTokenStore(e.AuthURL)
			usedFile, err := store.Save(tok)
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}
			if usedFile {
				fmt.Fprintln(app.ErrOut, "No OS keychain is available here, so the login was saved to a file only your user can read.")
			}

			client, err := api.NewClient(ctx, e, store)
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}
			id, err := client.WhoAmI(ctx)
			if err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("logged in, but couldn't read which app this account owns: %w", err)}
			}

			link := app.Config.Link
			if link.AppID != "" && link.AppID != id.AppID && !force {
				return &CLIError{Code: ExitRefused, Err: fmt.Errorf(
					"this repo is linked to app %s (%s), but you logged in to the account for app %s (%s); log in with the right account, or re-run with --force to re-link the repo",
					link.AppName, link.AppID, id.AppName, id.AppID)}
			}
			if link.AppID != id.AppID {
				link.PathKey = "" // a different app gets fresh hashes
			}
			link.AppID, link.AppName = id.AppID, id.AppName
			if link.PathKey == "" {
				link.PathKey, err = newPathKey()
				if err != nil {
					return err
				}
			}

			if err := config.WriteLink(path, link); err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}
			fmt.Fprintf(app.Out, "Linked to %s (%s). Updated %s; commit it so everyone's hashed paths agree.\n", id.AppName, id.AppID, path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "re-link a repo that's already linked to a different app")
	return cmd
}

func newUnlinkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unlink",
		Short: "Log this machine out of AppStorys (the repo's link section is kept)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())
			e, err := endpoints(app)
			if err != nil {
				return err
			}
			if err := api.NewTokenStore(e.AuthURL).Delete(); err != nil {
				return &CLIError{Code: ExitUsageOrConfig, Err: err}
			}
			fmt.Fprintln(app.Out, "Logged out. Revoke the login in the dashboard too if this machine is lost or shared.")
			return nil
		},
	}
}

func endpoints(app *App) (api.Endpoints, error) {
	e, err := api.Endpoints{
		APIURL:   app.Config.API.URL,
		AuthURL:  app.Config.API.AuthURL,
		ClientID: app.Config.API.ClientID,
	}.Resolve()
	if errors.Is(err, api.ErrNotConfigured) {
		return e, &CLIError{Code: ExitUsageOrConfig, Err: err}
	}
	return e, err
}

func newPathKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating the path key: %w", err)
	}
	return hex.EncodeToString(b), nil
}
