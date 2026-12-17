import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Check, Copy, ExternalLink, Globe, PlugZap, ShieldCheck } from 'lucide-react'
import api from '../../services/api'
import { Button } from '../../components/ui/Button'
import { claudeConnectorLink } from '../../components/integrations/HostedAiAppGuide'

interface OAuthConnection {
  id: string
  client_name: string
  scopes: string[]
  expires_at: string
  resource?: string
}

type ClientTab = 'claude' | 'claude-code' | 'codex' | 'chatgpt' | 'other'

const CLIENT_TABS: ReadonlyArray<{ id: ClientTab; label: string }> = [
  { id: 'claude', label: 'Claude' },
  { id: 'claude-code', label: 'Claude Code' },
  { id: 'codex', label: 'Codex' },
  { id: 'chatgpt', label: 'ChatGPT' },
  { id: 'other', label: 'Cursor & other' },
]

const CLAUDE_HELP_URL = 'https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp'
const CHATGPT_HELP_URL = 'https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt'

function isLoopbackUrl(value: string): boolean {
  try {
    const host = new URL(value).hostname.replace(/^\[|\]$/g, '')
    return host === 'localhost' || host === '127.0.0.1' || host === '0.0.0.0' || host === '::1'
  } catch {
    return false
  }
}

function shellQuote(value: string): string {
  return `'${value.replace(/'/g, `'\\''`)}'`
}

function CopyableCode({
  label,
  value,
  multiline = false,
}: {
  label: string
  value: string
  multiline?: boolean
}) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } catch {
      setCopied(false)
    }
  }

  return (
    <div className="space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        <span className="text-xs font-medium text-muted-foreground">{label}</span>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="h-7 gap-1.5 px-2 text-xs"
          onClick={() => void copy()}
          aria-label={`Copy ${label}`}
        >
          {copied ? <Check className="h-3.5 w-3.5 text-emerald-500" /> : <Copy className="h-3.5 w-3.5" />}
          {copied ? 'Copied' : 'Copy'}
        </Button>
      </div>
      {multiline ? (
        <pre
          aria-label={label}
          className="overflow-x-auto rounded-lg border border-border bg-muted/40 px-3 py-2.5 font-mono text-xs text-foreground"
        >
          {value}
        </pre>
      ) : (
        <code
          aria-label={label}
          className="block overflow-x-auto rounded-lg border border-border bg-muted/40 px-3 py-2 font-mono text-xs text-foreground select-all"
        >
          {value}
        </code>
      )}
    </div>
  )
}

export interface GatewayConnectPanelProps {
  /** Legacy prop retained for callers that already resolve gatewayBaseUrl(). */
  base?: string
  /** Optional connected network server ID (used on Mac so the endpoint resolves to the hosted org server, never 127.0.0.1). */
  connection?: string
  /** Optional display label for the connected network server. */
  networkLabel?: string
  /** Optional network switcher rendered in the top bar when >1 network server is connected. */
  networkSwitcher?: ReactNode
}

/**
 * Flat, network-backed Organization › MCP endpoint screen (#8857):
 * shows the Vault MCP Server URL immediately at the top with direct per-client setup tabs
 * and OAuth connected-app management below — no nested 2-step app picker.
 */
export function GatewayConnectPanel({
  connection,
  networkLabel,
  networkSwitcher,
}: GatewayConnectPanelProps) {
  const [endpoint, setEndpoint] = useState('')
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [activeTab, setActiveTab] = useState<ClientTab>('claude')
  const [connections, setConnections] = useState<OAuthConnection[]>([])
  const [connectionsError, setConnectionsError] = useState('')
  const [revokeError, setRevokeError] = useState('')
  const lastLoggedRef = useRef('')

  useEffect(() => {
    let active = true
    setLoading(true)
    setEndpoint('')
    setError('')
    setConnections([])
    setConnectionsError('')
    setRevokeError('')

    const requestConfig = connection
      ? { connection, skipSessionContext: true }
      : { skipSessionContext: true }

    void api
      .get<{ endpoint?: string }>('/api/vault/connection', requestConfig)
      .then(({ data }) => {
        if (!active) return
        const resolved = typeof data?.endpoint === 'string' ? data.endpoint.trim() : ''
        if (resolved) {
          setEndpoint(resolved)
          const loopback = isLoopbackUrl(resolved)
          const key = `ok:${connection || 'current'}:${loopback ? 1 : 0}`
          if (lastLoggedRef.current !== key) {
            lastLoggedRef.current = key
            console.info(
              `[VAULT] event=mcp_endpoint_loaded connection=${connection || 'current'} loopback=${loopback} ok=true`,
            )
          }
        } else {
          setError('Vault’s MCP endpoint is not configured on this organization server.')
        }
      })
      .catch((err: unknown) => {
        if (!active) return
        const status = (err as { response?: { status?: number } })?.response?.status
        const reason = status === 403 ? 'forbidden' : status === 503 ? 'unconfigured' : 'load_failed'
        const key = `err:${connection || 'current'}:${reason}`
        if (lastLoggedRef.current !== key) {
          lastLoggedRef.current = key
          console.info(
            `[VAULT] event=mcp_endpoint_loaded connection=${connection || 'current'} ok=false reason=${reason}`,
          )
        }
        if (status === 403) {
          setError('Your account does not have Vault access on this organization server.')
        } else if (status === 503) {
          setError('This organization server does not have a public URL configured for MCP yet.')
        } else {
          setError('Could not load the organization MCP endpoint. Check your server connection.')
        }
      })
      .finally(() => {
        if (active) setLoading(false)
      })

    void api
      .get<{ connections?: OAuthConnection[] }>('/api/oauth/vault/connections', requestConfig)
      .then(({ data }) => {
        if (!active) return
        if (Array.isArray(data?.connections)) {
          setConnections(data.connections)
        }
      })
      .catch(() => {
        if (active) setConnectionsError('Connected apps list is unavailable right now.')
      })

    return () => {
      active = false
    }
  }, [connection])

  const loopback = useMemo(() => (endpoint ? isLoopbackUrl(endpoint) : false), [endpoint])
  const cursorJson = useMemo(
    () => (endpoint ? JSON.stringify({ mcpServers: { vault: { url: endpoint } } }, null, 2) : ''),
    [endpoint],
  )

  const revoke = async (id: string) => {
    setRevokeError('')
    try {
      const requestConfig = connection
        ? { connection, skipSessionContext: true }
        : { skipSessionContext: true }
      await api.delete(`/api/oauth/vault/connections/${encodeURIComponent(id)}`, requestConfig)
      setConnections(prev => prev.filter(item => item.id !== id))
    } catch (err) {
      setRevokeError(err instanceof Error ? err.message : 'Could not revoke app connection.')
    }
  }

  return (
    <div className="space-y-5" data-testid="gateway-connect">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-base font-semibold text-foreground">MCP endpoint</h2>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Connect Claude, Claude Code, Codex, or another MCP client to your organization’s Vault with browser OAuth sign-in.
          </p>
        </div>
        <div className="flex items-center gap-2">
          {networkLabel && !networkSwitcher && (
            <span className="inline-flex items-center gap-1.5 rounded-full border border-border bg-muted/40 px-2.5 py-1 text-xs text-muted-foreground">
              <Globe className="h-3 w-3 shrink-0" aria-hidden="true" />
              {networkLabel}
            </span>
          )}
          {networkSwitcher}
        </div>
      </div>

      {loading ? (
        <p role="status" className="rounded-xl border border-border bg-card px-4 py-6 text-sm text-muted-foreground">
          Loading organization MCP endpoint…
        </p>
      ) : error ? (
        <div role="alert" className="rounded-xl border border-destructive/30 bg-destructive/5 px-4 py-4 text-sm text-destructive">
          {error}
        </div>
      ) : (
        <>
          {/* Endpoint URL card — always visible immediately */}
          <section
            aria-label="MCP server URL"
            className="space-y-3 rounded-xl border border-border bg-card p-4"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-2 text-xs font-medium text-foreground">
                <PlugZap className="h-4 w-4 text-primary" aria-hidden="true" />
                <span>Organization Vault MCP URL</span>
              </div>
              <span className="inline-flex items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
                <ShieldCheck className="h-3 w-3 text-emerald-500" aria-hidden="true" />
                Streamable HTTP · OAuth
              </span>
            </div>

            <CopyableCode label="Server URL" value={endpoint} />

            <p className="text-xs text-muted-foreground">
              No API keys to paste — when you add this URL, your AI app opens your browser to sign in and uses your own organization permissions.
            </p>

            {loopback && (
              <p className="rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300">
                This is a local address ({endpoint}). CLI and editor apps on this computer can reach it, but hosted apps like Claude Web and ChatGPT need a public organization server URL.
              </p>
            )}
          </section>

          {/* Direct per-client instructions — flat tabs, zero drill-in */}
          <section
            aria-label="Install in your AI app"
            className="overflow-hidden rounded-xl border border-border bg-card"
          >
            <div
              role="tablist"
              aria-label="AI client"
              className="flex flex-wrap items-center gap-1 border-b border-border bg-muted/20 px-3 py-2"
            >
              {CLIENT_TABS.map(item => {
                const selected = activeTab === item.id
                return (
                  <button
                    key={item.id}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    onClick={() => setActiveTab(item.id)}
                    className={`rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors ${
                      selected
                        ? 'bg-background text-foreground shadow-xs ring-1 ring-border'
                        : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground'
                    }`}
                  >
                    {item.label}
                  </button>
                )
              })}
            </div>

            <div role="tabpanel" className="space-y-4 p-4">
              {activeTab === 'claude' && (
                <>
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div>
                      <h3 className="text-sm font-semibold text-foreground">Claude (web, desktop, phone & Cowork)</h3>
                      <p className="mt-0.5 text-xs text-muted-foreground">
                        One connector covers Claude on web, desktop, mobile, Cowork, and Duet.
                      </p>
                    </div>
                    {!loopback && (
                      <a
                        href={claudeConnectorLink('Vault', endpoint)}
                        target="_blank"
                        rel="noreferrer"
                        className="inline-flex h-8 items-center gap-1.5 rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:opacity-90"
                      >
                        <ExternalLink className="h-3.5 w-3.5" aria-hidden="true" />
                        Add to Claude
                      </a>
                    )}
                  </div>
                  <ol className="list-decimal space-y-1.5 pl-4 text-xs text-muted-foreground">
                    <li>
                      {loopback
                        ? 'In Claude, open Settings → Connectors → Add custom connector and paste your organization’s public Server URL.'
                        : 'Click Add to Claude above (or open Settings → Connectors → Add custom connector and paste the Server URL).'}
                    </li>
                    <li>Sign in to AgentWorks in your browser and approve access.</li>
                    <li>Start a chat — Claude can now use the tools and secrets allowed by your Vault access.</li>
                  </ol>
                  <a
                    href={CLAUDE_HELP_URL}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex items-center gap-1 text-xs text-primary hover:underline"
                  >
                    Claude custom connector docs
                    <ExternalLink className="h-3 w-3" aria-hidden="true" />
                  </a>
                </>
              )}

              {activeTab === 'claude-code' && (
                <>
                  <div>
                    <h3 className="text-sm font-semibold text-foreground">Claude Code</h3>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      Run this once in your terminal, then approve sign-in in your browser when Claude Code connects.
                    </p>
                  </div>
                  <CopyableCode
                    label="Terminal command"
                    value={`claude mcp add --transport http vault ${shellQuote(endpoint)}`}
                  />
                </>
              )}

              {activeTab === 'codex' && (
                <>
                  <div>
                    <h3 className="text-sm font-semibold text-foreground">Codex</h3>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      Add the remote server and sign in through your browser.
                    </p>
                  </div>
                  <div className="space-y-3">
                    <CopyableCode
                      label="1. Add Vault MCP"
                      value={`codex mcp add vault --url ${shellQuote(endpoint)}`}
                    />
                    <CopyableCode
                      label="2. Sign in with OAuth"
                      value="codex mcp login vault"
                    />
                  </div>
                </>
              )}

              {activeTab === 'chatgpt' && (
                <>
                  <div>
                    <h3 className="text-sm font-semibold text-foreground">ChatGPT</h3>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      Add the Server URL above as an OAuth MCP connector in ChatGPT.
                    </p>
                  </div>
                  <ol className="list-decimal space-y-1.5 pl-4 text-xs text-muted-foreground">
                    <li>Open ChatGPT → Apps (or Plugins) → Add custom MCP server.</li>
                    <li>Name it <strong className="font-medium text-foreground">Vault</strong>, paste the Server URL above, and choose <strong className="font-medium text-foreground">OAuth</strong>.</li>
                    <li>Approve access in your browser, then enable Vault in any chat.</li>
                  </ol>
                  <a
                    href={CHATGPT_HELP_URL}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex items-center gap-1 text-xs text-primary hover:underline"
                  >
                    ChatGPT MCP setup docs
                    <ExternalLink className="h-3 w-3" aria-hidden="true" />
                  </a>
                </>
              )}

              {activeTab === 'other' && (
                <>
                  <div>
                    <h3 className="text-sm font-semibold text-foreground">Cursor & other MCP clients</h3>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      Works with any MCP client that supports remote Streamable HTTP servers with OAuth (Cursor, Muse, Grok, custom tools).
                    </p>
                  </div>
                  <CopyableCode label="~/.cursor/mcp.json" value={cursorJson} multiline />
                  <CopyableCode label="Sign in from Cursor" value="cursor-agent mcp login vault" />
                </>
              )}
            </div>
          </section>

          {/* Connected OAuth apps */}
          <section
            aria-label="Connected apps"
            className="space-y-3 rounded-xl border border-border bg-card p-4"
          >
            <div className="flex items-center justify-between gap-2">
              <div>
                <h3 className="text-sm font-semibold text-foreground">Connected apps</h3>
                <p className="text-xs text-muted-foreground">
                  AI apps you’ve authorized on this server. Revoke any app you no longer use.
                </p>
              </div>
              {connections.length > 0 && (
                <span className="rounded-full bg-muted px-2 py-0.5 text-[11px] font-medium tabular-nums text-muted-foreground">
                  {connections.length}
                </span>
              )}
            </div>

            {connectionsError && (
              <p role="alert" className="text-xs text-amber-600 dark:text-amber-400">
                {connectionsError}
              </p>
            )}

            {connections.length === 0 ? (
              <p className="text-xs text-muted-foreground">
                No AI apps connected yet.
              </p>
            ) : (
              <ul className="divide-y divide-border rounded-lg border border-border">
                {connections.map(item => (
                  <li key={item.id} className="flex items-center justify-between gap-3 px-3 py-2 text-sm">
                    <span className="min-w-0 truncate font-medium text-foreground">{item.client_name}</span>
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="h-7 text-xs"
                      onClick={() => void revoke(item.id)}
                    >
                      Revoke
                    </Button>
                  </li>
                ))}
              </ul>
            )}

            {revokeError && (
              <p role="alert" className="text-xs text-destructive">
                {revokeError}
              </p>
            )}
          </section>
        </>
      )}
    </div>
  )
}
