import { currentConversationOverlay } from './terminalConversationSelection'
import { rememberPluginDraft } from '../../utils/pluginDraftNotice'
import { useCallback, useEffect, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { skillsApi } from '../../api/skills'
import { useChatStore } from '../../stores/useChatStore'
import { fillOwnTabDraft, ownWritableTabs } from '../../utils/agentPurposeDraft'
import { teamRequest, type TeamTarget } from './teamApi'

type Plugin = { id: string; name: string; digest: string; version?: string; notice?: string }
const states: Record<string, string> = {
  update_client: 'Update AgentWorks on this computer to check this plugin.',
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
  const refresh = useCallback(async (dismiss?: string, install?: Plugin) => {
    const covered = install && currentConversationOverlay(projectId)
    const tab = useChatStore.getState().activeTabId
    const sequence = ++request.current
    try {
      const { plugins } = await teamRequest<{ plugins: Plugin[] }>(
        { project, connection, sshConnection, localProject, folderId }, '/checklists', 'POST',
        dismiss ? { action: 'setup_plugin_dismiss', plugin_notice: dismiss } : { action: 'setup_plugins' })
      if (sequence !== request.current) return
      setItems([...plugins].sort((a, b) => Number(!!b.notice) - Number(!!a.notice)))
      setError('')
      const labels: Record<string, string> = {}
      if (setup && workspacePath && !sshConnection && plugins.length) {
        const resolved = await skillsApi.packages(workspacePath, { action: 'resolve' }).catch(() => null)
        if (sequence !== request.current) return
        for (const row of resolved?.plugins ?? []) labels[row.id + ':' + row.digest] = row.state
        for (const item of plugins) {
          const key = item.id + ':' + item.digest
          // A pre-GitHub desktop may describe a bundle as a standalone skill.
          // Diagnose only. Never substitute that reference for the shared one.
          if (!labels[key] && item.id.startsWith('company-plugin:') && labels[key.replace(/^company-plugin:/,'company:')]) {
            labels[key] = 'update_client'
          }
        }
      }
      setStatus(labels)
      if (install) {
        const current = plugins.find(p => p.id === install.id && p.digest === install.digest)
        if (!current) return setError('That plugin changed or is no longer shared.')
        const state = labels[current.id + ':' + current.digest]
        if (state === 'update_client' || state === 'installed' || state === 'policy_blocked') return
        const prompt = `Help me install this shared plugin in this project: ${JSON.stringify({ id: current.id, digest: current.digest })}. Check access, the version and what is installed here first. Explain the changes and ask me to confirm before installing. After installation, verify it works and tell me about any remaining setup.`
        if (covered || currentConversationOverlay(projectId) || !tab || tab !== useChatStore.getState().activeTabId ||
            !ownWritableTabs(projectId).some(t => t.tabId === tab) || !fillOwnTabDraft(tab, prompt)) {
          setError('Open your own chat in this project to install a plugin.')
        } else rememberPluginDraft(projectId, current.id, current.digest)
      }
    } catch {
      if (sequence !== request.current) return
      setItems([])
      setError('Could not check shared plugins.')
    }
  }, [project, connection, sshConnection, localProject, folderId, projectId, workspacePath, setup])

  useEffect(() => {
    const update = () => { if (!document.hidden) void refresh() }
    update()
    document.addEventListener('visibilitychange', update)
    window.addEventListener('agentworks:team-updated', update)
    window.addEventListener('focus', update)
    const timer = window.setInterval(update, 60000)
    return () => {
      request.current++
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', update)
      window.removeEventListener('agentworks:team-updated', update)
      window.removeEventListener('focus', update)
    }
  }, [refresh])

  const visible = setup ? (open ? items : items.slice(0, 2)) : items.filter(item => item.notice).slice(0, 1)
  if (!visible.length && !(setup && error)) return null
  return <section className="min-w-0 space-y-1 text-xs" aria-label="Shared plugins">
    {visible.length > 0 && <h4 className="font-medium">{setup ? 'Shared plugins · Optional' : 'Shared with your team'}</h4>}
    {visible.map(item => {
      const state = status[item.id + ':' + item.digest]
      const label = state === 'different_version' ? 'Review in chat' : state === 'available' || !state ? 'Install in chat' : 'Check in chat'
      return <div key={item.id} className="border-b border-border py-1.5">
        <div className="flex items-center gap-1">
          {item.notice && <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-success" aria-label="New" role="img" />}
          <span className="min-w-0 flex-1 font-medium [overflow-wrap:anywhere]">{item.name} {item.version}</span>
          {item.notice && <button type="button" aria-label="Dismiss plugin notice" className="p-1" onClick={() => void refresh(item.notice)}><X className="h-4 w-4" /></button>}
        </div>
        <div className="flex flex-wrap items-center justify-between gap-1">
          <span className="text-muted-foreground">{states[state] || 'Status unknown'}</span>
          {state !== 'update_client' && state !== 'installed' && state !== 'policy_blocked' && <button type="button" className="py-1 text-primary hover:underline" onClick={() => void refresh(undefined, item)}>{label}</button>}
        </div>
      </div>
    })}
    {setup && items.length > 2 && <button type="button" className="py-1 text-primary" onClick={() => setOpen(!open)}>{open ? 'Show fewer' : `Show ${items.length - 2} more`}</button>}
    {error && <p role="alert" className="text-muted-foreground">{error} <button type="button" onClick={() => void refresh()} className="text-primary">Retry</button></p>}
  </section>
}
