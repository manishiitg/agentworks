import { useEffect, useState } from 'react'
import { Copy, Download, Plug, Shield, Sparkles } from 'lucide-react'
import { SettingsCard } from '../ui/SettingsCard'
import { Button } from '../ui/Button'
import { useAuthStore } from '../../stores/useAuthStore'
import { HostedAiAppGuide } from './HostedAiAppGuide'
import { AiAppPicker, isHostedAiApp, type AiApp } from './AiAppPicker'
import { LocalMcpTokenPanel } from './LocalMcpTokenPanel'
import { CommandRow, CopyButton } from './LocalAgentSetupSteps'
import api, { externalSkillApi, getApiBaseUrl } from '../../services/api'
import { copyPersonalMcpStarterPrompt, PERSONAL_MCP_CATCHUP_STARTER_PROMPT } from '../../products/work/personalMcpCatchUp'

interface OAuthConnection { id: string; client_name: string; mode?: 'read_act' | 'read_only'; scopes: string[]; expires_at: string; resource?: string; all_workflows?: boolean }

function JsonBlock({ json, label, hint }: { json: string; label: string; hint: string }) {
  return <div className="space-y-1">
    <div className="flex items-center justify-between gap-2"><span className="text-xs font-medium text-foreground">{label}</span><CopyButton text={json} label={label} /></div>
    <pre className="overflow-x-auto rounded-md border border-border bg-muted/40 px-3 py-2 font-mono text-xs text-foreground" aria-label={label}>{json}</pre>
    <p className="text-xs text-muted-foreground">{hint}</p>
  </div>
}

