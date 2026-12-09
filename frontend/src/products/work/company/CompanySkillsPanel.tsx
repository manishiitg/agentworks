import { useCallback, useEffect, useRef, useState, type ChangeEvent } from 'react'
import { CheckCircle2, Copy, FileCode2, FileText, FolderUp, Lock, Search, ShieldAlert, Trash2, Users } from 'lucide-react'
import { Button } from '../../../components/ui/Button'
import { Input } from '../../../components/ui/Input'
import ConfirmationDialog from '../../../components/ui/ConfirmationDialog'
import {
  companySkillsApi,
  type CompanyDirectoryUser,
  type CompanySkillAccess,
  type CompanySkillFile,
  type CompanySkillPackage,
  type CompanySkillsListResponse,
  type CompanySkillSummary,
} from '../../../api/companySkills'
import { useAuthStore } from '../../../stores/useAuthStore'
import { errorText } from './signInApps'

const SCRIPT_EXTENSIONS = new Set([
  '.py', '.sh', '.bash', '.zsh', '.js', '.mjs', '.cjs', '.ts',
  '.rb', '.pl', '.php', '.ps1', '.bat', '.cmd', '.lua', '.go',
])

function isScriptPath(relPath: string): boolean {
  const lower = relPath.toLowerCase()
  if (lower.startsWith('scripts/')) return true
  const dot = lower.lastIndexOf('.')
  return dot >= 0 && SCRIPT_EXTENSIONS.has(lower.slice(dot))
}

function shortVersion(version: string): string {
  const clean = version.replace(/^v_/, '')
  return clean.length > 8 ? clean.slice(0, 8) : clean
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

function normalizeSlug(raw: string): string {
  return raw
    .trim()
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
}

function bytesToBase64(bytes: Uint8Array): string {
  let binary = ''
  const chunk = 0x8000
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk))
  }
  return btoa(binary)
}

function decodeTextIfUTF8(bytes: Uint8Array): string | null {
  try {
    const text = new TextDecoder('utf-8', { fatal: true }).decode(bytes)
    for (let i = 0; i < text.length; i++) {
      const code = text.charCodeAt(i)
      if (code < 32 && code !== 9 && code !== 10 && code !== 13) return null
    }
    return text
  } catch {
    return null
  }
}

async function readFolderSelection(fileList: FileList): Promise<{ slug: string; files: CompanySkillFile[] }> {
  const entries = Array.from(fileList)
  let rootName = ''
  const raw: Array<{ rel: string; file: File }> = []
  for (const file of entries) {
    const webkitRel = (file as File & { webkitRelativePath?: string }).webkitRelativePath || file.name
    const parts = webkitRel.replace(/\\/g, '/').split('/').filter(Boolean)
    if (parts.length > 1) {
      if (!rootName) rootName = parts[0]
      const rel = parts.slice(1).join('/')
      if (rel.split('/').some(seg => seg.startsWith('.'))) continue
      raw.push({ rel, file })
    } else if (parts.length === 1 && !parts[0].startsWith('.')) {
      raw.push({ rel: parts[0], file })
    }
  }
  raw.sort((a, b) => a.rel.localeCompare(b.rel))
  const files: CompanySkillFile[] = []
  for (const item of raw) {
    const buf = new Uint8Array(await item.file.arrayBuffer())
    const text = decodeTextIfUTF8(buf)
    if (text !== null) {
      files.push({ path: item.rel, content: text })
    } else {
      files.push({ path: item.rel, content_base64: bytesToBase64(buf) })
    }
  }
  return { slug: normalizeSlug(rootName), files }
}

/**
 * Company › Skills (#6534): standalone company-wide skill registry, decoupled from Brain knowledge.
 * Any teammate can browse, inspect, copy install sources, and publish instruction-only skill folders;
 * skills containing scripts require an administrator (enforced by the server).
 */
