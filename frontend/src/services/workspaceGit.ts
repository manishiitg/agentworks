import api from './api'
import type {
  ChatReviewAttribution,
  ChatReviewPoint,
  ChatReviewSummary,
  ChatSnapshotReference,
  ChatStartMessage,
  DeveloperToolsStatus,
  GitBlameLine,
  GitBranch,
  GitBranchCompare,
  GitBranchFile,
  GitChangedFile,
  GitCommit,
  GitCommitDetail,
  GitFileStatus,
  GitPullRequestRef,
  GitRepo,
  GitStash,
  PRPostComment,
  PRPostRequest,
  PRPostResult,
  ProjectWorktreeJob,
  VersionHistoryActionResult,
  VersionHistoryState,
  VersionHistoryStatus,
  WorktreeActionInfo,
  WorktreeJob,
  WorktreeLogResult,
  WorktreeRepo,
  WorktreeScripts,
} from '../generated/workspace-git'

export type {
  ChatReviewAttribution,
  ChatReviewPoint,
  ChatReviewSummary,
  ChatSnapshotReference,
  ChatStartMessage,
  DeveloperToolsStatus,
  GitBlameLine,
  GitBranch,
  GitBranchCompare,
  GitBranchFile,
  GitChangedFile,
  GitCommit,
  GitCommitDetail,
  GitFileStatus,
  GitPullRequestRef,
  GitRepo,
  GitStash,
  PRPostComment,
  PRPostRequest,
  PRPostResult,
  ProjectWorktreeJob,
  VersionHistoryActionResult,
  VersionHistoryState,
  VersionHistoryStatus,
  WorktreeActionInfo,
  WorktreeJob,
  WorktreeLogResult,
  WorktreeRepo,
  WorktreeScripts,
}

const ENDPOINT = '/api/workspace-git'

export type GitAction =
  | { op: 'pull' | 'push' }
  | { op: 'stage' | 'unstage' | 'discard'; files: string[] }
  | { op: 'stage' | 'unstage'; all: true }
  | { op: 'commit'; message: string; all?: boolean; files?: string[] }
  | { op: 'checkout'; branch: string; remote?: boolean }
  | { op: 'create_branch' | 'delete_branch'; branch: string }
  | { op: 'stash'; message?: string }
  | { op: 'stash_apply' | 'stash_pop' | 'stash_drop'; ref: string }
  | { op: 'resolve'; files: [string]; choice: 'ours' | 'theirs' | 'both' }

/** The server's own sentence for a failed action (permission, nothing staged, filters, lock...). */
export function gitActionError(error: unknown): string {
  const data = (error as { response?: { data?: { error?: string | {message?: string} } } })?.response?.data
  return typeof data?.error === 'string' ? data.error : data?.error?.message || 'Git could not do that.'
}

/** A button's answer: a job, or status needs_approval / removed / kept / no_file with a message. */
export type WorktreeResult = Partial<WorktreeJob> & { status?: string; message?: string; stopped?: string[] }
export type WorktreeOp = 'worktree_setup' | 'worktree_run' | 'worktree_stop' | 'worktree_finish'

