import { useEffect, useState } from 'react'
import { usePanelSessions, type PanelSession } from '../../commands/panelCommands'
import { useWorkModelSources } from '../../products/work/useWorkModelChoices'
import api from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { getWorkspaceScopedStorageKey } from '../../stores/useWorkspaceConnectionStore'
import { buildDiscussModelChoices, type ChatDiscussion } from '../../utils/chatDiscuss'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'

const endpoint = '/api/agent-profiles/work/conversation/discuss'
const button = 'rounded-md border border-border px-3 py-1.5 text-xs hover:bg-muted disabled:opacity-50'
const primary = 'rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground disabled:opacity-50'
const input = 'block w-full min-w-0 rounded-md border border-border bg-background p-2 text-sm'
type Props = { tabId: string; workspacePath: string; onDraft: (text: string) => void }

export function PluginCommandPanel(props: Props) {
  const session = usePanelSessions(s => s[props.tabId])
  const conversation = useChatStore(s => s.chatTabs[props.tabId]?.metadata?.agentProfileConversationKey)
  const user = useAuthStore(s => s.user?.id)
  if (!session || !user || !props.workspacePath || session.conversation !== conversation) return null
  const storage = getWorkspaceScopedStorageKey('plugin-roles:' + JSON.stringify([user, props.workspacePath, session.command]))
  return <Panel key={storage} {...props} session={session} storage={storage} />
}

function savedRoles(storage: string): string[] {
  try {
    const value = JSON.parse(localStorage.getItem(storage) || 'null')
    return Array.isArray(value) && value.every(x => typeof x === 'string') ? value : []
  } catch { return [] }
}

export function panelResults(run: ChatDiscussion, questions: boolean) {
  return run.panelists.flatMap(p => {
    const answer = p.rounds?.[0]?.answer?.trim()
    if (!answer) return []
    const lines = questions ? [answer] : answer.split(/\n+/).map(line => line.replace(/^\s*(?:[-*]|\d+[.)])\s+/, '').trim()).filter(Boolean)
    return lines.map((text, i) => ({ id: p.id + '-' + i, role: p.alias, text }))
  })
}