export function CompanySkillsPanel() {
  const currentUserId = useAuthStore(state => state.user?.id || '')
  const [data, setData] = useState<CompanySkillsListResponse | null>(null)
  const [loadError, setLoadError] = useState('')
  const [query, setQuery] = useState('')
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  const [openSlug, setOpenSlug] = useState<string | null>(null)
  const [packages, setPackages] = useState<Record<string, CompanySkillPackage>>({})
  const [directoryUsers, setDirectoryUsers] = useState<CompanyDirectoryUser[]>([])
  const [publishAccess, setPublishAccess] = useState<CompanySkillAccess>('company')
  const [publishAllowedUsers, setPublishAllowedUsers] = useState<string[]>([])
  const [editingAccessSlug, setEditingAccessSlug] = useState<string | null>(null)
  const [editAccess, setEditAccess] = useState<CompanySkillAccess>('company')
  const [editAllowedUsers, setEditAllowedUsers] = useState<string[]>([])
  const [savingAccess, setSavingAccess] = useState(false)
  const [loadingSlug, setLoadingSlug] = useState<string | null>(null)
  const [selectedFileBySlug, setSelectedFileBySlug] = useState<Record<string, string>>({})
  const [adding, setAdding] = useState(false)
  const [addTab, setAddTab] = useState<'folder' | 'write'>('folder')
  const [folderSlug, setFolderSlug] = useState('')
  const [folderFiles, setFolderFiles] = useState<CompanySkillFile[]>([])
  const [writeName, setWriteName] = useState('')
  const [writeDesc, setWriteDesc] = useState('')
  const [writeBody, setWriteBody] = useState('# Instructions\n\nDescribe when and how agents should use this skill.\n')
  const [publishing, setPublishing] = useState(false)
  const [removing, setRemoving] = useState<string | null>(null)
  const [removingBusy, setRemovingBusy] = useState(false)
  const folderInputRef = useRef<HTMLInputElement>(null)

  const load = useCallback(async () => {
    try {
      setData(await companySkillsApi.list())
      setLoadError('')
    } catch (cause) {
      setLoadError(errorText(cause, 'Could not load company skills.'))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const ensureDirectoryLoaded = useCallback(async () => {
    if (directoryUsers.length > 0) return
    try {
      const users = await companySkillsApi.listDirectoryUsers()
      setDirectoryUsers(users)
    } catch {
      // Directory lookup is best-effort; fallback shows raw IDs if unavailable.
    }
  }, [directoryUsers.length])

  useEffect(() => {
    if (adding || editingAccessSlug) {
      void ensureDirectoryLoaded()
    }
  }, [adding, editingAccessSlug, ensureDirectoryLoaded])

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
      setSelectedFileBySlug(prev => ({
        ...prev,
        [slug]: pkg.files.find(f => f.path === 'SKILL.md')?.path ?? pkg.files[0]?.path ?? '',
      }))
    } catch (cause) {
      setError(errorText(cause, `Could not load ${slug}.`))
    } finally {
      setLoadingSlug(null)
    }
  }

  const copyInstall = (slug: string) => {
    const source = `company:${slug}`
    if (navigator.clipboard) {
      void navigator.clipboard.writeText(source).catch(() => {})
    }
    setError('')
    setNotice(`Copied ${source}. Ask any agent: "Install company skill ${source}".`)
  }

  const onFolderSelected = async (event: ChangeEvent<HTMLInputElement>) => {
    const list = event.target.files
    if (!list || list.length === 0) return
    setError('')
    try {
      const parsed = await readFolderSelection(list)
      setFolderFiles(parsed.files)
      if (parsed.slug) setFolderSlug(parsed.slug)
    } catch (cause) {
      setError(errorText(cause, 'Could not read the selected folder.'))
    }
    event.target.value = ''
  }

  const folderHasSkillMD = folderFiles.some(f => f.path === 'SKILL.md')
  const folderHasScripts = folderFiles.some(f => isScriptPath(f.path))
  const canPublishScripts = data?.can_publish_scripts === true

  const submitPublish = async () => {
    setError('')
    setNotice('')
    let payload: {
      slug?: string
      files: CompanySkillFile[]
      access: CompanySkillAccess
      allowed_users?: string[]
    }
    if (addTab === 'folder') {
      if (folderFiles.length === 0) {
        setError('Choose a skill folder that contains a SKILL.md file.')
        return
      }
      if (!folderHasSkillMD) {
        setError('The selected folder must include SKILL.md at its top level.')
        return
      }
      payload = {
        slug: normalizeSlug(folderSlug) || undefined,
        files: folderFiles,
        access: publishAccess,
        allowed_users: publishAccess === 'users' ? publishAllowedUsers : undefined,
      }
    } else {
      const name = writeName.trim()
      const slug = normalizeSlug(name)
      if (!slug) {
        setError('Enter a skill name (letters, digits, or hyphens).')
        return
      }
      const desc = writeDesc.trim()
      const md = `---\nname: ${slug}\ndescription: ${desc || name}\n---\n\n${writeBody.trim()}\n`
      payload = {
        slug,
        files: [{ path: 'SKILL.md', content: md }],
        access: publishAccess,
        allowed_users: publishAccess === 'users' ? publishAllowedUsers : undefined,
      }
    }

    setPublishing(true)
    try {
      const saved = await companySkillsApi.publish(payload)
      setAdding(false)
      setFolderFiles([])
      setFolderSlug('')
      setWriteName('')
      setWriteDesc('')
      setPublishAccess('company')
      setPublishAllowedUsers([])
      setPackages(prev => {
        const next = { ...prev }
        delete next[saved.slug]
        return next
      })
      await load()
      setNotice(
        saved.access === 'users'
          ? `Published company:${saved.slug} for ${saved.allowed_users?.length || 0} selected people (+ author & admins).`
          : `Published company:${saved.slug}. Everyone at the company can now install it into any project.`,
      )
    } catch (cause) {
      setError(errorText(cause, 'Could not publish the company skill.'))
    } finally {
      setPublishing(false)
    }
  }

  const startEditAccess = (skill: CompanySkillSummary) => {
    setEditingAccessSlug(skill.slug)
    setEditAccess(skill.access === 'users' ? 'users' : 'company')
    setEditAllowedUsers(skill.allowed_users ? [...skill.allowed_users] : [])
    setError('')
    setNotice('')
  }

  const saveAccess = async (slug: string) => {
    setSavingAccess(true)
    setError('')
    setNotice('')
    try {
      const updated = await companySkillsApi.updateAccess(slug, editAccess, editAllowedUsers)
      setEditingAccessSlug(null)
      setPackages(prev => (prev[slug] ? { ...prev, [slug]: { ...prev[slug], ...updated } } : prev))
      await load()
      setNotice(
        updated.access === 'users'
          ? `Updated access for ${slug}: visible to ${updated.allowed_users?.length || 0} selected people (+ author & admins).`
          : `Updated access for ${slug}: visible to everyone at the company.`,
      )
    } catch (cause) {
      setError(errorText(cause, `Could not update access for ${slug}.`))
    } finally {
      setSavingAccess(false)
    }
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
      setNotice(`Removed ${removedSlug} from Company Skills. Projects that already installed a copy keep working.`)
    } catch (cause) {
      setError(errorText(cause, `Could not remove ${removing}.`))
      setRemoving(null)
    } finally {
      setRemovingBusy(false)
    }
  }

  const q = query.trim().toLowerCase()
  const skills = data?.skills ?? []
  const filtered = skills.filter(
    s => !q || `${s.name} ${s.slug} ${s.description} ${s.published_by_name || ''} ${s.updated_by_name || ''}`.toLowerCase().includes(q),
  )
  const effectiveUserId = data?.current_user_id || currentUserId

  return (
    <section aria-label="Company skills" className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-7">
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
        {data?.can_publish !== false && (
          <Button
            size="sm"
            variant={adding ? 'outline' : 'default'}
            onClick={() => {
              setAdding(!adding)
              setError('')
            }}
          >
            {adding ? 'Done' : 'Add skill'}
          </Button>
        )}
      </div>
      <p className="mb-4 mt-1 text-sm text-muted-foreground">
        Reusable skill folders anyone at the company can install into their projects — separate from Brain notes.
      </p>

      {loadError && (
        <p role="alert" className="mb-4 text-xs text-destructive">
          {loadError}{' '}
          <button type="button" className="underline" onClick={() => void load()}>
            Try again
          </button>
        </p>
      )}
      {error && (
        <p role="alert" className="mb-4 rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          {error}
        </p>
      )}

      {adding && (
        <div className="mb-5 rounded-lg border border-primary/50 bg-card p-4">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <h3 className="text-sm font-semibold">Share a company skill</h3>
            <div className="inline-flex rounded-md bg-muted p-0.5 text-xs">
              <button
                type="button"
                onClick={() => { setAddTab('folder'); setError('') }}
                className={`rounded px-2.5 py-1 font-medium ${addTab === 'folder' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground'}`}
              >
                Upload folder
              </button>
              <button
                type="button"
                onClick={() => { setAddTab('write'); setError('') }}
                className={`rounded px-2.5 py-1 font-medium ${addTab === 'write' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground'}`}
              >
                Write SKILL.md
              </button>
            </div>
          </div>

          {addTab === 'folder' ? (
            <div className="space-y-3">
              <input
                ref={folderInputRef}
                type="file"
                multiple
                className="hidden"
                data-testid="company-skill-folder-input"
                {...({ webkitdirectory: '', directory: '' } as Record<string, string>)}
                onChange={event => void onFolderSelected(event)}
              />
              <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-dashed border-border bg-muted/30 p-4">
                <div className="min-w-0">
                  <p className="text-xs font-medium">Select a skill folder (SKILL.md + references/, scripts/, assets/)</p>
                  <p className="mt-0.5 text-[11px] text-muted-foreground">
                    Hidden files (like .DS_Store) are skipped automatically.
                  </p>
                </div>
                <Button size="sm" variant="outline" onClick={() => folderInputRef.current?.click()}>
                  <FolderUp aria-hidden="true" className="mr-1.5 h-3.5 w-3.5" />
                  Choose folder
                </Button>
              </div>

              {folderFiles.length > 0 && (
                <>
                  <div>
                    <label htmlFor="company-skill-folder-slug" className="mb-1 block text-[11px] font-medium text-muted-foreground">
                      Skill slug (optional, defaults to SKILL.md name)
                    </label>
                    <Input
                      id="company-skill-folder-slug"
                      value={folderSlug}
                      onChange={event => setFolderSlug(event.target.value)}
                      placeholder="e.g. release-notes"
                    />
                  </div>
                  <div className="rounded-md border border-border bg-background p-2.5 text-xs">
                    <p className="mb-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
                      Files ready to publish · {folderFiles.length}
                    </p>
                    <ul className="max-h-36 space-y-1 overflow-y-auto font-mono text-[11px]">
                      {folderFiles.map(file => (
                        <li key={file.path} className="flex items-center justify-between gap-2">
                          <span className="truncate">{file.path}</span>
                          {isScriptPath(file.path) && (
                            <span className="rounded-full border border-amber-500/40 bg-amber-500/10 px-1.5 py-0.5 font-sans text-[10px] font-medium text-amber-700 dark:text-amber-300">
                              script
                            </span>
                          )}
                        </li>
                      ))}
                    </ul>
                  </div>
                  {!folderHasSkillMD && (
                    <p className="text-xs text-destructive">Missing SKILL.md at the top level of the folder.</p>
                  )}
                  {folderHasScripts && !canPublishScripts && (
                    <p className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300">
                      <ShieldAlert aria-hidden="true" className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                      <span>
                        Skills with scripts run in teammates’ workspaces, so only an administrator can publish them. Ask an admin to publish this folder, or remove the script files to share instructions only.
                      </span>
                    </p>
                  )}
                </>
              )}
            </div>
          ) : (
            <div className="space-y-3">
              <div>
                <label htmlFor="company-skill-name" className="mb-1 block text-[11px] font-medium text-muted-foreground">
                  Skill name
                </label>
                <Input
                  id="company-skill-name"
                  value={writeName}
                  onChange={event => setWriteName(event.target.value)}
                  placeholder="e.g. weekly-digest"
                />
              </div>
              <div>
                <label htmlFor="company-skill-desc" className="mb-1 block text-[11px] font-medium text-muted-foreground">
                  Short description
                </label>
                <Input
                  id="company-skill-desc"
                  value={writeDesc}
                  onChange={event => setWriteDesc(event.target.value)}
                  placeholder="What this skill helps an agent do"
                />
              </div>
              <div>
                <label htmlFor="company-skill-body" className="mb-1 block text-[11px] font-medium text-muted-foreground">
                  Instructions (SKILL.md body)
                </label>
                <textarea
                  id="company-skill-body"
                  rows={5}
                  value={writeBody}
                  onChange={event => setWriteBody(event.target.value)}
                  className="w-full rounded-md border border-border bg-background px-3 py-2 font-mono text-xs focus:outline-none focus:ring-2 focus:ring-ring"
                />
              </div>
            </div>
          )}

          <div className="mt-4 rounded-md border border-border bg-muted/20 p-3">
            <p className="mb-2 text-[11px] font-medium text-muted-foreground">Who can see &amp; install this skill</p>
            <AccessControlPicker
              access={publishAccess}
              allowedUsers={publishAllowedUsers}
              directoryUsers={directoryUsers}
              onChangeAccess={setPublishAccess}
              onToggleUser={uid =>
                setPublishAllowedUsers(prev => (prev.includes(uid) ? prev.filter(id => id !== uid) : [...prev, uid]))
              }
            />
          </div>

          <div className="mt-4 flex justify-end gap-2">
            <Button size="sm" variant="outline" onClick={() => setAdding(false)} disabled={publishing}>
              Cancel
            </Button>
            <Button
              size="sm"
              onClick={() => void submitPublish()}
              disabled={publishing || (addTab === 'folder' && (!folderHasSkillMD || (folderHasScripts && !canPublishScripts)))}
            >
              {publishing ? 'Publishing…' : 'Publish skill'}
            </Button>
          </div>
        </div>
      )}

      {!data && !loadError && <p role="status" className="text-sm text-muted-foreground">Loading…</p>}

      {data && skills.length === 0 && !adding && (
        <div className="rounded-lg border border-dashed border-border p-6 text-center">
          <p className="text-sm font-medium">No company skills yet</p>
          <p className="mb-3 mt-1 text-xs text-muted-foreground">
            Upload a skill folder once so every teammate and agent can install it into any project — even when Brain is off.
          </p>
          <Button size="sm" onClick={() => setAdding(true)}>
            Add skill
          </Button>
        </div>
      )}

      {data && skills.length > 0 && (
        <>
          <label className="relative mb-3 block">
            <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-2.5 h-3.5 w-3.5 text-muted-foreground" />
            <Input
              aria-label="Search company skills"
              className="pl-8"
              placeholder="Search company skills"
              value={query}
              onChange={event => setQuery(event.target.value)}
            />
          </label>
          <p className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            Company skills · {filtered.length}
          </p>
          {filtered.length === 0 ? (
            <p className="text-xs text-muted-foreground">No company skills match “{query}”.</p>
          ) : (
            filtered.map(skill => {
              const ownerId = skill.published_by || skill.updated_by
              const canManage = canPublishScripts || (!skill.has_scripts && ownerId === effectiveUserId)
              return (
                <CompanySkillRow
                  key={skill.slug}
                  skill={skill}
                  open={openSlug === skill.slug}
                  loading={loadingSlug === skill.slug}
                  pkg={packages[skill.slug]}
                  selectedFile={selectedFileBySlug[skill.slug] || 'SKILL.md'}
                  canDelete={canManage}
                  canEditAccess={canManage}
                  editingAccess={editingAccessSlug === skill.slug}
                  editAccess={editAccess}
                  editAllowedUsers={editAllowedUsers}
                  savingAccess={savingAccess}
                  directoryUsers={directoryUsers}
                  onStartEditAccess={() => startEditAccess(skill)}
                  onCancelEditAccess={() => setEditingAccessSlug(null)}
                  onChangeEditAccess={setEditAccess}
                  onToggleEditUser={uid =>
                    setEditAllowedUsers(prev => (prev.includes(uid) ? prev.filter(id => id !== uid) : [...prev, uid]))
                  }
                  onSaveAccess={() => void saveAccess(skill.slug)}
                  onInspect={() => void inspectSkill(skill.slug)}
                  onSelectFile={path => setSelectedFileBySlug(prev => ({ ...prev, [skill.slug]: path }))}
                  onCopyInstall={() => copyInstall(skill.slug)}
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
        title={`Remove ${removing ?? ''} from Company Skills?`}
        confirmText="Remove"
        message="It stops showing in Company Skills. Projects that already installed a copy keep working."
      />
    </section>
  )
}

function AccessControlPicker({
  access,
  allowedUsers,
  directoryUsers,
  onChangeAccess,
  onToggleUser,
}: {
  access: CompanySkillAccess
  allowedUsers: string[]
  directoryUsers: CompanyDirectoryUser[]
  onChangeAccess: (next: CompanySkillAccess) => void
  onToggleUser: (userId: string) => void
}) {
  return (
    <div className="space-y-2.5">
      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          onClick={() => onChangeAccess('company')}
          className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium ${
            access === 'company'
              ? 'border-primary bg-primary/10 text-foreground'
              : 'border-border bg-background text-muted-foreground hover:text-foreground'
          }`}
        >
          <Users aria-hidden="true" className="h-3.5 w-3.5" />
          Everyone at company
        </button>
        <button
          type="button"
          onClick={() => onChangeAccess('users')}
          className={`inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium ${
            access === 'users'
              ? 'border-primary bg-primary/10 text-foreground'
              : 'border-border bg-background text-muted-foreground hover:text-foreground'
          }`}
        >
          <Lock aria-hidden="true" className="h-3.5 w-3.5" />
          Specific people
        </button>
      </div>
      {access === 'users' && (
        <div>
          {directoryUsers.length === 0 ? (
            <p className="text-[11px] text-muted-foreground">No company directory users loaded yet (admins and author always have access).</p>
          ) : (
            <div className="flex flex-wrap gap-1.5">
              {directoryUsers.map(user => {
                const selected = allowedUsers.includes(user.id)
                return (
                  <button
                    key={user.id}
                    type="button"
                    onClick={() => onToggleUser(user.id)}
                    className={`rounded-full border px-2.5 py-1 text-[11px] font-medium transition-colors ${
                      selected
                        ? 'border-primary bg-primary text-primary-foreground'
                        : 'border-border bg-background text-foreground hover:bg-muted'
                    }`}
                  >
                    {selected ? '✓ ' : ''}
                    {user.username || user.email || user.id}
                  </button>
                )
              })}
            </div>
          )}
        </div>
      )}
    </div>
  )
}

function CompanySkillRow({
  skill,
  open,
  loading,
  pkg,
  selectedFile,
  canDelete,
  canEditAccess,
  editingAccess,
  editAccess,
  editAllowedUsers,
  savingAccess,
  directoryUsers,
  onStartEditAccess,
  onCancelEditAccess,
  onChangeEditAccess,
  onToggleEditUser,
  onSaveAccess,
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
  canEditAccess: boolean
  editingAccess: boolean
  editAccess: CompanySkillAccess
  editAllowedUsers: string[]
  savingAccess: boolean
  directoryUsers: CompanyDirectoryUser[]
  onStartEditAccess: () => void
  onCancelEditAccess: () => void
  onChangeEditAccess: (next: CompanySkillAccess) => void
  onToggleEditUser: (userId: string) => void
  onSaveAccess: () => void
  onInspect: () => void
  onSelectFile: (path: string) => void
  onCopyInstall: () => void
  onRemove: () => void
}) {
  const activeFile = pkg?.files.find(f => f.path === selectedFile) ?? pkg?.files[0]
  const publisherLabel = skill.published_by_name || skill.updated_by_name || skill.published_by || skill.updated_by
  const isRestricted = skill.access === 'users'
  const allowedCount = skill.allowed_users?.length || 0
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
                {allowedCount} {allowedCount === 1 ? 'person' : 'people'}
              </span>
            ) : (
              <span className="rounded-full border border-border bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">
                Everyone
              </span>
            )}
            <span className="rounded-full border border-border bg-muted px-2 py-0.5 font-mono text-[10px] text-muted-foreground">
              v_{shortVersion(skill.version)}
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
          <div className="mb-3 rounded-md border border-border bg-background p-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="text-xs">
                <span className="font-medium">Access: </span>
                <span className="text-muted-foreground">
                  {isRestricted
                    ? `Specific people (${allowedCount} selected + author & admins)`
                    : 'Everyone at the company can browse, install, and receive auto-updates.'}
                </span>
              </div>
              {canEditAccess && !editingAccess && (
                <Button size="sm" variant="outline" onClick={onStartEditAccess}>
                  Edit access
                </Button>
              )}
            </div>
            {editingAccess && (
              <div className="mt-2.5 border-t border-border pt-2.5">
                <AccessControlPicker
                  access={editAccess}
                  allowedUsers={editAllowedUsers}
                  directoryUsers={directoryUsers}
                  onChangeAccess={onChangeEditAccess}
                  onToggleUser={onToggleEditUser}
                />
                <div className="mt-2.5 flex justify-end gap-2">
                  <Button size="sm" variant="outline" onClick={onCancelEditAccess} disabled={savingAccess}>
                    Cancel
                  </Button>
                  <Button size="sm" onClick={onSaveAccess} disabled={savingAccess}>
                    {savingAccess ? 'Saving…' : 'Save access'}
                  </Button>
                </div>
              </div>
            )}
          </div>
          {loading && !pkg ? (
            <p role="status" className="text-xs text-muted-foreground">Loading skill files…</p>
          ) : pkg ? (
            <div className="grid grid-cols-1 gap-3 md:grid-cols-[1fr_220px]">
              <div className="min-w-0">
                <p className="mb-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
                  {activeFile?.path || 'SKILL.md'}
                </p>
                {activeFile?.content !== undefined ? (
                  <pre className="max-h-60 overflow-auto whitespace-pre-wrap break-words rounded-md border border-border bg-background p-3 font-mono text-[11px]">
                    {activeFile.content}
                  </pre>
                ) : (
                  <div className="rounded-md border border-border bg-background p-3 text-xs text-muted-foreground">
                    Binary file ({activeFile?.content_base64 ? Math.floor((activeFile.content_base64.length * 3) / 4) : 0} bytes)
                  </div>
                )}
              </div>
              <div className="min-w-0">
                <p className="mb-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
                  Files · {pkg.files.length}
                </p>
                <ul className="max-h-48 space-y-1 overflow-y-auto rounded-md border border-border bg-background p-2">
                  {pkg.files.map(file => {
                    const active = file.path === activeFile?.path
                    return (
                      <li key={file.path}>
                        <button
                          type="button"
                          onClick={() => onSelectFile(file.path)}
                          className={`flex w-full items-center justify-between gap-2 rounded px-2 py-1 text-left font-mono text-[11px] ${
                            active ? 'bg-muted font-semibold text-foreground' : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground'
                          }`}
                        >
                          <span className="truncate">{file.path}</span>
                          {isScriptPath(file.path) && (
                            <span className="shrink-0 rounded-full border border-amber-500/40 bg-amber-500/10 px-1.5 font-sans text-[10px] text-amber-700 dark:text-amber-300">
                              script
                            </span>
                          )}
                        </button>
                      </li>
                    )
                  })}
                </ul>
                <div className="mt-3 flex justify-end">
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
            </div>
          ) : null}
        </div>
      )}
    </div>
  )
}
