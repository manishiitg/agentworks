import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, Copy, FileCode2, FileText, Lock, MessageSquare, Search, Trash2 } from 'lucide-react'
import { Button } from '../../../components/ui/Button'
import { Input } from '../../../components/ui/Input'
import ConfirmationDialog from '../../../components/ui/ConfirmationDialog'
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

const AGENT_PROMPTS = [
  {
    label: 'Publish a skill',
    prompt: 'Publish my release-notes skill from this project to Organization Skills',
  },
  {
    label: 'Assign specific users',
    prompt: 'Restrict release-notes in Organization Skills to teammate@example.com',
  },
  {
    label: 'Push a new version',
    prompt: 'Update release-notes in Organization Skills from this project',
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

/**
 * Company › Skills (#6534, #6596, #6626): standalone company skill directory, separate from Brain.
 * Skills are authored, versioned, and access-controlled from any chat agent (`company_skills`);
 * this tab lets people browse accessible skills, inspect files, see publisher/access, and copy install sources.
 */
export function CompanySkillsPanel() {
  const currentUserId = useAuthStore(state => state.user?.id || '')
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
  const [removing, setRemoving] = useState<string | null>(null)
  const [removingBusy, setRemovingBusy] = useState(false)

  const load = useCallback(async () => {
    setLoadError('')
    try {
      const resp = await companySkillsApi.list()
      setData(resp)
    } catch (cause) {
      setLoadError(errorText(cause, 'Could not load organization skills.'))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const canPublishScripts = data?.can_publish_scripts === true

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

  const confirmRemove = async () => {
    if (!removing) return
    setRemovingBusy(true)
    setError('')
    setNotice('')
    try {
      await companySkillsApi.remove(removing)
      if (openSlug === removing) setOpenSlug(null)
      setPackages(prev => {
        const next = { ...prev }
        delete next[removing]
        return next
      })
      const removedSlug = removing
      setRemoving(null)
      await load()
      setNotice(`Removed ${removedSlug} from Organization Skills. Projects that already installed a copy keep working.`)
    } catch (cause) {
      setError(errorText(cause, `Could not remove ${removing}.`))
      setRemoving(null)
    } finally {
      setRemovingBusy(false)
    }
  }

  const teamFilter = useCompanyPageStore(state => state.teamFilter)
  const setTeamFilter = useCompanyPageStore(state => state.setTeamFilter)
  const q = query.trim().toLowerCase()
  const skills = data?.skills ?? []
  const filtered = skills.filter(s => {
    if (teamFilter && s.access !== 'company' && !(s.allowed_teams || []).includes(teamFilter.id)) return false
    return !q || `${s.name} ${s.slug} ${s.description} ${s.published_by_name || ''} ${s.updated_by_name || ''}`.toLowerCase().includes(q)
  })
  const effectiveUserId = data?.current_user_id || currentUserId

  return (
    <section aria-label="Organization skills" className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
      {teamFilter && (
        <div className="mb-3 flex items-center gap-2 text-xs">
          <span className="inline-flex items-center gap-1.5 rounded-full border border-primary/30 bg-primary/10 px-2.5 py-0.5 font-medium text-primary">
            Filtered: {teamFilter.name}
            <button type="button" aria-label="Clear team filter" onClick={() => setTeamFilter(null)} className="hover:opacity-75">×</button>
          </span>
          <span className="text-muted-foreground">Showing Organization-wide and {teamFilter.name} skills &amp; plugins.</span>
        </div>
      )}
      {notice && (
        <p
          role="status"
          className="mb-4 flex items-start gap-2 rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-300"
        >
          <CheckCircle2 aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />
          <span>{notice}</span>
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="flex-1 text-base font-semibold">Skills</h2>
        <Button size="sm" variant={showGuide ? 'outline' : 'default'} onClick={() => setShowGuide(!showGuide)}>
          <MessageSquare aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
          {showGuide ? 'Hide instructions' : 'How to publish via chat'}
        </Button>
      </div>
      <p className="mb-4 mt-1 text-sm text-muted-foreground">
        Shared skill folders you can install into any project from <strong>Project → Plugins → More install options → Organization</strong> — installed copies auto-update when new versions are published.
      </p>

      {loadError && (
        <p role="alert" className="mb-4 text-xs text-destructive">
          {loadError}{' '}
          <button type="button" className="underline" onClick={() => void load()}>
            Retry
          </button>
        </p>
      )}
      {error && (
        <p role="alert" className="mb-4 text-xs text-destructive">
          {error}
        </p>
      )}

      {(showGuide || (data && skills.length === 0)) && (
        <div
          data-testid="company-skills-agent-guide"
          className="mb-5 rounded-lg border border-border bg-card p-4"
        >
          <p className="text-sm font-medium">Publish, update, and assign skills from any chat</p>
          <p className="mt-1 text-xs text-muted-foreground">
            Organization Skills are managed directly by your agents using the <code className="rounded bg-muted px-1 py-0.5 text-[11px]">company_skills</code> tool. Ask any chat agent in a project where your skill lives:
          </p>
          <div className="mt-3 space-y-2">
            {AGENT_PROMPTS.map(item => (
              <div
                key={item.label}
                className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-background px-3 py-2"
              >
                <div className="min-w-0 flex-1">
                  <p className="text-[11px] font-medium text-muted-foreground">{item.label}</p>
                  <p className="mt-0.5 font-mono text-xs text-foreground">“{item.prompt}”</p>
                </div>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={() => copyText(item.prompt, `Copied prompt for "${item.label}". Paste it into any project chat.`)}
                >
                  <Copy aria-hidden="true" className="mr-1.5 h-3 w-3" />
                  Copy
                </Button>
              </div>
            ))}
          </div>
          <p className="mt-3 text-[11px] text-muted-foreground">
            Text-only skills can be published by any signed-in teammate (updates and access changes require the original publisher or an admin). Skills containing scripts require an admin.
          </p>
        </div>
      )}

      {!data && !loadError && <p role="status" className="text-sm text-muted-foreground">Loading…</p>}

      {data && skills.length === 0 && (
        <p className="text-xs text-muted-foreground">No organization skills have been published yet.</p>
      )}

      {data && skills.length > 0 && (
        <>
          <label className="relative mb-3 block">
            <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
            <Input
              aria-label="Search organization skills"
              className="pl-8"
              placeholder="Search organization skills or publishers"
              value={query}
              onChange={event => setQuery(event.target.value)}
            />
          </label>
          <p className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            Organization skills · {filtered.length}
          </p>
          {filtered.length === 0 ? (
            <p className="text-xs text-muted-foreground">No organization skills match “{query}”.</p>
          ) : (
            filtered.map(skill => {
              const ownerId = skill.published_by || skill.updated_by
              const canDelete = canPublishScripts || (!skill.has_scripts && ownerId === effectiveUserId)
              return (
                <CompanySkillRow
                  key={skill.slug}
                  skill={skill}
                  open={openSlug === skill.slug}
                  loading={loadingSlug === skill.slug}
                  pkg={packages[skill.slug]}
                  selectedFile={selectedFileBySlug[skill.slug] || 'SKILL.md'}
                  canDelete={canDelete}
                  onInspect={() => void inspectSkill(skill.slug)}
                  onSelectFile={path => setSelectedFileBySlug(prev => ({ ...prev, [skill.slug]: path }))}
                  onCopyInstall={() =>
                    copyText(
                      `Install the company skill company:${skill.slug} into this project`,
                      `Copied install prompt for ${skill.slug} — paste it into any project chat to install.`,
                    )
                  }
                  onRemove={() => setRemoving(skill.slug)}
                />
              )
            })
          )}
        </>
      )}

      <ConfirmationDialog
        isOpen={removing !== null}
        onClose={() => setRemoving(null)}
        onConfirm={() => void confirmRemove()}
        isLoading={removingBusy}
        loadingText="Removing…"
        title={`Remove ${removing ?? ''} from Organization Skills?`}
        confirmText="Remove"
        message="It stops showing in Organization Skills. Projects that already installed a copy keep working, with auto-updates paused."
      />
    </section>
  )
}

function CompanySkillRow({
  skill,
  open,
  loading,
  pkg,
  selectedFile,
  canDelete,
  onInspect,
  onSelectFile,
  onCopyInstall,
  onRemove,
}: {
  skill: CompanySkillSummary
  open: boolean
  loading: boolean
  pkg?: CompanySkillPackage
  selectedFile: string
  canDelete: boolean
  onInspect: () => void
  onSelectFile: (path: string) => void
  onCopyInstall: () => void
  onRemove: () => void
}) {
  const [viewMode, setViewMode] = useState<'preview' | 'raw'>('preview')
  const activeFile = pkg?.files.find(f => f.path === selectedFile) ?? pkg?.files[0]
  const activeIsMarkdown = Boolean(activeFile?.path && isMarkdownPath(activeFile.path))
  const publisherLabel = skill.published_by_name || skill.updated_by_name || skill.published_by || skill.updated_by
  const isRestricted = skill.access === 'users'
  const allowedCount = skill.allowed_users?.length || 0
  const allowedTeamCount = skill.allowed_teams?.length || 0
  const scopeLabel = [
    allowedTeamCount > 0 ? `${allowedTeamCount} ${allowedTeamCount === 1 ? 'team' : 'teams'}` : '',
    allowedCount > 0 ? `${allowedCount} ${allowedCount === 1 ? 'person' : 'people'}` : '',
  ].filter(Boolean).join(', ') || 'Restricted'
  return (
    <div
      data-testid={`company-skill-${skill.slug}`}
      className={`mb-2.5 rounded-lg border bg-card ${open ? 'border-primary' : 'border-border'}`}
    >
      <div className="flex flex-wrap items-center gap-3 p-3.5">
        <span
          aria-hidden="true"
          className="grid h-8 w-8 shrink-0 place-items-center rounded-md bg-muted text-muted-foreground"
        >
          {skill.has_scripts ? <FileCode2 className="h-4 w-4" /> : <FileText className="h-4 w-4" />}
        </span>
        <div className="min-w-[180px] flex-1">
          <p className="flex flex-wrap items-center gap-2 text-sm font-medium">
            <span className="break-words">{skill.name}</span>
            {skill.has_scripts ? (
              <span className="rounded-full border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300">
                Includes scripts
              </span>
            ) : (
              <span className="rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300">
                Instructions
              </span>
            )}
            {isRestricted ? (
              <span className="inline-flex items-center gap-1 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary">
                <Lock aria-hidden="true" className="h-2.5 w-2.5" />
                {scopeLabel}
              </span>
            ) : (
              <span className="rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">
                Everyone
              </span>
            )}
            <span className="rounded-full border border-border bg-muted px-2 py-0.5 font-mono text-[10px] text-muted-foreground">
              {formatCompanySkillVersion(skill)}
            </span>
          </p>
          {skill.description && <p className="mt-0.5 break-words text-xs text-muted-foreground">{skill.description}</p>}
          <p className="mt-1 text-[11px] text-muted-foreground">
            <code className="rounded bg-muted px-1 py-0.5 text-[10px]">company:{skill.slug}</code> · {skill.file_count}{' '}
            {skill.file_count === 1 ? 'file' : 'files'}
            {publisherLabel ? ` · Published by ${publisherLabel}` : ''}
            {skill.updated_at ? ` · Updated ${formatUpdatedAt(skill.updated_at)}` : ''}
          </p>
        </div>
        <div className="flex items-center gap-1.5">
          <Button size="sm" variant="outline" onClick={onInspect}>
            {open ? 'Hide' : 'Inspect'}
          </Button>
          <Button size="sm" onClick={onCopyInstall}>
            <Copy aria-hidden="true" className="mr-1.5 h-3 w-3" />
            Copy install
          </Button>
        </div>
      </div>

      {open && (
        <div className="border-t border-border bg-muted/20 p-3.5">
          {loading && !pkg ? (
            <p role="status" className="text-xs text-muted-foreground">Loading skill files…</p>
          ) : pkg ? (
            <div className="space-y-3">
              {pkg.files.length > 1 && (
                <div role="tablist" aria-label="Skill files" className="flex flex-wrap items-center gap-1.5">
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

              <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
                <span className="text-[11px] text-muted-foreground">
                  Ask any chat agent to push a new version or change who has access.
                </span>
                {canDelete ? (
                  <Button size="sm" variant="outline" className="text-destructive hover:bg-destructive/10" onClick={onRemove}>
                    <Trash2 aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
                    Remove skill
                  </Button>
                ) : (
                  <span className="text-[11px] text-muted-foreground">
                    {skill.has_scripts ? 'Admin required to remove script skills' : 'Only the author or an admin can remove'}
                  </span>
                )}
              </div>
            </div>
          ) : null}
        </div>
      )}
    </div>
  )
}