export const workspaceGitApi = {
  /** Stage, unstage, discard or commit in one repo; resolves with the repo's new state. */
  async act(workspacePath: string, repo: string, action: GitAction): Promise<GitRepo | null> {
    const response = await api.post(ENDPOINT, { workspace_path: workspacePath, repo, ...action })
    return (response.data?.repo as GitRepo | undefined) ?? null
  },
  /** Project files from each repository's Git file list (fast on large projects). mode path: a relative,
   * possibly shortened path; name: part of a file name. repos is 0 when the project has no repository. */
  async find(workspacePath: string, q: string, mode: 'path' | 'name', limit = 30, signal?: AbortSignal): Promise<{ files: { path: string; repo: string; file: string }[]; repos: number }> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'find', q, mode, limit }, signal })
    return { files: response.data?.files ?? [], repos: Number(response.data?.repos ?? 0) }
  },
  /** The repo setup commands of a copy (git worktree) and what runs in it. */
  async worktreeStatus(workspacePath: string, repo: string): Promise<WorktreeScripts> {
    const response = await api.post(ENDPOINT, { workspace_path: workspacePath, repo, op: 'worktree_status' })
    return (response.data ?? {}) as WorktreeScripts
  },
  /** The project's repositories with their setup commands and this person's approval on this computer. */
  async worktreeRepos(workspacePath: string): Promise<WorktreeRepo[]> {
    const response = await api.post(ENDPOINT, { workspace_path: workspacePath, repo: '', op: 'worktree_repos' })
    return (response.data?.repos ?? []) as WorktreeRepo[]
  },
  /** Approves the commands shown (hash) or revokes the approval; resolves with the repository's new state. */
  async worktreeRepoAction(workspacePath: string, repo: string, op: 'worktree_approve' | 'worktree_revoke', approveHash?: string): Promise<WorktreeRepo> {
    const response = await api.post(ENDPOINT, { workspace_path: workspacePath, repo, op, approve_hash: approveHash })
    return response.data as WorktreeRepo
  },
  /** Runs a copy's setup, an action, stop or finish; approveHash approves the commands the person was shown. */
  async worktree(workspacePath: string, repo: string, op: WorktreeOp, options: { name?: string; approveHash?: string } = {}): Promise<WorktreeResult> {
    const response = await api.post(ENDPOINT, { workspace_path: workspacePath, repo, op, name: options.name, approve_hash: options.approveHash })
    notifyWorktreeJobsChanged()
    return (response.data ?? {}) as WorktreeResult
  },
  /** Tail of a repo setup / action job's log file (op=worktree_logs). */
  async worktreeLogs(workspacePath: string, repo: string, options: { jobId?: string; name?: string; lines?: number } = {}): Promise<WorktreeLogResult> {
    const response = await api.post(ENDPOINT, {
      workspace_path: workspacePath,
      repo,
      op: 'worktree_logs',
      job_id: options.jobId,
      name: options.name,
      lines: options.lines,
    })
    return (response.data ?? { output: '', lines: 0 }) as WorktreeLogResult
  },
  /** Active and recent repo-script jobs across all checkouts in this local project (op=worktree_jobs). */
  async worktreeJobs(workspacePath: string): Promise<ProjectWorktreeJob[]> {
    const response = await api.post(ENDPOINT, { workspace_path: workspacePath, repo: '', op: 'worktree_jobs' })
    return (response.data?.jobs ?? []) as ProjectWorktreeJob[]
  },
  async status(workspacePath: string): Promise<GitRepo[]> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'status' } })
    if (response.data?.git_unavailable) throw new Error('Git is unavailable.')
    return (response.data?.repos as GitRepo[] | undefined) ?? []
  },
  async diff(workspacePath: string, repo: string, file: string): Promise<{ diff: string; truncated: boolean }> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'diff', repo, file } })
    return { diff: String(response.data?.diff ?? ''), truncated: !!response.data?.truncated }
  },
  /** Read-only git status relayed from the owner's Mac over the paired session relay (#4902). */
  async macSessionChangesStatus(sessionId: string): Promise<GitRepo[]> {
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/changes`, { params: { op: 'status' } })
    if (response.data?.git_unavailable) throw new Error('Git is unavailable.')
    return (response.data?.repos as GitRepo[] | undefined) ?? []
  },
  /** Read-only git diff for one file relayed from the owner's Mac over the paired session relay (#4902). */
  async macSessionChangesDiff(sessionId: string, repo: string, file: string): Promise<{ diff: string; truncated: boolean }> {
    const response = await api.get(`/api/sessions/${encodeURIComponent(sessionId)}/changes`, { params: { op: 'diff', repo, file } })
    return { diff: String(response.data?.diff ?? ''), truncated: !!response.data?.truncated }
  },
  async log(workspacePath: string, repo: string, file?: string): Promise<GitCommit[]> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'log', repo, file } })
    return (response.data?.commits as GitCommit[] | undefined) ?? []
  },
  async branches(workspacePath: string, repo: string): Promise<GitBranch[]> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'branches', repo } })
    return (response.data?.branches as GitBranch[] | undefined) ?? []
  },
  async stashes(workspacePath: string, repo: string): Promise<GitStash[]> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'stashes', repo } })
    return (response.data?.stashes as GitStash[] | undefined) ?? []
  },
  async blame(workspacePath: string, repo: string, file: string): Promise<{ lines: GitBlameLine[]; truncated: boolean }> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'blame', repo, file } })
    return { lines: (response.data?.lines as GitBlameLine[] | undefined) ?? [], truncated: !!response.data?.truncated }
  },
  /** base empty: the server picks the pull request's target, else the default branch. */
  async branchCompare(workspacePath: string, repo: string, base?: string): Promise<GitBranchCompare> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'branch_compare', repo, base: base || undefined } })
    return response.data as GitBranchCompare
  },
  async branchDiff(workspacePath: string, repo: string, file: string, baseSha: string, headSha: string): Promise<{ diff: string; truncated: boolean }> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'branch_diff', repo, file, base_sha: baseSha, head_sha: headSha } })
    return { diff: String(response.data?.diff ?? ''), truncated: !!response.data?.truncated }
  },
  async commit(workspacePath: string, repo: string, commit: string): Promise<GitCommitDetail> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'commit', repo, commit } })
    return response.data as GitCommitDetail
  },
  async show(workspacePath: string, repo: string, file: string, commit: string): Promise<{ diff: string; truncated: boolean }> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'show', repo, file, commit } })
    return { diff: String(response.data?.diff ?? ''), truncated: !!response.data?.truncated }
  },
  async versionHistoryStatus(workspacePath: string): Promise<VersionHistoryStatus> {
    const response = await api.get(ENDPOINT, { params: { workspace_path: workspacePath, op: 'version_history_status' } })
    return response.data as VersionHistoryStatus
  },
  async versionHistoryInit(workspacePath: string): Promise<VersionHistoryActionResult> {
    const response = await api.post(ENDPOINT, { workspace_path: workspacePath, op: 'version_history_init' })
    notifyVersionHistoryChanged()
    return response.data as VersionHistoryActionResult
  },
  async versionHistorySave(workspacePath: string, options: { message?: string; sync?: boolean } = {}): Promise<VersionHistoryActionResult> {
    const response = await api.post(ENDPOINT, {
      workspace_path: workspacePath,
      op: 'version_history_save',
      message: options.message,
      sync: options.sync,
    })
    notifyVersionHistoryChanged()
    return response.data as VersionHistoryActionResult
  },
  async versionHistoryRestore(workspacePath: string, ref: string, file?: string): Promise<VersionHistoryActionResult> {
    const response = await api.post(ENDPOINT, {
      workspace_path: workspacePath,
      op: 'version_history_restore',
      ref,
      files: file ? [file] : undefined,
    })
    notifyVersionHistoryChanged()
    return response.data as VersionHistoryActionResult
  },
  async versionHistoryUndoFile(workspacePath: string, file: string): Promise<VersionHistoryActionResult> {
    const response = await api.post(ENDPOINT, { workspace_path: workspacePath, op: 'version_history_undo_file', files: [file] })
    notifyVersionHistoryChanged()
    return response.data as VersionHistoryActionResult
  },
  async versionHistorySettings(workspacePath: string, patch: { auto_save?: boolean; mode?: 'simple' | 'git'; backup_paused?: boolean }): Promise<VersionHistoryActionResult> {
    const response = await api.post(ENDPOINT, {
      workspace_path: workspacePath,
      op: 'version_history_settings',
      ...patch,
    })
    notifyVersionHistoryChanged()
    return response.data as VersionHistoryActionResult
  },
  async versionHistoryBackupEnable(workspacePath: string, name?: string): Promise<VersionHistoryActionResult> {
    const response = await api.post(ENDPOINT, {
      workspace_path: workspacePath,
      op: 'version_history_backup_enable',
      name,
    })
    notifyVersionHistoryChanged()
    return response.data as VersionHistoryActionResult
  },
  async versionHistoryBackupSync(workspacePath: string, saveUnsaved = false): Promise<VersionHistoryActionResult> {
    const response = await api.post(ENDPOINT, {
      workspace_path: workspacePath,
      op: 'version_history_backup_sync',
      all: saveUnsaved,
    })
    notifyVersionHistoryChanged()
    return response.data as VersionHistoryActionResult
  },
  async developerToolsStatus(workspacePath: string, signal?: AbortSignal): Promise<DeveloperToolsStatus> {
    const response = await api.get(ENDPOINT, {
      params: { workspace_path: workspacePath, op: 'developer_tools_status' },
      signal,
    })
    return response.data as DeveloperToolsStatus
  },
}

/** What Add asks the agent: write the repository's setup commands from its own instructions and land them on main. */
export const WORKTREE_JOBS_CHANGED_EVENT = 'agentworks:worktree-jobs-changed'
export const OPEN_DEV_PREVIEW_EVENT = 'agentworks:open-dev-preview'
export const VERSION_HISTORY_CHANGED_EVENT = 'agentworks:version-history-changed'
export const DEVELOPER_TOOLS_CHANGED_EVENT = 'agentworks:developer-tools-changed'

export function notifyDeveloperToolsChanged() {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new Event(DEVELOPER_TOOLS_CHANGED_EVENT))
  }
}

export function notifyVersionHistoryChanged() {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new Event(VERSION_HISTORY_CHANGED_EVENT))
  }
}

export function notifyWorktreeJobsChanged() {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new Event(WORKTREE_JOBS_CHANGED_EVENT))
  }
}

export function requestOpenDevPreview(detail: { repo: string; jobId?: string }) {
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent(OPEN_DEV_PREVIEW_EVENT, { detail }))
  }
}

export function worktreeAddPrompt(repository: string): string {
  return `Read the crew-builder skill first. Add worktree setup commands for ${repository} (.agentworks/worktree.json): setup for a new copy, actions such as running the app and the checks, and teardown if needed, from its AGENTS.md / CLAUDE.md. Land them on main.`
}