/** One connection path at a time. Browser approval keeps credentials out of setup instructions. */
export function CliMcpSetupContent({ target = 'agentworks', endpoint }: { target?: 'agentworks' | 'vault'; endpoint?: string } = {}) {
  const localAccount = useAuthStore(state => state.isMultiUserModeChecked && !state.isMultiUserMode)
  const serverName = target
  const serviceName = target === 'vault' ? 'Vault' : 'AgentWorks'
  const connectionPath = `/api/oauth/${target === 'vault' ? 'vault' : 'mcp'}/connections`
  const [app, setApp] = useState<AiApp | null>(null)
  const [connections, setConnections] = useState<OAuthConnection[]>([])
  const [personalMcpCatchup, setPersonalMcpCatchup] = useState(false)
  const [starterCopied, setStarterCopied] = useState(false)
  const [togglingId, setTogglingId] = useState<string | null>(null)
  const [connectionLoadError, setConnectionLoadError] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [skillBusy, setSkillBusy] = useState<'download' | 'copy' | 'plugin' | null>(null)
  const [skillMsg, setSkillMsg] = useState<string | null>(null)
  const [pluginMsg, setPluginMsg] = useState<string | null>(null)
  const origin = (getApiBaseUrl() || window.location.origin).replace(/\/+$/, '')
  const quoted = (value: string) => `'${value.replace(/'/g, `'\\''`)}'`
  const mcpUrl = endpoint ?? `${origin}/api/external/v1/mcp`
  const mcpJson = JSON.stringify({ mcpServers: { [serverName]: { url: mcpUrl } } }, null, 2)
  const museJson = JSON.stringify({ schema_version: 1, mcpServers: { [serverName]: { url: mcpUrl } } }, null, 2)
  const isLoopbackOrigin = (() => { try { return ['localhost', '127.0.0.1', '0.0.0.0', '::1'].includes(new URL(mcpUrl).hostname.replace(/^\[|\]$/g, '')) } catch { return false } })()

  const useLocalToken = target === 'agentworks' && localAccount && isLoopbackOrigin

  useEffect(() => {
    if (useLocalToken) return
    let cancelled = false
    api.get<{ connections: OAuthConnection[]; personal_mcp_catchup?: boolean }>(connectionPath)
      .then(({ data }) => {
        if (cancelled) return
        setPersonalMcpCatchup(data?.personal_mcp_catchup === true)
        if (Array.isArray(data?.connections)) {
          setConnections(data.connections)
          return
        }
        setConnections([])
        setConnectionLoadError(true)
      })
      .catch(() => { /* Setup instructions remain available. */ })
    return () => { cancelled = true }
  }, [connectionPath, useLocalToken])

  const revoke = async (id: string) => {
    setError(null)
    try {
      await api.delete(`${connectionPath}/${encodeURIComponent(id)}`)
      setConnections(current => current.filter(item => item.id !== id))
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not revoke connection') }
  }

  const toggleMode = async (item: OAuthConnection) => {
    setError(null)
    setTogglingId(item.id)
    const nextMode: 'read_act' | 'read_only' = item.mode === 'read_only' ? 'read_act' : 'read_only'
    try {
      const { data } = await api.patch<{ id: string; mode: 'read_act' | 'read_only'; scopes: string[] }>(`${connectionPath}/${encodeURIComponent(item.id)}`, { mode: nextMode })
      setConnections(current => current.map(c => c.id === item.id ? { ...c, mode: data?.mode || nextMode, scopes: data?.scopes || c.scopes } : c))
    } catch (err) { setError(err instanceof Error ? err.message : 'Could not change connection mode') }
    finally { setTogglingId(null) }
  }

  const downloadSkill = async () => {
    setSkillBusy('download'); setSkillMsg(null)
    try {
      const blob = await externalSkillApi.downloadSkillZIP()
      const url = URL.createObjectURL(blob)
      try {
        const anchor = document.createElement('a')
        anchor.href = url; anchor.download = 'agentworks-skill.zip'
        document.body.appendChild(anchor); anchor.click(); anchor.remove()
      } finally { URL.revokeObjectURL(url) }
      setSkillMsg('Downloaded agentworks-skill.zip')
    } catch { setSkillMsg('Download failed — try again.') }
    finally { setSkillBusy(null) }
  }

  const downloadCoworkPlugin = async () => {
    setSkillBusy('plugin'); setPluginMsg(null)
    try {
      const blob = await externalSkillApi.downloadCoworkPlugin()
      const url = URL.createObjectURL(blob)
      try {
        const anchor = document.createElement('a')
        anchor.href = url; anchor.download = 'agentworks.plugin'
        document.body.appendChild(anchor); anchor.click(); anchor.remove()
      } finally { URL.revokeObjectURL(url) }
      setPluginMsg('Downloaded agentworks.plugin')
    } catch { setPluginMsg('Plugin download failed — try again.') }
    finally { setSkillBusy(null) }
  }

  const copySkill = async () => {
    setSkillBusy('copy'); setSkillMsg(null)
    try { await navigator.clipboard.writeText(await externalSkillApi.fetchSkillMD()); setSkillMsg('Skill text copied') }
    catch { setSkillMsg('Copy failed — try again.') }
    finally { setSkillBusy(null) }
  }

  if (useLocalToken) return <LocalMcpTokenPanel endpoint={mcpUrl} origin={origin} />

  return <div className="space-y-5">
    <div><h3 className="text-base font-semibold text-foreground">Use {serviceName} in your AI app</h3><p className="mt-1 text-sm text-muted-foreground">{target === 'vault' ? 'Let your AI app use the tools and secrets allowed by your Vault access.' : 'Let your AI app work with the projects, knowledge and tools you can access.'}</p></div>
    {target === 'agentworks' && personalMcpCatchup && <div className="space-y-3 rounded-xl border border-primary/25 bg-primary/5 p-3.5 text-xs">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="space-y-0.5">
          <h4 className="flex items-center gap-1.5 text-sm font-semibold text-foreground"><Sparkles className="h-4 w-4 text-primary" aria-hidden="true" />What your personal agent can do</h4>
          <p className="text-muted-foreground">Catch up across all your Teams in one ask, search shared chats &amp; knowledge, and read shared Artifacts — your AI app synthesizes using your live access (zero server LLMs, never reads private chats).</p>
        </div>
        <Button variant="outline" size="sm" onClick={() => { void copyPersonalMcpStarterPrompt().then(ok => { if (ok) { setStarterCopied(true); window.setTimeout(() => setStarterCopied(false), 2000) } }) }}>
          <Copy className="mr-1 h-3.5 w-3.5" aria-hidden="true" />{starterCopied ? 'Starter prompt copied' : 'Copy starter prompt'}
        </Button>
      </div>
      <p className="rounded-md border border-border/70 bg-background/70 px-2.5 py-1.5 font-mono text-[11px] text-foreground">{PERSONAL_MCP_CATCHUP_STARTER_PROMPT}</p>
      <div className="grid gap-2 sm:grid-cols-2" aria-label="Connection access modes">
        <div className="rounded-lg border border-primary/35 bg-background p-2.5">
          <div className="flex items-center justify-between gap-1 font-semibold text-foreground">
            <span>Read &amp; Act</span>
            <span className="rounded-full bg-primary/10 px-1.5 py-px text-[10px] font-medium text-primary">Current default</span>
          </div>
          <p className="mt-1 text-[11px] text-muted-foreground">Catch up, search, ask shared agents, sync “All caught up” after synthesis, and use your authorized tools.</p>
        </div>
        <div className="rounded-lg border border-border bg-background p-2.5">
          <div className="flex items-center justify-between gap-1 font-semibold text-foreground">
            <span className="inline-flex items-center gap-1"><Shield className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />Strict Read-only</span>
            <span className="rounded-full border border-border px-1.5 py-px text-[10px] font-medium text-muted-foreground">Optional · Zero writes</span>
          </div>
          <p className="mt-1 text-[11px] text-muted-foreground">Pure-read Catch up, search, and Artifacts only. Zero writes — blocks mark-seen, asking agents, and Vault MCP calls.</p>
        </div>
      </div>
    </div>}
    <AiAppPicker value={app} localOnly={isLoopbackOrigin} onChange={setApp} />
    {isHostedAiApp(app) && <HostedAiAppGuide app={app} endpoint={mcpUrl} serviceName={serviceName} localServer={isLoopbackOrigin}>
      {app === 'claude' && target === 'agentworks' && <details className="rounded-md border border-border p-3 text-xs text-muted-foreground"><summary className="cursor-pointer font-medium">Optional: Cowork plugin</summary><p className="my-2">Download the plugin, then open Customize → Plugins in Cowork and upload it.</p><Button variant="outline" size="sm" disabled={skillBusy !== null || isLoopbackOrigin} onClick={() => void downloadCoworkPlugin()}><Download className="mr-1 h-3.5 w-3.5" />Download Cowork plugin</Button>{pluginMsg && <p className="mt-2">{pluginMsg}</p>}</details>}
      {target === 'agentworks' && app === 'chatgpt' && <details className="rounded-md border border-border p-3 text-xs text-muted-foreground"><summary className="cursor-pointer font-medium">Optional: give the assistant workflow guidance</summary><p className="mt-2">Upload the skill where Skills are supported, or paste its text into the app's custom instructions.</p><div className="mt-3 flex flex-wrap gap-2"><Button variant="outline" size="sm" disabled={skillBusy !== null} onClick={() => void downloadSkill()}><Download className="mr-1 h-3.5 w-3.5" />Download skill .zip</Button><Button variant="ghost" size="sm" disabled={skillBusy !== null} onClick={() => void copySkill()}><Copy className="mr-1 h-3.5 w-3.5" />Copy skill text</Button></div>{skillMsg && <p className="mt-2">{skillMsg}</p>}</details>}
    </HostedAiAppGuide>}
    {app === 'other' && <SettingsCard icon={<Plug className="h-4 w-4 text-primary" />} title="Connect another app" description={`Use the step for your app, then approve access when ${serviceName} opens in your browser.`}>
      <div className="space-y-5">
        <CommandRow label="Connection address" command={mcpUrl} />
        <section aria-label="Claude Code" className="space-y-2"><h4 className="text-sm font-medium">Claude Code</h4><CommandRow label={`Add ${serviceName} to Claude Code`} command={`claude mcp add --transport http ${serverName} ${quoted(mcpUrl)}`} /></section>
        <section aria-label="Codex" className="space-y-2"><h4 className="text-sm font-medium">Codex</h4><CommandRow label={`Add ${serviceName} to Codex`} command={`codex mcp add ${serverName} --url ${quoted(mcpUrl)}`} /><CommandRow label={`Sign in to ${serviceName} from Codex`} command={`codex mcp login ${serverName}`} /></section>
        <section aria-label="Cursor" className="space-y-2"><h4 className="text-sm font-medium">Cursor</h4><JsonBlock label="Add to ~/.cursor/mcp.json" json={mcpJson} hint={`Merge the ${serverName} entry into mcpServers if the file already has servers.`} /><CommandRow label={`Sign in to ${serviceName} from Cursor`} command={`cursor-agent mcp login ${serverName}`} /></section>
        <section aria-label="Muse Code" className="space-y-2"><h4 className="text-sm font-medium">Muse Code</h4><JsonBlock label="Add to ~/.config/muse/settings.json" json={museJson} hint={`Merge the ${serverName} entry into mcpServers if the file already has settings.`} /><CommandRow label={`Sign in to ${serviceName} from Muse Code`} command={`muse mcp login ${serverName}`} /></section>
        <p className="text-xs text-muted-foreground">Any other app: add the address as a remote (HTTP) MCP server with OAuth sign-in. A local server address works only for apps on this computer.</p>
        {target === 'agentworks' && <details className="rounded-md border border-border p-3 text-xs text-muted-foreground"><summary className="cursor-pointer font-medium text-foreground">Optional: the AgentWorks skill for Claude Code</summary><p className="mt-2">The skill teaches Claude Code how to use the workflow tools. Once {serviceName} is connected, ask Claude to install it; it fetches the text through its own connection, so nothing is public and nothing is pasted.</p><div className="mt-2"><CommandRow label="Tell Claude" command="Install the AgentWorks skill: call get_skill and save its content to ~/.claude/skills/agentworks/SKILL.md" /></div><div className="mt-3 flex flex-wrap gap-2"><Button variant="ghost" size="sm" disabled={skillBusy !== null} onClick={() => void copySkill()}><Copy className="mr-1 h-3.5 w-3.5" />Copy skill text</Button></div>{skillMsg && <p className="mt-2">{skillMsg}</p>}</details>}
      </div>
    </SettingsCard>}
    {connectionLoadError && <p role="alert" className="text-sm text-amber-600">Connected apps are unavailable. Restart or update the AgentWorks server to use browser sign-in.</p>}
    {connections.length > 0 && <SettingsCard icon={<Plug className="h-4 w-4 text-primary" />} title="Connected apps" description="Revoke access to an AI app when you are done.">
      <div className="space-y-2">{connections.map(item => {
        const isReadOnly = item.mode === 'read_only'
        const canSwitchMode = target === 'agentworks' && personalMcpCatchup && item.all_workflows !== false && !item.client_name.startsWith('Agent: ')
        return <div key={item.id} className="flex flex-wrap items-center justify-between gap-2 text-sm">
          <div className="flex min-w-0 flex-1 items-center gap-2">
            <span className="min-w-0 truncate">{item.client_name}</span>
            {target === 'agentworks' && personalMcpCatchup && <span className={`shrink-0 rounded-full px-2 py-px text-[11px] font-medium ${isReadOnly ? 'border border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300' : 'border border-primary/30 bg-primary/10 text-primary'}`}>{isReadOnly ? 'Strict Read-only' : 'Read & Act'}</span>}
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            {canSwitchMode && <Button variant="ghost" size="sm" disabled={togglingId === item.id} onClick={() => void toggleMode(item)}>{isReadOnly ? 'Switch to Read & Act' : 'Switch to Strict Read-only'}</Button>}
            <Button variant="outline" size="sm" onClick={() => void revoke(item.id)}>Revoke</Button>
          </div>
        </div>
      })}</div>
      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    </SettingsCard>}
  </div>
}
