import { useCallback, useEffect, useState } from 'react'
import { AlertTriangle, Cloud, Folder, GitBranch, Info, Laptop, Loader2, Server, X } from 'lucide-react'
import ModalPortal from '../../components/ui/ModalPortal'
import { Input } from '../../components/ui/Input'
import { agentApi } from '../../services/api'
import { remoteProjectConnection } from '../../utils/remoteSessions'
import type { WorkSession } from './workSessions'

export type DeleteProjectPlaceKind = 'mac' | 'ssh' | 'online'

export interface DeleteProjectInfo {
  folder_backed: boolean
  folder_path?: string
  can_delete_folder: boolean
  trash_supported: boolean
  protected_reason?: string
  file_count?: number
  file_count_capped?: boolean
  is_git_repo?: boolean
  uncommitted_count?: number
  active_turn?: boolean
  blocking_workflows?: string[]
  workflow_check_failed?: boolean
}

export interface DeleteProjectDialogProps {
  project: WorkSession | null
  noun: string
  hasIdentity: boolean
  placeLabel: string
  placeKind: DeleteProjectPlaceKind
  isDeleting: boolean
  error: string | null
  onClearError: () => void
  onClose: () => void
  onConfirm: (options: { deleteFolder: boolean; info: DeleteProjectInfo | null }) => void
  onStopActiveTurn?: (project: WorkSession) => Promise<void>
}

function fallbackDeleteInfo(project: WorkSession): DeleteProjectInfo {
  const folderBacked = Boolean(project.filesPath && project.filesPath !== project.workspacePath)
  return {
    folder_backed: folderBacked,
    can_delete_folder: false,
    trash_supported: false,
  }
}

function formatFileCount(info: DeleteProjectInfo): string {
  const count = info.file_count ?? 0
  if (count <= 0) return 'its files'
  if (info.file_count_capped) return `${count}+ files`
  return count === 1 ? '1 file' : `${count} files`
}

