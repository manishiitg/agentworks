package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/platformtools"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var brainSecretNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

func normalizeBrainRoleArg(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "reader", "read":
		return "Reader", nil
	case "editor", "write", "edit":
		return "Editor", nil
	case "owner", "admin":
		return "Owner", nil
	default:
		return "", fmt.Errorf("role must be Reader, Editor, or Owner (got %q)", raw)
	}
}

func extractBrainACLVersion(raw any) string {
	m, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	if v, ok := m["acl_version"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if nested, ok := m["result"].(map[string]any); ok {
		if v, ok := nested["acl_version"].(string); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func (o *options) resolveBrainACLVersion(cmd *cobra.Command, folderPath, explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit), nil
	}
	client, err := o.client()
	if err != nil {
		return "", err
	}
	name, inspectArgs := platformtools.Invocation("brain_access", map[string]any{
		"action":      "inspect",
		"folder_path": folderPath,
	})
	res, err := client.Call(cmd.Context(), name, inspectArgs)
	if err != nil {
		return "", err
	}
	version := extractBrainACLVersion(res)
	if version == "" {
		return "", errors.New("could not determine current folder acl_version; pass --expected-acl-version explicitly")
	}
	return version, nil
}

// brainCommand is Brain administration for the signed-in person & CLI/agent tooling:
// - `brain access`: inspect/list/grant/revoke folder permissions and manage service accounts via `brain_access`
// - `brain secret`: manage Brain's own secrets (values typed directly with hidden input, never through chat).
func brainCommand(o *options) *cobra.Command {
	brain := &cobra.Command{Use: "brain", Short: "Brain administration for the signed-in person"}

	access := &cobra.Command{Use: "access", Short: "Inspect and configure Brain folder access (admin / folder owner)"}
	access.AddCommand(&cobra.Command{
		Use:   "inspect [FOLDER]",
		Args:  cobra.MaximumNArgs(1),
		Short: "Inspect effective role and grants for a Brain folder (empty = root)",
		RunE: func(cmd *cobra.Command, args []string) error {
			folder := ""
			if len(args) > 0 {
				folder = strings.TrimSpace(args[0])
			}
			return o.callWithArguments(cmd, "brain_access", map[string]any{
				"action":      "inspect",
				"folder_path": folder,
			})
		},
	})
	access.AddCommand(&cobra.Command{
		Use:   "list [FOLDER]",
		Args:  cobra.MaximumNArgs(1),
		Short: "List Brain folder grants and identities",
		RunE: func(cmd *cobra.Command, args []string) error {
			folder := ""
			if len(args) > 0 {
				folder = strings.TrimSpace(args[0])
			}
			return o.callWithArguments(cmd, "brain_access", map[string]any{
				"action":      "list",
				"folder_path": folder,
			})
		},
	})

	var grantACLVersion, grantRequestID, grantScope, grantTeam string
	grantCmd := &cobra.Command{
		Use:   "grant FOLDER [IDENTITY] ROLE",
		Args:  cobra.RangeArgs(2, 3),
		Short: "Grant Reader, Editor, or Owner access on a Brain folder (organization, team, or person; use \"\" for root)",
		RunE: func(cmd *cobra.Command, args []string) error {
			folder := strings.TrimSpace(args[0])
			scope := strings.ToLower(strings.TrimSpace(grantScope))
			team := strings.TrimSpace(grantTeam)
			if scope == "" && team != "" {
				scope = "team"
			}
			var identity, roleArg string
			if len(args) == 2 {
				roleArg = args[1]
				if scope != "organization" && team == "" {
					return errors.New("pass IDENTITY (or use --scope organization / --team <team>)")
				}
			} else {
				if scope == "team" && team == "" {
					team = strings.TrimSpace(args[1])
				} else {
					identity = strings.TrimSpace(args[1])
				}
				roleArg = args[2]
			}
			role, err := normalizeBrainRoleArg(roleArg)
			if err != nil {
				return err
			}
			aclVersion, err := o.resolveBrainACLVersion(cmd, folder, grantACLVersion)
			if err != nil {
				return err
			}
			reqID := strings.TrimSpace(grantRequestID)
			if reqID == "" {
				reqID = uuid.NewString()
			}
			payload := map[string]any{
				"action":               "grant",
				"folder_path":          folder,
				"role":                 role,
				"expected_acl_version": aclVersion,
				"request_id":           reqID,
			}
			if scope != "" {
				payload["scope"] = scope
			}
			if team != "" {
				payload["team_id"] = team
			}
			if identity != "" {
				payload["identity_id"] = identity
			}
			return o.callWithArguments(cmd, "brain_access", payload)
		},
	}
	grantCmd.Flags().StringVar(&grantScope, "scope", "", "Grant scope: organization, team, or person (default person)")
	grantCmd.Flags().StringVar(&grantTeam, "team", "", "Company Team ID or name (implies --scope team)")
	grantCmd.Flags().StringVar(&grantACLVersion, "expected-acl-version", "", "Expected folder acl_version (auto-fetched if omitted)")
	grantCmd.Flags().StringVar(&grantRequestID, "request-id", "", "Idempotency request_id (auto-generated if omitted)")
	access.AddCommand(grantCmd)

	var revokeACLVersion, revokeRequestID, revokeScope, revokeTeam string
	revokeCmd := &cobra.Command{
		Use:   "revoke FOLDER [IDENTITY]",
		Args:  cobra.RangeArgs(1, 2),
		Short: "Revoke a direct grant on a Brain folder (organization, team, or person; use \"\" for root)",
		RunE: func(cmd *cobra.Command, args []string) error {
			folder := strings.TrimSpace(args[0])
			scope := strings.ToLower(strings.TrimSpace(revokeScope))
			team := strings.TrimSpace(revokeTeam)
			if scope == "" && team != "" {
				scope = "team"
			}
			var identity string
			if len(args) == 1 {
				if scope != "organization" && team == "" {
					return errors.New("pass IDENTITY (or use --scope organization / --team <team>)")
				}
			} else {
				if scope == "team" && team == "" {
					team = strings.TrimSpace(args[1])
				} else {
					identity = strings.TrimSpace(args[1])
				}
			}
			aclVersion, err := o.resolveBrainACLVersion(cmd, folder, revokeACLVersion)
			if err != nil {
				return err
			}
			reqID := strings.TrimSpace(revokeRequestID)
			if reqID == "" {
				reqID = uuid.NewString()
			}
			payload := map[string]any{
				"action":               "revoke",
				"folder_path":          folder,
				"expected_acl_version": aclVersion,
				"request_id":           reqID,
			}
			if scope != "" {
				payload["scope"] = scope
			}
			if team != "" {
				payload["team_id"] = team
			}
			if identity != "" {
				payload["identity_id"] = identity
			}
			return o.callWithArguments(cmd, "brain_access", payload)
		},
	}
	revokeCmd.Flags().StringVar(&revokeScope, "scope", "", "Grant scope: organization, team, or person (default person)")
	revokeCmd.Flags().StringVar(&revokeTeam, "team", "", "Company Team ID or name (implies --scope team)")
	revokeCmd.Flags().StringVar(&revokeACLVersion, "expected-acl-version", "", "Expected folder acl_version (auto-fetched if omitted)")
	revokeCmd.Flags().StringVar(&revokeRequestID, "request-id", "", "Idempotency request_id (auto-generated if omitted)")
	access.AddCommand(revokeCmd)

	serviceAccount := &cobra.Command{Use: "service-account", Short: "Create or disable Brain service accounts (admin)"}
	var saCreateReqID string
	saCreateCmd := &cobra.Command{
		Use:   "create NAME",
		Args:  cobra.ExactArgs(1),
		Short: "Create a Brain service account",
		RunE: func(cmd *cobra.Command, args []string) error {
			reqID := strings.TrimSpace(saCreateReqID)
			if reqID == "" {
				reqID = uuid.NewString()
			}
			return o.callWithArguments(cmd, "brain_access", map[string]any{
				"action":     "create_service_account",
				"name":       strings.TrimSpace(args[0]),
				"request_id": reqID,
			})
		},
	}
	saCreateCmd.Flags().StringVar(&saCreateReqID, "request-id", "", "Idempotency request_id (auto-generated if omitted)")
	serviceAccount.AddCommand(saCreateCmd)

	var saDisableReqID string
	saDisableCmd := &cobra.Command{
		Use:   "disable IDENTITY",
		Args:  cobra.ExactArgs(1),
		Short: "Disable a Brain service account",
		RunE: func(cmd *cobra.Command, args []string) error {
			reqID := strings.TrimSpace(saDisableReqID)
			if reqID == "" {
				reqID = uuid.NewString()
			}
			return o.callWithArguments(cmd, "brain_access", map[string]any{
				"action":      "disable_service_account",
				"identity_id": strings.TrimSpace(args[0]),
				"request_id":  reqID,
			})
		},
	}
	saDisableCmd.Flags().StringVar(&saDisableReqID, "request-id", "", "Idempotency request_id (auto-generated if omitted)")
	serviceAccount.AddCommand(saDisableCmd)
	access.AddCommand(serviceAccount)
	brain.AddCommand(access)

	secret := &cobra.Command{Use: "secret", Short: "Brain's own secrets (for example the Git backup token)"}
	secret.AddCommand(&cobra.Command{
		Use: "set NAME", Args: cobra.ExactArgs(1), Short: "Set a Brain secret; the value is typed with hidden input",
		Long: "Prompts for the value with hidden input in a real terminal, sends it over your own sign-in and prints only the name. " +
			"It refuses when stdin is not a terminal or when run under a coding agent: type it yourself.\n" +
			"Name the secret in the backup setup (brain_access configure_backup pat_secret=NAME) so no token passes through a chat.",
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(args[0])
			if !brainSecretNamePattern.MatchString(name) {
				return errors.New("secret names use letters, digits and underscores, starting with a letter")
			}
			if err := personTerminal("brain secret set", "set a Brain secret", "run `agentworks brain secret set "+name+"` yourself in your own terminal"); err != nil {
				return err
			}
			fmt.Fprintf(o.stderr, "Value for %s (hidden): ", name)
			value, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(o.stderr)
			if err != nil {
				return fmt.Errorf("could not read the value: %w", err)
			}
			if strings.TrimSpace(string(value)) == "" {
				return errors.New("the value is empty; nothing was changed")
			}
			client, err := o.client()
			if err != nil {
				return err
			}
			result, err := client.BrainSecretSet(cmd.Context(), name, string(value))
			for i := range value {
				value[i] = 0
			}
			if err != nil {
				return err
			}
			fmt.Fprintf(o.stderr, "Set %s.\n", name)
			return o.output(map[string]any{"secret": name, "result": result})
		},
	})
	secret.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, Short: "List the names of Brain's secrets (never values)", RunE: func(cmd *cobra.Command, _ []string) error {
		return o.callWithArguments(cmd, "brain_admin", map[string]any{"action": "secrets_list"})
	}})
	secret.AddCommand(&cobra.Command{Use: "delete NAME", Args: cobra.ExactArgs(1), Short: "Delete a Brain secret by name", RunE: func(cmd *cobra.Command, args []string) error {
		return o.callWithArguments(cmd, "brain_admin", map[string]any{"action": "secrets_delete", "name": strings.TrimSpace(args[0])})
	}})
	brain.AddCommand(secret)
	return brain
}
