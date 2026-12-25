package cmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
	apiKeyQuota       int
	apiKeyDesc        string
	apiKeyJSON        bool
	apiKeyReveal      bool
	apiKeyQuotaSet    bool
	apiKeyUnlimited   bool
	apiKeyQuotaDelta  int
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
		if apiKeyQuota < 0 {
			return fmt.Errorf("quota must be >= 0 (0 means unlimited)")
		}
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

		created, err := serv.CreateApiKey(cmd.Context(), key, apiKeyQuota, perms, apiKeyDesc)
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
		fmt.Fprintf(cmd.OutOrStdout(), "Created API key:\n  ID:          %s\n  Key:         %s\n  Permissions: %s\n  Quota:       %s\n  Description: %s\n",
			created.ID.Hex(),
			created.Key,
			formatPermissions(created.Permissions),
			formatQuota(created.Used, created.Quota),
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
				Used        int                 `json:"used"`
				Quota       int                 `json:"quota"`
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
					Used:        k.Used,
					Quota:       k.Quota,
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
		fmt.Fprintln(w, "ID\tKEY\tUSAGE\tPERMISSIONS\tDESCRIPTION")
		for _, k := range keys {
			shown := maskAPIKey(k.Key)
			if apiKeyReveal {
				shown = k.Key
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
				k.ID.Hex(),
				shown,
				formatQuota(k.Used, k.Quota),
				formatPermissions(k.Permissions),
				k.Description,
			)
		}
		return w.Flush()
	},
}

var apiKeyQuotaCmd = &cobra.Command{
	Use:   "quota <id-or-key> [amount]",
	Short: "Adjust quota of an API key (delta by default; use --delta -N, -- -N, --set, or --unlimited)",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		deltaFlagChanged := cmd.Flags().Changed("delta")
		if apiKeyUnlimited && (apiKeyQuotaSet || deltaFlagChanged) {
			return fmt.Errorf("--unlimited cannot be combined with --set or --delta")
		}
		if apiKeyQuotaSet && deltaFlagChanged {
			return fmt.Errorf("--set and --delta are mutually exclusive")
		}
		var amount int
		switch {
		case apiKeyUnlimited:
			if len(args) > 1 {
				return fmt.Errorf("do not pass an amount with --unlimited")
			}
		case deltaFlagChanged:
			if len(args) > 1 {
				return fmt.Errorf("do not pass a positional amount together with --delta")
			}
			amount = apiKeyQuotaDelta
		default:
			if len(args) != 2 {
				return fmt.Errorf("amount is required unless --unlimited or --delta is set")
			}
			parsed, err := strconv.Atoi(args[1])
			if err != nil {
				return fmt.Errorf("invalid quota amount %q: %w", args[1], err)
			}
			amount = parsed
		}

		serv, closeDB, err := openAPIKeyService(cmd.Context())
		if err != nil {
			return err
		}
		defer func() { _ = closeDB() }()

		ent, err := resolveAPIKeyTarget(cmd.Context(), serv, args[0])
		if err != nil {
			return err
		}

		var updated *entity.ApiKey
		if !apiKeyQuotaSet && !apiKeyUnlimited {
			var ok bool
			updated, ok, err = serv.AdjustApiKeyQuota(cmd.Context(), ent.Key, amount)
			if err != nil {
				return err
			}
			if !ok {
				if updated.Quota == 0 {
					return fmt.Errorf("key currently has unlimited quota (0); use --set <n> to assign a finite quota")
				}
				return fmt.Errorf("resulting quota %d must be > 0 (use --unlimited to grant unlimited quota)", updated.Quota+amount)
			}
		} else {
			newQuota, err := computeUpdatedQuota(ent.Quota, amount, apiKeyQuotaSet, apiKeyUnlimited)
			if err != nil {
				return err
			}
			if err := serv.SetApiKeyQuota(cmd.Context(), ent.Key, newQuota); err != nil {
				return err
			}
			updated, err = serv.GetApiKeyByID(cmd.Context(), ent.ID)
			if err != nil {
				return err
			}
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Updated API key %s (%s) usage: %s\n",
			updated.ID.Hex(), maskAPIKey(updated.Key), formatQuota(updated.Used, updated.Quota))
		return nil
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
	apiKeyCreateCmd.Flags().IntVarP(&apiKeyQuota, "quota", "q", 0, "Total request quota (0 for unlimited)")
	apiKeyCreateCmd.Flags().StringVarP(&apiKeyDesc, "desc", "d", "", "Human-readable description")
	apiKeyCreateCmd.Flags().BoolVar(&apiKeyJSON, "json", false, "Output as JSON")

	apiKeyListCmd.Flags().BoolVar(&apiKeyJSON, "json", false, "Output as JSON")
	apiKeyListCmd.Flags().BoolVar(&apiKeyReveal, "reveal", false, "Show full API key strings")

	apiKeyQuotaCmd.Flags().BoolVar(&apiKeyQuotaSet, "set", false, "Set absolute quota instead of adding a delta")
	apiKeyQuotaCmd.Flags().BoolVar(&apiKeyUnlimited, "unlimited", false, "Set quota to unlimited (0)")
	apiKeyQuotaCmd.Flags().IntVar(&apiKeyQuotaDelta, "delta", 0, "Signed quota delta to add (supports negative values like --delta -5)")

	apiKeyCmd.AddCommand(apiKeyCreateCmd, apiKeyListCmd, apiKeyQuotaCmd, apiKeyDeleteCmd)
	rootCmd.AddCommand(apiKeyCmd)
}

func computeUpdatedQuota(current, amount int, setAbsolute, unlimited bool) (int, error) {
	if unlimited {
		return 0, nil
	}
	if setAbsolute {
		if amount <= 0 {
			return 0, fmt.Errorf("absolute quota with --set must be > 0 (use --unlimited for unlimited)")
		}
		return amount, nil
	}
	if current == 0 {
		return 0, fmt.Errorf("key currently has unlimited quota (0); use --set <n> to assign a finite quota")
	}
	next := current + amount
	if next <= 0 {
		return 0, fmt.Errorf("resulting quota %d must be > 0 (use --unlimited to grant unlimited quota)", next)
	}
	return next, nil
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

func formatQuota(used, quota int) string {
	if quota == 0 {
		return fmt.Sprintf("%d/unlimited", used)
	}
	return fmt.Sprintf("%d/%d", used, quota)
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