export default function DeleteProjectDialog({
  project,
  noun,
  hasIdentity,
  placeLabel,
  placeKind,
  isDeleting,
  error,
  onClearError,
  onClose,
  onConfirm,
  onStopActiveTurn,
}: DeleteProjectDialogProps) {
  const [info, setInfo] = useState<DeleteProjectInfo | null>(null)
  const [loadingInfo, setLoadingInfo] = useState(false)
  const [deleteMode, setDeleteMode] = useState<'keep' | 'delete'>('keep')
  const [typed, setTyped] = useState('')
  const [copied, setCopied] = useState(false)
  const [stoppingTurn, setStoppingTurn] = useState(false)

  const loadInfo = useCallback(async (target: WorkSession) => {
    setLoadingInfo(true)
    try {
      const connection = target.connectionId || remoteProjectConnection(target.id)
      const data = await agentApi.getAgentProfileProjectDeleteInfo(target.product, target.id, connection)
      setInfo(data)
    } catch {
      setInfo(fallbackDeleteInfo(target))
    } finally {
      setLoadingInfo(false)
    }
  }, [])

  useEffect(() => {
    if (!project) {
      setInfo(null)
      setTyped('')
      setDeleteMode('keep')
      setCopied(false)
      setStoppingTurn(false)
      return
    }
    setTyped('')
    setDeleteMode('keep')
    setCopied(false)
    setStoppingTurn(false)
    void loadInfo(project)
  }, [project, loadInfo])

  useEffect(() => {
    if (!project) return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !isDeleting) {
        event.preventDefault()
        onClose()
      }
    }
    document.addEventListener('keydown', handleKeyDown)
    return () => document.removeEventListener('keydown', handleKeyDown)
  }, [project, isDeleting, onClose])

  if (!project) return null

  const effectiveInfo = info ?? fallbackDeleteInfo(project)
  const blockingWorkflows = effectiveInfo.blocking_workflows ?? []
  const isBlocked = Boolean(effectiveInfo.active_turn || blockingWorkflows.length > 0)
  const canChooseDeleteFolder = effectiveInfo.folder_backed && effectiveInfo.can_delete_folder
  const wantsDeleteFolder = canChooseDeleteFolder && deleteMode === 'delete'
  const matches = typed === project.title
  const hasMismatch = typed.length > 0 && !matches
  const canSubmit = !loadingInfo && !isBlocked && !isDeleting && matches

  const placeIcon = placeKind === 'ssh'
    ? <Server className="h-3 w-3 shrink-0" aria-hidden="true" />
    : placeKind === 'online'
      ? <Cloud className="h-3 w-3 shrink-0" aria-hidden="true" />
      : <Laptop className="h-3 w-3 shrink-0" aria-hidden="true" />

  const confirmLabel = (() => {
    if (isDeleting) {
      return wantsDeleteFolder ? `Deleting ${noun.toLowerCase()} & files…` : `Deleting ${noun.toLowerCase()}…`
    }
    if (!effectiveInfo.folder_backed) return `Delete ${noun.toLowerCase()}`
    if (wantsDeleteFolder) {
      return effectiveInfo.trash_supported
        ? `Delete ${noun.toLowerCase()} & trash folder`
        : `Delete ${noun.toLowerCase()} & files`
    }
    return `Remove ${noun.toLowerCase()}`
  })()

  const handleCopyName = () => {
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(project.title).then(() => {
        setCopied(true)
        window.setTimeout(() => setCopied(false), 1500)
      }).catch(() => { /* clipboard may be blocked in non-secure contexts */ })
    }
  }

  const handleStopTurn = async () => {
    if (!onStopActiveTurn || stoppingTurn) return
    setStoppingTurn(true)
    try {
      await onStopActiveTurn(project)
      await loadInfo(project)
    } finally {
      setStoppingTurn(false)
    }
  }

  const submit = () => {
    if (!canSubmit) return
    onConfirm({ deleteFolder: wantsDeleteFolder, info: effectiveInfo })
  }

  return (
    <ModalPortal>
      <div
        className="fixed inset-0 z-[10000] flex items-center justify-center overflow-y-auto bg-overlay/50 p-4"
        onMouseDown={event => {
          if (event.target === event.currentTarget && !isDeleting) onClose()
        }}
      >
        <div
          data-theme-surface="dialog"
          data-testid="delete-project-dialog"
          role="dialog"
          aria-modal="true"
          aria-labelledby="delete-project-dialog-title"
          className="my-auto w-full max-w-[468px] overflow-hidden rounded-xl border border-border bg-surface-panel shadow-xl"
        >
          {/* Header */}
          <div className="flex items-center justify-between gap-3 border-b border-border px-5 py-4">
            <div className="flex min-w-0 items-center gap-2.5">
              <AlertTriangle className="h-5 w-5 shrink-0 text-destructive" aria-hidden="true" />
              <h3 id="delete-project-dialog-title" className="text-[15px] font-semibold text-foreground">
                Delete {noun}
              </h3>
            </div>
            <button
              type="button"
              onClick={onClose}
              disabled={isDeleting}
              aria-label="Close"
              className="inline-flex h-7 w-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-45"
            >
              <X className="h-4 w-4" aria-hidden="true" />
            </button>
          </div>

          {/* Body */}
          <div className="flex flex-col gap-3.5 px-5 py-4">
            {/* Project target card */}
            <div className="flex flex-col gap-1.5 rounded-lg border border-border bg-muted/60 px-3 py-2.5">
              <div className="flex flex-wrap items-start justify-between gap-2">
                <span className="min-w-0 flex-1 break-words text-sm font-semibold text-foreground">
                  {project.title}
                </span>
                <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border border-border bg-card px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
                  {placeIcon}
                  <span>{placeLabel}</span>
                </span>
              </div>
              {loadingInfo ? (
                <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                  <Loader2 className="h-3.5 w-3.5 animate-spin shrink-0" aria-hidden="true" />
                  <span>Checking project folder and status…</span>
                </div>
              ) : effectiveInfo.folder_backed && effectiveInfo.folder_path ? (
                <div className="flex items-start gap-1.5 break-all font-mono text-[11.5px] leading-4 text-muted-foreground" data-testid="delete-project-folder-path">
                  <Folder className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                  <span>{effectiveInfo.folder_path}</span>
                </div>
              ) : (
                <div className="flex items-start gap-1.5 font-mono text-[11.5px] leading-4 text-muted-foreground">
                  <Cloud className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                  <span>{effectiveInfo.folder_backed ? 'Local project folder' : 'Managed inside AgentWorks server storage'}</span>
                </div>
              )}
            </div>

            {/* Blockers */}
            {!loadingInfo && effectiveInfo.active_turn && (
              <div className="flex items-start gap-2.5 rounded-lg border border-warning/35 bg-warning/10 px-3 py-2.5 text-xs leading-relaxed text-foreground" role="alert" data-testid="delete-project-blocked-turn">
                <Info className="mt-0.5 h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
                <div className="min-w-0 flex-1">
                  <div className="font-semibold">An agent is still working</div>
                  <p className="mt-0.5 text-muted-foreground">
                    Stop the active turn in <strong className="text-foreground">{project.title}</strong> before deleting it.
                  </p>
                  {onStopActiveTurn && (
                    <button
                      type="button"
                      onClick={() => { void handleStopTurn() }}
                      disabled={stoppingTurn}
                      className="mt-2 inline-flex items-center gap-1.5 rounded-md border border-border bg-card px-2.5 py-1 text-xs font-medium text-foreground transition-colors hover:bg-muted disabled:opacity-50"
                    >
                      {stoppingTurn && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                      <span>{stoppingTurn ? 'Stopping…' : 'Stop active turn'}</span>
                    </button>
                  )}
                </div>
              </div>
            )}

            {!loadingInfo && blockingWorkflows.length > 0 && (
              <div className="flex items-start gap-2.5 rounded-lg border border-warning/35 bg-warning/10 px-3 py-2.5 text-xs leading-relaxed text-foreground" role="alert" data-testid="delete-project-blocked-workflows">
                <Info className="mt-0.5 h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
                <div className="min-w-0 flex-1">
                  <div className="font-semibold">
                    Used by {blockingWorkflows.length === 1 ? '1 workflow' : `${blockingWorkflows.length} workflows`}
                  </div>
                  <p className="mt-0.5 text-muted-foreground">
                    Remove <strong className="text-foreground">{project.title}</strong> from{' '}
                    <strong className="text-foreground">{blockingWorkflows.join(', ')}</strong> before deleting it.
                  </p>
                </div>
              </div>
            )}

            {/* Inline delete error */}
            {error && (
              <div className="flex items-start gap-2.5 rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2.5 text-xs leading-relaxed text-foreground" role="alert" data-testid="delete-project-error">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-destructive" aria-hidden="true" />
                <div className="min-w-0 flex-1">
                  <div className="font-semibold text-destructive">Delete failed</div>
                  <p className="mt-0.5 break-words">{error}</p>
                </div>
              </div>
            )}

            {/* File handling section */}
            {!loadingInfo && !isBlocked && (
              effectiveInfo.folder_backed ? (
                <div className="flex flex-col gap-2" role="radiogroup" aria-label="What happens to your files">
                  <div className="text-xs font-semibold text-foreground">What should happen to your files?</div>

                  <label
                    className={`flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 transition-colors ${
                      deleteMode === 'keep'
                        ? 'border-primary bg-primary/5'
                        : 'border-border bg-card hover:bg-muted/45'
                    }`}
                  >
                    <input
                      type="radio"
                      name="delete-project-files"
                      value="keep"
                      checked={deleteMode === 'keep'}
                      disabled={isDeleting}
                      onChange={() => { setDeleteMode('keep'); onClearError() }}
                      className="mt-0.5 shrink-0 accent-primary"
                    />
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5 text-[13px] font-semibold text-foreground">
                        <span>Remove from AgentWorks only</span>
                        <span className="rounded-full bg-success/15 px-1.5 py-0.5 text-[10.5px] font-semibold text-success">
                          Keeps files
                        </span>
                      </div>
                      <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                        Your folder and {formatFileCount(effectiveInfo)} stay untouched on {placeLabel}. Removes only AgentWorks setup (<code className="font-mono text-[11px]">.agentworks</code>), chat history, {hasIdentity ? 'schedules, bots, ' : ''}dashboards, and database.
                      </p>
                    </div>
                  </label>

                  <label
                    className={`flex items-start gap-2.5 rounded-lg border px-3 py-2.5 transition-colors ${
                      !canChooseDeleteFolder
                        ? 'cursor-not-allowed border-border bg-muted/40 opacity-65'
                        : deleteMode === 'delete'
                          ? 'cursor-pointer border-destructive bg-destructive/10'
                          : 'cursor-pointer border-border bg-card hover:bg-muted/45'
                    }`}
                  >
                    <input
                      type="radio"
                      name="delete-project-files"
                      value="delete"
                      checked={wantsDeleteFolder}
                      disabled={isDeleting || !canChooseDeleteFolder}
                      onChange={() => { setDeleteMode('delete'); onClearError() }}
                      className="mt-0.5 shrink-0 accent-destructive"
                    />
                    <div className="min-w-0 flex-1">
                      <div className={`flex flex-wrap items-center gap-1.5 text-[13px] font-semibold ${wantsDeleteFolder ? 'text-destructive' : 'text-foreground'}`}>
                        <span>
                          {effectiveInfo.trash_supported
                            ? 'Also move folder and files to Trash'
                            : 'Also delete folder and files'}
                        </span>
                        {canChooseDeleteFolder && (
                          <span className="rounded-full bg-destructive/15 px-1.5 py-0.5 text-[10.5px] font-semibold text-destructive">
                            {effectiveInfo.trash_supported ? 'Moves to Trash' : 'Permanent'}
                          </span>
                        )}
                      </div>
                      <p className="mt-0.5 break-words text-xs leading-relaxed text-muted-foreground">
                        {!canChooseDeleteFolder
                          ? (effectiveInfo.protected_reason || 'Folder deletion is unavailable for this project. AgentWorks can only disconnect it and keep your files.')
                          : effectiveInfo.trash_supported
                            ? <>Moves <code className="font-mono text-[11px]">{effectiveInfo.folder_path}</code> ({formatFileCount(effectiveInfo)}) to Trash so you can recover it if needed.</>
                            : <>Permanently deletes <code className="font-mono text-[11px]">{effectiveInfo.folder_path}</code> ({formatFileCount(effectiveInfo)}) on {placeLabel}. This cannot be undone.</>}
                      </p>
                    </div>
                  </label>

                  {wantsDeleteFolder && effectiveInfo.is_git_repo && (
                    <div className="flex items-start gap-2.5 rounded-lg border border-warning/35 bg-warning/10 px-3 py-2.5 text-xs leading-relaxed text-foreground" role="alert" data-testid="delete-project-git-warning">
                      <GitBranch className="mt-0.5 h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
                      <div className="min-w-0 flex-1">
                        <div className="font-semibold">This folder is a git repository</div>
                        <p className="mt-0.5 text-muted-foreground">
                          {effectiveInfo.uncommitted_count && effectiveInfo.uncommitted_count > 0
                            ? <>It has <strong className="text-foreground">{effectiveInfo.uncommitted_count} uncommitted {effectiveInfo.uncommitted_count === 1 ? 'change' : 'changes'}</strong>. </>
                            : null}
                          {effectiveInfo.trash_supported ? 'Moving it to Trash' : 'Deleting it'} removes your local code too.
                        </p>
                      </div>
                    </div>
                  )}
                </div>
              ) : (
                <div className="flex items-start gap-2.5 rounded-lg border border-destructive/35 bg-destructive/10 px-3 py-2.5 text-xs leading-relaxed text-foreground" data-testid="delete-project-managed-warning">
                  <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-destructive" aria-hidden="true" />
                  <div className="min-w-0 flex-1">
                    <div className="font-semibold">Project files will be permanently deleted</div>
                    <p className="mt-0.5 text-muted-foreground">
                      Hosted on <strong className="text-foreground">{placeLabel}</strong> with no separate local folder. Deleting permanently removes its project files, chat history, {hasIdentity ? 'schedules, triggers, bots, ' : ''}dashboards, and database. This cannot be undone.
                    </p>
                  </div>
                </div>
              )
            )}

            {/* Confirmation input */}
            {!loadingInfo && !isBlocked && (
              <div className="flex flex-col gap-1.5">
                <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-muted-foreground">
                  <label htmlFor="delete-project-confirm-input">
                    Type{' '}
                    <span className="break-all rounded bg-muted px-1.5 py-0.5 font-mono text-[11.5px] font-semibold text-foreground">
                      {project.title}
                    </span>{' '}
                    to confirm
                  </label>
                  <button
                    type="button"
                    onClick={handleCopyName}
                    disabled={isDeleting}
                    className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-45"
                  >
                    {copied ? 'Copied' : 'Copy name'}
                  </button>
                </div>
                <Input
                  id="delete-project-confirm-input"
                  data-testid="delete-project-confirm-input"
                  value={typed}
                  onChange={event => { setTyped(event.target.value); if (error) onClearError() }}
                  onKeyDown={event => {
                    if (event.key === 'Enter' && canSubmit) {
                      event.preventDefault()
                      submit()
                    }
                  }}
                  placeholder={project.title}
                  autoComplete="off"
                  spellCheck={false}
                  autoFocus
                  disabled={isDeleting}
                  className={
                    hasMismatch
                      ? 'border-destructive focus-visible:ring-destructive/30'
                      : matches
                        ? 'border-success focus-visible:ring-success/30'
                        : undefined
                  }
                />
                <div
                  aria-live="polite"
                  data-testid="delete-project-confirm-hint"
                  className={`min-h-[17px] text-xs ${
                    hasMismatch
                      ? 'text-destructive'
                      : matches
                        ? 'text-success'
                        : 'text-muted-foreground'
                  }`}
                >
                  {hasMismatch
                    ? `Doesn’t match “${project.title}” yet — check spelling and capitalization.`
                    : matches
                      ? 'Name matches. Ready to proceed.'
                      : effectiveInfo.folder_backed && !wantsDeleteFolder
                        ? 'Your files on disk will not be touched.'
                        : 'This action cannot be undone from AgentWorks.'}
                </div>
              </div>
            )}
          </div>

          {/* Footer */}
          <div className="flex flex-col-reverse items-stretch justify-end gap-2 border-t border-border bg-muted/35 px-5 py-3 sm:flex-row sm:items-center">
            <button
              type="button"
              onClick={onClose}
              disabled={isDeleting}
              className="inline-flex items-center justify-center rounded-md border border-border bg-card px-3.5 py-1.5 text-[13px] font-medium text-foreground transition-colors hover:bg-muted disabled:opacity-45"
            >
              Cancel
            </button>
            {!isBlocked && (
              <button
                type="button"
                data-testid="delete-project-confirm-btn"
                onClick={submit}
                disabled={!canSubmit}
                className="inline-flex items-center justify-center gap-1.5 rounded-md bg-destructive px-3.5 py-1.5 text-[13px] font-medium text-destructive-foreground transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-45"
              >
                {isDeleting && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
                <span>{confirmLabel}</span>
              </button>
            )}
          </div>
        </div>
      </div>
    </ModalPortal>
  )
}
