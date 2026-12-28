package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/spf13/cobra"

	"github.com/appversal/appstorys-cli/internal/api"
	"github.com/appversal/appstorys-cli/internal/output"
)

func newTokenCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Mint, list and revoke the account's SDK API keys",
		Long: "The SDK API keys of the account the CLI is logged in to — the same keys the dashboard's " +
			"API keys page shows. `token create` mints one and prints it once; the CLI never stores a " +
			"key's value. Needs `appstorys-cli link`.",
	}
	cmd.AddCommand(newTokenCreateCmd(), newTokenListCmd(), newTokenRevokeCmd())
	return cmd
}

func newTokenCreateCmd() *cobra.Command {
	var name, scopes, expiresAt string

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Mint an SDK API key and print it once",
		Long: "Mints an SDK API key for the account this repo is linked to and prints the token " +
			"(apstr_live_…) alone on stdout. It is shown this one time — the backend stores only its " +
			"hash — so copy it into the app's build config (BuildConfig.APPSTORYS_API_TOKEN, " +
			"String.fromEnvironment('APPSTORYS_API_TOKEN'), your env file, …). The CLI does not save it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())
			if strings.TrimSpace(name) == "" {
				return &CLIError{Code: ExitUsageOrConfig, Err: errors.New("--name is required: it is the label the dashboard shows for this key")}
			}
			var scopeList []string
			for _, s := range strings.Split(scopes, ",") {
				if s = strings.TrimSpace(s); s != "" {
					scopeList = append(scopeList, s)
				}
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			client, err := linkedClient(ctx, app)
			if err != nil {
				return asCLIError(err)
			}
			key, err := client.CreateAPIKey(ctx, name, scopeList, expiresAt)
			if err != nil {
				return asCLIError(fmt.Errorf("creating the API key: %w — if the connection dropped the key may still exist; `appstorys-cli token list` shows it", err))
			}
			if key.Token == "" {
				return &CLIError{Code: ExitUsageOrConfig, Err: errors.New(
					"the backend didn't return a token; the key may have been created anyway — `appstorys-cli token list` shows it, and `token revoke` removes it")}
			}
			fmt.Fprintln(app.Out, key.Token)
			fmt.Fprintf(app.ErrOut, "Created API key %q (#%s). The token above is not shown again, and this CLI does not store it.\n", key.Name, key.KeyID)
			if key.ExpiresAt != nil {
				fmt.Fprintf(app.ErrOut, "It expires on %s.\n", shortDate(*key.ExpiresAt))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "label for the key, shown in the dashboard (required)")
	cmd.Flags().StringVar(&scopes, "scopes", "", "comma-separated scopes for the key (default: none)")
	cmd.Flags().StringVar(&expiresAt, "expires-at", "", "RFC 3339 expiry, e.g. 2027-01-31T00:00:00Z (default: never)")
	return cmd
}

func newTokenListCmd() *cobra.Command {
	var format string

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the account's SDK API keys",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())
			if format != "table" && format != "json" {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf("unknown --format %q", format)}
			}

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			client, err := linkedClient(ctx, app)
			if err != nil {
				return asCLIError(err)
			}
			keys, err := client.ListAPIKeys(ctx)
			if err != nil {
				return asCLIError(err)
			}
			if format == "json" {
				return output.WriteJSON(app.Out, keys)
			}
			rows := make([][]string, 0, len(keys))
			for _, k := range keys {
				rows = append(rows, []string{
					k.ID, k.KeyID, k.Name,
					shortDate(k.CreatedAt), shortDate(deref(k.LastUsedAt)),
					shortDate(deref(k.ExpiresAt)), apiKeyStatus(k),
				})
			}
			return output.WriteTable(app.Out,
				[]string{"ID", "KEY ID", "NAME", "CREATED", "LAST USED", "EXPIRES", "STATUS"}, rows)
		},
	}
	cmd.Flags().StringVar(&format, "format", "table", "table|json")
	return cmd
}

func newTokenRevokeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <id|key-id>",
		Short: "Revoke an SDK API key",
		Long: "Revokes one of the account's SDK API keys by its id or its key_id (both are in " +
			"`appstorys-cli token list`). The key stops authenticating once the backend's key cache refreshes.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app := FromContext(cmd.Context())

			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			client, err := linkedClient(ctx, app)
			if err != nil {
				return asCLIError(err)
			}
			keys, err := client.ListAPIKeys(ctx)
			if err != nil {
				return asCLIError(err)
			}
			id, ok := api.ResolveAPIKeyID(keys, args[0])
			if !ok {
				return &CLIError{Code: ExitUsageOrConfig, Err: fmt.Errorf(
					"no API key %q in this account; `appstorys-cli token list` shows them", args[0])}
			}
			key, err := client.RevokeAPIKey(ctx, id)
			if err != nil {
				return asCLIError(err)
			}
			fmt.Fprintf(app.Out, "Revoked API key %q (#%s).\n", key.Name, key.KeyID)
			return nil
		},
	}
}

func apiKeyStatus(k api.APIKey) string {
	switch {
	case k.RevokedAt != nil:
		return "revoked"
	case k.IsActive:
		return "active"
	default:
		return "expired"
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// shortDate is the date part of a backend timestamp (RFC 3339), or "-"
// when there is none.
func shortDate(s string) string {
	if s == "" {
		return "-"
	}
	if i := strings.IndexByte(s, 'T'); i > 0 {
		return s[:i]
	}
	return s
}
