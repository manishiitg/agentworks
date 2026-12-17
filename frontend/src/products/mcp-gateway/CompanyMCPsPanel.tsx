import { useCallback, useEffect, useMemo, useState } from 'react'
import { CheckCircle2, Copy, KeyRound, Lock, MessageSquare, RefreshCw, Search, X } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { Input } from '../../components/ui/Input'
import { CompanyAppIcon } from '../../components/integrations/CompanyAppIcon'
import { companyAppsApi, type AdminCompanyApps } from '../../api/companyApps'
import { useCompanyPageStore } from '../work/company/companyPageStore'
import { errorText } from '../work/company/signInApps'

const MCP_AGENT_PROMPTS = [
  {
    label: 'Add a catalog MCP',
    prompt: 'Add Notion to Organization MCPs for Everyone',
  },
  {
    label: 'Add a custom MCP with a linked Vault key',
    prompt: 'Add Sentry MCP (https://mcp.sentry.dev/mcp) to Organization MCPs for Engineering and link SENTRY_AUTH_TOKEN',
  },
  {
    label: 'Scope to a Team or person',
    prompt: 'Restrict Sentry in Organization MCPs to Engineering and teammate@example.com',
  },
  {
    label: 'Remove an MCP',
    prompt: 'Remove Notion from Organization MCPs',
  },
]

/**
 * Organization › Vault › MCPs (#8818, owner 17 Dec):
 * Clean view-only list of MCPs offered by the organization (catalog and custom MCPs, audience, and
 * optional linked Vault keys). Admins add, configure, scope, or remove MCPs through any chat agent
 * (`manage_vault_access` → `configure_company_app`) — no forms or delete controls in the UI.
 */
