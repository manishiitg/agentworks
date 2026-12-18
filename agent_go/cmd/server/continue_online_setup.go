package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Online Agents v1 §8 (#9057): the move installs the agent's setup in the space instead of a read-only copy under
// from-mac/setup, and adds the Mac project's Brain repos to the space.

// spaceFiles reads and writes one online project's files as the person moving the agent.
type spaceFiles interface {
	read(ctx context.Context, path string) (content string, exists bool, err error)
	write(ctx context.Context, path, content string) error
}

type serverSpaceFiles struct {
	owner, project string
	conn           desktopConnection
}

func (s serverSpaceFiles) read(ctx context.Context, path string) (string, bool, error) {
	out, err := callServerTool(ctx, s.owner, s.conn, "files", map[string]any{"action": "read", "crew_id": s.project, "path": path})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			return "", false, nil
		}
		return "", false, err
	}
	if b64, _ := out["content_base64"].(string); b64 != "" {
		data, err := base64.StdEncoding.DecodeString(b64)
		return string(data), true, err
	}
	content, _ := out["content"].(string)
	return content, true, nil
}

func (s serverSpaceFiles) write(ctx context.Context, path, content string) error {
	_, err := callServerTool(ctx, s.owner, s.conn, "files", map[string]any{"action": "write", "crew_id": s.project, "path": path, "content_base64": base64.StdEncoding.EncodeToString([]byte(content))})
	return err
}

// installSetupInSpace installs each setup file at its real path. A missing file is written. PROJECT_INSTRUCTIONS.md,
// AGENTS.md and MEMORY.md that already differ get a "## From <agent>" section (once). A skill that already exists with
// different content keeps the online one and is reported in kept. A file the space refuses (a User may not change the
// instructions or skills) is reported in err and the rest are still installed.
func installSetupInSpace(ctx context.Context, space spaceFiles, agentName string, setup []continueOnlineFile) (installed, kept []string, err error) {
	failed := []error{}
	for _, f := range setup {
		data, readErr := os.ReadFile(f.Source)
		if readErr != nil || f.Dropped {
			continue
		}
		local := string(data)
		current, exists, err := space.read(ctx, f.To)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", f.To, err))
			continue
		}
		next := local
		switch {
		case !exists:
		case strings.TrimSpace(current) == strings.TrimSpace(local):
			continue
		case strings.HasPrefix(f.To, "skills/"):
			kept = append(kept, f.To)
			continue
		default:
			section := "## From " + firstNonEmptyTrimmed(agentName, "the Mac") + "\n\n" + strings.TrimSpace(local)
			if strings.Contains(current, section) {
				continue
			}
			next = strings.TrimRight(current, "\n") + "\n\n" + section + "\n"
		}
		if err := space.write(ctx, f.To, next); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", f.To, err))
			continue
		}
		installed = append(installed, f.To)
	}
	return installed, kept, errors.Join(failed...)
}

// addSpaceBrainRepos adds each Mac project Brain repo to the space (adding one it already has changes nothing) and
// returns the ones added.
func addSpaceBrainRepos(repos []string, add func(repo string) error) []string {
	added := []string{}
	for _, repo := range repos {
		if err := add(repo); err != nil {
			logOnlineAgent("brain_repo", "repo", repo, "outcome", "failed", "reason", "add_refused")
			continue
		}
		added = append(added, repo)
	}
	return added
}
