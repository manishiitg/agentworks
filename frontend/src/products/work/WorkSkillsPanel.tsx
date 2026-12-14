import { useCallback, useEffect, useRef, useState } from 'react'
import { Lock, Search } from 'lucide-react'
import { companySkillsApi, formatCompanySkillVersion, type CompanySkillPackage, type CompanySkillSummary } from '../../api/companySkills'
import { WorkspacePanelBack, useWorkspacePanelChatDraft } from '../../components/workspace/WorkspacePanelNavigation'
import { useDefaultPlugins } from '../../commands/defaultPlugins'
import { InstalledPlugins } from './InstalledPlugins'
import { skillsApi, type PluginRecord } from '../../api/skills'
import DiscoverSkillsDialog from '../../components/skills/DiscoverSkillsDialog'
import SkillsManagerPanel from '../../components/skills/SkillsManagerPanel'
import { useChatStore } from '../../stores/useChatStore'
import { isLocalDeployment } from '../productSurfaceConfig'
import { PluginCleanupWarning, PluginPackagesPanel } from './PluginPackagesPanel'
import { DefaultPluginsPanel } from './DefaultPluginsPanel'
import { useProjectProduct } from './projectProduct'

const EMPTY_SKILLS: string[] = []

/** User-installed project skills plus in-project Company Skills browser on server deployments (#6596). */
export function WorkSkillsPanel({ workspacePath, projectId, tabId, onSelectedSkillsChange, onOpenFile }: {
  workspacePath: string
  projectId: string
  tabId: string
  onSelectedSkillsChange: (skills: string[]) => Promise<unknown>
  onOpenFile?: (path: string) => void
}) {
  const product = useProjectProduct()
  const [discover, setDiscover] = useState(false)
  const [revision, setRevision] = useState(0)
  const [mode, setMode] = useState<'installed' | 'company' | 'plugins' | 'packages' | 'options'>('installed')
  const work = product.profileId === 'work'
  const draft = useWorkspacePanelChatDraft(tabId)
  const [drafting, setDrafting] = useState(false)
  const [command, setCommand] = useState<string>()
  const [packageId, setPackageId] = useState<string>()
  const [localCompanyAvailable, setLocalCompanyAvailable] = useState(false)
  const local = isLocalDeployment()
  useEffect(() => {
    if (work && mode !== 'options') return
    if (!local) {
      setLocalCompanyAvailable(false)
      return
    }
    let cancelled = false
    void companySkillsApi.list(undefined, workspacePath)
      .then((resp) => {
        if (!cancelled) setLocalCompanyAvailable(resp.available !== false)
      })
      .catch(() => {
        if (!cancelled) setLocalCompanyAvailable(false)
      })
    return () => { cancelled = true }
  }, [local, workspacePath, mode, work])
  const showCompanyTab = !local || localCompanyAvailable
  const selectedSkills = useChatStore(state => state.chatTabs[tabId]?.config.selectedSkills || EMPTY_SKILLS)
  const pendingSkillSaves = useRef<Promise<void>>(Promise.resolve())
  const toggleSkill = async (folderName: string) => {
    const next = selectedSkills.includes(folderName)
      ? selectedSkills.filter((name) => name !== folderName)
      : [...selectedSkills, folderName]
    const store = useChatStore.getState()
    const save = onSelectedSkillsChange(next)
    pendingSkillSaves.current = Promise.all([pendingSkillSaves.current, save]).then(() => undefined, () => undefined)
    try {
      await save
    } catch (cause) {
      store.addToast(cause instanceof Error ? cause.message : 'Could not save project skills.', 'error')
      return
    }
    for (const tab of Object.values(store.chatTabs)) {
      if (tab.metadata?.agentProfileId !== product.profileId || tab.metadata?.agentProfileProjectId !== projectId) continue
      store.setTabConfig(tab.tabId, { selectedSkills: next })
      store.setTabMetadata(tab.tabId, { agentProfileRuntimeDirty: true })
    }
  }

  const handleUninstalled = async (name: string) => {
    const currentSelection = useChatStore.getState().chatTabs[tabId]?.config.selectedSkills || []
    await onSelectedSkillsChange(currentSelection.filter(skill => skill !== name))
    const store = useChatStore.getState()
    for (const tab of Object.values(store.chatTabs)) {
      if (tab.metadata?.agentProfileId !== product.profileId || tab.metadata?.agentProfileProjectId !== projectId) continue
      store.setTabConfig(tab.tabId, { selectedSkills: (tab.config.selectedSkills || []).filter(skill => skill !== name) })
      store.setTabMetadata(tab.tabId, { agentProfileRuntimeDirty: true })
    }
  }

  const installInChat = async () => {
    setDrafting(true)
    try {
      await draft('Show me what this plugin includes and ask before installing it in this project.\n\nPlugin name or link: ')
    } catch (cause) {
      useChatStore.getState().addToast(cause instanceof Error ? cause.message : 'Could not open project chat.', 'error')
    } finally {
      setDrafting(false)
    }
  }
  const secondary = 'rounded-md border border-border px-2.5 py-1.5 text-xs font-medium hover:bg-muted'
  const openPackages = (id?: string) => { setPackageId(id); setMode('packages') }
  const openDefaults = (name?: string) => { setCommand(name); setMode('plugins') }
  const discoverButton = <button type="button" onClick={() => setDiscover(true)} className={secondary}>Discover &amp; import…</button>
  return <>
    {work && mode !== 'installed' && <WorkspacePanelBack label="Back to Plugins" onBack={() => setMode('installed')} />}
    {!work && showCompanyTab && <div className="flex flex-wrap gap-2 pb-3">
      <button type="button" aria-pressed={mode === 'installed'} className={secondary} onClick={() => setMode('installed')}>Installed</button>
      <button type="button" aria-pressed={mode === 'company'} className={secondary} onClick={() => setMode('company')}>Organization</button>
      {discoverButton}
    </div>}
    {mode === 'options' && <div className="flex flex-col items-start gap-3">
      <h3 className="text-sm font-medium">More install options</h3>
      {showCompanyTab && <button type="button" className={secondary} onClick={() => setMode('company')}>Organization</button>}
      <button type="button" className={secondary} onClick={() => openPackages()}>GitHub, marketplace or ZIP</button>
      {discoverButton}
    </div>}
    {mode === 'options' ? null : mode === 'packages' && work ? (
      <PluginPackagesPanel packageId={packageId} key={workspacePath} workspacePath={workspacePath} onChanged={() => {
        const store = useChatStore.getState()
        for (const tab of Object.values(store.chatTabs)) {
          if (tab.metadata?.agentProfileProjectId === projectId) store.setTabMetadata(tab.tabId, { agentProfileRuntimeDirty: true })
        }
        setRevision(value => value + 1)
      }} />
    ) : mode === 'plugins' && work ? <DefaultPluginsPanel command={command} key={workspacePath} workspacePath={workspacePath} /> : mode === 'installed' || (!work && !showCompanyTab) ? (
      <SkillsManagerPanel
        key={revision}
        headerAction={work ? (
          <button type="button" disabled={drafting} onClick={() => void installInChat()} className="rounded-md bg-primary px-3 py-2 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50">Install in chat</button>
        ) : showCompanyTab ? undefined : discoverButton}
        renderInventory={work ? (skills, openSkill) => <>
          <ProjectPluginList key={workspacePath} workspacePath={workspacePath} skills={skills} openSkill={openSkill}
            openPackage={openPackages} openCommand={openDefaults} />
          <div className="flex flex-wrap items-center justify-between gap-2">
            <button type="button" className={secondary} onClick={() => openDefaults()}>Manage built-ins</button>
            <button type="button" className="py-1.5 text-xs font-medium text-muted-foreground hover:text-foreground" onClick={() => setMode('options')}>More install options</button>
          </div>
        </> : undefined}
        compact
        manageOwnScroll={false}
        customOnly
        allowManage
        profileId={product.profileId}
        profileVersion={product.profileVersion}
        onOpenFile={onOpenFile ? path => onOpenFile(path.startsWith(`${workspacePath}/`) ? path : `${workspacePath}/${path}`) : undefined}
        workspacePath={workspacePath}
        selectedSkills={selectedSkills}
        onBeforeUninstall={() => pendingSkillSaves.current}
        onUninstalled={handleUninstalled}
        onToggleSkill={folderName => { void toggleSkill(folderName) }}
        selectionScopeLabel="Project"
        emptySelectionText={`No custom skills have been added to this ${product.noun} yet.`}
      />
    ) : (
      <CompanySkillsProjectBrowser
        workspacePath={workspacePath}
        onChanged={() => setRevision(value => value + 1)}
        onUninstalled={handleUninstalled}
      />
    )}

    {discover && <DiscoverSkillsDialog key={workspacePath} workspacePath={workspacePath} close={() => setDiscover(false)} onImported={() => setRevision(value => value + 1)} />}
  </>
}

