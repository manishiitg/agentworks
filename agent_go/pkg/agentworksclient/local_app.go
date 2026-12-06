package agentworksclient

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
)

// LocalAppServer names the local AgentWorks desktop app reached through its
// private OS-enforced transport (Unix domain socket on macOS/Linux, owner-only
// named pipe on Windows). Port 0 is never a TCP address: New routes this exact
// server to the local transport, so a request for it cannot leave this machine.
// The app attaches the machine owner's messaging login to local requests; no
// credential is saved for it.
const LocalAppServer = "http://localhost:0"

func localAppDir() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "agentworks", "local-app"), nil
}

// LocalAppConfigPath is separate from browser logins and holds no token.
func LocalAppConfigPath() (string, error) {
	dir, err := localAppDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "connection.json"), nil
}

// LoadLocalAppConfig is the connection for a chat with no chosen network: the
// local desktop app's private transport, while the app is open.
func LoadLocalAppConfig() (Config, string, error) {
	path, err := LocalAppConfigPath()
	if err != nil {
		return Config{}, "", err
	}
	if err = localAppReady(); err != nil {
		return Config{}, path, err
	}
	cfg := Config{Server: LocalAppServer}
	if saved, e := LoadConfig(path); e != nil || saved.Server != cfg.Server || saved.Token != "" || saved.RefreshToken != "" {
		if err = SaveConfig(path, cfg); err != nil {
			return Config{}, path, err
		}
	}
	return cfg, path, nil
}

// LocalAppTransport returns an HTTP transport that dials only the local
// desktop app's verified private socket/pipe and never touches TCP or proxies.
func LocalAppTransport() *http.Transport {
	return localAppTransport()
}

func localAppTransport() *http.Transport {
	return &http.Transport{Proxy: nil, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialLocalApp(ctx)
	}}
}
