package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/browser"
	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/browserrelay"
)

const browserExtensionConnectPath = "/api/browser/extension/connect"

func (api *StreamingAPI) projectExtensionAccess(r *http.Request, workspace, profile string) (string, error) {
	claims := GetUserFromContext(r.Context())
	normalized := normalizeConversationWorkspace(workspace)
	if (profile == "" || profile == "workflow") && strings.HasPrefix(normalized, "Workflow/") && strings.Count(normalized, "/") == 1 {
		if claims == nil || !userAllowedProduct(claims, "agentworks") {
			return "", fmt.Errorf("Workflow product access required")
		}
		if _, err := api.browserWorkspaceAccess(r, workspace, "workflow", true); err != nil {
			return "", err
		}
		_, manifest := workflowAccessForWorkspacePath(r.Context(), claims, workspace)
		if manifest == nil {
			return "", fmt.Errorf("Open a workflow browser")
		}
		return api.browserWorkspaceAccess(r, workspace, "workflow", true)
	}
	if !(profile == crewProfileID && isCrewProjectPath(workspace)) {
		return "", fmt.Errorf("Browser extension access requires a project or a workflow")
	}
	if claims == nil || !userAllowedProduct(claims, profile) {
		return "", fmt.Errorf("Product access required")
	}
	if !crewProjectOwnedByCaller(claims.UserID, workspace) {
		return "", fmt.Errorf("Project ownership required")
	}
	return api.browserWorkspaceAccess(r, workspace, profile, true)
}
func (api *StreamingAPI) browserExtensionStatusForRequest(r *http.Request, workspace, profile string) (browserrelay.Status, workspaceBrowserSettings, int, error) {
	physical, err := api.projectExtensionAccess(r, workspace, profile)
	if err != nil {
		return browserrelay.Status{}, workspaceBrowserSettings{}, http.StatusForbidden, err
	}
	user := GetUserFromContext(r.Context()).UserID
	scope := browserSessionForWorkspace(user, workspace)
	if scope == "" {
		return browserrelay.Status{}, workspaceBrowserSettings{}, http.StatusBadRequest, fmt.Errorf("Open a project or workflow browser")
	}
	settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
	if err != nil {
		return browserrelay.Status{}, workspaceBrowserSettings{}, http.StatusBadGateway, fmt.Errorf("Cannot load project browser settings")
	}
	status := browserrelay.Default.Status(user, scope)
	if !settings.allowsMode("extension") {
		status.Selected, status.Connected = false, false
	}
	return status, settings, http.StatusOK, nil
}

func removeBrowserMode(modes []string, target string) []string {
	var out []string
	for _, m := range modes {
		if !strings.EqualFold(strings.TrimSpace(m), target) {
			out = append(out, m)
		}
	}
	return out
}

