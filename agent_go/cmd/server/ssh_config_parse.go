package server

import (
	"bufio"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type sshConfigHost struct {
	Alias        string `json:"alias"`
	HostName     string `json:"hostname,omitempty"`
	User         string `json:"user,omitempty"`
	Port         int    `json:"port,omitempty"`
	IdentityFile string `json:"identity_file,omitempty"`
	ProxyJump    string `json:"proxy_jump,omitempty"`
}

var (
	sshTargetDisallowed = ";|&`$()<>\\'\"\t\r\n "
	linuxUsernameRegexp = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

func validateSSHTarget(target string) error {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return fmt.Errorf("enter a host alias or user@host")
	}
	if len(trimmed) > 253 {
		return fmt.Errorf("SSH host target is too long")
	}
	if strings.HasPrefix(trimmed, "-") {
		return fmt.Errorf("SSH host target cannot start with '-'")
	}
	if strings.ContainsAny(trimmed, sshTargetDisallowed) {
		return fmt.Errorf("SSH host target contains unsupported characters")
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("SSH host target contains unsupported characters")
		}
	}
	if strings.Count(trimmed, "@") > 1 {
		return fmt.Errorf("SSH host target can contain at most one '@'")
	}
	if user, host, hasAt := strings.Cut(trimmed, "@"); hasAt {
		if user == "" || host == "" || strings.HasPrefix(host, "-") {
			return fmt.Errorf("enter a valid user@host")
		}
	}
	return nil
}

func validateSSHPort(port int) error {
	if port < 0 || port > 65535 {
		return fmt.Errorf("SSH port must be between 1 and 65535")
	}
	return nil
}

func validateLinuxUsername(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("enter a Linux username")
	}
	if trimmed == "root" {
		return fmt.Errorf("AgentWorks cannot run as root; choose a normal Linux user")
	}
	if !linuxUsernameRegexp.MatchString(trimmed) {
		return fmt.Errorf("use a lowercase Linux username (letters, digits, hyphens, underscores)")
	}
	return nil
}

func sshBinaryPath() string {
	for _, candidate := range []string{"/usr/bin/ssh", "/bin/ssh"} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if found, err := exec.LookPath("ssh"); err == nil {
		return found
	}
	return ""
}

func splitSSHConfigDirective(line string) (string, string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", "", false
	}
	// Strip trailing inline comments outside quotes.
	var clean strings.Builder
	inQuote := false
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if ch == '"' {
			inQuote = !inQuote
		}
		if ch == '#' && !inQuote {
			break
		}
		clean.WriteByte(ch)
	}
	s := strings.TrimSpace(clean.String())
	if s == "" {
		return "", "", false
	}
	// SSH config allows either whitespace or '=' between key and value.
	sep := strings.IndexAny(s, " \t=")
	if sep <= 0 {
		return "", "", false
	}
	key := strings.ToLower(strings.TrimSpace(s[:sep]))
	val := strings.TrimSpace(strings.TrimLeft(s[sep:], " \t="))
	val = strings.Trim(val, `"`)
	if key == "" || val == "" {
		return "", "", false
	}
	return key, val, true
}

func isSelectableSSHHostPattern(pattern string) bool {
	if pattern == "" || strings.HasPrefix(pattern, "!") || strings.HasPrefix(pattern, "-") {
		return false
	}
	if strings.ContainsAny(pattern, "*?") {
		return false
	}
	return validateSSHTarget(pattern) == nil
}

func parseSSHConfigFile(path, sshDir string, depth int, visited map[string]bool, order *[]string, hosts map[string]*sshConfigHost) {
	if depth > 4 {
		return
	}
	absPath, err := filepath.Abs(path)
	if err != nil || visited[absPath] {
		return
	}
	visited[absPath] = true

	f, err := os.Open(absPath)
	if err != nil {
		return
	}
	defer f.Close()

	var current []*sshConfigHost
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		key, val, ok := splitSSHConfigDirective(scanner.Text())
		if !ok {
			continue
		}
		switch key {
		case "include":
			// Include resets or runs in-place; parse matched files.
			for _, pattern := range strings.Fields(val) {
				if strings.HasPrefix(pattern, "~/") {
					if home, herr := os.UserHomeDir(); herr == nil {
						pattern = filepath.Join(home, strings.TrimPrefix(pattern, "~/"))
					}
				} else if !filepath.IsAbs(pattern) {
					pattern = filepath.Join(sshDir, pattern)
				}
				matches, gerr := filepath.Glob(pattern)
				if gerr != nil {
					continue
				}
				for _, match := range matches {
					parseSSHConfigFile(match, sshDir, depth+1, visited, order, hosts)
				}
			}
		case "match":
			current = nil
		case "host":
			current = nil
			for _, rawPattern := range strings.Fields(val) {
				pattern := strings.Trim(rawPattern, `"`)
				if !isSelectableSSHHostPattern(pattern) {
					continue
				}
				entry, exists := hosts[pattern]
				if !exists {
					entry = &sshConfigHost{Alias: pattern}
					hosts[pattern] = entry
					*order = append(*order, pattern)
				}
				current = append(current, entry)
			}
		case "hostname":
			for _, entry := range current {
				if entry.HostName == "" {
					entry.HostName = val
				}
			}
		case "user":
			for _, entry := range current {
				if entry.User == "" {
					entry.User = val
				}
			}
		case "port":
			if p, perr := strconv.Atoi(val); perr == nil && p > 0 && p <= 65535 {
				for _, entry := range current {
					if entry.Port == 0 {
						entry.Port = p
					}
				}
			}
		case "identityfile":
			for _, entry := range current {
				if entry.IdentityFile == "" {
					entry.IdentityFile = filepath.Base(val)
				}
			}
		case "proxyjump":
			for _, entry := range current {
				if entry.ProxyJump == "" {
					entry.ProxyJump = val
				}
			}
		}
	}
}

func parseSSHConfigHosts(configPath string) []sshConfigHost {
	order := []string{}
	hosts := map[string]*sshConfigHost{}
	visited := map[string]bool{}
	parseSSHConfigFile(configPath, filepath.Dir(configPath), 0, visited, &order, hosts)
	out := make([]sshConfigHost, 0, len(order))
	for _, alias := range order {
		out = append(out, *hosts[alias])
	}
	return out
}

func (api *StreamingAPI) handleSSHHosts(w http.ResponseWriter, r *http.Request) {
	if !desktopConnectionGate(w, r) {
		return
	}
	if !IsLocalMode() || IsMultiUserMode() {
		log.Printf("[SSH_BOOTSTRAP] event=hosts_refused reason=local_desktop_required")
		http.Error(w, `{"error":"SSH machines can only be connected from the desktop app."}`, http.StatusForbidden)
		return
	}
	sshPath := sshBinaryPath()
	hosts := []sshConfigHost{}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		hosts = parseSSHConfigHosts(filepath.Join(home, ".ssh", "config"))
	}
	desktopJSON(w, map[string]any{
		"hosts":         hosts,
		"ssh_available": sshPath != "",
	})
}
