import { useCallback, useEffect, useState, type ReactNode } from 'react'
import {
  CheckCircle2,
  Copy,
  Eye,
  EyeOff,
  KeyRound,
  Lock,
  MessageSquare,
  MoreHorizontal,
  Plus,
  Search,
  Trash2,
  X,
} from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { Checkbox } from '../../components/ui/checkbox'
import { Input } from '../../components/ui/Input'
import { SecretField } from '../../components/ui/SecretField'
import ConfirmationDialog from '../../components/ui/ConfirmationDialog'
import {
  secretsApi,
  type CompanyKeyItem,
  type CompanyKeys,
  type CompanyKeyTarget,
} from '../../api/secrets'

type ScopeFilter = 'all' | 'organization' | 'teams' | 'users'

const AGENT_PROMPTS = [
  {
    label: 'Add a key for a Team',
    prompt: 'Add STRIPE_API_KEY to Organization Vault for the Engineering team',
  },
  {
    label: 'Share with one person',
    prompt: 'Give teammate@example.com access to FIGMA_PAT in Organization Vault',
  },
  {
    label: 'Add from terminal (never paste in chat)',
    prompt: 'agentworks secret set OPENAI_API_KEY --vault',
  },
]

function formatUpdatedAt(iso?: string): string {
  if (!iso) return ''
  const ts = Date.parse(iso)
  if (Number.isNaN(ts)) return ''
  const diffMin = Math.floor((Date.now() - ts) / 60000)
  if (diffMin < 1) return 'Just now'
  if (diffMin < 60) return `${diffMin}m ago`
  const diffHr = Math.floor(diffMin / 60)
  if (diffHr < 24) return `${diffHr}h ago`
  const diffDays = Math.floor(diffHr / 24)
  if (diffDays < 14) return `${diffDays}d ago`
  return new Date(ts).toLocaleDateString()
}

function errorMessage(cause: unknown, fallback: string): string {
  if (cause && typeof cause === 'object' && 'response' in cause) {
    const data = (cause as { response?: { data?: unknown } }).response?.data
    if (typeof data === 'string' && data.trim()) return data.trim()
    if (data && typeof data === 'object') {
      const msg = (data as { error?: string; message?: string }).error || (data as { message?: string }).message
      if (typeof msg === 'string' && msg.trim()) return msg.trim()
    }
  }
  if (cause instanceof Error && cause.message.trim()) return cause.message.trim()
  return fallback
}

function normalizeKeyItems(view: CompanyKeys): CompanyKeyItem[] {
  if (view.items && view.items.length > 0) return view.items
  return (view.keys || []).map(name => ({
    name,
    access: 'organization',
    audience_label: 'Everyone',
  }))
}

/**
 * Organization › Vault & Vault › Secrets (#4148, #8697):
 * Built to the approved org-vault-secrets mockup: one searchable list supporting Everyone,
 * Company Teams (Organization › Teams), and specific people, with collapsible "+ Add key"
 * drawer, inline Access editor, compact row overflow menu, and copyable chat/Claude Code guide.
 */
