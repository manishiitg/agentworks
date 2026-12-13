import { useCallback, useEffect, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { skillsApi } from '../../api/skills'
import { fillOpenChatDraft } from '../../utils/agentPurposeDraft'
import { teamRequest, type TeamTarget } from './teamApi'

type Plugin = { id: string; name: string; digest: string; version?: string; notice?: string }
const states: Record<string, string> = {
  installed: 'Installed', different_version: 'Different version', partial: 'Partly installed',
  local_changes: 'Local changes', name_conflict: 'Name conflict', hidden: 'Hidden',
  policy_blocked: 'Blocked by policy', available: 'Available',
}

export function TeamSharedPlugins({ target, projectId, workspacePath, setup }: {
  target: TeamTarget; projectId: string; workspacePath?: string; setup: boolean
}) {
  const { project, connection, sshConnection, localProject, folderId } = target
  const [items, setItems] = useState<Plugin[]>([])
  const [open, setOpen] = useState(false)
  const [status, setStatus] = useState<Record<string, string>>({})
  const [error, setError] = useState('')
  const request = useRef(0)
  const refresh = useCallback(async (dismiss?: string, preview?: Plugin) => {
    const sequence = ++request.current
    try {
      const { plugins } = await teamRequest<{ plugins: Plugin[] }>(
        { project, connection, sshConnection, localProject, folderId }, '/checklists', 'POST',
        dismiss ? { action: 'setup_plugin_dismiss', plugin_notice: dismiss } : { action: 'setup_plugins' })
      if (sequence !== request.current) return
      setItems(plugins)
      setError('')
      if (preview) {
        const current = plugins.find(p => p.id === preview.id && p.digest === preview.digest)
        if (!current) return setError('That plugin changed or is no longer shared.')
        if (!fillOpenChatDraft(projectId, 'Preview the shared plugin ' + JSON.stringify(current.id) +
          ' for this project. Check my access and installation here. Explain what it adds and ask before installing or changing anything.')) {
          setError('Open your own chat in this project to preview a plugin.')
        }
      }
      if (!open || !setup || !workspacePath || sshConnection || !plugins.length) return
      // Installation belongs to this workspace, not the Team server or the publisher.
      const resolved = await skillsApi.packages(workspacePath, { action: 'resolve' }).catch(() => null)
      if (sequence !== request.current) return
      const labels: Record<string, string> = {}
      for (const row of resolved?.plugins ?? []) labels[row.id + ':' + row.digest] = states[row.state]
      setStatus(labels)
    } catch {
      if (sequence !== request.current) return
      setItems([])
      setError('Could not check shared plugins.')
    }
  }, [project, connection, sshConnection, localProject, folderId, projectId, workspacePath, open, setup])

  useEffect(() => {
    const update = () => { if (!document.hidden) void refresh() }
    update()
    document.addEventListener('visibilitychange', update)
    window.addEventListener('focus', update)
    const timer = window.setInterval(update, 60000)
    return () => {
      request.current++
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', update)
      window.removeEventListener('focus', update)
    }
  }, [refresh])

  const pending = items.find(item => item.notice)
  if (!pending && !setup && !error) return null
  return <>
    {pending && <div className="flex items-center gap-2 rounded-lg bg-muted px-2 py-1.5 text-xs">
      <button className="min-w-0 flex-1 break-words text-left" onClick={() => void refresh(undefined, pending)}>
        Shared with your team: <span className="text-primary">{pending.name} · Preview in chat</span>
      </button>
      <button aria-label="Dismiss plugin notice" onClick={() => void refresh(pending.notice)}><X className="h-4 w-4" /></button>
    </div>}
    {setup && items.length > 0 && <details className="text-xs" open={open} onToggle={e => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer font-medium">Shared plugins · {items.length}</summary>
      {items.map(item => <div key={item.id} className="flex items-center gap-2 border-b border-border py-2">
        <div className="min-w-0 flex-1 break-words">{item.name} {item.version}
          <div className="text-muted-foreground">{status[item.id + ':' + item.digest] || 'Check in chat'}</div>
        </div>
        <button className="shrink-0 text-primary" onClick={() => void refresh(undefined, item)}>Preview in chat</button>
      </div>)}
    </details>}
    {error && (setup || items.length > 0) && <p role="alert" className="text-xs text-muted-foreground">{error} <button onClick={() => void refresh()} className="text-primary">Retry</button></p>}
  </>
}
