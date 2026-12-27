package cmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/database"
	"github.com/krau/ManyACG/internal/model/entity"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/internal/shared"
	"github.com/krau/ManyACG/internal/shared/errs"
	"github.com/spf13/cobra"
	"github.com/unvgo/ouid"
)

var (
	apiKeyCustom      string
	apiKeyPermissions string
	apiKeyDesc        string
	apiKeyJSON        bool
	apiKeyReveal      bool
)

var apiKeyCmd = &cobra.Command{
	Use:         "apikey",
	Short:       "Manage API keys for programmatic access",
	Annotations: map[string]string{mainCommandAnnotation: "true"},
}

func openAPIKeyService(ctx context.Context) (*service.Service, func() error, error) {
	cfg := runtimecfg.Get()
	db, err := database.Open(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	serv := service.NewService(db, nil, nil, nil, nil, cfg.Storage)
	return serv, db.Close, nil
}

// resolveAPIKeyTarget finds an API key either by its 24-hex OUID or by its raw key string.
func resolveAPIKeyTarget(ctx context.Context, serv *service.Service, target string) (*entity.ApiKey, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("api key id or value is required")
	}
	if id, err := ouid.FromObjectIDHex(target); err == nil {
		if ent, getErr := serv.GetApiKeyByID(ctx, id); getErr == nil {
			return ent, nil
		} else if !errors.Is(getErr, errs.ErrRecordNotFound) {
			return nil, getErr
		}
	}
	return serv.GetApiKeyByKey(ctx, target)
}

var apiKeyCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new API key",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		perms, err := parsePermissionList(apiKeyPermissions)
		if err != nil {
			return err
		}
		key := strings.TrimSpace(apiKeyCustom)
		if key == "" {
			key, err = generateAPIKey()
			if err != nil {
				return err
			}
		} else if err := validateCustomAPIKey(key); err != nil {
			return err
		}

		serv, closeDB, err := openAPIKeyService(cmd.Context())
		if err != nil {
			return err
		}
		defer func() { _ = closeDB() }()

		created, err := serv.CreateApiKey(cmd.Context(), key, perms, apiKeyDesc)
		if err != nil {
			return err
		}
		if apiKeyJSON {
			enc, err := json.MarshalIndent(created, "", "  ")
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(enc))
			return nil
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Created API key:\n  ID:          %s\n  Key:         %s\n  Permissions: %s\n  Description: %s\n",
			created.ID.Hex(),
			created.Key,
			formatPermissions(created.Permissions),
			created.Description,
		)
		return nil
	},
}

var apiKeyListCmd = &cobra.Command{
	Use:   "list",
	Short: "List existing API keys",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		serv, closeDB, err := openAPIKeyService(cmd.Context())
		if err != nil {
			return err
		}
		defer func() { _ = closeDB() }()

		keys, err := serv.ListApiKeys(cmd.Context())
		if err != nil {
			return err
		}
		if apiKeyJSON {
			type item struct {
				ID          string              `json:"id"`
				Key         string              `json:"key"`
				Permissions []shared.Permission `json:"permissions"`
				Description string              `json:"description"`
			}
			out := make([]item, 0, len(keys))
			for _, k := range keys {
				shown := maskAPIKey(k.Key)
				if apiKeyReveal {
					shown = k.Key
				}
				out = append(out, item{
					ID:          k.ID.Hex(),
					Key:         shown,
					Permissions: k.Permissions,
					Description: k.Description,
				})
			}
			enc, err := json.MarshalIndent(out, "", "  ")
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), string(enc))
			return nil
		}
		if len(keys) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "No API keys found.")
			return nil
		}
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tKEY\tPERMISSIONS\tDESCRIPTION")
		for _, k := range keys {
			shown := maskAPIKey(k.Key)
			if apiKeyReveal {
				shown = k.Key
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
				k.ID.Hex(),
				shown,
				formatPermissions(k.Permissions),
				k.Description,
			)
		}
		return w.Flush()
	},
}

var apiKeyDeleteCmd = &cobra.Command{
	Use:   "delete <id-or-key>",
	Short: "Delete an API key by ID or key value",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		serv, closeDB, err := openAPIKeyService(cmd.Context())
		if err != nil {
			return err
		}
		defer func() { _ = closeDB() }()

		ent, err := resolveAPIKeyTarget(cmd.Context(), serv, args[0])
		if err != nil {
			return err
		}
		if err := serv.DeleteApiKeyByID(cmd.Context(), ent.ID); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Deleted API key %s (%s)\n", ent.ID.Hex(), maskAPIKey(ent.Key))
		return nil
	},
}

func init() {
	apiKeyCreateCmd.Flags().StringVar(&apiKeyCustom, "key", "", "Custom API key string (auto-generated if empty)")
	apiKeyCreateCmd.Flags().StringVarP(&apiKeyPermissions, "permissions", "p", "fetch_artwork,post_artwork,edit_artwork", "Comma-separated permissions ("+strings.Join(shared.PermissionNames(), ",")+")")
	apiKeyCreateCmd.Flags().StringVarP(&apiKeyDesc, "desc", "d", "", "Human-readable description")
	apiKeyCreateCmd.Flags().BoolVar(&apiKeyJSON, "json", false, "Output as JSON")

	apiKeyListCmd.Flags().BoolVar(&apiKeyJSON, "json", false, "Output as JSON")
	apiKeyListCmd.Flags().BoolVar(&apiKeyReveal, "reveal", false, "Show full API key strings")

	apiKeyCmd.AddCommand(apiKeyCreateCmd, apiKeyListCmd, apiKeyDeleteCmd)
	rootCmd.AddCommand(apiKeyCmd)
}

func validateCustomAPIKey(key string) error {
	if len(key) < 8 {
		return fmt.Errorf("custom API key must be at least 8 characters long")
	}
	for _, r := range key {
		if r > unicode.MaxASCII || unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("custom API key must contain only visible ASCII characters without whitespace")
		}
	}
	return nil
}

func generateAPIKey() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random api key: %w", err)
	}
	return "macg_" + hex.EncodeToString(buf), nil
}

func parsePermissionList(raw string) ([]shared.Permission, error) {
	parts := strings.Split(raw, ",")
	seen := make(map[shared.Permission]struct{}, len(parts))
	out := make([]shared.Permission, 0, len(parts))
	for _, p := range parts {
		token := strings.TrimSpace(p)
		if token == "" {
			continue
		}
		parsed, err := shared.ParsePermission(token)
		if err != nil {
			return nil, fmt.Errorf("invalid permission %q (valid: %s)", token, strings.Join(shared.PermissionNames(), ", "))
		}
		if _, dup := seen[parsed]; dup {
			continue
		}
		seen[parsed] = struct{}{}
		out = append(out, parsed)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one permission is required")
	}
	return out, nil
}

func formatPermissions(perms []shared.Permission) string {
	names := make([]string, len(perms))
	for i, p := range perms {
		names[i] = p.String()
	}
	return strings.Join(names, ",")
}

func maskAPIKey(key string) string {
	runes := []rune(key)
	switch {
	case len(runes) < 12:
		return "****"
	case len(runes) < 20:
		return string(runes[:2]) + "..." + string(runes[len(runes)-2:])
	default:
		return string(runes[:6]) + "..." + string(runes[len(runes)-4:])
	}
}
