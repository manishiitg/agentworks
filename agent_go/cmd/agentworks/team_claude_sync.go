package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type claudeSyncManifestItem struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Digest      string `json:"digest"`
	Provenance  string `json:"provenance,omitempty"`
	CommandSlug string `json:"command_slug"`
	Content     string `json:"content"`
}

type claudeSyncScriptedItem struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Digest      string `json:"digest"`
	Provenance  string `json:"provenance,omitempty"`
	Source      string `json:"source,omitempty"`
	Reason      string `json:"reason"`
}

type claudeSyncManifest struct {
	SetupAllowed    bool                     `json:"setup_allowed"`
	Revision        string                   `json:"revision"`
	AutoItems       []claudeSyncManifestItem `json:"auto_items"`
	ScriptedPending []claudeSyncScriptedItem `json:"scripted_pending"`
	VaultMCPCount   int                      `json:"vault_mcp_count"`
	VaultKeyCount   int                      `json:"vault_key_count"`
}

type claudeSyncLedgerEntry struct {
	ItemID            string `json:"item_id"`
	Kind              string `json:"kind"`
	Name              string `json:"name"`
	Version           string `json:"version,omitempty"`
	AppliedDigest     string `json:"applied_digest"`
	LocalBaselineHash string `json:"local_baseline_hash"`
	FilePath          string `json:"file_path"`
	Conflict          bool   `json:"conflict,omitempty"`
}

type claudeSyncScriptedNotice struct {
	Digest   string `json:"digest"`
	Notified bool   `json:"notified"`
}

type claudeSyncHostScope struct {
	LastRevision    string                              `json:"last_revision,omitempty"`
	LastCheckedAt   time.Time                           `json:"last_checked_at,omitempty"`
	Entries         map[string]claudeSyncLedgerEntry    `json:"entries"`
	ScriptedNoticed map[string]claudeSyncScriptedNotice `json:"scripted_noticed,omitempty"`
}

type claudeSyncLedger struct {
	Scopes map[string]claudeSyncHostScope `json:"scopes"`
}

type claudeSyncOptions struct {
	Force     bool
	Review    bool
	TakeTeam  bool
	SkipIfSSH bool
}

type claudeSyncSummary struct {
	Applied         int
	Updated         int
	Removed         int
	Detached        int
	Conflicts       int
	ScriptedPending []claudeSyncScriptedItem
	NewScripted     []claudeSyncScriptedItem
	VaultMCPCount   int
	VaultKeyCount   int
	SetupAllowed    bool
	SkippedThrottle bool
}

const claudeSyncAutoInterval = 60 * time.Second

func claudeSyncLedgerPath(home string) string {
	return filepath.Join(home, ".agentworks", "claude-sync-ledger.json")
}

func claudeSyncCommandsDir(home string) string {
	return filepath.Join(home, ".claude", "commands")
}

func claudeSyncManagedFile(home, slug string) string {
	return filepath.Join(claudeSyncCommandsDir(home), "aw-"+slug+".md")
}

func claudeSyncSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func claudeSyncHostName() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "local"
	}
	return strings.TrimSpace(h)
}

func isSSHSessionEnv() bool {
	return strings.TrimSpace(os.Getenv("SSH_CONNECTION")) != "" || strings.TrimSpace(os.Getenv("SSH_CLIENT")) != ""
}

func readClaudeSyncLedger(path string) (claudeSyncLedger, error) {
	out := claudeSyncLedger{Scopes: map[string]claudeSyncHostScope{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return claudeSyncLedger{Scopes: map[string]claudeSyncHostScope{}}, nil
	}
	if out.Scopes == nil {
		out.Scopes = map[string]claudeSyncHostScope{}
	}
	return out, nil
}

func writeClaudeSyncLedger(path string, ledger claudeSyncLedger) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomicPrivate(path, data)
}

func writeFileAtomicPrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// applyClaudeSyncManifest reconciles one server+host scope's managed user-scope
// ~/.claude/commands/aw-*.md files against manifest, protecting local edits,
// cleaning up unedited revoked items, and never auto-installing scripted plugins.
func applyClaudeSyncManifest(home, scopeKey string, manifest claudeSyncManifest, opts claudeSyncOptions, now time.Time) (claudeSyncSummary, error) {
	started := time.Now()
	summary := claudeSyncSummary{
		SetupAllowed:    manifest.SetupAllowed,
		VaultMCPCount:   manifest.VaultMCPCount,
		VaultKeyCount:   manifest.VaultKeyCount,
		ScriptedPending: manifest.ScriptedPending,
	}
	ledgerPath := claudeSyncLedgerPath(home)
	ledger, err := readClaudeSyncLedger(ledgerPath)
	if err != nil {
		return summary, err
	}
	scope := ledger.Scopes[scopeKey]
	if scope.Entries == nil {
		scope.Entries = map[string]claudeSyncLedgerEntry{}
	}
	if scope.ScriptedNoticed == nil {
		scope.ScriptedNoticed = map[string]claudeSyncScriptedNotice{}
	}

	// Build desired map; when setup_allowed is false, desired stays empty so no new
	// managed files are installed (and existing unedited ones clean up cleanly).
	desired := map[string]claudeSyncManifestItem{}
	if manifest.SetupAllowed {
		for _, it := range manifest.AutoItems {
			slug := strings.TrimSpace(it.CommandSlug)
			if slug == "" || strings.ContainsAny(slug, "/\\.\x00 ") {
				continue
			}
			contentBytes := []byte(it.Content)
			if it.Digest != "" && claudeSyncSHA256(contentBytes) != it.Digest {
				log.Printf("[NATIVE_SYNC] event=refused provider=claude item=%s reason=digest_mismatch", it.ID)
				continue
			}
			desired[it.ID] = it
		}
	}

	// 1. Apply / update desired managed files.
	for id, it := range desired {
		contentBytes := []byte(it.Content)
		contentHash := claudeSyncSHA256(contentBytes)
		targetPath := claudeSyncManagedFile(home, it.CommandSlug)
		prev, existed := scope.Entries[id]

		diskBytes, diskErr := os.ReadFile(targetPath)
		diskExists := diskErr == nil
		if existed && diskExists {
			diskHash := claudeSyncSHA256(diskBytes)
			if diskHash == contentHash && prev.AppliedDigest == it.Digest {
				prev.Conflict = false
				scope.Entries[id] = prev
				continue
			}
			if diskHash != prev.LocalBaselineHash && !opts.TakeTeam {
				prev.Conflict = true
				scope.Entries[id] = prev
				summary.Conflicts++
				log.Printf("[NATIVE_SYNC] event=conflict provider=claude item=%s reason=local_edit", id)
				continue
			}
		} else if !existed && diskExists {
			// A pre-existing untracked file at aw-<slug>.md: don't clobber unless identical or forced.
			if claudeSyncSHA256(diskBytes) != contentHash && !opts.TakeTeam {
				summary.Conflicts++
				log.Printf("[NATIVE_SYNC] event=conflict provider=claude item=%s reason=untracked_file", id)
				continue
			}
		}

		if err := writeFileAtomicPrivate(targetPath, contentBytes); err != nil {
			return summary, err
		}
		if existed {
			summary.Updated++
		} else {
			summary.Applied++
		}
		scope.Entries[id] = claudeSyncLedgerEntry{
			ItemID:            id,
			Kind:              it.Kind,
			Name:              it.Name,
			Version:           it.Version,
			AppliedDigest:     it.Digest,
			LocalBaselineHash: contentHash,
			FilePath:          targetPath,
			Conflict:          false,
		}
	}

	// 2. Clean up removed / revoked items (never deleting locally edited files).
	for id, prev := range scope.Entries {
		if _, stillWanted := desired[id]; stillWanted {
			continue
		}
		if prev.FilePath != "" {
			if diskBytes, err := os.ReadFile(prev.FilePath); err == nil {
				if claudeSyncSHA256(diskBytes) == prev.LocalBaselineHash {
					_ = os.Remove(prev.FilePath)
					summary.Removed++
				} else {
					summary.Detached++
				}
			} else {
				summary.Removed++
			}
		}
		delete(scope.Entries, id)
	}

	// 3. Dedupe scripted/hook plugin notices by (item_id, digest).
	activeScripted := map[string]bool{}
	for _, sp := range manifest.ScriptedPending {
		activeScripted[sp.ID] = true
		noticed := scope.ScriptedNoticed[sp.ID]
		if !noticed.Notified || noticed.Digest != sp.Digest {
			summary.NewScripted = append(summary.NewScripted, sp)
			scope.ScriptedNoticed[sp.ID] = claudeSyncScriptedNotice{Digest: sp.Digest, Notified: true}
		}
	}
	for id := range scope.ScriptedNoticed {
		if !activeScripted[id] {
			delete(scope.ScriptedNoticed, id)
		}
	}

	scope.LastRevision = manifest.Revision
	scope.LastCheckedAt = now
	ledger.Scopes[scopeKey] = scope
	if err := writeClaudeSyncLedger(ledgerPath, ledger); err != nil {
		return summary, err
	}
	log.Printf("[NATIVE_SYNC] event=reconciled provider=claude applied=%d updated=%d removed=%d conflicts=%d scripted_pending=%d ms=%d",
		summary.Applied, summary.Updated, summary.Removed, summary.Conflicts, len(summary.ScriptedPending), time.Since(started).Milliseconds())
	return summary, nil
}

