package musecli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/llmtypes"
	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/procshutdown"
)

// MuseListedModel is one model a Muse account may run, as `muse serve`
// reports it over MSP `model/list` (#6808).
type MuseListedModel struct {
	ID            string
	Name          string
	ContextWindow int
	OutputLimit   int
	Efforts       []string
	DefaultEffort string
}

// museModelListBinary is the Muse CLI the lister starts; tests swap it.
var museModelListBinary = "muse"

// museModelListTimeout bounds one listing when ctx has no earlier deadline.
const museModelListTimeout = 45 * time.Second

// ListMuseModels starts `muse serve` in dir with exactly env (the account's
// isolated home and login, never this process's), asks MSP `model/list`, and
// stops the process. It returns the models, the raw result for logs, and an
// error when Muse could not answer. Muse's own default is not reported:
// AgentWorks' default (DefaultModelID) decides which model is preselected.
func ListMuseModels(ctx context.Context, env []string, dir string) ([]MuseListedModel, string, error) {
	path, err := exec.LookPath(museModelListBinary)
	if err != nil {
		return nil, "", fmt.Errorf("muse CLI not in PATH: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, museModelListTimeout)
	defer cancel()
	provider := (&MuseCLIAdapter{}).museExecProvider()
	cmd := exec.CommandContext(ctx, path, "serve", "--provider", provider, "--trust-workspace")
	cmd.Dir = dir
	cmd.Env = env
	procshutdown.SetGroup(cmd)
	procshutdown.KillGroupOnCancel(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", err
	}
	if err := cmd.Start(); err != nil {
		return nil, "", fmt.Errorf("start muse serve: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		cancel()
		_ = cmd.Wait()
	}()
	type reply struct {
		raw json.RawMessage
		err error
	}
	done := make(chan reply, 1)
	go func() {
		raw, err := museModelListExchange(stdin, stdout)
		done <- reply{raw, err}
	}()
	select {
	case <-ctx.Done():
		return nil, "", fmt.Errorf("muse model/list: %w", ctx.Err())
	case r := <-done:
		if r.err != nil {
			return nil, string(r.raw), r.err
		}
		models, err := ParseMuseModelList(r.raw)
		return models, string(r.raw), err
	}
}

// museModelListExchange speaks the minimal MSP handshake: initialize,
// initialized, model/list. Notifications and other ids are skipped.
func museModelListExchange(stdin io.Writer, stdout io.Reader) (json.RawMessage, error) {
	write := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = stdin.Write(append(b, '\n'))
		return err
	}
	reader := bufio.NewReaderSize(stdout, 64*1024)
	await := func(id string) (json.RawMessage, error) {
		for {
			line, err := reader.ReadBytes('\n')
			if len(strings.TrimSpace(string(line))) > 0 {
				var msg museRPCMessage
				if json.Unmarshal(line, &msg) == nil && strings.Trim(string(msg.ID), `"`) == id {
					if msg.Error != nil {
						return nil, fmt.Errorf("muse %s error %d: %s", id, msg.Error.Code, msg.Error.Message)
					}
					return msg.Result, nil
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					return nil, fmt.Errorf("muse serve exited before answering")
				}
				return nil, err
			}
		}
	}
	if err := write(map[string]any{"jsonrpc": "2.0", "id": "init", "method": "initialize", "params": map[string]any{"clientInfo": map[string]string{"name": "agentworks", "version": "1"}}}); err != nil {
		return nil, err
	}
	if _, err := await("init"); err != nil {
		return nil, err
	}
	if err := write(map[string]any{"jsonrpc": "2.0", "method": "initialized"}); err != nil {
		return nil, err
	}
	if err := write(map[string]any{"jsonrpc": "2.0", "id": "models", "method": "model/list", "params": map[string]any{}}); err != nil {
		return nil, err
	}
	return await("models")
}

// ParseMuseModelList reads an MSP `model/list` result. Retired ids (Ember
// 1.0) and duplicates are dropped; an empty list is an error so the caller
// falls back to the code catalog.
func ParseMuseModelList(raw json.RawMessage) ([]MuseListedModel, error) {
	var result struct {
		Models []struct {
			ModelID                string   `json:"modelId"`
			DisplayLabel           string   `json:"displayLabel"`
			ContextLimit           int      `json:"contextLimit"`
			OutputLimit            int      `json:"outputLimit"`
			Variants               []string `json:"variants"`
			DefaultReasoningEffort string   `json:"defaultReasoningEffort"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("muse model/list: %w", err)
	}
	var out []MuseListedModel
	seen := map[string]bool{}
	for _, m := range result.Models {
		id := strings.TrimSpace(m.ModelID)
		if id == "" || llmtypes.IsRetiredModelID("muse-cli", id) || seen[strings.ToLower(id)] {
			continue
		}
		seen[strings.ToLower(id)] = true
		name := strings.TrimSpace(m.DisplayLabel)
		if known := museCatalogName(id); known != "" {
			name = known
		}
		if name == "" {
			name = id
		}
		out = append(out, MuseListedModel{ID: id, Name: name, ContextWindow: m.ContextLimit, OutputLimit: m.OutputLimit, Efforts: m.Variants, DefaultEffort: m.DefaultReasoningEffort})
	}
	if len(out) == 0 {
		return nil, errors.New("muse model/list returned no models")
	}
	return out, nil
}

// museCatalogName is the code catalog's display name for a known id.
func museCatalogName(id string) string {
	for _, known := range knownMuseCLIModels {
		if strings.EqualFold(known.id, id) {
			return known.name
		}
	}
	return ""
}
