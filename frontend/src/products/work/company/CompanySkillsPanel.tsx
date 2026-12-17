import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, Copy, FileCode2, FileText, Lock, MessageSquare, Search, X } from 'lucide-react'
import { Button } from '../../../components/ui/Button'
import { Input } from '../../../components/ui/Input'
import { MarkdownRenderer } from '../../../components/ui/MarkdownRenderer'
import {
  companySkillsApi,
  formatCompanySkillVersion,
  type CompanySkillPackage,
  type CompanySkillsListResponse,
  type CompanySkillSummary,
} from '../../../api/companySkills'
import { useAuthStore } from '../../../stores/useAuthStore'
import { useCompanyPageStore } from './companyPageStore'
import { errorText } from './signInApps'

const SCRIPT_EXTENSIONS = new Set([
  '.py', '.sh', '.bash', '.zsh', '.js', '.mjs', '.cjs', '.ts',
  '.rb', '.pl', '.php', '.ps1', '.bat', '.cmd', '.lua', '.go',
])

const PLUGIN_AGENT_PROMPTS = [
  {
    label: 'Publish a plugin',
    prompt: 'Publish my release-notes plugin from this project to Organization Plugins for Everyone',
  },
  {
    label: 'Scope to a Team or person',
    prompt: 'Restrict release-notes in Organization Plugins to the Engineering team and teammate@example.com',
  },
  {
    label: 'Push a new version',
    prompt: 'Update release-notes in Organization Plugins from this project',
  },
  {
    label: 'Remove a plugin',
    prompt: 'Remove release-notes from Organization Plugins',
  },
]

function isScriptPath(relPath: string): boolean {
  const lower = relPath.toLowerCase()
  if (lower.startsWith('scripts/')) return true
  const dot = lower.lastIndexOf('.')
  return dot >= 0 && SCRIPT_EXTENSIONS.has(lower.slice(dot))
}

function isMarkdownPath(relPath: string): boolean {
  const lower = relPath.toLowerCase()
  return lower.endsWith('.md') || lower.endsWith('.markdown')
}

function stripFrontmatter(raw: string): string {
  const match = raw.match(/^---\r?\n[\s\S]*?\r?\n---\r?\n?/)
  return match ? raw.slice(match[0].length).trimStart() : raw
}

function formatUpdatedAt(iso: string): string {
  if (!iso) return ''
  const ts = Date.parse(iso)
  if (Number.isNaN(ts)) return iso
  const diffMin = Math.floor((Date.now() - ts) / 60000)
  if (diffMin < 1) return 'Just now'
  if (diffMin < 60) return `${diffMin}m ago`
  const diffHr = Math.floor(diffMin / 60)
  if (diffHr < 24) return `${diffHr}h ago`
  const diffDays = Math.floor(diffHr / 24)
  if (diffDays < 14) return `${diffDays}d ago`
  return new Date(ts).toLocaleDateString()
}

function audienceNamesFor(skill: CompanySkillSummary): string {
  if (skill.access !== 'users') return 'Everyone'
  const teams = skill.allowed_team_names?.length
    ? skill.allowed_team_names
    : (skill.allowed_teams ?? [])
  const users = skill.allowed_user_names?.length
    ? skill.allowed_user_names
    : (skill.allowed_users ?? [])
  const combined = [...teams, ...users].map(s => s.trim()).filter(Boolean)
  if (combined.length === 0) return 'Admins only'
  if (combined.length <= 3) return combined.join(', ')
  return `${combined.slice(0, 3).join(', ')} +${combined.length - 3}`
}

/**
 * Organization › Plugins (#6534, #8818, owner 17 Dec):
 * Clean view-only directory of organization plugins. Shows real Team & People names (never "1 team" or
 * "Restricted"), omits the noisy "Instructions" badge, and leaves adding, updating, scoping, and removing
 * strictly to administrators through chat agents (`company_skills`).
 */