export function CompanyKeysPanel({ manageVaultAction }: { manageVaultAction?: ReactNode } = {}) {
  const [view, setView] = useState<CompanyKeys | null>(null)
  const [loadError, setLoadError] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<ScopeFilter>('all')
  const [showGuide, setShowGuide] = useState(false)
  const [showAdd, setShowAdd] = useState(false)
  const [showMove, setShowMove] = useState(false)
  const [leaveOut, setLeaveOut] = useState<string[]>([])
  const [busy, setBusy] = useState(false)

  // Add / Rotate drawer state
  const [addName, setAddName] = useState('')
  const [addValue, setAddValue] = useState('')
  const [addAccess, setAddAccess] = useState<'organization' | 'scoped'>('organization')
  const [addTeams, setAddTeams] = useState<string[]>([])
  const [addUsers, setAddUsers] = useState<string[]>([])
  const [rotatingName, setRotatingName] = useState<string | null>(null)

  // Inline Access editor state
  const [editingAccess, setEditingAccess] = useState<string | null>(null)
  const [editAccessMode, setEditAccessMode] = useState<'organization' | 'scoped'>('organization')
  const [editTeams, setEditTeams] = useState<string[]>([])
  const [editUsers, setEditUsers] = useState<string[]>([])

  // Row overflow menu, reveal, and delete confirmation
  const [menuOpen, setMenuOpen] = useState<string | null>(null)
  const [revealed, setRevealed] = useState<Record<string, string>>({})
  const [removing, setRemoving] = useState<string | null>(null)

  const load = useCallback(async () => {
    try {
      const next = await secretsApi.getCompanyKeys()
      setView(next)
      setLoadError('')
    } catch (cause) {
      setLoadError(errorMessage(cause, "Organization keys could not be loaded: Vault isn't answering."))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const copyText = (text: string, message: string) => {
    setError('')
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(text).catch(() => undefined)
    }
    setNotice(message)
  }

  const toggleId = (list: string[], id: string) =>
    list.includes(id) ? list.filter(x => x !== id) : [...list, id]

  const openAddDrawer = (prefill?: CompanyKeyItem) => {
    setError('')
    setEditingAccess(null)
    setMenuOpen(null)
    if (prefill) {
      setRotatingName(prefill.name)
      setAddName(prefill.name)
      setAddValue('')
      setAddAccess(prefill.access === 'scoped' ? 'scoped' : 'organization')
      setAddTeams((prefill.allowed_teams || []).map(t => t.id))
      setAddUsers((prefill.allowed_users || []).map(u => u.id))
      setShowAdd(true)
    } else if (showAdd && !rotatingName) {
      setShowAdd(false)
    } else {
      setRotatingName(null)
      setAddName('')
      setAddValue('')
      setAddAccess('organization')
      setAddTeams([])
      setAddUsers([])
      setShowAdd(true)
    }
  }

  const openAccessEditor = (item: CompanyKeyItem) => {
    setError('')
    setMenuOpen(null)
    setShowAdd(false)
    if (editingAccess === item.name) {
      setEditingAccess(null)
      return
    }
    setEditingAccess(item.name)
    setEditAccessMode(item.access === 'scoped' ? 'scoped' : 'organization')
    setEditTeams((item.allowed_teams || []).map(t => t.id))
    setEditUsers((item.allowed_users || []).map(u => u.id))
  }

  const saveKey = async () => {
    const key = addName.trim()
    if (!key || !addValue) return
    if (addAccess === 'scoped' && addTeams.length === 0 && addUsers.length === 0) {
      setError('Select at least one Team or person when restricting access.')
      return
    }
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await secretsApi.saveCompanyKey(key, addValue, {
        access: addAccess,
        allowed_teams: addAccess === 'scoped' ? addTeams : [],
        allowed_users: addAccess === 'scoped' ? addUsers : [],
      })
      setShowAdd(false)
      setRotatingName(null)
      setAddName('')
      setAddValue('')
      setAddTeams([])
      setAddUsers([])
      await load()
      setNotice(
        addAccess === 'scoped'
          ? `Saved ${key}. Matching teammates can now use $SECRET_${key}.`
          : `Saved ${key}. Everyone on this server can now use $SECRET_${key}.`,
      )
    } catch (cause) {
      setError(errorMessage(cause, `Could not save ${key}. Try again.`))
    } finally {
      setBusy(false)
    }
  }

  const saveAccess = async (name: string) => {
    if (editAccessMode === 'scoped' && editTeams.length === 0 && editUsers.length === 0) {
      setError('Select at least one Team or person, or switch back to Everyone.')
      return
    }
    setBusy(true)
    setError('')
    setNotice('')
    try {
      await secretsApi.updateCompanyKeyAccess(
        name,
        editAccessMode,
        editAccessMode === 'scoped' ? editTeams : [],
        editAccessMode === 'scoped' ? editUsers : [],
      )
      setEditingAccess(null)
      await load()
      setNotice(`Updated access for ${name}. Teammates see the change right away.`)
    } catch (cause) {
      setError(errorMessage(cause, `Could not update access for ${name}.`))
    } finally {
      setBusy(false)
    }
  }

  const toggleReveal = async (name: string) => {
    setMenuOpen(null)
    if (revealed[name] !== undefined) {
      setRevealed(prev => {
        const next = { ...prev }
        delete next[name]
        return next
      })
      return
    }
    setError('')
    try {
      const resp = await secretsApi.revealGlobalSecret(name)
      setRevealed(prev => ({ ...prev, [name]: resp.value }))
    } catch (cause) {
      setError(errorMessage(cause, `Could not reveal ${name}.`))
    }
  }

  const confirmRemove = async () => {
    if (!removing) return
    setBusy(true)
    setError('')
    setNotice('')
    const target = removing
    try {
      await secretsApi.deleteCompanyKey(target)
      setRemoving(null)
      setRevealed(prev => {
        const next = { ...prev }
        delete next[target]
        return next
      })
      if (editingAccess === target) setEditingAccess(null)
      await load()
      setNotice(`Removed ${target}. Projects stop receiving $SECRET_${target} on their next message.`)
    } catch (cause) {
      setError(errorMessage(cause, `Could not remove ${target}.`))
      setRemoving(null)
    } finally {
      setBusy(false)
    }
  }

  const runMove = async () => {
    setBusy(true)
    setError('')
    setNotice('')
    try {
      const result = await secretsApi.moveCompanyKeys(leaveOut)
      setLeaveOut([])
      setShowMove(false)
      await load()
      setNotice(
        `Moved ${result.moved} keys to Organization keys.${result.left_out ? ` ${result.left_out} left out are in your own vault.` : ''}`,
      )
    } catch (cause) {
      setError(errorMessage(cause, 'Could not complete key migration.'))
    } finally {
      setBusy(false)
    }
  }

  if (!view) {
    return loadError ? (
      <div role="alert" className="rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive">
        {loadError}{' '}
        <Button size="xs" variant="ghost" onClick={() => void load()}>
          Try again
        </Button>
      </div>
    ) : (
      <p role="status" className="text-xs text-muted-foreground">
        Loading organization keys…
      </p>
    )
  }

  const items = normalizeKeyItems(view)
  const availableTeams: CompanyKeyTarget[] = view.available_teams ?? []
  const availableUsers: CompanyKeyTarget[] = view.available_users ?? []
  const toMove = !view.on && view.admin ? view.to_move ?? [] : []

  const q = query.trim().toLowerCase()
  const filtered = items.filter(item => {
    if (filter === 'organization' && item.access !== 'organization') return false
    if (filter === 'teams' && (item.allowed_teams?.length ?? 0) === 0) return false
    if (filter === 'users' && (item.allowed_users?.length ?? 0) === 0) return false
    if (!q) return true
    const haystack = [
      item.name,
      item.audience_label || '',
      item.updated_by || '',
      ...(item.allowed_teams || []).map(t => t.name),
      ...(item.allowed_users || []).map(u => `${u.name} ${u.email || ''}`),
    ]
      .join(' ')
      .toLowerCase()
    return haystack.includes(q)
  })

  const counts = {
    all: items.length,
    organization: items.filter(i => i.access !== 'scoped').length,
    teams: items.filter(i => (i.allowed_teams?.length ?? 0) > 0).length,
    users: items.filter(i => (i.allowed_users?.length ?? 0) > 0).length,
  }

  return (
    <section className="space-y-4" aria-label="Organization keys">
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
        <h2 className="flex-1 text-base font-semibold">Organization keys</h2>
        {view.admin && (
          <Button size="sm" variant={showGuide ? 'outline' : 'ghost'} onClick={() => setShowGuide(!showGuide)}>
            <MessageSquare aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
            {showGuide ? 'Hide chat guide' : 'Manage via chat'}
          </Button>
        )}
        {manageVaultAction}
        {view.admin && (
          <Button size="sm" onClick={() => openAddDrawer()}>
            <Plus aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
            Add key
          </Button>
        )}
      </div>

      <p className="text-sm text-muted-foreground">
        {view.admin
          ? 'Share encrypted secrets with everyone, specific Teams, or specific people. Delivered automatically as $SECRET_<NAME>.'
          : 'Keys shared with you by your organization or Teams. Ready to use as $SECRET_<NAME> — values stay hidden.'}
      </p>

      {error && (
        <p role="alert" className="rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {error}
        </p>
      )}

      {toMove.length > 0 && (
        <div className="rounded-lg border border-border bg-card px-3.5 py-2.5 text-xs" aria-label="Move group keys">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span>
              <strong>{toMove.length} legacy group {toMove.length === 1 ? 'key' : 'keys'}</strong> ready to switch to Organization keys.
            </span>
            <Button size="xs" variant="outline" onClick={() => setShowMove(!showMove)}>
              {showMove ? 'Hide' : 'Review & move'}
            </Button>
          </div>
          {showMove && (
            <div className="mt-3 space-y-2.5 border-t border-border pt-3">
              <p className="text-muted-foreground">
                Untick a key to keep it only for you (moves into your own vault). A backup is written first.
              </p>
              {view.note && <p className="text-muted-foreground">{view.note}</p>}
              <div className="divide-y divide-border rounded-md border border-border">
                {toMove.map(row => (
                  <label key={row.name} className="flex flex-wrap items-center gap-2 px-3 py-2">
                    <Checkbox
                      aria-label={`Make ${row.name} an organization key`}
                      checked={!leaveOut.includes(row.name)}
                      onCheckedChange={() =>
                        setLeaveOut(cur => (cur.includes(row.name) ? cur.filter(n => n !== row.name) : [...cur, row.name]))
                      }
                    />
                    <span className="min-w-0 flex-1 break-all font-mono">{row.name}</span>
                    <span className="text-muted-foreground">
                      Today: {row.groups?.length ? row.groups.join(', ') : 'no group'}
                    </span>
                    <span className="font-medium">
                      {leaveOut.includes(row.name) ? 'Your own vault' : 'Everyone'}
                    </span>
                  </label>
                ))}
              </div>
              <Button size="sm" disabled={busy} onClick={() => void runMove()}>
                {busy ? 'Moving…' : 'Move keys'}
              </Button>
            </div>
          )}
        </div>
      )}

      {showGuide && (
        <div data-testid="company-keys-chat-guide" className="rounded-lg border border-border bg-card p-4">
          <p className="text-sm font-medium">Manage Organization Vault from chat or Claude Code</p>
          <p className="mt-1 text-xs text-muted-foreground">
            Admins can manage keys and access from any AgentWorks project chat (via <code className="rounded bg-muted px-1 py-0.5 text-[11px]">vault</code>) or their own Claude Code (via <code className="rounded bg-muted px-1 py-0.5 text-[11px]">company_secrets</code>). Values are encrypted immediately and never shown.
          </p>
          <div className="mt-3 space-y-2">
            {AGENT_PROMPTS.map(item => (
              <div
                key={item.label}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-background px-3 py-2"
              >
                <div className="min-w-0 flex-1">
                  <p className="text-[11px] font-medium text-muted-foreground">{item.label}</p>
                  <p className="mt-0.5 break-all font-mono text-xs text-foreground">{item.prompt}</p>
                </div>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => copyText(item.prompt, `Copied "${item.label}".`)}
                >
                  <Copy aria-hidden="true" className="mr-1.5 h-3 w-3" />
                  Copy
                </Button>
              </div>
            ))}
          </div>
        </div>
      )}

      {view.admin && showAdd && (
        <form
          aria-label={rotatingName ? `Rotate ${rotatingName}` : 'Add an organization key'}
          className="space-y-3 rounded-lg border border-primary/40 bg-card p-4"
          onSubmit={event => {
            event.preventDefault()
            void saveKey()
          }}
        >
          <div className="flex items-center justify-between">
            <h3 className="text-sm font-semibold">
              {rotatingName ? `Rotate ${rotatingName}` : 'Add an organization key'}
            </h3>
            <button
              type="button"
              aria-label="Close add key form"
              className="p-1 text-muted-foreground hover:text-foreground"
              onClick={() => {
                setShowAdd(false)
                setRotatingName(null)
              }}
            >
              <X className="h-4 w-4" />
            </button>
          </div>
          <label className="block space-y-1 text-xs">
            <span className="font-medium text-muted-foreground">Key name</span>
            <Input
              aria-label="Organization key name"
              placeholder="e.g. OPENAI_API_KEY"
              className="font-mono"
              value={addName}
              disabled={busy || rotatingName !== null}
              onChange={event => setAddName(event.target.value)}
            />
          </label>
          <SecretField label="Secret value" value={addValue} onChange={setAddValue} disabled={busy} />
          <ScopePicker
            access={addAccess}
            teams={availableTeams}
            users={availableUsers}
            selectedTeams={addTeams}
            selectedUsers={addUsers}
            onAccessChange={setAddAccess}
            onToggleTeam={id => setAddTeams(cur => toggleId(cur, id))}
            onToggleUser={id => setAddUsers(cur => toggleId(cur, id))}
          />
          <p className="text-[11px] text-muted-foreground">
            Delivered automatically as <code className="rounded bg-muted px-1">$SECRET_{addName.trim() || 'NAME'}</code>. Values stay encrypted on the server and are never written to user disks.
          </p>
          <div className="flex items-center gap-2">
            <Button size="sm" type="submit" disabled={busy || !addName.trim() || !addValue}>
              {busy ? 'Saving…' : rotatingName ? 'Save rotated value' : 'Save key'}
            </Button>
            <Button
              size="sm"
              variant="outline"
              type="button"
              onClick={() => {
                setShowAdd(false)
                setRotatingName(null)
              }}
            >
              Cancel
            </Button>
          </div>
        </form>
      )}

      {items.length === 0 ? (
        <div className="rounded-lg border border-border bg-card px-4 py-10 text-center">
          <KeyRound aria-hidden="true" className="mx-auto mb-2 h-5 w-5 text-muted-foreground/70" />
          <p className="text-sm font-medium">No organization keys yet</p>
          <p className="mt-1 text-xs text-muted-foreground">
            {view.admin
              ? 'Add a key for everyone, a Team, or a specific person — delivered automatically as $SECRET_<NAME>.'
              : 'No keys have been shared with you yet. Ask an admin, or save a personal key inside your project.'}
          </p>
          {view.admin && !showAdd && (
            <Button size="sm" className="mt-4" onClick={() => openAddDrawer()}>
              <Plus aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
              Add the first key
            </Button>
          )}
        </div>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <label className="relative min-w-[180px] flex-1">
              <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
              <Input
                aria-label="Search organization keys"
                className="pl-8"
                placeholder="Search keys, teams, or people"
                value={query}
                onChange={event => setQuery(event.target.value)}
              />
            </label>
            {view.admin && (
              <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Filter by access scope">
                {(
                  [
                    ['all', `All (${counts.all})`],
                    ['organization', `Everyone (${counts.organization})`],
                    ['teams', `Teams (${counts.teams})`],
                    ['users', `People (${counts.users})`],
                  ] as const
                ).map(([id, label]) => (
                  <button
                    key={id}
                    type="button"
                    aria-pressed={filter === id}
                    onClick={() => setFilter(id)}
                    className={`rounded-full border px-2.5 py-1 text-[11px] font-medium transition-colors ${
                      filter === id
                        ? 'border-primary bg-primary/10 text-primary'
                        : 'border-border bg-card text-muted-foreground hover:text-foreground'
                    }`}
                  >
                    {label}
                  </button>
                ))}
              </div>
            )}
          </div>

          <div className="divide-y divide-border rounded-lg border border-border bg-card">
            {filtered.length === 0 ? (
              <p className="p-6 text-center text-xs text-muted-foreground">No organization keys match “{query}”.</p>
            ) : (
              filtered.map(item => {
                const isScoped = item.access === 'scoped'
                const updatedLabel = formatUpdatedAt(item.updated_at)
                return (
                  <div key={item.name} data-testid={`company-key-${item.name}`}>
                    <div className="flex flex-wrap items-center gap-3 px-3.5 py-3">
                      <span
                        aria-hidden="true"
                        className="grid h-8 w-8 shrink-0 place-items-center rounded-md bg-muted text-muted-foreground"
                      >
                        <KeyRound className="h-4 w-4" />
                      </span>
                      <div className="min-w-[160px] flex-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="break-all font-mono text-xs font-semibold text-foreground">{item.name}</span>
                          {isScoped ? (
                            <span className="inline-flex items-center gap-1 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary">
                              <Lock aria-hidden="true" className="h-2.5 w-2.5" />
                              {item.audience_label || 'Restricted'}
                            </span>
                          ) : (
                            <span className="rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">
                              Everyone
                            </span>
                          )}
                          {!view.admin && (
                            <span className="rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">
                              Ready
                            </span>
                          )}
                        </div>
                        <div className="mt-1 flex flex-wrap items-center gap-1.5 text-[11px] text-muted-foreground">
                          <button
                            type="button"
                            className="rounded bg-muted px-1.5 py-0.5 font-mono text-[10.5px] hover:text-foreground"
                            onClick={() => copyText(`$SECRET_${item.name}`, `Copied $SECRET_${item.name}`)}
                          >
                            $SECRET_{item.name}
                          </button>
                          {updatedLabel && <span>· Updated {updatedLabel}</span>}
                          {item.updated_by && <span>· by {item.updated_by}</span>}
                          {revealed[item.name] !== undefined && (
                            <span className="break-all font-mono text-foreground">· {revealed[item.name]}</span>
                          )}
                        </div>
                      </div>

                      <div className="relative flex items-center gap-1.5">
                        {view.admin ? (
                          <>
                            <Button size="xs" variant="outline" onClick={() => openAccessEditor(item)}>
                              Access
                            </Button>
                            <Button
                              size="xs"
                              variant="outline"
                              aria-label={`More actions for ${item.name}`}
                              aria-expanded={menuOpen === item.name}
                              onClick={() => setMenuOpen(cur => (cur === item.name ? null : item.name))}
                            >
                              <MoreHorizontal className="h-3.5 w-3.5" />
                            </Button>
                            {menuOpen === item.name && (
                              <div
                                role="menu"
                                className="absolute right-0 top-8 z-30 w-44 rounded-md border border-border bg-card p-1 shadow-lg"
                              >
                                <button
                                  type="button"
                                  role="menuitem"
                                  className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs hover:bg-muted"
                                  onClick={() => void toggleReveal(item.name)}
                                >
                                  {revealed[item.name] !== undefined ? <EyeOff className="h-3.5 w-3.5" /> : <Eye className="h-3.5 w-3.5" />}
                                  {revealed[item.name] !== undefined ? 'Hide value' : 'Reveal value'}
                                </button>
                                <button
                                  type="button"
                                  role="menuitem"
                                  className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs hover:bg-muted"
                                  onClick={() => openAddDrawer(item)}
                                >
                                  <KeyRound className="h-3.5 w-3.5" />
                                  Rotate value
                                </button>
                                <button
                                  type="button"
                                  role="menuitem"
                                  className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs hover:bg-muted"
                                  onClick={() => {
                                    setMenuOpen(null)
                                    copyText(`$SECRET_${item.name}`, `Copied $SECRET_${item.name}`)
                                  }}
                                >
                                  <Copy className="h-3.5 w-3.5" />
                                  Copy $SECRET_ name
                                </button>
                                <button
                                  type="button"
                                  role="menuitem"
                                  className="flex w-full items-center gap-2 rounded px-2 py-1.5 text-left text-xs text-destructive hover:bg-muted"
                                  onClick={() => {
                                    setMenuOpen(null)
                                    setRemoving(item.name)
                                  }}
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                  Remove key
                                </button>
                              </div>
                            )}
                          </>
                        ) : (
                          <Button
                            size="xs"
                            variant="outline"
                            onClick={() => copyText(`$SECRET_${item.name}`, `Copied $SECRET_${item.name}`)}
                          >
                            <Copy aria-hidden="true" className="mr-1 h-3 w-3" />
                            Copy name
                          </Button>
                        )}
                      </div>
                    </div>

                    {view.admin && editingAccess === item.name && (
                      <div className="space-y-3 border-t border-border bg-muted/30 px-4 py-3">
                        <ScopePicker
                          label={`Who can use ${item.name}`}
                          access={editAccessMode}
                          teams={availableTeams}
                          users={availableUsers}
                          selectedTeams={editTeams}
                          selectedUsers={editUsers}
                          onAccessChange={setEditAccessMode}
                          onToggleTeam={id => setEditTeams(cur => toggleId(cur, id))}
                          onToggleUser={id => setEditUsers(cur => toggleId(cur, id))}
                        />
                        <div className="flex items-center gap-2">
                          <Button size="xs" disabled={busy} onClick={() => void saveAccess(item.name)}>
                            {busy ? 'Saving…' : 'Save access'}
                          </Button>
                          <Button size="xs" variant="outline" onClick={() => setEditingAccess(null)}>
                            Cancel
                          </Button>
                        </div>
                      </div>
                    )}
                  </div>
                )
              })
            )}
          </div>
        </>
      )}

      <ConfirmationDialog
        isOpen={removing !== null}
        onClose={() => setRemoving(null)}
        onConfirm={() => void confirmRemove()}
        isLoading={busy}
        loadingText="Removing…"
        title={`Remove ${removing ?? ''} from Organization Vault?`}
        confirmText="Remove"
        message="Projects and teammates using this key will stop receiving it on their next message."
      />
    </section>
  )
}

