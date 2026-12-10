package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/manishiitg/multi-llm-provider-go/pkg/adapters/internal/procshutdown"
)

// No prompt is yielded: initialization and supportedModels are control requests only, so listing starts no model
// turn and saves no session. Hooks, tools and MCP servers stay off while it runs.
const claudeAccountModelsScript = `
const {pathToFileURL} = require('node:url');
(async () => {
 const {query} = await import(pathToFileURL(process.argv[1]).href);
 const abort = new AbortController();
 const q = query({prompt:(async function*(){await new Promise(resolve => abort.signal.addEventListener('abort', resolve, {once:true}));})(),options:{
  abortController:abort, pathToClaudeCodeExecutable:process.argv[2], cwd:process.cwd(),
  persistSession:false, settingSources:[], settings:{disableAllHooks:true}, tools:[], mcpServers:{}, strictMcpConfig:true,
  env:{...process.env,ENABLE_CLAUDEAI_MCP_SERVERS:'false',CLAUDE_CODE_AUTO_CONNECT_IDE:'0',CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL:'1',CLAUDE_CODE_DISABLE_ACCOUNT_DIALOG:'1'},stderr:()=>{}
 }});
 try {
  const models = await q.supportedModels();
  process.stdout.write(JSON.stringify((models || []).map(m => ({value:m.value, resolved_model:m.resolvedModel, display_name:m.displayName, overflow:m.overflow === true}))));
 } finally {abort.abort();q.close();}
})().catch(()=>{process.exitCode=1});
`

// ClaudeAccountModel is one model Claude Code offers the signed-in account (Agent SDK supportedModels()).
// Value may be an alias such as "opus" or "default"; ResolvedModel is the model ID it runs. Overflow marks the
// older models Claude Code lists under "more models".
type ClaudeAccountModel struct {
	Value         string `json:"value"`
	ResolvedModel string `json:"resolved_model"`
	DisplayName   string `json:"display_name"`
	Overflow      bool   `json:"overflow"`
}

// ListAccountModels lists the models the account in environment can run. It reads only the supplied environment
// (the account's own login), never the server's. raw is the JSON Claude returned, for the cache and logs.
func ListAccountModels(ctx context.Context, environment []string) (models []ClaudeAccountModel, raw string, err error) {
	entry, err := claudeSDKEntry()
	if err != nil {
		return nil, "", errors.New("sdk_unavailable")
	}
	binary, err := exec.LookPath("claude")
	if err != nil {
		return nil, "", errors.New("cli_unavailable")
	}
	dir, err := os.MkdirTemp("", "claude-account-models-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", claudeAccountModelsScript, entry, binary)
	cmd.Dir = dir
	cmd.Env = withoutClaudeParentSessionEnv(append([]string{}, environment...))
	procshutdown.SetGroup(cmd)
	procshutdown.KillGroupOnCancel(cmd)
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, "", errors.New("timeout")
	}
	if err != nil {
		return nil, "", errors.New("list_failed")
	}
	raw = strings.TrimSpace(string(output))
	if json.Unmarshal([]byte(raw), &models) != nil {
		return nil, raw, errors.New("unreadable_reply")
	}
	return models, raw, nil
}
