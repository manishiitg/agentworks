import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { Cloud, CloudOff, ExternalLink, History, PanelLeft, RefreshCw, RotateCcw, Save, Settings2, ShieldCheck } from 'lucide-react'
import {
  gitActionError,
  workspaceGitApi,
  type GitChangedFile,
  type GitCommit,
  type GitCommitDetail,
  type GitRepo,
  type VersionHistoryStatus,
} from '../../services/workspaceGit'
import { ReplyFileViewer } from './ReplyFileViewer'
import { openProjectIntegrations } from '../../utils/projectIntegrationNavigation'
import { formatRelativeSeconds } from '../../utils/relativeTime'

export type VersionHistoryTab = 'unsaved' | 'history' | 'chat' | 'backup'

const iconButton = 'inline-flex h-6 w-6 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring'

function splitPath(path: string): { name: string; dir: string } {
  const clean = path.replace(/\/+$/, '')
  const idx = clean.lastIndexOf('/')
  if (idx < 0) return { name: path, dir: '' }
  return { name: clean.slice(idx + 1) + (path.endsWith('/') ? '/' : ''), dir: clean.slice(0, idx + 1) }
}

function statusWord(status: GitChangedFile['status']): string {
  switch (status) {
    case 'untracked':
    case 'added':
      return 'New'
    case 'deleted':
      return 'Deleted'
    case 'renamed':
      return 'Renamed'
    default:
      return 'Edited'
  }
}

function formatCommitWhen(iso: string): string {
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return iso
  const seconds = Math.floor(ts / 1000)
  const diff = Math.max(0, Math.floor(Date.now() / 1000) - seconds)
  if (diff < 7 * 86400) {
    return formatRelativeSeconds(seconds, { style: 'long' })
  }
  return new Date(ts).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
}

const formatHistorySubject = (subject: string) => (
  subject === 'Version history turned on' ? 'Backup & history turned on' : subject
)

/** Simple Git-backed Backup & history & Private online backup UI (#4941).
 * Uses plain-English labels (Unsaved, History, Save version, Restore, Online backup)
 * on top of standard Git history so users can switch to full Git view anytime. */
