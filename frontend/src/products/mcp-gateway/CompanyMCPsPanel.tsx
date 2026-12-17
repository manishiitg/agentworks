import { useCallback, useEffect, useMemo, useState } from 'react'
import { CheckCircle2, KeyRound, Lock, Plus, RefreshCw, Search, Trash2, X } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { Input } from '../../components/ui/Input'
import ConfirmationDialog from '../../components/ui/ConfirmationDialog'
import { CompanyAppIcon } from '../../components/integrations/CompanyAppIcon'
import { companyAppsApi, type AdminCompanyApp, type AdminCompanyApps } from '../../api/companyApps'
import { useCompanyPageStore } from '../work/company/companyPageStore'
import { errorText } from '../work/company/signInApps'
import { OrgAppOAuthSetupForm, OrgMcpAccessEditor } from './OrgMcpEditors'

/**
 * Organization › Vault › MCPs (#8818, owner 17 Dec):
 * Pure organization MCP list matching Organization › Vault › Keys.
 * Admins pick which MCPs users should install in their projects, scope them to Everyone or specific
 * Teams & people, and optionally link a Vault key from Organization › Vault › Keys.
 * No gateway account connections or tool inspection live here.
 */
export function CompanyMCPsPanel({ readOnly = false }: { readOnly?: boolean }) {
  const [data, setData] = useState<AdminCompanyApps | null>(null)
  const [loadError, setLoadError] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [loading, setLoading] = useState(false)
  const [busy, setBusy] = useState('')

  const [query, setQuery] = useState('')
  const [catalogQuery, setCatalogQuery] = useState('')
  const [removing, setRemoving] = useState<string | null>(null)

  const [editingAccess, setEditingAccess] = useState<string | null>(null)
  const [accessMode, setAccessMode] = useState<'organization' | 'scoped'>('organization')
  const [accessTeams, setAccessTeams] = useState<string[]>([])
  const [accessUsers, setAccessUsers] = useState<string[]>([])
  const [accessLinkedKey, setAccessLinkedKey] = useState('')
  const [savingAccess, setSavingAccess] = useState(false)
  const [oauthSetupApp, setOauthSetupApp] = useState<string | null>(null)

  const teamFilter = useCompanyPageStore(state => state.teamFilter)
  const showAdd = useCompanyPageStore(state => state.vaultBrowseCatalog)
  const setShowAdd = useCompanyPageStore(state => state.setVaultBrowseCatalog)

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

  const openAccessEditor = (app: AdminCompanyApp) => {
    setError('')
    setOauthSetupApp(null)
    if (editingAccess === app.name) {
      setEditingAccess(null)
      return
    }
    setEditingAccess(app.name)
    setAccessMode(app.access === 'scoped' ? 'scoped' : 'organization')
    setAccessTeams((app.allowed_teams ?? []).map(t => t.id))
    setAccessUsers((app.allowed_users ?? []).map(u => u.id))
    setAccessLinkedKey(app.linked_key ?? '')
  }

  const addApp = async (name: string, needsOAuth: boolean) => {
    setBusy(name)
    setError('')
    setNotice('')
    try {
      await companyAppsApi.add(name, { signs_in: 'each', access: 'organization' })
      await load()
      setNotice(
        needsOAuth
          ? `${name} added. Complete its one-time OAuth app setup below so people can connect.`
          : `${name} added. People can now connect it in their projects.`,
      )
      if (needsOAuth) {
        setShowAdd(false)
        setOauthSetupApp(name)
      }
    } catch (cause) {
      setError(errorText(cause, `Could not add ${name}.`))
    } finally {
      setBusy('')
    }
  }

  const saveAccess = async (appName: string) => {
    setSavingAccess(true)
    setError('')
    try {
      await companyAppsApi.add(appName, {
        signs_in: 'each',
        access: accessMode,
        allowed_teams: accessMode === 'scoped' ? accessTeams : [],
        allowed_users: accessMode === 'scoped' ? accessUsers : [],
        linked_key: accessLinkedKey,
      })
      setEditingAccess(null)
      setNotice(`Updated access for ${appName}.`)
      await load()
    } catch (cause) {
      setError(errorText(cause, `Could not update access for ${appName}.`))
    } finally {
      setSavingAccess(false)
    }
  }

  const confirmRemove = async () => {
    if (!removing) return
    const target = removing
    setBusy(target)
    setError('')
    try {
      await companyAppsApi.remove(target)
      setRemoving(null)
      if (editingAccess === target) setEditingAccess(null)
      if (oauthSetupApp === target) setOauthSetupApp(null)
      setNotice(`${target} removed from organization MCPs. Accounts people already connected keep working.`)
      await load()
    } catch (cause) {
      setError(errorText(cause, `Could not remove ${target}.`))
      setRemoving(null)
    } finally {
      setBusy('')
    }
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
      `${app.name} ${app.audience_label || ''} ${app.linked_key || ''}`.toLowerCase().includes(q),
    )
  }, [apps, q])

  const cq = catalogQuery.trim().toLowerCase()
  const catalog = useMemo(() => {
    return (data?.catalog ?? []).filter(item => !cq || item.name.toLowerCase().includes(cq))
  }, [data, cq])

  const availableTeams = data?.available_teams ?? []
  const availableUsers = data?.available_users ?? []
  const availableKeys = useMemo(() => [...(data?.available_keys ?? [])].sort((a, b) => a.localeCompare(b)), [data])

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
        {!readOnly && data && (
          <Button
            size="sm"
            variant={showAdd ? 'outline' : 'default'}
            onClick={() => {
              setShowAdd(!showAdd)
              setCatalogQuery('')
            }}
          >
            {showAdd ? (
              'Done'
            ) : (
              <>
                <Plus aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
                Add MCP
              </>
            )}
          </Button>
        )}
      </div>

      <p className="text-sm text-muted-foreground">
        {readOnly
          ? 'MCPs offered by your organization. Connect them in any project to start using them.'
          : 'Choose which MCPs everyone or specific Teams should install in their projects. Optionally link a Vault key so it attaches automatically.'}
      </p>

      {loadError && (
        <div role="alert" className="flex items-center gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          <span>{loadError}</span>
          <Button size="xs" variant="ghost" onClick={() => void load()}>
            Try again
          </Button>
        </div>
      )}

      {error && (
        <p role="alert" className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {error}
        </p>
      )}

      {!readOnly && data && showAdd && (
        <div className="rounded-lg border border-border bg-card p-3.5" data-testid="org-mcps-add-drawer">
          <div className="mb-3 flex flex-wrap items-center gap-2">
            <label className="relative min-w-44 flex-1 sm:max-w-xs">
              <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                aria-label="Search MCP catalog"
                className="pl-8"
                placeholder="Search MCPs to offer…"
                value={catalogQuery}
                onChange={event => setCatalogQuery(event.target.value)}
                autoFocus
              />
            </label>
            <span className="text-xs text-muted-foreground">Click an MCP to add it to your organization’s list.</span>
          </div>
          {catalog.length === 0 ? (
            <p className="text-xs text-muted-foreground">
              {(data.catalog?.length ?? 0) > 0 ? 'No matching MCPs.' : 'Every MCP in the catalog is already offered.'}
            </p>
          ) : (
            <div className="grid grid-cols-[repeat(auto-fill,minmax(185px,1fr))] gap-2">
              {catalog.map(item => (
                <button
                  key={item.name}
                  type="button"
                  data-testid={`org-mcp-catalog-${item.name}`}
                  disabled={!!busy}
                  onClick={() => void addApp(item.name, item.needs_company_app)}
                  className="flex items-center gap-2.5 rounded-lg border border-border bg-background p-2.5 text-left transition-colors hover:border-primary disabled:opacity-60"
                >
                  <span aria-hidden="true" className="shrink-0">
                    <CompanyAppIcon name={item.name} size="sm" />
                  </span>
                  <span className="min-w-0">
                    <span className="block truncate text-sm font-medium">{busy === item.name ? 'Adding…' : item.name}</span>
                    <span className="block text-[11px] text-muted-foreground">
                      {item.needs_company_app ? 'Needs OAuth app' : 'Ready right away'}
                    </span>
                  </span>
                </button>
              ))}
            </div>
          )}
        </div>
      )}

      {!data && !loadError ? (
        <p role="status" className="text-xs text-muted-foreground">
          Loading organization MCPs…
        </p>
      ) : data && apps.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border p-8 text-center">
          <p className="text-sm font-medium">No organization MCPs yet</p>
          <p className="mt-1 text-xs text-muted-foreground">
            Add MCPs like Notion, Dropbox, Linear, or Sentry so teammates can install them in one click.
          </p>
          {!readOnly && !showAdd && (
            <Button size="sm" className="mt-3" onClick={() => setShowAdd(true)}>
              <Plus aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
              Add MCP
            </Button>
          )}
        </div>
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
                const needsOAuth = app.needs_company_app && !app.ready
                const canConfigureOAuth = !readOnly && app.needs_company_app && !!app.app_key
                const isEditingAccess = editingAccess === app.name
                const isEditingOAuth = oauthSetupApp === app.name
                const statusText = !app.in_catalog
                  ? 'Unavailable on this server'
                  : needsOAuth
                    ? 'Needs one-time OAuth app setup'
                    : 'Users connect their own account in projects'

                return (
                  <div key={app.name} data-testid={`org-mcp-${app.name}`}>
                    <div className="flex flex-wrap items-center gap-3 px-3.5 py-3">
                      <span aria-hidden="true" className="shrink-0">
                        <CompanyAppIcon name={app.name} size="sm" />
                      </span>

                      <div className="min-w-[160px] flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="text-sm font-semibold text-foreground">{app.name}</span>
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
                        <p className={`mt-0.5 text-xs ${needsOAuth ? 'text-amber-700 dark:text-amber-300' : 'text-muted-foreground'}`}>
                          {statusText}
                        </p>
                      </div>

                      {!readOnly && (
                        <div className="flex flex-wrap items-center gap-1.5">
                          {canConfigureOAuth && (
                            <Button
                              size="xs"
                              variant={needsOAuth || isEditingOAuth ? 'default' : 'outline'}
                              onClick={() => {
                                setEditingAccess(null)
                                setOauthSetupApp(cur => (cur === app.name ? null : app.name))
                              }}
                            >
                              {needsOAuth ? 'Set up OAuth' : 'OAuth app'}
                            </Button>
                          )}
                          <Button
                            size="xs"
                            variant={isEditingAccess ? 'default' : 'outline'}
                            onClick={() => openAccessEditor(app)}
                          >
                            Access
                          </Button>
                          <Button
                            size="xs"
                            variant="ghost"
                            aria-label={`Remove ${app.name}`}
                            className="text-muted-foreground hover:text-destructive"
                            disabled={busy === app.name}
                            onClick={() => setRemoving(app.name)}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      )}
                    </div>

                    {isEditingOAuth && app.app_key && (
                      <div className="border-t border-border px-3.5 pb-3.5">
                        <OrgAppOAuthSetupForm
                          name={app.name}
                          appKey={app.app_key}
                          configured={app.ready}
                          redirectURI={data.redirect_uri || ''}
                          onSaved={async () => {
                            setOauthSetupApp(null)
                            setNotice(`${app.name} OAuth app saved. People can now connect ${app.name} in any project.`)
                            await load()
                          }}
                          onCancel={() => setOauthSetupApp(null)}
                        />
                      </div>
                    )}

                    {isEditingAccess && (
                      <div className="border-t border-border px-3.5 pb-3.5">
                        <OrgMcpAccessEditor
                          testId={`org-mcp-access-${app.name}`}
                          name={app.name}
                          accessMode={accessMode}
                          onAccessModeChange={setAccessMode}
                          accessTeams={accessTeams}
                          onAccessTeamsChange={setAccessTeams}
                          accessUsers={accessUsers}
                          onAccessUsersChange={setAccessUsers}
                          linkedKey={accessLinkedKey}
                          onLinkedKeyChange={setAccessLinkedKey}
                          availableTeams={availableTeams}
                          availableUsers={availableUsers}
                          availableKeys={availableKeys}
                          saving={savingAccess}
                          onSave={() => saveAccess(app.name)}
                          onCancel={() => setEditingAccess(null)}
                        />
                      </div>
                    )}
                  </div>
                )
              })
            )}
          </div>
        </>
      ) : null}

      <ConfirmationDialog
        isOpen={removing !== null}
        onClose={() => setRemoving(null)}
        onConfirm={() => void confirmRemove()}
        isLoading={!!removing && busy === removing}
        loadingText="Removing…"
        title={`Remove ${removing ?? ''} from organization MCPs?`}
        confirmText="Remove"
        message="It stops showing in projects’ Connections lists. Accounts people already connected keep working."
      />
    </section>
  )
}
