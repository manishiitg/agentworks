package services

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
)

// SelectPersonalConnection changes only an item's reference, never credentials.
// The server verifies the Builder and ownership before calling this method.
// Selecting one personal account replaces any previous personal account of the
// same owner in that project (#7447: one active account per project).
func (g *GmailService) SelectPersonalConnection(ctx context.Context, id, workspace string, selected bool) error {
	workspace = strings.Trim(strings.TrimSpace(workspace), "/")
	if workspace == "" {
		return fmt.Errorf("Choose an item in Google apps first.")
	}
	root := connectionWorkspaceRoot(workspace)
	err := g.UpdateConfig(ctx, func(cfg *GmailConfig) (bool, error) {
		idx := -1
		for i := range cfg.Connections {
			if cfg.Connections[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			return false, fmt.Errorf("Google account not found. Choose an account from Google apps.")
		}
		c := &cfg.Connections[idx]
		if !c.IsPrivate() {
			return false, fmt.Errorf("Company accounts are managed by an administrator.")
		}
		// Preserve the original Code reference and store identity when adopting a legacy account.
		if !c.Personal && c.ScopeWorkspace != "" && len(c.Workspaces) == 0 {
			c.Workspaces = []string{strings.Trim(c.ScopeWorkspace, "/")}
		}
		owner := strings.TrimSpace(c.OwnerID)
		contains := slices.ContainsFunc(c.Workspaces, func(w string) bool { return connectionWorkspaceRoot(w) == root })
		isOff := personalProjectOffContains(cfg, owner, root)
		if !selected && !contains && isOff {
			return false, fmt.Errorf("This account is not added to that item. Open its Google apps to see the selected accounts.")
		}
		if !selected && !contains && !isOff {
			// Workflows never inherit the all-projects personal default (#7529),
			// and projects only allow detaching an account that is the active default.
			if isWorkflowWorkspaceRoot(root) {
				return false, fmt.Errorf("This account is not added to that item. Open its Google apps to see the selected accounts.")
			}
			if def, ok := personalDefaultFromConfig(cfg, owner); !ok || def.ID != c.ID {
				return false, fmt.Errorf("This account is not added to that item. Open its Google apps to see the selected accounts.")
			}
		}
		c.Personal = true
		if selected {
			setPersonalProjectOffInConfig(cfg, owner, root, false)
			// One personal Google account per owner per project (#7447).
			for i := range cfg.Connections {
				if i == idx || !cfg.Connections[i].Personal || cfg.Connections[i].OwnerID != owner {
					continue
				}
				cfg.Connections[i].Workspaces = slices.DeleteFunc(cfg.Connections[i].Workspaces, func(s string) bool { return connectionWorkspaceRoot(s) == root })
			}
			if !contains {
				c.Workspaces = append(c.Workspaces, workspace)
			}
		} else {
			c.Workspaces = slices.DeleteFunc(c.Workspaces, func(s string) bool { return connectionWorkspaceRoot(s) == root })
			if owner != "" && !isWorkflowWorkspaceRoot(root) {
				setPersonalProjectOffInConfig(cfg, owner, root, true)
			}
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	log.Printf("[GOOGLE_ACCOUNTS] connection=%s workspace=%s selected=%t", id, workspace, selected)
	return nil
}

func normalizePersonalGooglePrefs(cfg *GmailConfig) {
	if cfg == nil {
		return
	}
	if len(cfg.PersonalDefaults) > 0 {
		cleaned := make(map[string]string, len(cfg.PersonalDefaults))
		for owner, id := range cfg.PersonalDefaults {
			owner, id = strings.TrimSpace(owner), strings.TrimSpace(id)
			if owner == "" || id == "" {
				continue
			}
			for _, c := range cfg.Connections {
				if c.ID == id && c.Personal && c.OwnerID == owner {
					cleaned[owner] = id
					break
				}
			}
		}
		if len(cleaned) > 0 {
			cfg.PersonalDefaults = cleaned
		} else {
			cfg.PersonalDefaults = nil
		}
	}
	if len(cfg.PersonalProjectOff) > 0 {
		cleaned := make(map[string][]string, len(cfg.PersonalProjectOff))
		for owner, list := range cfg.PersonalProjectOff {
			owner = strings.TrimSpace(owner)
			if owner == "" {
				continue
			}
			seen := map[string]bool{}
			roots := []string{}
			for _, raw := range list {
				root := connectionWorkspaceRoot(raw)
				if root == "" || seen[root] {
					continue
				}
				seen[root] = true
				roots = append(roots, root)
			}
			if len(roots) > 0 {
				cleaned[owner] = roots
			}
		}
		if len(cleaned) > 0 {
			cfg.PersonalProjectOff = cleaned
		} else {
			cfg.PersonalProjectOff = nil
		}
	}
}

func personalProjectOffContains(cfg *GmailConfig, owner, root string) bool {
	if cfg == nil || owner == "" || root == "" {
		return false
	}
	for _, w := range cfg.PersonalProjectOff[owner] {
		if connectionWorkspaceRoot(w) == root {
			return true
		}
	}
	return false
}

func setPersonalProjectOffInConfig(cfg *GmailConfig, owner, root string, off bool) {
	if cfg == nil || owner == "" || root == "" {
		return
	}
	if off {
		if cfg.PersonalProjectOff == nil {
			cfg.PersonalProjectOff = map[string][]string{}
		}
		if !personalProjectOffContains(cfg, owner, root) {
			cfg.PersonalProjectOff[owner] = append(cfg.PersonalProjectOff[owner], root)
		}
		return
	}
	if len(cfg.PersonalProjectOff) == 0 {
		return
	}
	list := slices.DeleteFunc(cfg.PersonalProjectOff[owner], func(w string) bool { return connectionWorkspaceRoot(w) == root })
	if len(list) == 0 {
		delete(cfg.PersonalProjectOff, owner)
	} else {
		cfg.PersonalProjectOff[owner] = list
	}
}

func personalDefaultFromConfig(cfg *GmailConfig, owner string) (GmailConnection, bool) {
	owner = strings.TrimSpace(owner)
	if cfg == nil || owner == "" {
		return GmailConnection{}, false
	}
	if chosen := strings.TrimSpace(cfg.PersonalDefaults[owner]); chosen != "" {
		for _, c := range cfg.Connections {
			if c.ID == chosen && c.Personal && c.Enabled && c.OwnerID == owner {
				return c.Clone(), true
			}
		}
	}
	// First enabled connected personal account (or one with a verified email / gog backend)
	// becomes the person's all-projects default automatically (#7447).
	var fallback *GmailConnection
	for i := range cfg.Connections {
		c := &cfg.Connections[i]
		if !c.Personal || !c.Enabled || c.OwnerID != owner {
			continue
		}
		if c.Status == GmailConnectionConnected {
			return c.Clone(), true
		}
		if fallback == nil && (strings.TrimSpace(c.Email) != "" || strings.TrimSpace(c.AuthBackend) != "") {
			fallback = c
		}
	}
	if fallback != nil {
		return fallback.Clone(), true
	}
	return GmailConnection{}, false
}

// PersonalDefaultFor returns owner's all-projects default personal Google account (#7447).
func (g *GmailService) PersonalDefaultFor(owner string) (GmailConnection, bool) {
	cfg := g.GetConfig()
	return personalDefaultFromConfig(cfg, owner)
}

// IsPersonalProjectOff reports whether owner turned their personal Google account off in workspace (#7447).
func (g *GmailService) IsPersonalProjectOff(owner, workspace string) bool {
	return personalProjectOffContains(g.GetConfig(), strings.TrimSpace(owner), connectionWorkspaceRoot(workspace))
}

// isWorkflowWorkspaceRoot reports whether workspace addresses a saved workflow
// or Python script ("Workflow/<name>", optionally under "_users/<owner>/").
// Workflows execute as their owning project's run-as user even when triggered
// by another person, a schedule, or a webhook, so a person's all-projects
// personal Google default never auto-attaches to a workflow (#7529); it must
// be explicitly selected on that workflow in Workspaces.
func isWorkflowWorkspaceRoot(workspace string) bool {
	root := connectionWorkspaceRoot(workspace)
	if root == "" {
		return false
	}
	if root == "Workflow" || strings.HasPrefix(root, "Workflow/") {
		return true
	}
	if strings.HasPrefix(root, "_users/") {
		parts := strings.SplitN(root, "/", 4)
		if len(parts) >= 3 && parts[2] == "Workflow" {
			return true
		}
	}
	return false
}

// ResolvePersonalProjectAccount resolves owner's personal Google account for workspace:
//   - ("override", true): owner explicitly selected a non-default account for this workspace
//   - ("default", true): owner's all-projects default (projects only; never auto-attaches to workflows)
//   - ("off", false): owner turned personal Google off in this workspace
//   - ("none", false): owner has no personal Google account for this workspace
func (g *GmailService) ResolvePersonalProjectAccount(owner, workspace string) (GmailConnection, string, bool) {
	owner = strings.TrimSpace(owner)
	root := connectionWorkspaceRoot(workspace)
	if owner == "" || root == "" {
		return GmailConnection{}, "none", false
	}
	cfg := g.GetConfig()
	if personalProjectOffContains(cfg, owner, root) {
		return GmailConnection{}, "off", false
	}
	def, hasDef := personalDefaultFromConfig(cfg, owner)
	var attached []GmailConnection
	for _, c := range cfg.Connections {
		if !c.Personal || !c.Enabled || c.OwnerID != owner {
			continue
		}
		if slices.ContainsFunc(c.Workspaces, func(w string) bool { return connectionWorkspaceRoot(w) == root }) {
			attached = append(attached, c.Clone())
		}
	}
	if len(attached) > 1 {
		return GmailConnection{}, "ambiguous", false
	}
	workflow := isWorkflowWorkspaceRoot(root)
	if len(attached) == 1 {
		if !workflow && hasDef && attached[0].ID == def.ID {
			return attached[0], "default", true
		}
		return attached[0], "override", true
	}
	if workflow {
		return GmailConnection{}, "none", false
	}
	if hasDef {
		return def, "default", true
	}
	return GmailConnection{}, "none", false
}

// SetPersonalDefault makes id owner's default Google account across all their projects (#7447).
func (g *GmailService) SetPersonalDefault(ctx context.Context, owner, id string) error {
	owner, id = strings.TrimSpace(owner), strings.TrimSpace(id)
	if owner == "" || id == "" {
		return fmt.Errorf("Choose one of your saved Google accounts first.")
	}
	err := g.UpdateConfig(ctx, func(cfg *GmailConfig) (bool, error) {
		found := false
		for _, c := range cfg.Connections {
			if c.ID == id && c.Personal && c.OwnerID == owner {
				found = true
				break
			}
		}
		if !found {
			return false, fmt.Errorf("Choose one of your own saved Google accounts.")
		}
		if cfg.PersonalDefaults == nil {
			cfg.PersonalDefaults = map[string]string{}
		}
		cfg.PersonalDefaults[owner] = id
		return true, nil
	})
	if err != nil {
		return err
	}
	log.Printf("[GOOGLE_ACCOUNTS] event=set_default owner=%s account=%s", owner, id)
	return nil
}

// SetPersonalProjectOff turns owner's personal Google account off or back on for one workspace (#7447).
func (g *GmailService) SetPersonalProjectOff(ctx context.Context, owner, workspace string, off bool) error {
	owner = strings.TrimSpace(owner)
	root := connectionWorkspaceRoot(workspace)
	if owner == "" || root == "" {
		return fmt.Errorf("Open a project in Google apps first.")
	}
	err := g.UpdateConfig(ctx, func(cfg *GmailConfig) (bool, error) {
		setPersonalProjectOffInConfig(cfg, owner, root, off)
		if off {
			for i := range cfg.Connections {
				if cfg.Connections[i].Personal && cfg.Connections[i].OwnerID == owner {
					cfg.Connections[i].Workspaces = slices.DeleteFunc(cfg.Connections[i].Workspaces, func(s string) bool { return connectionWorkspaceRoot(s) == root })
				}
			}
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	log.Printf("[GOOGLE_ACCOUNTS] event=project_off owner=%s item=%s off=%t", owner, root, off)
	return nil
}

// ResetPersonalProjectToDefault clears any per-project override or off state for owner in workspace (#7447).
func (g *GmailService) ResetPersonalProjectToDefault(ctx context.Context, owner, workspace string) error {
	owner = strings.TrimSpace(owner)
	root := connectionWorkspaceRoot(workspace)
	if owner == "" || root == "" {
		return fmt.Errorf("Open a project in Google apps first.")
	}
	err := g.UpdateConfig(ctx, func(cfg *GmailConfig) (bool, error) {
		setPersonalProjectOffInConfig(cfg, owner, root, false)
		for i := range cfg.Connections {
			if cfg.Connections[i].Personal && cfg.Connections[i].OwnerID == owner {
				cfg.Connections[i].Workspaces = slices.DeleteFunc(cfg.Connections[i].Workspaces, func(s string) bool { return connectionWorkspaceRoot(s) == root })
			}
		}
		return true, nil
	})
	if err != nil {
		return err
	}
	log.Printf("[GOOGLE_ACCOUNTS] event=project_use_default owner=%s item=%s", owner, root)
	return nil
}

// ResolvePersonalGoogleIdentity keeps one saved account for an owner's verified
// Google identity. Only OAuth's verified address is accepted here.
func (g *GmailService) ResolvePersonalGoogleIdentity(ctx context.Context, id, email string) (GmailConnection, error) {
	pending, ok := g.GetConnection(id)
	if !ok {
		return GmailConnection{}, fmt.Errorf("This Google connection no longer exists. Connect again in your project's Vault panel or in chat.")
	}
	if !pending.IsPrivate() || pending.Email != "" {
		return pending, nil
	}
	for _, saved := range g.ListConnections() {
		if saved.ID == id || !saved.IsPrivate() || saved.OwnerID != pending.OwnerID || !strings.EqualFold(strings.TrimSpace(saved.Email), strings.TrimSpace(email)) {
			continue
		}
		// A different client cannot import tokens into the existing client's login.
		if saved.ClientName != pending.ClientName {
			if err := g.DeleteConnection(ctx, id); err != nil {
				return GmailConnection{}, err
			}
			return GmailConnection{}, fmt.Errorf("This Google account is already saved with another sign-in app. Use its saved account or Change access in your project's Vault panel or in chat.")
		}
		for _, workspace := range pending.Workspaces {
			if err := g.SelectPersonalConnection(ctx, saved.ID, workspace, true); err != nil {
				return GmailConnection{}, err
			}
		}
		if err := g.DeleteConnection(ctx, id); err != nil {
			return GmailConnection{}, err
		}
		saved, _ = g.GetConnection(saved.ID)
		log.Printf("[GOOGLE_ACCOUNTS] connection=%s reason=reuse_verified_identity", saved.ID)
		return saved, nil
	}
	return pending, nil
}

// Repeated Connect clicks reuse the unfinished personal sign-in, with no item
// selected. A verified email distinguishes separate Google accounts.
func (g *GmailService) CreateOrReusePersonalGooglePending(ctx context.Context, input GmailConnectionInput) (GmailConnection, error) {
	if input.Personal && len(input.Workspaces) == 0 {
		for _, c := range g.ListConnections() {
			if c.Personal && c.OwnerID == input.OwnerID && c.ClientName == input.ClientName && c.Email == "" && len(c.Workspaces) == 0 && c.ScopeWorkspace == "" {
				return g.UpdateConnection(ctx, c.ID, GmailConnectionInput{AllowReadAccess: input.AllowReadAccess, AllowAgentWriteAccess: input.AllowAgentWriteAccess, Services: input.Services, ServicesSet: true})
			}
		}
	}
	return g.CreateConnection(ctx, input)
}