func reconcileClaudeTeamSync(ctx context.Context, o *options, opts claudeSyncOptions) (claudeSyncSummary, error) {
	if opts.SkipIfSSH && isSSHSessionEnv() {
		return claudeSyncSummary{SkippedThrottle: true}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return claudeSyncSummary{}, errors.New("could not resolve home directory")
	}
	cfg, _, err := o.connection(false)
	if err != nil {
		return claudeSyncSummary{}, err
	}
	server := strings.TrimRight(strings.TrimSpace(cfg.Server), "/")
	if server == "" {
		return claudeSyncSummary{}, errors.New("not signed in to an AgentWorks server")
	}
	scopeKey := server + "|" + claudeSyncHostName()
	now := time.Now()
	if !opts.Force {
		if ledger, lErr := readClaudeSyncLedger(claudeSyncLedgerPath(home)); lErr == nil {
			if sc, ok := ledger.Scopes[scopeKey]; ok && !sc.LastCheckedAt.IsZero() && now.Sub(sc.LastCheckedAt) < claudeSyncAutoInterval {
				return claudeSyncSummary{SkippedThrottle: true}, nil
			}
		}
	}
	client, err := o.client()
	if err != nil {
		return claudeSyncSummary{}, err
	}
	raw, err := client.Call(ctx, "crew_team_sync", map[string]any{"action": "native_sync_manifest"})
	if err != nil {
		return claudeSyncSummary{}, err
	}
	var manifest claudeSyncManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return claudeSyncSummary{}, fmt.Errorf("invalid sync manifest: %w", err)
	}
	return applyClaudeSyncManifest(home, scopeKey, manifest, opts, now)
}

// autoSyncClaudeTeamBundle runs quietly on Mac app startup and Claude Code
// connect (skipping SSH hosts). Returns a one-line note only when scripted
// plugins need explicit review or a local-edit conflict was detected.
func autoSyncClaudeTeamBundle(ctx context.Context, o *options) string {
	syncCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	sum, err := reconcileClaudeTeamSync(syncCtx, o, claudeSyncOptions{SkipIfSSH: true})
	if err != nil || sum.SkippedThrottle {
		return ""
	}
	var parts []string
	if len(sum.NewScripted) > 0 {
		names := make([]string, 0, len(sum.NewScripted))
		for _, sp := range sum.NewScripted {
			names = append(names, sp.Name)
		}
		parts = append(parts, fmt.Sprintf("Team plugin(s) with scripts/hooks require review (%s) — run /agentworks sync --review.", strings.Join(names, ", ")))
	}
	if sum.Conflicts > 0 {
		parts = append(parts, fmt.Sprintf("%d locally edited Team command(s) kept untouched — run /agentworks sync --take-team to take Team versions.", sum.Conflicts))
	}
	if len(parts) == 0 {
		return ""
	}
	return "AgentWorks: " + strings.Join(parts, " ")
}

func formatClaudeSyncStatus(sum claudeSyncSummary, review bool) string {
	if review {
		if len(sum.ScriptedPending) == 0 {
			return "AgentWorks sync: no scripted or hook-bearing Team plugins are waiting for review."
		}
		var b strings.Builder
		b.WriteString("AgentWorks plugins requiring explicit review (never auto-installed):\n")
		for _, sp := range sum.ScriptedPending {
			b.WriteString(fmt.Sprintf("- %s (%s, %s): review and install in AgentWorks Team > Onboarding or via claude plugin install.\n", sp.Name, sp.Version, sp.Provenance))
		}
		return strings.TrimSpace(b.String())
	}
	if !sum.SetupAllowed {
		return "AgentWorks sync: managed local installs are disabled for Project User access (live Shared guidance and Team Agents remain available)."
	}
	line := fmt.Sprintf("AgentWorks synced ~/.claude/commands (added %d, updated %d, removed %d", sum.Applied, sum.Updated, sum.Removed)
	if sum.Conflicts > 0 {
		line += fmt.Sprintf(", %d local edits kept", sum.Conflicts)
	}
	line += ")."
	if sum.VaultMCPCount > 0 || sum.VaultKeyCount > 0 {
		line += fmt.Sprintf(" Vault: %d MCP(s) and %d key(s) available automatically via AgentWorks MCP.", sum.VaultMCPCount, sum.VaultKeyCount)
	}
	if len(sum.ScriptedPending) > 0 {
		line += fmt.Sprintf(" %d scripted/hook plugin(s) need review (/agentworks sync --review).", len(sum.ScriptedPending))
	}
	return line
}

func personSyncCommand(ctx context.Context, o *options, words []string) string {
	opts := claudeSyncOptions{Force: true}
	for _, w := range words[2:] {
		switch w {
		case "--review":
			opts.Review = true
		case "--take-team":
			opts.TakeTeam = true
		default:
			return "Use /agentworks sync, /agentworks sync --review, or /agentworks sync --take-team."
		}
	}
	syncCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	sum, err := reconcileClaudeTeamSync(syncCtx, o, opts)
	if err != nil {
		return "AgentWorks sync failed: " + err.Error()
	}
	return formatClaudeSyncStatus(sum, opts.Review)
}

func syncCommand(o *options) *cobra.Command {
	var review, takeTeam bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync safe Org/Team plugins and slash commands into ~/.claude",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sum, err := reconcileClaudeTeamSync(cmd.Context(), o, claudeSyncOptions{
				Force:    true,
				Review:   review,
				TakeTeam: takeTeam,
			})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(o.stdout, formatClaudeSyncStatus(sum, review))
			return err
		},
	}
	cmd.Flags().BoolVar(&review, "review", false, "List scripted or hook-bearing Team plugins that require explicit review")
	cmd.Flags().BoolVar(&takeTeam, "take-team", false, "Overwrite locally edited managed Team commands with the Team version")
	return cmd
}