func (api *StreamingAPI) handleBrowserExtension(w http.ResponseWriter, r *http.Request) {
	workspace := r.URL.Query().Get("workspace_path")
	if workspace == "" {
		api.handleAccountBrowsers(w, r)
		return
	}
	if r.Method == http.MethodGet {
		status, settings, code, err := api.browserExtensionStatusForRequest(r, workspace, r.URL.Query().Get("profile_id"))
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			browserrelay.Status
			Mode         string             `json:"mode"`
			AlsoModes    []string           `json:"also_modes,omitempty"`
			AllowedModes []string           `json:"allowed_modes"`
			CDPBrowsers  []browser.CDPEntry `json:"cdp_browsers,omitempty"`
		}{status, settings.Mode, settings.AlsoModes, workspaceBrowserModes(workspace), settings.cdpEntries()})
		return
	}
	physical, err := api.projectExtensionAccess(r, workspace, r.URL.Query().Get("profile_id"))
	if err != nil {
		http.Error(w, err.Error(), 403)
		return
	}
	user := GetUserFromContext(r.Context()).UserID
	profile := r.URL.Query().Get("profile_id")
	if profile == "" {
		profile = "workflow"
	}
	scope := browserSessionForWorkspace(user, workspace)
	if scope == "" {
		http.Error(w, "Open a project or workflow browser", 400)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodPost {
		var req struct {
			Action    string `json:"action"`
			BrowserID string `json:"browser_id"`
			Mode      string `json:"mode"`
			Port      int    `json:"port"`
			Name      string `json:"name"`
			KeepAlso  bool   `json:"keep_also"`
		}
		if json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req) != nil {
			http.Error(w, "Invalid browser request", 400)
			return
		}
		if (req.Action == "connect" || req.Action == "also") && serverBrowserOnly(workspace) {
			log.Printf("[BROWSER_MODE] event=refused action=%s workspace=%q user=%s reason=server_browser_only", req.Action, workspace, user)
			http.Error(w, serverBrowserOnlyMessage, 400)
			return
		}
		switch req.Action {
		case "connect":
			if strings.TrimSpace(req.BrowserID) == "" {
				http.Error(w, "Choose a saved browser from Browser connections", 400)
				return
			}
			// The owner explicitly chose the extension for this project. Reuse
			// the account browser without returning or copying its credential.
			if _, err := browserrelay.Default.PairForProfile(user, scope, workspace, profile); err != nil {
				http.Error(w, "Cannot start Chrome bridge", 503)
				return
			}
			if err := browserrelay.Default.SelectBrowser(user, scope, req.BrowserID); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err != nil {
				http.Error(w, "Cannot load project browser settings", 502)
				return
			}
			prevMode := settings.Mode
			settings.Mode = "extension"
			if req.KeepAlso && (prevMode == "cdp" || prevMode == "headless") {
				settings.AlsoModes = append(settings.AlsoModes, prevMode)
			}
			settings.AlsoModes = browser.FilterVisibleAlsoModes(settings.Mode, settings.AlsoModes)
			if err := saveWorkspaceBrowserSettings(r.Context(), physical, settings); err != nil {
				http.Error(w, "Cannot save project browser choice", 502)
				return
			}
			log.Printf("[BROWSER_MODE] event=connect workspace=%q mode=%s also_modes=%v keep_also=%v", workspace, settings.Mode, settings.AlsoModes, req.KeepAlso)
			browserrelay.Default.RequestProjectConnection(user, scope)
		case "workspace":
			if req.Mode != "cdp" && req.Mode != "headless" && req.Mode != "none" {
				http.Error(w, "Choose an available browser", 400)
				return
			}
			if err := browser.ValidateMode(req.Mode); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err != nil {
				http.Error(w, "Cannot load project browser settings", 502)
				return
			}
			prevMode := settings.Mode
			settings.Mode = req.Mode
			if req.Mode == "none" {
				settings.AlsoModes = nil
			} else {
				if req.KeepAlso && (prevMode == "extension" || prevMode == "cdp" || prevMode == "headless") && prevMode != req.Mode {
					settings.AlsoModes = append(settings.AlsoModes, prevMode)
				}
				settings.AlsoModes = browser.FilterVisibleAlsoModes(settings.Mode, settings.AlsoModes)
			}
			if req.Port != 0 {
				if req.Port < 1 || req.Port > 65535 {
					http.Error(w, "Invalid Chrome port", 400)
					return
				}
				settings.Port = req.Port
			}
			if err := saveWorkspaceBrowserSettings(r.Context(), physical, settings); err != nil {
				http.Error(w, "Cannot save project browser choice", 502)
				return
			}
			log.Printf("[BROWSER_MODE] event=workspace workspace=%q mode=%s also_modes=%v keep_also=%v", workspace, settings.Mode, settings.AlsoModes, req.KeepAlso)
			if !settings.allowsMode("extension") {
				if err := browserrelay.Default.Disconnect(user, scope); err != nil {
					http.Error(w, "Cannot release the previous browser", 503)
					return
				}
			}
		case "also_mode":
			target := strings.ToLower(strings.TrimSpace(req.Mode))
			if target != "cdp" && target != "headless" {
				http.Error(w, "Choose an available browser mode", 400)
				return
			}
			if !browser.IsVisibleMode(target) {
				http.Error(w, fmt.Sprintf("Choose additional browser modes from %s", strings.Join(browser.VisibleModes(), ", ")), 400)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err != nil {
				http.Error(w, "Cannot load project browser settings", 502)
				return
			}
			if req.Port != 0 {
				if req.Port < 1 || req.Port > 65535 {
					http.Error(w, "Invalid Chrome port", 400)
					return
				}
				settings.Port = req.Port
			}
			if settings.Mode == "" || settings.Mode == "none" {
				settings.Mode = target
			} else if settings.Mode != target {
				settings.AlsoModes = browser.FilterVisibleAlsoModes(settings.Mode, append(settings.AlsoModes, target))
			}
			if err := saveWorkspaceBrowserSettings(r.Context(), physical, settings); err != nil {
				http.Error(w, "Cannot save project browser choice", 502)
				return
			}
			log.Printf("[BROWSER_MODE] event=also_mode workspace=%q mode=%s also_modes=%v", workspace, settings.Mode, settings.AlsoModes)
		case "stop_also_mode":
			target := strings.ToLower(strings.TrimSpace(req.Mode))
			if target != "cdp" && target != "headless" && target != "extension" {
				http.Error(w, "Choose an available browser mode", 400)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err != nil {
				http.Error(w, "Cannot load project browser settings", 502)
				return
			}
			settings.AlsoModes = removeBrowserMode(settings.AlsoModes, target)
			if err := saveWorkspaceBrowserSettings(r.Context(), physical, settings); err != nil {
				http.Error(w, "Cannot save project browser choice", 502)
				return
			}
			if target == "extension" && settings.Mode != "extension" {
				if err := browserrelay.Default.Disconnect(user, scope); err != nil {
					http.Error(w, "Cannot release the browser", 503)
					return
				}
			}
			log.Printf("[BROWSER_MODE] event=stop_also_mode workspace=%q target=%s mode=%s also_modes=%v", workspace, target, settings.Mode, settings.AlsoModes)
		case "add_cdp":
			if !browser.IsVisibleMode("cdp") {
				http.Error(w, "CDP is not available on this installation", 400)
				return
			}
			if req.Port < 1 || req.Port > 65535 {
				http.Error(w, "Invalid Chrome port", 400)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err != nil {
				http.Error(w, "Cannot load project browser settings", 502)
				return
			}
			entries := settings.cdpEntries()
			updated := false
			for i := range entries {
				if entries[i].Port == req.Port {
					entries[i].Name = strings.TrimSpace(req.Name)
					updated = true
					break
				}
			}
			if !updated {
				if len(entries) >= browser.MaxCDPPorts {
					http.Error(w, fmt.Sprintf("A project can use up to %d CDP Chrome ports", browser.MaxCDPPorts), 400)
					return
				}
				entries = append(entries, browser.CDPEntry{Port: req.Port, Name: strings.TrimSpace(req.Name)})
			}
			settings.CDPPorts = browser.NormalizeCDPEntries(settings.Port, entries)
			if len(settings.CDPPorts) > 0 {
				settings.Port = settings.CDPPorts[0].Port
			}
			if settings.Mode == "" || settings.Mode == "none" {
				settings.Mode = "cdp"
			} else if settings.Mode != "cdp" {
				settings.AlsoModes = browser.FilterVisibleAlsoModes(settings.Mode, append(settings.AlsoModes, "cdp"))
			}
			if err := saveWorkspaceBrowserSettings(r.Context(), physical, settings); err != nil {
				http.Error(w, "Cannot save project browser choice", 502)
				return
			}
			log.Printf("[BROWSER_MODE] event=add_cdp workspace=%q port=%d total_cdp=%d mode=%s also_modes=%v", workspace, req.Port, len(settings.CDPPorts), settings.Mode, settings.AlsoModes)
		case "update_cdp":
			if req.Port < 1 || req.Port > 65535 {
				http.Error(w, "Invalid Chrome port", 400)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err != nil {
				http.Error(w, "Cannot load project browser settings", 502)
				return
			}
			entries := settings.cdpEntries()
			found := false
			for i := range entries {
				if entries[i].Port == req.Port {
					entries[i].Name = strings.TrimSpace(req.Name)
					found = true
					break
				}
			}
			if !found {
				http.Error(w, "CDP port not found in this project", 404)
				return
			}
			settings.CDPPorts = browser.NormalizeCDPEntries(settings.Port, entries)
			if err := saveWorkspaceBrowserSettings(r.Context(), physical, settings); err != nil {
				http.Error(w, "Cannot save project browser choice", 502)
				return
			}
			log.Printf("[BROWSER_MODE] event=update_cdp workspace=%q port=%d", workspace, req.Port)
		case "remove_cdp":
			if req.Port < 1 || req.Port > 65535 {
				http.Error(w, "Invalid Chrome port", 400)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err != nil {
				http.Error(w, "Cannot load project browser settings", 502)
				return
			}
			entries := settings.cdpEntries()
			remaining := make([]browser.CDPEntry, 0, len(entries))
			for _, entry := range entries {
				if entry.Port != req.Port {
					remaining = append(remaining, entry)
				}
			}
			if len(remaining) == 0 {
				settings.Port = defaultCDPPort
				settings.CDPPorts = browser.NormalizeCDPEntries(defaultCDPPort, nil)
				if settings.Mode != "cdp" {
					settings.AlsoModes = removeBrowserMode(settings.AlsoModes, "cdp")
				}
			} else {
				settings.Port = remaining[0].Port
				settings.CDPPorts = remaining
			}
			if err := saveWorkspaceBrowserSettings(r.Context(), physical, settings); err != nil {
				http.Error(w, "Cannot save project browser choice", 502)
				return
			}
			log.Printf("[BROWSER_MODE] event=remove_cdp workspace=%q port=%d remaining=%d mode=%s also_modes=%v", workspace, req.Port, len(remaining), settings.Mode, settings.AlsoModes)
		case "disconnect":
			if err := browserrelay.Default.Disconnect(user, scope); err != nil {
				http.Error(w, "Cannot save browser selection", 503)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err == nil && settings.hasAlsoMode("extension") {
				settings.AlsoModes = removeBrowserMode(settings.AlsoModes, "extension")
				_ = saveWorkspaceBrowserSettings(r.Context(), physical, settings)
			}
		case "also":
			// Also use another saved browser here, next to the main one (each keeps its own sign-ins).
			if strings.TrimSpace(req.BrowserID) == "" {
				http.Error(w, "Choose a saved browser from Browser connections", 400)
				return
			}
			if _, err := browserrelay.Default.PairForProfile(user, scope, workspace, profile); err != nil {
				http.Error(w, "Cannot start Chrome bridge", 503)
				return
			}
			if err := browserrelay.Default.AlsoUseBrowser(user, scope, req.BrowserID); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err != nil {
				http.Error(w, "Cannot load project browser settings", 502)
				return
			}
			if settings.Mode != "extension" {
				if settings.Mode == "" || settings.Mode == "none" {
					settings.Mode = "extension"
				} else {
					settings.AlsoModes = browser.FilterVisibleAlsoModes(settings.Mode, append(settings.AlsoModes, "extension"))
				}
				if err := saveWorkspaceBrowserSettings(r.Context(), physical, settings); err != nil {
					http.Error(w, "Cannot save project browser choice", 502)
					return
				}
				log.Printf("[BROWSER_MODE] event=also_extension workspace=%q mode=%s also_modes=%v", workspace, settings.Mode, settings.AlsoModes)
			}
		case "stop_also":
			if err := browserrelay.Default.StopAlsoBrowser(user, scope, req.BrowserID); err != nil {
				http.Error(w, "Cannot save browser selection", 503)
				return
			}
			settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
			if err == nil && settings.hasAlsoMode("extension") {
				st := browserrelay.Default.Status(user, scope)
				if !st.Selected && len(st.AlsoBrowsers) == 0 {
					settings.AlsoModes = removeBrowserMode(settings.AlsoModes, "extension")
					_ = saveWorkspaceBrowserSettings(r.Context(), physical, settings)
				}
			}
		default:
			http.Error(w, "Unknown action", 400)
			return
		}
	}
	settings, err := readWorkspaceBrowserSettings(r.Context(), physical)
	if err != nil {
		http.Error(w, "Cannot load project browser settings", 502)
		return
	}
	status := browserrelay.Default.Status(user, scope)
	if !settings.allowsMode("extension") {
		status.Selected, status.Connected = false, false
	}
	json.NewEncoder(w).Encode(struct {
		browserrelay.Status
		Mode         string             `json:"mode"`
		AlsoModes    []string           `json:"also_modes,omitempty"`
		AllowedModes []string           `json:"allowed_modes"`
		CDPBrowsers  []browser.CDPEntry `json:"cdp_browsers,omitempty"`
	}{status, settings.Mode, settings.AlsoModes, workspaceBrowserModes(workspace), settings.cdpEntries()})
}
func (api *StreamingAPI) handleBrowserExtensionConnect(w http.ResponseWriter, r *http.Request) {
	browserrelay.Default.ServeExtensionAuthorizedWithNames(w, r, func(user, scope, workspace, profile string) error {
		claims := &UserClaims{UserID: user}
		if rec := directoryUserFor(user, "", ""); rec != nil {
			if rec.Disabled {
				return fmt.Errorf("account disabled")
			}
			claims.Username, claims.Email = rec.Username, rec.Email
		} else if IsMultiUserMode() {
			return fmt.Errorf("account unavailable")
		}
		if scope == "" && workspace == "" {
			return nil
		}
		checked := r.WithContext(context.WithValue(r.Context(), UserContextKey, claims))
		if _, err := api.projectExtensionAccess(checked, workspace, profile); err != nil {
			return err
		}
		if browserSessionForWorkspace(user, workspace) != scope {
			return fmt.Errorf("browser scope changed")
		}
		return nil
	}, func(user, workspace, profile string) string {
		ctx := context.WithValue(r.Context(), UserContextKey, &UserClaims{UserID: user})
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		filename := "product.json"
		if profile == "workflow" {
			filename = "workflow.json"
		}
		raw, found, err := readFileFromWorkspace(ctx, workspace+"/"+filename)
		if err != nil {
			// On a transient startup/read failure, let the extension wait for
			// the real display name rather than grouping tabs under the folder slug.
			return ""
		}
		name := path.Base(workspace)
		if found {
			var manifest struct {
				Title, Label string
				Identity     struct{ Name string }
			}
			if json.Unmarshal([]byte(raw), &manifest) == nil {
				if profile == "workflow" {
					name = firstNonEmptyTrimmed(manifest.Label, name)
				} else {
					name = firstNonEmptyTrimmed(manifest.Title, manifest.Label, name)
				}
			}
		}
		name = strings.TrimSpace(strings.Map(func(c rune) rune {
			if unicode.IsControl(c) {
				return ' '
			}
			return c
		}, name))
		runes := []rune(name)
		if len(runes) > 120 {
			name = string(runes[:120])
		}
		return name
	})
}
func (api *StreamingAPI) handleBrowserExtensionDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="AgentWorks-Chrome-Bridge.zip"`)
	w.Write(browserrelay.ExtensionZip)
}

// Only creation calls this: visiting a panel never replaces an existing choice.
// Reusing a personal account browser grants only this new Crew's own tabs.
func selectSoleNewCrewBrowser(ctx context.Context, user, workspace, profile string) error {
	if serverBrowserOnly(workspace) {
		return nil
	}
	var id string
	for _, connection := range browserrelay.Default.Browsers(user) {
		if !connection.Enabled || !connection.Connected {
			continue
		}
		if id != "" {
			return nil
		}
		id = connection.ID
	}
	if id == "" {
		return nil
	}
	scope := browserSessionForWorkspace(user, workspace)
	if _, err := browserrelay.Default.PairForProfile(user, scope, workspace, profile); err != nil {
		return err
	}
	if err := browserrelay.Default.SelectBrowser(user, scope, id); err != nil {
		return err
	}
	settings, err := readWorkspaceBrowserSettings(ctx, workspace)
	if err != nil {
		return err
	}
	settings.Mode = "extension"
	if err := saveWorkspaceBrowserSettings(ctx, workspace, settings); err != nil {
		return err
	}
	browserrelay.Default.RequestProjectConnection(user, scope)
	return nil
}