// Event IDs are unique per recipient and withdrawal. Persist no plugin details.
function reviewedWithdrawal(event: string, dismiss = false) {
  const key = 'plugin-withdrawal:' + event
  try {
    if (dismiss) localStorage.setItem(key, '1')
    return localStorage.getItem(key) === '1'
  } catch { return false }
}

function ProjectPluginList({ workspacePath, ...props }: {
  workspacePath: string
} & Omit<React.ComponentProps<typeof InstalledPlugins>, 'catalog' | 'packages' | 'pending'>) {
  const { catalog, error } = useDefaultPlugins(workspacePath)
  const [records, setRecords] = useState<PluginRecord[]>()
  const [cleanupIncomplete, setCleanupIncomplete] = useState(false)
  const [personalAvailable, setPersonalAvailable] = useState(false)
  const [withdrawals, setWithdrawals] = useState<string[]>([])
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (!catalog?.can_manage) return
    let generation = 0
    const load = () => {
      const request = ++generation
      void skillsApi.packages(workspacePath, { action: 'list' }, true).then(result => {
        if (request !== generation) return
        setCleanupIncomplete(!!result.cleanup_incomplete)
        setPersonalAvailable(result.personal_available === true)
        setWithdrawals((result.withdrawals ?? []).filter(id => !reviewedWithdrawal(id)))
        setRecords([...result.installed, ...(result.personal ?? []).filter(p => p.archived || (p.share_state && p.share_state !== 'active') || !result.installed.some(pin => pin.current.id === p.current.id)).map(p => ({ ...p, scope: 'personal' as const }))])
        setFailed(false)
      }).catch(() => { if (request === generation) setFailed(true) })
    }
    load()
    window.addEventListener('focus', load)
    return () => { generation++; window.removeEventListener('focus', load) }
  }, [workspacePath, catalog?.can_manage])
  const pending = !error && !failed && (!catalog || (catalog.can_manage && !records))
  return <div>
    {pending && <p role="status" className="text-xs text-muted-foreground">Loading plugins…</p>}
    {(error || failed) && <p role="alert" className="mb-2 text-xs text-destructive">Some plugins couldn’t load. Refresh to try again.</p>}
    {catalog?.can_manage && !error && !failed && cleanupIncomplete && <PluginCleanupWarning />}
    {catalog?.can_manage && !error && !failed && withdrawals.length > 0 && <section className="mb-3 space-y-1 rounded-md border border-border p-3 text-xs">
      <strong>{personalAvailable ? 'Nothing to remove here' : 'Shared access ended'}</strong>
      <p>Shared access ended for {withdrawals.length === 1 ? 'a plugin' : withdrawals.length + ' plugins'}{personalAvailable ? ' not installed in this project or your personal library.' : '. Your personal library could not be checked.'}</p>
      <p>Review any installed copies in other projects or on other devices.</p>
      <button type="button" className="rounded-md bg-primary px-3 py-1 text-primary-foreground" onClick={() => {
        withdrawals.forEach(id => reviewedWithdrawal(id, true))
        setWithdrawals([])
      }}>Done</button>
    </section>}
    <InstalledPlugins {...props} catalog={catalog} packages={catalog?.can_manage ? records ?? [] : []} pending={pending} />
  </div>
}