function Panel({ tabId, workspacePath, session, storage, onDraft }: Props & { session: PanelSession; storage: string }) {
  const { command, panel, conversation, runId } = session
  const [saved] = useState(() => savedRoles(storage))
  const [roles, setRoles] = useState(saved)
  const [remember, setRemember] = useState(!!saved.length)
  const [task, setTask] = useState(session.task)
  const [run, setRun] = useState<ChatDiscussion>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [answers, setAnswers] = useState<Record<string, string>>({})
  const [retry, setRetry] = useState(0)
  const sources = useWorkModelSources({ profileId: 'work', accountProduct: 'work', workspacePath, enabled: !runId })
  const options = (sources.accounts ?? []).flatMap(account => {
    if (!account.id || account.relation === 'admin_view' || account.paused || account.usable === false || account.configured === false) return []
    const { choices } = buildDiscussModelChoices({ profileOptions: sources.options, accounts: [account], providerManifest: sources.providerManifest })
    return choices.map(c => ({
      key: JSON.stringify([c.engine, account.id, c.modelId]),
      label: [c.label, account.display_name || account.scope].join(' · '),
      engine: c.engine, model_id: c.modelId, connection_id: account.id,
    }))
  })
  const picks = panel.roles.map((_, i) => options.find(o => o.key === roles[i]))
  const missing = panel.roles.some((_, i) => roles[i] && !picks[i])
  const same = !!picks[0] && picks[0].connection_id === picks[1]?.connection_id
  const active = !!runId && (!run || run.status === 'running')
  const questions = panel.output === 'question'
  const results = run ? panelResults(run, questions) : []
  const chosen = results.filter(r => selected.includes(r.id)).map(r => [r.text, answers[r.id]?.trim()].filter(Boolean).join('\n')).join('\n\n')

  useEffect(() => {
    if (!runId || !active) return
    let closed = false
    let timer: ReturnType<typeof setTimeout>
    const poll = async () => {
      try {
        const { data } = await api.get<{ discussion: ChatDiscussion }>(endpoint + '/' + encodeURIComponent(runId), { params: { conversation_key: conversation } })
        if (closed) return
        setRun(data.discussion)
        if (data.discussion.status === 'running') timer = setTimeout(poll, 1500)
      } catch {
        if (!closed) setError('Could not refresh results. Retry or stop this run.')
      }
    }
    void poll()
    return () => { closed = true; clearTimeout(timer) }
  }, [active, runId, conversation, retry])

  async function start(nextTask: string) {
    const identity = captureChatIdentity()
    setBusy(true)
    setError('')
    try {
      const models = picks.flatMap(p => p ? [{ engine: p.engine, model_id: p.model_id, connection_id: p.connection_id, label: p.label }] : [])
      const { data } = await api.post<{ discussion: ChatDiscussion }>(endpoint, { conversation_key: conversation, plugin: command, question: nextTask, models })
      if (!isChatIdentityCurrent(identity) || usePanelSessions.getState()[tabId] !== session) return
      usePanelSessions.setState({ [tabId]: { ...session, task: nextTask, runId: data.discussion.id } })
      setTask(nextTask)
      setRun(data.discussion)
      setSelected([])
      setAnswers({})
      try {
        if (remember) localStorage.setItem(storage, JSON.stringify(roles))
        else localStorage.removeItem(storage)
      } catch { setError('Could not save role preferences on this device.') }
    } catch {
      setError('Could not start. Check project access and the selected accounts, then try again.')
    } finally { setBusy(false) }
  }
  async function stop() {
    setBusy(true)
    try {
      const { data } = await api.post<{ discussion: ChatDiscussion }>(endpoint + '/' + encodeURIComponent(runId!) + '/stop', {})
      setRun(data.discussion)
      setError('')
    } catch { setError('Stop was not confirmed. Retry to check the run.') }
    finally { setBusy(false) }
  }
  const close = () => usePanelSessions.setState({ [tabId]: undefined })
  const configure = (next: string) => {
    setTask(next)
    setRun(undefined)
    setError('')
    usePanelSessions.setState({ [tabId]: { ...session, task: next, runId: undefined } })
  }
  return <section aria-label={'/' + command} className="max-h-[55vh] space-y-3 overflow-y-auto rounded-lg border border-border bg-card p-3 text-sm text-foreground">
    <div className="flex items-center justify-between"><strong>/{command}</strong>
      <button type="button" className={button} disabled={busy} onClick={active ? stop : close}>{active ? 'Stop' : 'Close'}</button>
    </div>
    {!runId ? <>
      <label className="block">{panel.input}<textarea className={input} rows={3} maxLength={4000} disabled={busy} value={task} onChange={e => setTask(e.target.value)} /></label>
      <div className="grid gap-2 sm:grid-cols-2">{panel.roles.map((role, i) => <label className="min-w-0" key={role}>{role}
        <select className={input} disabled={busy} value={roles[i] || ''} onChange={e => { const next = panel.roles.map((_, index) => roles[index] || ''); next[i] = e.target.value; setRoles(next) }}>
          <option value="">{i ? 'None' : 'Choose an account'}</option>
          {roles[i] && !picks[i] && <option disabled value={roles[i]}>Unavailable · choose again</option>}
          {options.map(o => <option key={o.key} value={o.key}>{o.label}</option>)}
        </select>
      </label>)}</div>
      <label className="block text-xs"><input type="checkbox" checked={remember} onChange={e => setRemember(e.target.checked)} /> Remember roles for this project</label>
      <p className="text-xs text-muted-foreground">{sources.accounts === null ? 'Loading accounts…' : !options.length ? 'Connect a coding account first.' : missing ? 'Choose a replacement for the unavailable account.' : same ? 'Choose two different accounts.' : 'Each selected account uses its allowance. Agents receive this task and can read project files. Chat history stays out. No edits.'}</p>
      <button type="button" className={primary} disabled={busy || !task.trim() || task.length > 4000 || !picks[0] || missing || same} onClick={() => void start(task.trim())}>{busy ? 'Starting…' : 'Start'}</button>
    </> : <>
      <div role="status">{run?.panelists.map(p => <p key={p.id} className="break-words text-xs">{p.alias} · {p.label} · {p.status}</p>) ?? 'Checking progress…'}</div>
      {results.map(r => <div key={r.id} className="border-t border-border pt-2">
        <label className="block whitespace-pre-wrap break-words"><input type="checkbox" checked={selected.includes(r.id)} onChange={e => setSelected(e.target.checked ? [...selected, r.id] : selected.filter(id => id !== r.id))} /> {r.role} · {r.text}</label>
        {questions && <textarea aria-label={'Answer ' + r.role} className={input} placeholder="Your answer" value={answers[r.id] || ''} onChange={e => setAnswers({ ...answers, [r.id]: e.target.value })} />}
      </div>)}
      {!active && <div className="flex flex-wrap gap-2">
        <button type="button" className={button} onClick={() => configure(task)}>Change roles</button>
        {questions && <button type="button" className={button} disabled={!results.some(r => answers[r.id]?.trim())} onClick={() => configure([task, ...results.flatMap(r => answers[r.id]?.trim() ? [r.text, answers[r.id]] : [])].join('\n'))}>Next question</button>}
        <button type="button" className={primary} disabled={!chosen} onClick={() => { onDraft(chosen); close() }}>Add to draft</button>
      </div>}
    </>}
    {error && <div role="alert" className="text-xs text-destructive">{error} {active && <button type="button" className={button} onClick={() => { setError(''); setRetry(retry + 1) }}>Retry</button>}</div>}
  </section>
}