export function VersionHistoryPanel({
  workspacePath,
  projectDisplayName,
  sessionId,
  tabId,
  repo,
  status,
  initialTab,
  onStatusChange,
  onSwitchToDeveloperMode,
  onRefresh,
  onBrowse,
  renderChat,
}: {
  workspacePath: string
  projectDisplayName?: string
  sessionId: string
  tabId: string
  repo: GitRepo
  status: VersionHistoryStatus
  initialTab?: 'unsaved' | 'history' | 'backup'
  onStatusChange: (next: VersionHistoryStatus) => void
  onSwitchToDeveloperMode?: () => Promise<unknown>
  onRefresh: () => void
  onBrowse: () => void
  renderChat: (bar: ReactNode) => ReactNode
}) {
  const folderLabel = projectDisplayName || status.folder_name
  const [tab, setTab] = useState<VersionHistoryTab>(
    initialTab ?? (repo.files.length > 0 ? 'unsaved' : 'history'),
  )
  const [railOpen, setRailOpen] = useState(true)
  const [selectedFile, setSelectedFile] = useState<string>('')
  const [saveOpen, setSaveOpen] = useState(false)
  const [saveNote, setSaveNote] = useState('')
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [revision, setRevision] = useState(0)

  // History timeline state
  const [commits, setCommits] = useState<GitCommit[]>([])
  const [commitsLoading, setCommitsLoading] = useState(false)
  const [selectedCommitHash, setSelectedCommitHash] = useState('')
  const [commitDetail, setCommitDetail] = useState<GitCommitDetail | null>(null)
  const [commitDetailLoading, setCommitDetailLoading] = useState(false)
  const [selectedHistoryFile, setSelectedHistoryFile] = useState('')
  const [confirmRestoreHash, setConfirmRestoreHash] = useState('')

  const files = repo.files
  const currentFile = files.find(item => item.path === selectedFile) ?? files[0]

  const historySeqRef = useRef(0)
  const loadHistory = useCallback(async () => {
    const seq = ++historySeqRef.current
    setCommitsLoading(true)
    try {
      const list = await workspaceGitApi.log(workspacePath, repo.root)
      if (historySeqRef.current !== seq) return
      setCommits(list)
      setSelectedCommitHash(prev => (prev && list.some(c => c.hash === prev) ? prev : list[0]?.hash || ''))
    } catch (cause) {
      if (historySeqRef.current !== seq) return
      setError(gitActionError(cause))
    } finally {
      if (historySeqRef.current === seq) setCommitsLoading(false)
    }
  }, [workspacePath, repo.root])

  useEffect(() => {
    if (tab !== 'history') return
    void loadHistory()
    return () => { historySeqRef.current += 1 }
  }, [tab, loadHistory, revision])

  useEffect(() => {
    if (tab !== 'history' || !selectedCommitHash) {
      setCommitDetail(null)
      return
    }
    let live = true
    setCommitDetailLoading(true)
    void workspaceGitApi.commit(workspacePath, repo.root, selectedCommitHash)
      .then(detail => {
        if (!live) return
        setCommitDetail(detail)
        setSelectedHistoryFile(detail.files[0]?.path || '')
      })
      .catch(() => {
        if (live) setCommitDetail(null)
      })
      .finally(() => {
        if (live) setCommitDetailLoading(false)
      })
    return () => { live = false }
  }, [tab, selectedCommitHash, workspacePath, repo.root, revision])

  const refreshAll = () => {
    setError('')
    onRefresh()
    setRevision(v => v + 1)
  }

  const handleSave = async () => {
    if (busy || files.length === 0) return
    setBusy('save')
    setError('')
    setNotice('')
    try {
      const autoSync = Boolean(status.backup_repo && !status.backup_paused && status.github_connected)
      const result = await workspaceGitApi.versionHistorySave(workspacePath, {
        message: saveNote.trim() || undefined,
        sync: autoSync,
      })
      if (result.version_history) onStatusChange(result.version_history)
      setSaveOpen(false)
      setSaveNote('')
      if (result.backup_synced) {
        setNotice('Version saved and backed up online.')
      } else if (result.backup_note) {
        setNotice('Version saved locally. Online backup is waiting to sync.')
      } else {
        setNotice('Version saved locally.')
      }
      setTab('history')
      refreshAll()
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy('')
    }
  }

  const handleUndoFile = async (filePath: string) => {
    if (busy) return
    setBusy(`undo:${filePath}`)
    setError('')
    setNotice('')
    try {
      await workspaceGitApi.versionHistoryUndoFile(workspacePath, filePath)
      setNotice(`Restored ${filePath} to your last saved version.`)
      refreshAll()
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy('')
    }
  }

  const handleRestore = async (hash: string, file?: string) => {
    if (busy) return
    setBusy(file ? `restore:${file}` : `restore:${hash}`)
    setError('')
    setNotice('')
    try {
      const result = await workspaceGitApi.versionHistoryRestore(workspacePath, hash, file)
      if (result.version_history) onStatusChange(result.version_history)
      setConfirmRestoreHash('')
      setNotice(
        file
          ? `Restored ${file}. Your previous version was saved automatically so you can undo anytime.`
          : 'Restored entire version. Your previous files were saved automatically so you can undo anytime.',
      )
      refreshAll()
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy('')
    }
  }

  const handleToggleAutoSave = async () => {
    if (busy) return
    setBusy('autosave')
    setError('')
    try {
      const result = await workspaceGitApi.versionHistorySettings(workspacePath, { auto_save: !status.auto_save })
      if (result.version_history) onStatusChange(result.version_history)
      setNotice(!status.auto_save ? 'Auto-save after agent edits is now on.' : 'Auto-save paused.')
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy('')
    }
  }

  const handleSwitchToGit = async () => {
    if (busy) return
    setBusy('mode')
    setError('')
    try {
      const result = await workspaceGitApi.versionHistorySettings(workspacePath, { mode: 'git' })
      if (result.version_history) onStatusChange(result.version_history)
      await onSwitchToDeveloperMode?.()
      onRefresh()
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy('')
    }
  }

  const handleEnableBackup = async () => {
    if (busy) return
    setBusy('backup-enable')
    setError('')
    setNotice('')
    try {
      const result = await workspaceGitApi.versionHistoryBackupEnable(workspacePath)
      if (result.version_history) onStatusChange(result.version_history)
      setNotice('Private online backup is on and up to date.')
      refreshAll()
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy('')
    }
  }

  const handleSyncBackup = async () => {
    if (busy) return
    setBusy('backup-sync')
    setError('')
    setNotice('')
    try {
      const result = await workspaceGitApi.versionHistoryBackupSync(workspacePath, files.length > 0)
      if (result.version_history) onStatusChange(result.version_history)
      setNotice('All saved versions backed up to your private repository.')
      refreshAll()
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy('')
    }
  }

  const handleTogglePauseBackup = async () => {
    if (busy) return
    setBusy('backup-pause')
    setError('')
    try {
      const result = await workspaceGitApi.versionHistorySettings(workspacePath, { backup_paused: !status.backup_paused })
      if (result.version_history) onStatusChange(result.version_history)
      setNotice(!status.backup_paused ? 'Online backup paused. Local backup & history continues.' : 'Online backup resumed.')
    } catch (cause) {
      setError(gitActionError(cause))
    } finally {
      setBusy('')
    }
  }

  const backupPending = status.backup_pending ?? 0
  const backupButtonLabel = !status.backup_repo
    ? 'Online backup'
    : status.backup_paused
      ? 'Backup paused'
      : backupPending > 0
        ? `Backup (${backupPending} waiting)`
        : 'Backed up'

  const toolbar = (
    <div
      data-testid="version-history-toolbar"
      className="flex flex-wrap items-center gap-1.5 border-b border-border bg-card px-2.5 py-1.5 text-xs"
    >
      <div role="group" aria-label="Backup and history view" className="inline-flex rounded-md border border-border bg-muted/40 p-0.5 text-[11px]">
        <button
          type="button"
          aria-pressed={tab === 'unsaved'}
          onClick={() => setTab('unsaved')}
          className={`rounded px-2 py-0.5 transition-colors ${tab === 'unsaved' ? 'bg-background font-medium text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
        >
          Unsaved ({files.length})
        </button>
        <button
          type="button"
          aria-pressed={tab === 'history'}
          onClick={() => setTab('history')}
          className={`rounded px-2 py-0.5 transition-colors ${tab === 'history' ? 'bg-background font-medium text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
        >
          History ({Math.max(status.version_count, commits.length)})
        </button>
        <button
          type="button"
          aria-pressed={tab === 'chat'}
          onClick={() => setTab('chat')}
          className={`rounded px-2 py-0.5 transition-colors ${tab === 'chat' ? 'bg-background font-medium text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
        >
          This chat
        </button>
      </div>

      {status.can_write && (
        <button
          type="button"
          data-testid="vh-save-version-button"
          disabled={files.length === 0 || Boolean(busy)}
          onClick={() => { setSaveOpen(open => !open); setTab('unsaved') }}
          className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-45"
        >
          <Save className="h-3 w-3" aria-hidden="true" />
          Save version
        </button>
      )}

      <button
        type="button"
        data-testid="vh-backup-tab-button"
        aria-pressed={tab === 'backup'}
        onClick={() => setTab('backup')}
        className={`inline-flex items-center gap-1 rounded-md border px-2 py-1 text-[11px] font-medium transition-colors ${
          tab === 'backup'
            ? 'border-primary/40 bg-primary/10 text-primary'
            : status.backup_repo && !status.backup_paused && backupPending === 0
              ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
              : 'border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
        }`}
      >
        {status.backup_paused ? <CloudOff className="h-3 w-3" aria-hidden="true" /> : <Cloud className="h-3 w-3" aria-hidden="true" />}
        {backupButtonLabel}
      </button>

      <div className="ml-auto flex items-center gap-1">
        {status.can_write && (
          <button
            type="button"
            data-testid="vh-settings-button"
            aria-expanded={settingsOpen}
            onClick={() => setSettingsOpen(open => !open)}
            className={`inline-flex items-center gap-1 rounded px-1.5 py-1 text-[11px] transition-colors ${
              settingsOpen ? 'bg-muted text-foreground' : 'text-muted-foreground hover:bg-muted hover:text-foreground'
            }`}
          >
            <Settings2 className="h-3 w-3" aria-hidden="true" />
            Settings
          </button>
        )}
        <button type="button" aria-label="Refresh backup and history" title="Refresh" onClick={refreshAll} className={iconButton}>
          <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
        </button>
      </div>
    </div>
  )

  if (tab === 'chat') {
    return <>{renderChat(toolbar)}</>
  }

  const railToggle = (
    <button
      type="button"
      aria-label="Toggle list"
      aria-pressed={railOpen}
      title={railOpen ? 'Hide list' : 'Show list'}
      onClick={() => setRailOpen(open => !open)}
      className={`${iconButton} shrink-0 ${railOpen ? 'bg-muted/70 text-foreground' : ''}`}
    >
      <PanelLeft className="h-3.5 w-3.5" aria-hidden="true" />
    </button>
  )

  const activeCommit = commits.find(c => c.hash === selectedCommitHash) ?? commits[0]
  const activeHistoryFile = commitDetail?.files.find(f => f.path === selectedHistoryFile) ?? commitDetail?.files[0]

  return (
    <section className="flex h-full min-h-0 flex-col bg-background" aria-label="Backup & history">
      {toolbar}

      {saveOpen && (
        <div data-testid="vh-save-drawer" className="mx-2.5 mt-2 rounded-lg border border-primary/30 bg-primary/5 p-2.5 text-xs">
          <p className="mb-1.5 font-medium">
            Save a restore point for {files.length} updated {files.length === 1 ? 'file' : 'files'}
          </p>
          <div className="flex flex-wrap items-center gap-1.5">
            <input
              type="text"
              aria-label="Version note"
              value={saveNote}
              onChange={event => setSaveNote(event.target.value)}
              onKeyDown={event => {
                if (event.key === 'Enter') {
                  event.preventDefault()
                  void handleSave()
                }
              }}
              placeholder="Optional note (e.g. Before sending to client)"
              className="min-w-44 flex-1 rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            />
            <button
              type="button"
              disabled={busy === 'save'}
              onClick={() => void handleSave()}
              className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              {busy === 'save' ? 'Saving…' : 'Save now'}
            </button>
            <button
              type="button"
              onClick={() => setSaveOpen(false)}
              className="rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted"
            >
              Cancel
            </button>
          </div>
        </div>
      )}

      {settingsOpen && (
        <div data-testid="vh-settings-drawer" className="mx-2.5 mt-2 space-y-2 rounded-lg border border-border bg-card p-2.5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div>
              <p className="font-medium">Auto-save after agent edits</p>
              <p className="text-[11px] text-muted-foreground">Automatically creates a restore point whenever an agent finishes editing files.</p>
            </div>
            <button
              type="button"
              disabled={busy === 'autosave'}
              onClick={() => void handleToggleAutoSave()}
              className={`rounded-md border px-2.5 py-1 text-[11px] font-medium ${
                status.auto_save
                  ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
                  : 'border-border bg-background text-muted-foreground hover:bg-muted'
              }`}
            >
              {status.auto_save ? 'On' : 'Off'}
            </button>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-2">
            <div>
              <p className="font-medium">Developer tools</p>
              <p className="text-[11px] text-muted-foreground">Need branches, commits, or pull requests? Same underlying history, zero migration.</p>
            </div>
            <button
              type="button"
              data-testid="vh-switch-git-button"
              disabled={busy === 'mode'}
              onClick={() => void handleSwitchToGit()}
              className="rounded-md border border-border bg-background px-2.5 py-1 text-[11px] font-medium hover:bg-muted"
            >
              {busy === 'mode' ? 'Switching…' : 'Switch to full Git view'}
            </button>
          </div>
        </div>
      )}

      {notice && (
        <p role="status" className="border-b border-border bg-emerald-500/10 px-3 py-1.5 text-xs text-emerald-700 dark:text-emerald-400">
          {notice}
        </p>
      )}
      {error && (
        <p role="alert" className="border-b border-border bg-destructive/10 px-3 py-1.5 text-xs text-destructive">
          {error}
        </p>
      )}

      {tab === 'backup' && (
        <div data-testid="vh-backup-panel" className="flex-1 overflow-auto p-3">
          <div className="max-w-xl space-y-3 rounded-xl border border-border bg-card p-4 text-xs">
            <div className="flex flex-wrap items-center gap-2">
              <ShieldCheck className="h-4 w-4 text-primary" aria-hidden="true" />
              <h3 className="text-sm font-semibold">Online backup (Private)</h3>
              <span className={`rounded-full px-2 py-0.5 text-[10.5px] font-medium ${
                !status.backup_repo
                  ? 'bg-muted text-muted-foreground'
                  : status.backup_paused
                    ? 'bg-amber-500/15 text-amber-700 dark:text-amber-400'
                    : backupPending > 0
                      ? 'bg-amber-500/15 text-amber-700 dark:text-amber-400'
                      : 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-400'
              }`}>
                {!status.backup_repo
                  ? 'Off'
                  : status.backup_paused
                    ? 'Paused'
                    : backupPending > 0
                      ? `${backupPending} ${backupPending === 1 ? 'version' : 'versions'} waiting`
                      : 'Up to date'}
              </span>
            </div>

            {status.backup_repo ? (
              <p className="text-muted-foreground">
                Your saved versions are backed up privately to{' '}
                <a
                  href={`https://github.com/${status.backup_repo}`}
                  target="_blank"
                  rel="noopener noreferrer"
                  data-testid="vh-backup-repo-link"
                  title={`Open ${status.backup_repo} on GitHub`}
                  className="inline-flex items-center gap-1 rounded bg-muted px-1 py-0.5 font-mono text-primary hover:underline"
                >
                  <span>{status.backup_repo}</span>
                  <ExternalLink className="h-3 w-3 shrink-0" aria-hidden="true" />
                </a>{' '}
                (Private)
                {status.last_backup_at ? ` · last backed up ${formatRelativeSeconds(status.last_backup_at, { style: 'long' })}` : ''}.
              </p>
            ) : (
              <p className="text-muted-foreground">
                Keep a private copy of your saved versions off this computer using your connected GitHub account. Only you can view it unless you choose to share it.
              </p>
            )}

            {!status.github_connected ? (
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  onClick={() => openProjectIntegrations('github', sessionId)}
                  className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90"
                >
                  Connect GitHub
                </button>
                <span className="text-[11px] text-muted-foreground">Connect GitHub once to create a private backup repository automatically.</span>
              </div>
            ) : status.backup_repo ? (
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  data-testid="vh-backup-sync-button"
                  disabled={Boolean(busy)}
                  onClick={() => void handleSyncBackup()}
                  className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  {busy === 'backup-sync' ? 'Backing up…' : files.length > 0 ? 'Save & back up now' : 'Back up now'}
                </button>
                <button
                  type="button"
                  disabled={Boolean(busy)}
                  onClick={() => void handleTogglePauseBackup()}
                  className="rounded-md border border-border bg-background px-3 py-1.5 text-xs font-medium hover:bg-muted disabled:opacity-50"
                >
                  {status.backup_paused ? 'Resume online backup' : 'Pause online backup'}
                </button>
              </div>
            ) : (
              <div className="flex flex-wrap items-center gap-2">
                <button
                  type="button"
                  data-testid="vh-backup-enable-button"
                  disabled={Boolean(busy) || !status.can_write}
                  onClick={() => void handleEnableBackup()}
                  className="rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  {busy === 'backup-enable' ? 'Creating private backup…' : 'Turn on private online backup'}
                </button>
                {status.github_login && (
                  <span className="text-[11px] text-muted-foreground">Using connected account @{status.github_login}</span>
                )}
              </div>
            )}

            <ul className="list-disc space-y-1 pl-4 text-[11px] text-muted-foreground">
              <li>Created as a <strong>Private</strong> repository — only you have access.</li>
              <li>Automatically excludes secrets (<code>.env</code>), temporary files, and files larger than 25 MB.</li>
            </ul>
          </div>
        </div>
      )}

      {tab === 'unsaved' && (
        files.length === 0 ? (
          <div className="flex-1 overflow-auto p-4">
            <div className="max-w-md space-y-2 rounded-xl border border-border bg-card p-4 text-xs">
              <div className="flex items-center gap-2">
                <h3 className="text-sm font-semibold">All changes saved</h3>
                <span className="rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10.5px] font-medium text-emerald-700 dark:text-emerald-400">Up to date</span>
              </div>
              <p className="text-muted-foreground">
                Everything in <strong>{folderLabel}</strong> matches your latest saved version. Open History to browse or restore earlier versions.
              </p>
              <button
                type="button"
                onClick={() => setTab('history')}
                className="inline-flex items-center gap-1.5 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium hover:bg-muted"
              >
                <History className="h-3.5 w-3.5" aria-hidden="true" />
                View History ({status.version_count})
              </button>
            </div>
          </div>
        ) : (
          <div className="flex min-h-0 flex-1 flex-col overflow-hidden md:flex-row">
            {railOpen && (
              <aside aria-label="Unsaved files" className="max-h-44 shrink-0 overflow-auto border-b border-border bg-muted/20 p-1.5 md:max-h-none md:w-56 md:border-b-0 md:border-r">
                <div className="grid gap-0.5">
                  {files.map(file => {
                    const active = currentFile?.path === file.path
                    const { name, dir } = splitPath(file.path)
                    return (
                      <button
                        type="button"
                        key={file.path}
                        aria-pressed={active}
                        onClick={() => setSelectedFile(file.path)}
                        className={`flex items-center gap-1.5 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-muted/60 ${active ? 'bg-muted font-medium text-foreground' : 'text-foreground/90'}`}
                      >
                        <span className="min-w-0 flex-1">
                          <span className="block truncate">{name}</span>
                          {dir && <span className="block truncate text-[10px] font-normal text-muted-foreground">{dir}</span>}
                        </span>
                        <span className="shrink-0 text-[10px] text-muted-foreground">{statusWord(file.status)}</span>
                      </button>
                    )
                  })}
                </div>
              </aside>
            )}
            <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
              {currentFile && (
                <>
                  <div className="flex flex-wrap items-center gap-2 border-b border-border bg-muted/20 px-2.5 py-1.5 text-xs">
                    {railToggle}
                    <span className="min-w-0 flex-1 truncate font-medium">{currentFile.path}</span>
                    {status.can_write && !currentFile.path.endsWith('/') && (
                      <button
                        type="button"
                        disabled={Boolean(busy)}
                        onClick={() => void handleUndoFile(currentFile.path)}
                        className="inline-flex items-center gap-1 rounded border border-destructive/40 px-2 py-0.5 text-[11px] font-medium text-destructive hover:bg-destructive/10 disabled:opacity-50"
                      >
                        <RotateCcw className="h-3 w-3" aria-hidden="true" />
                        {busy === `undo:${currentFile.path}` ? 'Undoing…' : 'Undo changes to file'}
                      </button>
                    )}
                  </div>
                  <div className="min-h-0 flex-1 overflow-hidden">
                    {!currentFile.path.endsWith('/') ? (
                      <ReplyFileViewer
                        key={`vh-unsaved:${currentFile.path}:${revision}`}
                        embedded
                        diffSource={{
                          load: () => workspaceGitApi.diff(workspacePath, repo.root, currentFile.path),
                          lineContext: ({ side, line }) => `In ${currentFile.path}, ${side} line ${line} (unsaved changes):`,
                        }}
                        scopeLabel="Unsaved changes"
                        repoRoot={repo.root}
                        tabId={tabId}
                        onBack={onBrowse}
                        selection={{ reference: { workspacePath, sessionId, snapshotId: '' }, change: { path: currentFile.path, status: statusWord(currentFile.status) } }}
                      />
                    ) : (
                      <p className="p-3 text-xs text-muted-foreground">New folder {currentFile.path}. Save a version to track the files inside it.</p>
                    )}
                  </div>
                </>
              )}
            </div>
          </div>
        )
      )}

      {tab === 'history' && (
        <div data-testid="vh-history-panel" className="flex min-h-0 flex-1 flex-col overflow-hidden md:flex-row">
          {railOpen && (
            <aside aria-label="Saved versions" className="max-h-48 shrink-0 overflow-auto border-b border-border bg-muted/20 p-1.5 md:max-h-none md:w-60 md:border-b-0 md:border-r">
              {commitsLoading && commits.length === 0 ? (
                <p className="p-2 text-xs text-muted-foreground">Loading saved versions…</p>
              ) : commits.length === 0 ? (
                <p className="p-2 text-xs text-muted-foreground">No saved versions yet.</p>
              ) : (
                <div className="grid gap-1">
                  {commits.map(commit => {
                    const active = activeCommit?.hash === commit.hash
                    return (
                      <button
                        type="button"
                        key={commit.hash}
                        aria-pressed={active}
                        onClick={() => { setSelectedCommitHash(commit.hash); setConfirmRestoreHash('') }}
                        className={`rounded-md border px-2 py-1.5 text-left text-xs transition-colors ${
                          active
                            ? 'border-border bg-background font-medium text-foreground shadow-sm'
                            : 'border-transparent text-foreground/90 hover:bg-muted/60'
                        }`}
                      >
                        <span className="block truncate">{formatHistorySubject(commit.subject)}</span>
                        <span className="block truncate text-[10.5px] font-normal text-muted-foreground">
                          {formatCommitWhen(commit.date)}
                        </span>
                      </button>
                    )
                  })}
                </div>
              )}
            </aside>
          )}

          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
            {activeCommit ? (
              <>
                <div className="flex flex-wrap items-center gap-1.5 border-b border-border bg-muted/20 px-2.5 py-1.5 text-xs">
                  {railToggle}
                  <span className="min-w-0 flex-1 truncate font-medium">{formatHistorySubject(activeCommit.subject)}</span>
                  <span className="rounded-full bg-muted px-2 py-0.5 text-[10.5px] text-muted-foreground">{formatCommitWhen(activeCommit.date)}</span>
                  {status.can_write && activeHistoryFile && (
                    <button
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => void handleRestore(activeCommit.hash, activeHistoryFile.path)}
                      className="rounded border border-border bg-background px-2 py-0.5 text-[11px] font-medium hover:bg-muted disabled:opacity-50"
                    >
                      Restore {splitPath(activeHistoryFile.path).name}
                    </button>
                  )}
                  {status.can_write && (
                    <button
                      type="button"
                      data-testid="vh-restore-version-button"
                      disabled={Boolean(busy)}
                      onClick={() => setConfirmRestoreHash(activeCommit.hash)}
                      className="rounded border border-primary/35 bg-primary/10 px-2 py-0.5 text-[11px] font-medium text-primary hover:bg-primary/15 disabled:opacity-50"
                    >
                      Restore entire version
                    </button>
                  )}
                </div>

                {confirmRestoreHash === activeCommit.hash && (
                  <div data-testid="vh-restore-confirm" className="mx-2.5 mt-2 rounded-lg border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs">
                    <p className="font-medium">Restore all files to “{formatHistorySubject(activeCommit.subject)}”?</p>
                    <p className="mt-0.5 text-[11px] text-muted-foreground">
                      We’ll save your current files as a new restore point first, so you can undo this restore anytime.
                    </p>
                    <div className="mt-2 flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        data-testid="vh-confirm-restore-button"
                        disabled={Boolean(busy)}
                        onClick={() => void handleRestore(activeCommit.hash)}
                        className="rounded-md bg-primary px-2.5 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                      >
                        {busy ? 'Restoring…' : 'Save current & restore'}
                      </button>
                      <button
                        type="button"
                        onClick={() => setConfirmRestoreHash('')}
                        className="rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted"
                      >
                        Cancel
                      </button>
                    </div>
                  </div>
                )}

                {commitDetailLoading ? (
                  <p className="p-3 text-xs text-muted-foreground">Loading version details…</p>
                ) : !commitDetail || commitDetail.files.length === 0 ? (
                  <p className="p-3 text-xs text-muted-foreground">Baseline snapshot (no file changes recorded in this version).</p>
                ) : (
                  <>
                    <div className="flex flex-wrap items-center gap-1 border-b border-border px-2.5 py-1 text-[11px]">
                      {commitDetail.files.map(file => (
                        <button
                          type="button"
                          key={file.path}
                          aria-pressed={activeHistoryFile?.path === file.path}
                          onClick={() => setSelectedHistoryFile(file.path)}
                          className={`rounded px-2 py-0.5 transition-colors ${
                            activeHistoryFile?.path === file.path
                              ? 'bg-muted font-medium text-foreground'
                              : 'text-muted-foreground hover:bg-muted/50 hover:text-foreground'
                          }`}
                        >
                          {splitPath(file.path).name}
                        </button>
                      ))}
                    </div>
                    {activeHistoryFile && (
                      <div className="min-h-0 flex-1 overflow-hidden">
                        <ReplyFileViewer
                          key={`vh-hist:${commitDetail.hash}:${activeHistoryFile.path}`}
                          embedded
                          diffSource={{
                            load: () => workspaceGitApi.branchDiff(workspacePath, repo.root, activeHistoryFile.path, commitDetail.parent, commitDetail.hash),
                            lineContext: ({ side, line }) => `In ${activeHistoryFile.path}, ${side} line ${line} (version "${commitDetail.subject}"):`,
                          }}
                          scopeLabel={commitDetail.subject}
                          repoRoot={repo.root}
                          tabId={tabId}
                          onBack={onBrowse}
                          selection={{ reference: { workspacePath, sessionId, snapshotId: '' }, change: { path: activeHistoryFile.path, status: activeHistoryFile.status, binary: activeHistoryFile.binary } }}
                        />
                      </div>
                    )}
                  </>
                )}
              </>
            ) : (
              <p className="p-3 text-xs text-muted-foreground">Choose a saved version on the left to inspect or restore it.</p>
            )}
          </div>
        </div>
      )}
    </section>
  )
}