function CompanySkillsProjectBrowser({ workspacePath, onChanged, onUninstalled }: {
  workspacePath: string
  onChanged: () => void
  onUninstalled: (name: string) => Promise<void>
}) {
  const [skills, setSkills] = useState<CompanySkillSummary[]>([])
  const [installedMap, setInstalledMap] = useState<Record<string, { edited: boolean }>>({})
  const [query, setQuery] = useState('')
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [busySlug, setBusySlug] = useState<string | null>(null)
  const [expandedSlug, setExpandedSlug] = useState<string | null>(null)
  const [packages, setPackages] = useState<Record<string, CompanySkillPackage>>({})
  const [selectedFile, setSelectedFile] = useState<Record<string, string>>({})

  const load = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const [companyResp, installedResp] = await Promise.all([
        companySkillsApi.list(undefined, workspacePath),
        skillsApi.listSkills(workspacePath),
      ])
      if (companyResp.available === false) {
        setSkills([])
        setError(companyResp.error_message || 'Organization Skills are currently unavailable.')
      } else {
        setSkills(companyResp.skills || [])
      }
      const map: Record<string, { edited: boolean }> = {}
      for (const sk of installedResp.skills || []) {
        map[sk.folder_name] = { edited: !!sk.brain_edited }
      }
      setInstalledMap(map)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not load organization skills.')
    } finally {
      setLoading(false)
    }
  }, [workspacePath])

  useEffect(() => { void load() }, [load])

  const toggleExpand = async (slug: string) => {
    if (expandedSlug === slug) {
      setExpandedSlug(null)
      return
    }
    setExpandedSlug(slug)
    if (!packages[slug]) {
      try {
        const pkg = await companySkillsApi.get(slug, workspacePath)
        setPackages(prev => ({ ...prev, [slug]: pkg }))
        setSelectedFile(prev => ({ ...prev, [slug]: pkg.files[0]?.path || 'SKILL.md' }))
      } catch (cause) {
        setError(cause instanceof Error ? cause.message : `Could not read ${slug}.`)
      }
    }
  }

  const install = async (slug: string, reset = false) => {
    setBusySlug(slug)
    setError('')
    try {
      await companySkillsApi.installIntoWorkspace(slug, workspacePath, reset)
      await load()
      onChanged()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : `Could not install ${slug}.`)
    } finally {
      setBusySlug(null)
    }
  }

  const remove = async (slug: string) => {
    setBusySlug(slug)
    setError('')
    try {
      await skillsApi.deleteSkill(slug, workspacePath)
      await onUninstalled(slug)
      await load()
      onChanged()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : `Could not remove ${slug}.`)
    } finally {
      setBusySlug(null)
    }
  }

  const q = query.trim().toLowerCase()
  const filtered = skills.filter(
    s => !q || `${s.name} ${s.slug} ${s.description} ${s.published_by_name || ''}`.toLowerCase().includes(q),
  )

  return (
    <div className="flex flex-col">
      <div className="border-b border-border bg-card px-3 py-2 text-[11px] text-muted-foreground">
        Installed organization skills auto-update when new versions are published (local edits are never overwritten).
      </div>
      <div className="border-b border-border px-3 py-2">
        <label className="relative block">
          <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-muted-foreground" />
          <input
            aria-label="Search organization skills"
            value={query}
            onChange={e => setQuery(e.target.value)}
            placeholder="Search organization skills or publisher…"
            className="h-7 w-full rounded-md border border-input bg-background pl-8 pr-2.5 text-xs text-foreground focus:border-primary focus:outline-none"
          />
        </label>
      </div>
      {error && <p role="alert" className="border-b border-border px-3 py-2 text-xs text-destructive">{error}</p>}
      {loading ? (
        <p role="status" className="px-3 py-4 text-xs text-muted-foreground">Loading organization skills…</p>
      ) : filtered.length === 0 ? (
        <p className="px-3 py-6 text-center text-xs text-muted-foreground">
          {skills.length === 0 ? 'No organization skills available yet.' : `No organization skills match “${query}”.`}
        </p>
      ) : (
        filtered.map(skill => {
          const inst = installedMap[skill.slug]
          const isBusy = busySlug === skill.slug
          const isOpen = expandedSlug === skill.slug
          const pkg = packages[skill.slug]
          const activePath = selectedFile[skill.slug] || pkg?.files[0]?.path || 'SKILL.md'
          const activeFile = pkg?.files.find(f => f.path === activePath) ?? pkg?.files[0]
          const publisher = skill.published_by_name || skill.updated_by_name || skill.published_by || skill.updated_by
          return (
            <div key={skill.slug} className="border-b border-border px-3 py-2.5 last:border-b-0">
              <div className="flex items-start gap-2">
                <button
                  type="button"
                  onClick={() => void toggleExpand(skill.slug)}
                  className="min-w-0 flex-1 text-left"
                >
                  <div className="flex flex-wrap items-center gap-1.5 text-xs font-medium text-foreground">
                    <span>{skill.name}</span>
                    {skill.access === 'users' ? (
                      <span className="inline-flex items-center gap-0.5 rounded-full border border-primary/35 bg-primary/10 px-1.5 py-0 text-[10px] text-primary">
                        <Lock aria-hidden="true" className="h-2.5 w-2.5" />
                        {skill.allowed_users?.length || 0}
                      </span>
                    ) : (
                      <span className="rounded-full border border-border bg-muted px-1.5 py-0 text-[10px] text-muted-foreground">
                        Everyone
                      </span>
                    )}
                    {skill.has_scripts && (
                      <span className="rounded-full border border-amber-500/40 bg-amber-500/10 px-1.5 py-0 text-[10px] text-amber-700 dark:text-amber-300">
                        Scripts
                      </span>
                    )}
                    {inst && (
                      <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-1.5 py-0 text-[10px] text-emerald-700 dark:text-emerald-300">
                        {inst.edited ? 'Edited locally' : 'Installed'}
                      </span>
                    )}
                  </div>
                  {skill.description && <p className="mt-0.5 line-clamp-2 text-[11px] text-muted-foreground">{skill.description}</p>}
                  <p className="mt-1 text-[10.5px] text-muted-foreground">
                    {publisher ? `Published by ${publisher} · ` : ''}{formatCompanySkillVersion(skill)} · {skill.file_count} {skill.file_count === 1 ? 'file' : 'files'}
                  </p>
                </button>
                <div className="flex shrink-0 items-center gap-1">
                  {inst?.edited && (
                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => void install(skill.slug, true)}
                      className="rounded-md border border-border px-2 py-1 text-[11px] font-medium hover:bg-muted disabled:opacity-50"
                    >
                      Reset
                    </button>
                  )}
                  {inst ? (
                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => void remove(skill.slug)}
                      className="rounded-md border border-destructive/40 px-2 py-1 text-[11px] font-medium text-destructive hover:bg-destructive/10 disabled:opacity-50"
                    >
                      {isBusy ? '…' : 'Remove'}
                    </button>
                  ) : (
                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => void install(skill.slug, false)}
                      className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                    >
                      {isBusy ? '…' : 'Install'}
                    </button>
                  )}
                </div>
              </div>
              {isOpen && pkg && (
                <div className="mt-2 rounded-md border border-border bg-card p-2.5">
                  <div className="mb-2 flex flex-wrap gap-1">
                    {pkg.files.map(f => (
                      <button
                        key={f.path}
                        type="button"
                        onClick={() => setSelectedFile(prev => ({ ...prev, [skill.slug]: f.path }))}
                        className={`rounded border px-1.5 py-0.5 font-mono text-[10px] ${
                          activeFile?.path === f.path
                            ? 'border-primary bg-primary/15 text-primary'
                            : 'border-border bg-background text-muted-foreground hover:text-foreground'
                        }`}
                      >
                        {f.path}
                      </button>
                    ))}
                  </div>
                  <pre className="max-h-40 overflow-auto whitespace-pre-wrap break-words rounded border border-border bg-background p-2 font-mono text-[10.5px]">
                    {activeFile?.content ?? 'Binary file'}
                  </pre>
                </div>
              )}
            </div>
          )
        })
      )}
    </div>
  )
}