export function CompanySkillsPanel() {
  const authIsAdmin = useAuthStore(state => state.user?.is_admin === true)
  const [data, setData] = useState<CompanySkillsListResponse | null>(null)
  const [loadError, setLoadError] = useState('')
  const [query, setQuery] = useState('')
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [showGuide, setShowGuide] = useState(false)
  const [openSlug, setOpenSlug] = useState<string | null>(null)
  const [packages, setPackages] = useState<Record<string, CompanySkillPackage>>({})
  const [loadingSlug, setLoadingSlug] = useState<string | null>(null)
  const [selectedFileBySlug, setSelectedFileBySlug] = useState<Record<string, string>>({})

  const load = useCallback(async () => {
    setLoadError('')
    try {
      const resp = await companySkillsApi.list()
      setData(resp)
    } catch (cause) {
      setLoadError(errorText(cause, 'Could not load organization plugins.'))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const isAdmin = data ? (data.is_admin === true || data.can_publish_scripts === true) : authIsAdmin

  const inspectSkill = async (slug: string) => {
    if (openSlug === slug) {
      setOpenSlug(null)
      return
    }
    setOpenSlug(slug)
    setError('')
    if (packages[slug]) return
    setLoadingSlug(slug)
    try {
      const pkg = await companySkillsApi.get(slug)
      setPackages(prev => ({ ...prev, [slug]: pkg }))
      setSelectedFileBySlug(prev => ({ ...prev, [slug]: pkg.files[0]?.path || 'SKILL.md' }))
    } catch (cause) {
      setError(errorText(cause, `Could not read ${slug}.`))
    } finally {
      setLoadingSlug(null)
    }
  }

  const copyText = (text: string, confirmation: string) => {
    setError('')
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(text).catch(() => undefined)
    }
    setNotice(confirmation)
  }

  const teamFilter = useCompanyPageStore(state => state.teamFilter)
  const setTeamFilter = useCompanyPageStore(state => state.setTeamFilter)
  const q = query.trim().toLowerCase()
  const skills = data?.skills ?? []
  const filtered = skills.filter(s => {
    if (teamFilter && s.access !== 'company' && !(s.allowed_teams || []).includes(teamFilter.id)) return false
    if (!q) return true
    const haystack = [
      s.name,
      s.slug,
      s.description,
      s.published_by_name || '',
      s.updated_by_name || '',
      ...(s.allowed_team_names || []),
      ...(s.allowed_user_names || []),
    ]
      .join(' ')
      .toLowerCase()
    return haystack.includes(q)
  })

  return (
    <section aria-label="Organization plugins" className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
      <div className="mx-auto max-w-5xl space-y-4">
        {teamFilter && (
          <div className="flex items-center gap-2 text-xs">
            <span className="inline-flex items-center gap-1.5 rounded-full border border-primary/30 bg-primary/10 px-2.5 py-0.5 font-medium text-primary">
              Filtered: {teamFilter.name}
              <button type="button" aria-label="Clear team filter" onClick={() => setTeamFilter(null)} className="hover:opacity-75">
                ×
              </button>
            </span>
            <span className="text-muted-foreground">Showing organization-wide and {teamFilter.name} plugins.</span>
          </div>
        )}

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
          <h2 className="flex-1 text-base font-semibold">Plugins</h2>
          {isAdmin && (
            <Button size="sm" variant={showGuide ? 'outline' : 'default'} onClick={() => setShowGuide(!showGuide)}>
              <MessageSquare aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
              {showGuide ? 'Hide chat guide' : 'Manage via chat'}
            </Button>
          )}
        </div>

        <p className="text-sm text-muted-foreground">
          Organization plugins available to your projects. Installed copies update automatically when new versions are published.
          {isAdmin ? ' Administrators publish, scope, or remove plugins via chat.' : ''}
        </p>

        {loadError && (
          <p role="alert" className="text-xs text-destructive">
            {loadError}{' '}
            <button type="button" className="underline" onClick={() => void load()}>
              Retry
            </button>
          </p>
        )}
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}

        {isAdmin && (showGuide || (data && skills.length === 0)) && (
          <div data-testid="company-skills-agent-guide" className="rounded-lg border border-border bg-card p-4">
            <p className="text-sm font-medium">Manage Organization Plugins via chat (admins only)</p>
            <p className="mt-1 text-xs text-muted-foreground">
              Ask any chat agent to publish, update, scope to Teams or people, or remove plugins using{' '}
              <code className="rounded bg-muted px-1 py-0.5 text-[11px]">company_skills</code>.
            </p>
            <div className="mt-3 space-y-2">
              {PLUGIN_AGENT_PROMPTS.map(item => (
                <div
                  key={item.label}
                  className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-background px-3 py-2"
                >
                  <div className="min-w-0 flex-1">
                    <p className="text-[11px] font-medium text-muted-foreground">{item.label}</p>
                    <p className="mt-0.5 font-mono text-xs text-foreground">“{item.prompt}”</p>
                  </div>
                  <Button
                    size="xs"
                    variant="outline"
                    onClick={() => copyText(item.prompt, `Copied prompt for “${item.label}”. Paste it into any project chat.`)}
                  >
                    <Copy aria-hidden="true" className="mr-1 h-3 w-3" />
                    Copy
                  </Button>
                </div>
              ))}
            </div>
          </div>
        )}

        {!data && !loadError && <p role="status" className="text-xs text-muted-foreground">Loading organization plugins…</p>}

        {data && skills.length === 0 && (
          <p className="text-xs text-muted-foreground">No organization plugins have been published yet.</p>
        )}

        {data && skills.length > 0 && (
          <>
            <label className="relative block sm:max-w-xs">
              <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                aria-label="Search organization plugins"
                className="pl-8"
                placeholder="Search plugins, teams, or people…"
                value={query}
                onChange={event => setQuery(event.target.value)}
              />
            </label>

            <div className="divide-y divide-border rounded-lg border border-border bg-card">
              {filtered.length === 0 ? (
                <p className="p-6 text-center text-xs text-muted-foreground">No organization plugins match “{query}”.</p>
              ) : (
                filtered.map(skill => (
                  <CompanyPluginRow
                    key={skill.slug}
                    skill={skill}
                    open={openSlug === skill.slug}
                    loading={loadingSlug === skill.slug}
                    pkg={packages[skill.slug]}
                    selectedFile={selectedFileBySlug[skill.slug] || 'SKILL.md'}
                    onInspect={() => void inspectSkill(skill.slug)}
                    onSelectFile={path => setSelectedFileBySlug(prev => ({ ...prev, [skill.slug]: path }))}
                    onCopyInstall={() =>
                      copyText(
                        `Install the organization plugin company:${skill.slug} into this project`,
                        `Copied install prompt for ${skill.slug} — paste it into any project chat to install.`,
                      )
                    }
                  />
                ))
              )}
            </div>
          </>
        )}
      </div>
    </section>
  )
}

function CompanyPluginRow({
  skill,
  open,
  loading,
  pkg,
  selectedFile,
  onInspect,
  onSelectFile,
  onCopyInstall,
}: {
  skill: CompanySkillSummary
  open: boolean
  loading: boolean
  pkg?: CompanySkillPackage
  selectedFile: string
  onInspect: () => void
  onSelectFile: (path: string) => void
  onCopyInstall: () => void
}) {
  const [viewMode, setViewMode] = useState<'preview' | 'raw'>('preview')
  const activeFile = pkg?.files.find(f => f.path === selectedFile) ?? pkg?.files[0]
  const activeIsMarkdown = Boolean(activeFile?.path && isMarkdownPath(activeFile.path))
  const publisherLabel = skill.published_by_name || skill.updated_by_name || skill.published_by || skill.updated_by
  const isRestricted = skill.access === 'users'
  const audienceLabel = audienceNamesFor(skill)

  return (
    <div data-testid={`company-skill-${skill.slug}`}>
      <div className="flex flex-wrap items-center gap-3 px-3.5 py-3">
        <span
          aria-hidden="true"
          className="grid h-8 w-8 shrink-0 place-items-center rounded-md bg-muted text-muted-foreground"
        >
          {skill.has_scripts ? <FileCode2 className="h-4 w-4" /> : <FileText className="h-4 w-4" />}
        </span>

        <div className="min-w-[180px] flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="break-words text-sm font-semibold text-foreground">{skill.name}</span>
            {skill.has_scripts && (
              <span className="rounded-full border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                Includes scripts
              </span>
            )}
            {isRestricted ? (
              <span className="inline-flex items-center gap-1 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary">
                <Lock aria-hidden="true" className="h-2.5 w-2.5" />
                {audienceLabel}
              </span>
            ) : (
              <span className="rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">
                Everyone
              </span>
            )}
            <span className="rounded-full border border-border bg-muted px-2 py-0.5 font-mono text-[10px] text-muted-foreground">
              {formatCompanySkillVersion(skill)}
            </span>
          </div>
          {skill.description && <p className="mt-0.5 break-words text-xs text-muted-foreground">{skill.description}</p>}
          <p className="mt-1 text-[11px] text-muted-foreground">
            <code className="rounded bg-muted px-1 py-0.5 text-[10px]">company:{skill.slug}</code> · {skill.file_count}{' '}
            {skill.file_count === 1 ? 'file' : 'files'}
            {publisherLabel ? ` · Published by ${publisherLabel}` : ''}
            {skill.updated_at ? ` · Updated ${formatUpdatedAt(skill.updated_at)}` : ''}
          </p>
        </div>

        <div className="flex items-center gap-1.5">
          <Button size="xs" variant="outline" onClick={onInspect}>
            {open ? 'Hide' : 'Inspect'}
          </Button>
          <Button size="xs" variant="outline" onClick={onCopyInstall}>
            <Copy aria-hidden="true" className="mr-1 h-3 w-3" />
            Copy install
          </Button>
        </div>
      </div>

      {open && (
        <div className="border-t border-border bg-muted/20 p-3.5">
          {loading && !pkg ? (
            <p role="status" className="text-xs text-muted-foreground">Loading plugin files…</p>
          ) : pkg ? (
            <div className="space-y-3">
              {pkg.files.length > 1 && (
                <div role="tablist" aria-label="Plugin files" className="flex flex-wrap items-center gap-1.5">
                  {pkg.files.map(file => {
                    const active = file.path === activeFile?.path
                    return (
                      <button
                        key={file.path}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        onClick={() => onSelectFile(file.path)}
                        className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 font-mono text-[11px] transition-colors ${
                          active
                            ? 'border-primary/40 bg-background font-semibold text-foreground shadow-xs'
                            : 'border-transparent bg-muted/60 text-muted-foreground hover:bg-muted hover:text-foreground'
                        }`}
                      >
                        <span className="truncate">{file.path}</span>
                        {isScriptPath(file.path) && (
                          <span className="shrink-0 rounded-full border border-amber-500/40 bg-amber-500/10 px-1.5 font-sans text-[10px] text-amber-700 dark:text-amber-300">
                            script
                          </span>
                        )}
                      </button>
                    )
                  })}
                </div>
              )}

              <div className="overflow-hidden rounded-md border border-border bg-background">
                <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/30 px-3 py-1.5">
                  <span className="flex items-center gap-1.5 font-mono text-[11px] font-medium text-muted-foreground">
                    <span>{activeFile?.path || 'SKILL.md'}</span>
                    {activeFile?.path && isScriptPath(activeFile.path) && (
                      <span className="rounded-full border border-amber-500/40 bg-amber-500/10 px-1.5 font-sans text-[10px] text-amber-700 dark:text-amber-300">
                        script
                      </span>
                    )}
                  </span>
                  {activeIsMarkdown && activeFile?.content !== undefined && (
                    <div className="inline-flex rounded-md border border-border bg-background p-0.5 text-[11px]">
                      <button
                        type="button"
                        onClick={() => setViewMode('preview')}
                        className={`rounded px-2 py-0.5 font-medium transition-colors ${
                          viewMode === 'preview'
                            ? 'bg-muted text-foreground'
                            : 'text-muted-foreground hover:text-foreground'
                        }`}
                      >
                        Preview
                      </button>
                      <button
                        type="button"
                        onClick={() => setViewMode('raw')}
                        className={`rounded px-2 py-0.5 font-medium transition-colors ${
                          viewMode === 'raw'
                            ? 'bg-muted text-foreground'
                            : 'text-muted-foreground hover:text-foreground'
                        }`}
                      >
                        Raw
                      </button>
                    </div>
                  )}
                </div>

                {activeFile?.content !== undefined ? (
                  activeIsMarkdown && viewMode === 'preview' ? (
                    <div className="max-h-[520px] overflow-y-auto px-4 py-3 text-sm">
                      <MarkdownRenderer
                        content={stripFrontmatter(activeFile.content)}
                        untrustedContent
                        disablePathLinking
                        copyableCode
                      />
                    </div>
                  ) : (
                    <pre className="max-h-[520px] overflow-auto whitespace-pre-wrap break-words p-3.5 font-mono text-xs leading-relaxed text-foreground">
                      {activeFile.content}
                    </pre>
                  )
                ) : (
                  <div className="p-3.5 text-xs text-muted-foreground">
                    Binary file ({activeFile?.content_base64 ? Math.floor((activeFile.content_base64.length * 3) / 4) : 0} bytes)
                  </div>
                )}
              </div>
            </div>
          ) : null}
        </div>
      )}
    </div>
  )
}
