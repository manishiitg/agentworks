package server

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const localFoldersMaxEntries = 200

type localFolderEntry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	IsGit    bool   `json:"is_git,omitempty"`
	HasSetup bool   `json:"has_setup,omitempty"`
}

type localFoldersResponse struct {
	Path      string             `json:"path"`
	Parent    string             `json:"parent,omitempty"`
	Home      string             `json:"home"`
	Entries   []localFolderEntry `json:"entries"`
	Truncated bool               `json:"truncated,omitempty"`
}

func localFolderHasSetup(dir string) bool {
	for _, name := range []string{"CLAUDE.md", "AGENTS.md", ".claude", ".codex", ".cursor"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

func resolveLocalFoldersDir(raw, home string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	switch {
	case trimmed == "" || trimmed == "~":
		trimmed = home
	case strings.HasPrefix(trimmed, "~/"):
		trimmed = filepath.Join(home, strings.TrimPrefix(trimmed, "~/"))
	}
	if !filepath.IsAbs(trimmed) {
		return "", os.ErrInvalid
	}
	cleaned := filepath.Clean(trimmed)
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", os.ErrInvalid
	}
	return resolved, nil
}

// handleLocalFolders lists subdirectories on this personal computer (Mac or
// single-user Linux SSH box) so the New project picker can browse folders on an
// SSH machine over the desktop connection proxy without needing Finder.
func (api *StreamingAPI) handleLocalFolders(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	claims := GetUserFromContext(r.Context())
	if !localDesktopImportAllowed() {
		log.Printf("[LOCAL_FOLDERS] event=list_refused reason=local_desktop_required")
		externalError(w, http.StatusNotFound, "not_found", "Folder browsing is available on your own computer.")
		return
	}
	if status, message := projectCreationGate(claims, "work"); status != 0 {
		log.Printf("[LOCAL_FOLDERS] event=list_refused reason=create_denied status=%d", status)
		externalError(w, status, "forbidden", message)
		return
	}
	if claims != nil && claims.AccessToken != nil && claims.AccessToken.FileGuard != nil {
		log.Printf("[LOCAL_FOLDERS] event=list_refused reason=file_guard_present")
		externalError(w, http.StatusForbidden, "insufficient_scope", "Use a connection with full access to browse folders.")
		return
	}

	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		log.Printf("[LOCAL_FOLDERS] event=list_failed reason=home_unavailable err=%v", err)
		externalError(w, http.StatusInternalServerError, "home_unavailable", "Could not locate your home folder.")
		return
	}
	home = filepath.Clean(home)
	if evalHome, evalErr := filepath.EvalSymlinks(home); evalErr == nil {
		home = evalHome
	}

	dir, err := resolveLocalFoldersDir(r.URL.Query().Get("path"), home)
	if err != nil {
		log.Printf("[LOCAL_FOLDERS] event=list_refused reason=invalid_path err=%v", err)
		externalError(w, http.StatusBadRequest, "invalid_folder", "Choose an existing folder using its full path.")
		return
	}

	showHidden := r.URL.Query().Get("show_hidden") == "true"
	rawEntries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("[LOCAL_FOLDERS] event=list_failed path=%q reason=read_failed err=%v", dir, err)
		externalError(w, http.StatusForbidden, "unreadable_folder", "This folder could not be read.")
		return
	}

	entries := make([]localFolderEntry, 0, len(rawEntries))
	for _, entry := range rawEntries {
		name := entry.Name()
		if name == ".agentworks" {
			continue
		}
		if !showHidden && strings.HasPrefix(name, ".") {
			continue
		}
		childPath := filepath.Join(dir, name)
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(childPath); statErr == nil && info.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		_, gitErr := os.Stat(filepath.Join(childPath, ".git"))
		entries = append(entries, localFolderEntry{
			Name:     name,
			Path:     childPath,
			IsGit:    gitErr == nil,
			HasSetup: localFolderHasSetup(childPath),
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	truncated := false
	if len(entries) > localFoldersMaxEntries {
		entries = entries[:localFoldersMaxEntries]
		truncated = true
	}

	parent := filepath.Dir(dir)
	if parent == dir {
		parent = ""
	}

	writeAgentProfileJSON(w, http.StatusOK, localFoldersResponse{
		Path:      dir,
		Parent:    parent,
		Home:      home,
		Entries:   entries,
		Truncated: truncated,
	})
}