export function CompanyMCPsPanel({ readOnly = false }: { readOnly?: boolean }) {
  const [data, setData] = useState<AdminCompanyApps | null>(null)
  const [loadError, setLoadError] = useState('')
  const [notice, setNotice] = useState('')
  const [loading, setLoading] = useState(false)
  const [query, setQuery] = useState('')
  const [showGuide, setShowGuide] = useState(false)

  const teamFilter = useCompanyPageStore(state => state.teamFilter)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      setData(await companyAppsApi.adminList())
      setLoadError('')
    } catch (cause) {
      setLoadError(errorText(cause, 'Could not load organization MCPs.'))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const copyPrompt = (prompt: string, label: string) => {
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(prompt).catch(() => undefined)
    }
    setNotice(`Copied prompt for “${label}”. Paste it into any chat.`)
  }

  const apps = useMemo(() => {
    const raw = data?.apps ?? []
    return raw
      .filter(app => {
        if (!teamFilter) return true
        return app.access !== 'scoped' || (app.allowed_teams ?? []).some(t => t.id === teamFilter.id)
      })
      .sort((a, b) => a.name.localeCompare(b.name))
  }, [data, teamFilter])

  const q = query.trim().toLowerCase()
  const filteredApps = useMemo(() => {
    if (!q) return apps
    return apps.filter(app =>
      `${app.name} ${app.description || ''} ${app.url || ''} ${app.command || ''} ${app.audience_label || ''} ${app.linked_key || ''}`
        .toLowerCase()
        .includes(q),
    )
  }, [apps, q])

  const isAdmin = !readOnly

  return (
    <section className="mx-auto max-w-5xl space-y-4" aria-label="Organization MCPs" data-testid="organization-mcps-panel">
      {notice && (
        <div
          role="status"
          className="flex items-center justify-between gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"
        >
          <span className="flex items-center gap-2">
            <CheckCircle2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
            {notice}
          </span>
          <button
            type="button"
            aria-label="Dismiss status"
            className="p-0.5 opacity-70 hover:opacity-100"
            onClick={() => setNotice('')}
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      <div className="flex flex-wrap items-center gap-2">
        <h2 className="flex-1 text-base font-semibold">Organization MCPs</h2>
        {isAdmin && (
          <Button size="sm" variant={showGuide ? 'outline' : 'default'} onClick={() => setShowGuide(!showGuide)}>
            <MessageSquare aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
            {showGuide ? 'Hide chat guide' : 'Manage via chat'}
          </Button>
        )}
      </div>

      <p className="text-sm text-muted-foreground">
        MCPs offered by your organization for projects to install.
        {isAdmin ? ' Administrators add, configure, or remove MCPs through chat.' : ''}
      </p>

      {loadError && (
        <div role="alert" className="flex items-center gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          <span>{loadError}</span>
          <Button size="xs" variant="ghost" onClick={() => void load()}>
            Try again
          </Button>
        </div>
      )}

      {isAdmin && (showGuide || (data && apps.length === 0)) && (
        <div data-testid="org-mcps-chat-guide" className="rounded-lg border border-border bg-card p-4">
          <p className="text-sm font-medium">Manage Organization MCPs via chat (admins only)</p>
          <p className="mt-1 text-xs text-muted-foreground">
            Ask any chat agent to add catalog or custom MCPs (URL, command, headers, or linked Vault keys), scope them to Teams or people, or remove them.
          </p>
          <div className="mt-3 space-y-2">
            {MCP_AGENT_PROMPTS.map(item => (
              <div
                key={item.label}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-background px-3 py-2"
              >
                <div className="min-w-0 flex-1">
                  <p className="text-[11px] font-medium text-muted-foreground">{item.label}</p>
                  <p className="mt-0.5 font-mono text-xs text-foreground">“{item.prompt}”</p>
                </div>
                <Button size="xs" variant="outline" onClick={() => copyPrompt(item.prompt, item.label)}>
                  <Copy aria-hidden="true" className="mr-1 h-3 w-3" />
                  Copy
                </Button>
              </div>
            ))}
          </div>
        </div>
      )}

      {!data && !loadError ? (
        <p role="status" className="text-xs text-muted-foreground">
          Loading organization MCPs…
        </p>
      ) : data && apps.length === 0 ? (
        <p className="text-xs text-muted-foreground">No organization MCPs have been added yet.</p>
      ) : data ? (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <span className="relative min-w-44 flex-1 sm:max-w-xs">
              <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                aria-label="Search organization MCPs"
                placeholder="Search MCPs…"
                value={query}
                onChange={event => setQuery(event.target.value)}
                className="pl-8"
                data-testid="org-mcps-search"
              />
            </span>
            <Button
              size="icon"
              variant="ghost"
              className="ml-auto h-7 w-7"
              aria-label="Refresh organization MCPs"
              disabled={loading}
              onClick={() => void load()}
            >
              <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} />
            </Button>
          </div>

          <div className="divide-y divide-border rounded-lg border border-border bg-card">
            {filteredApps.length === 0 ? (
              <p className="p-6 text-center text-xs text-muted-foreground">No organization MCPs match “{query}”.</p>
            ) : (
              filteredApps.map(app => {
                const isScoped = app.access === 'scoped'
                const audienceLabel = app.audience_label || 'Everyone'
                const needsOAuth = !app.custom && app.needs_company_app && !app.ready
                const subtitle = app.custom
                  ? app.description || app.url || [app.command, ...(app.args ?? [])].filter(Boolean).join(' ')
                  : !app.in_catalog
                    ? 'Unavailable on this server'
                    : needsOAuth
                      ? 'Needs one-time OAuth app setup via chat'
                      : 'Users connect their own account in projects'

                return (
                  <div key={app.name} data-testid={`org-mcp-${app.name}`} className="flex flex-wrap items-center gap-3 px-3.5 py-3">
                    <span aria-hidden="true" className="shrink-0">
                      <CompanyAppIcon name={app.name} size="sm" />
                    </span>

                    <div className="min-w-[160px] flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-sm font-semibold text-foreground">{app.name}</span>
                        {app.custom && (
                          <span className="rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">
                            Custom
                          </span>
                        )}
                        {isScoped ? (
                          <span className="inline-flex items-center gap-1 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary">
                            <Lock aria-hidden="true" className="h-2.5 w-2.5" />
                            {audienceLabel}
                          </span>
                        ) : (
                          <span className="rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">
                            {audienceLabel}
                          </span>
                        )}
                        {app.linked_key && (
                          <span className="inline-flex items-center gap-1 rounded-full bg-violet-500/10 px-2 py-0.5 text-[11px] font-medium text-violet-700 dark:text-violet-300">
                            <KeyRound aria-hidden="true" className="h-3 w-3 opacity-80" />
                            Key: {app.linked_key}
                          </span>
                        )}
                      </div>
                      {subtitle && (
                        <p className={`mt-0.5 break-all text-xs ${needsOAuth ? 'text-amber-700 dark:text-amber-300' : 'text-muted-foreground'}`}>
                          {subtitle}
                        </p>
                      )}
                    </div>
                  </div>
                )
              })
            )}
          </div>
        </>
      ) : null}
    </section>
  )
}