function ScopePicker({
  label = 'Who can use this key',
  access,
  teams,
  users,
  selectedTeams,
  selectedUsers,
  onAccessChange,
  onToggleTeam,
  onToggleUser,
}: {
  label?: string
  access: 'organization' | 'scoped'
  teams: CompanyKeyTarget[]
  users: CompanyKeyTarget[]
  selectedTeams: string[]
  selectedUsers: string[]
  onAccessChange: (next: 'organization' | 'scoped') => void
  onToggleTeam: (id: string) => void
  onToggleUser: (id: string) => void
}) {
  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="text-xs font-medium text-muted-foreground">{label}</span>
        <div role="radiogroup" aria-label={label} className="inline-flex rounded-md bg-muted p-0.5 text-xs">
          {(
            [
              ['organization', 'Everyone'],
              ['scoped', 'Specific teams & people'],
            ] as const
          ).map(([id, text]) => (
            <button
              key={id}
              type="button"
              role="radio"
              aria-checked={access === id}
              onClick={() => onAccessChange(id)}
              className={`rounded px-2.5 py-1 font-medium transition-colors ${
                access === id ? 'bg-card text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'
              }`}
            >
              {text}
            </button>
          ))}
        </div>
      </div>

      {access === 'scoped' ? (
        <div className="space-y-2.5">
          <div>
            <p className="mb-1.5 text-[11px] font-medium text-muted-foreground">Teams (Organization › Teams)</p>
            {teams.length === 0 ? (
              <p className="text-[11px] text-muted-foreground">No Company Teams created yet.</p>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {teams.map(team => {
                  const active = selectedTeams.includes(team.id)
                  return (
                    <button
                      key={team.id}
                      type="button"
                      aria-pressed={active}
                      onClick={() => onToggleTeam(team.id)}
                      className={`rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors ${
                        active
                          ? 'border-primary bg-primary/10 text-primary'
                          : 'border-border bg-background text-muted-foreground hover:text-foreground'
                      }`}
                    >
                      {active ? '✓ ' : '+ '}
                      {team.name}
                    </button>
                  )
                })}
              </div>
            )}
          </div>
          <div>
            <p className="mb-1.5 text-[11px] font-medium text-muted-foreground">People</p>
            {users.length === 0 ? (
              <p className="text-[11px] text-muted-foreground">No active people found.</p>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {users.map(user => {
                  const active = selectedUsers.includes(user.id)
                  return (
                    <button
                      key={user.id}
                      type="button"
                      aria-pressed={active}
                      onClick={() => onToggleUser(user.id)}
                      className={`rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors ${
                        active
                          ? 'border-primary bg-primary/10 text-primary'
                          : 'border-border bg-background text-muted-foreground hover:text-foreground'
                      }`}
                    >
                      {active ? '✓ ' : '+ '}
                      {user.name}
                    </button>
                  )
                })}
              </div>
            )}
          </div>
        </div>
      ) : (
        <p className="text-[11px] text-muted-foreground">
          Every active person in the organization receives this key automatically.
        </p>
      )}
    </div>
  )
}
