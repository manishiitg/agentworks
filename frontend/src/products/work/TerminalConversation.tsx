import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { useEffect, useRef, useState } from 'react'
import { ArrowLeft } from 'lucide-react'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { TeammateAsk } from './TeamAgentAsk'
import { rankOwnAskAgents } from './TeammateChatIdentity'
import { useAuthStore } from '../../stores/useAuthStore'
import { ForkTeammateAgent } from './ForkTeammateAgent'
import { WorkContextChip } from './WorkContextChip'
import { teamRequest, teamFailure, useTeamTab, type TeamTarget } from './teamApi'
import type { TerminalConversationSelection } from './terminalConversationSelection'

type Message = { native_message_id?: string; Role: string; Parts: { Text: string }[]; tool_id?: string; tool_name?: string; tool_phase?: 'call' | 'result' }
const LOAD_TIMEOUT_MS = 25_000

/** The native display projection is already admitted/redacted by the server.
 * Markdown is untrusted, and tool records are closed disclosures, never actions. */
function NativeMessages({ messages, name }: { messages: Message[]; name: string }) {
  const rows: { message: Message; result?: Message }[] = []
  const tools = new Map<string, typeof rows[number]>()
  for (const message of messages) {
    if (message.Role === 'tool' && message.tool_id) {
      const previous = tools.get(message.tool_id)
      if (message.tool_phase === 'result' && previous) { previous.result = message; continue }
      const row = { message }; rows.push(row); tools.set(message.tool_id, row)
    } else rows.push({ message })
  }
  const text = (message: Message) => message.Parts.map(part => part.Text).join('\n\n')
  return <div className="mx-auto max-w-3xl space-y-6">{rows.map(({ message, result }, index) => message.Role === 'tool'
    ? <details key={message.native_message_id || index} className="rounded-xl border border-border bg-muted/30 px-4 py-3 text-xs">
        <summary className="cursor-pointer font-medium">{message.tool_name || 'Tool'} · {result || message.tool_phase === 'result' ? 'Result' : 'Call'}</summary>
        <pre className="mt-3 overflow-x-auto whitespace-pre-wrap break-words text-muted-foreground">{text(message)}{result ? `\n\n${text(result)}` : ''}</pre>
      </details>
    : <article key={message.native_message_id || index} aria-label={message.Role === 'human' || message.Role === 'user' ? 'Your message' : `${name} message`} className={message.Role === 'human' || message.Role === 'user' ? 'ml-auto max-w-[90%] rounded-2xl bg-muted px-4 py-3' : 'px-1'}>
        <p className="mb-2 text-xs font-medium text-muted-foreground">{message.Role === 'human' || message.Role === 'user' ? 'Person' : name}</p>
        <MarkdownRenderer content={text(message)} untrustedContent disablePathLinking copyableCode />
      </article>)}</div>
}

/** A failed or timed-out read drops private text; all callbacks are identity fenced. */
export function TerminalTranscript({ target, agent }: { target: TeamTarget; agent: { id: string; name: string } }) {
  const scope = JSON.stringify([captureChatIdentity(), target.project, target.connection, agent.id])
  const [state, setState] = useState<{ scope: string; messages: Message[]; error?: string }>()
  const retry = useRef(() => {})
  useEffect(() => {
    let active = true, reading = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let request: AbortController | undefined
    const identity = captureChatIdentity()
    const load = async () => {
      if (!active || reading || document.visibilityState !== 'visible') return
      reading = true
      request = new AbortController()
      const controller = request, started = performance.now()
      const timeout = setTimeout(() => controller.abort(), LOAD_TIMEOUT_MS)
      const log = (outcome: string, reason?: string) => console.info('[NATIVE_CONVERSATION]', { project: target.project, agent: agent.id, outcome, ...(reason ? { reason } : {}), ms: Math.round(performance.now() - started) })
      log('load_started')
      try {
        const data = await teamRequest<{ messages: Message[] }>(target, `/terminal/${encodeURIComponent(agent.id)}/live`, 'GET', undefined, false, controller.signal)
        if (!active || !isChatIdentityCurrent(identity)) { log('skipped', 'scope_changed'); return }
        if (!Array.isArray(data?.messages) || data.messages.some(message => typeof message.Role !== 'string' || !Array.isArray(message.Parts) || message.Parts.some(part => typeof part.Text !== 'string'))) {
          setState({ scope, messages: [], error: 'The native conversation could not be read. Try again.' }); log('failed', 'invalid_response'); return
        }
        setState({ scope, messages: data.messages }); log('loaded')
      } catch (e) {
        if (active && isChatIdentityCurrent(identity)) {
          const timedOut = controller.signal.aborted
          setState({ scope, messages: [], error: timedOut ? 'The terminal did not answer in time. Keep AgentWorks open on its Mac, then try again.' : teamFailure(e).message })
          log('failed', timedOut ? 'timeout' : 'request_failed')
        }
      } finally {
        clearTimeout(timeout); reading = false
        if (active && document.visibilityState === 'visible') timer = setTimeout(() => void load(), 5000)
      }
    }
    const wake = () => { clearTimeout(timer); void load() }
    retry.current = wake
    document.addEventListener('visibilitychange', wake)
    void load()
    return () => { active = false; clearTimeout(timer); request?.abort(); retry.current = () => {}; document.removeEventListener('visibilitychange', wake) }
  }, [scope]) // eslint-disable-line react-hooks/exhaustive-deps
  const current = state?.scope === scope ? state : undefined
  return <div data-terminal-transcript className="min-h-0 flex-1 overflow-y-auto px-4 py-6 text-sm">
    {current?.error ? <div><p role="alert" className="text-muted-foreground">{current.error}</p><button type="button" onClick={() => retry.current()} className="mt-2 text-primary hover:underline">Try again</button></div> : !current ? <p role="status">Loading conversation…</p> : current.messages.length === 0 ? <p className="text-muted-foreground">No messages yet.</p> : <NativeMessages messages={current.messages} name={agent.name} />}
  </div>
}

function useNativeIdentity(selection: TerminalConversationSelection) {
  const team = useTeamTab(selection.projectId)
  const agent = team.view?.agents.find(row => row.id === selection.agent.id)
  const reachable = team.view?.reachable?.find(row => row.agent_id === selection.agent.id)
  const engine = agent?.engine || reachable?.engine || selection.agent.provider || ''
  const cli = agent?.cli || reachable?.cli || ''
  const provider = /codex/i.test(engine + cli) ? (/desktop/i.test(cli) ? 'Codex desktop' : 'Codex') : /claude/i.test(engine + cli) ? 'Claude Code' : selection.agent.provider_name || ''
  const person = agent?.owner_name || reachable?.person || 'your teammate'
  const place = (agent?.place === 'server' || agent?.online_project || reachable?.online_project) ? 'the server' : selection.owner ? 'this Mac' : `${person.split('@')[0]}'s Mac`
  const online = reachable?.online ?? agent?.online
  const state = agent?.activity === 'running' || reachable?.activity === 'running' ? 'Working' : online === true ? 'Idle' : online === false ? 'Offline' : ''
  const line = selection.kind === 'app'
    ? `${provider ? `${provider} agent` : 'Agent'} on ${place}`
    : `Native agent${provider ? ` · ${provider}` : ''} running in ${selection.owner ? 'your' : 'a'} terminal on ${place}`
  const hidden = selection.kind === 'app' || (!selection.owner && (agent?.chat_share === 'agent' || reachable?.chat_share === 'agent' || !!agent?.chat_private_line))
  const privateLine = selection.owner && selection.kind === 'app'
    ? 'Online agent on the server. Ask it directly here.'
    : agent?.chat_private_line || `${person.split('@')[0]} shares this agent, not the chat. Ask it what it's working on, how to do something, or hand it a task.`
  const purpose = (agent?.purpose || '').trim()
  const examples = (agent?.examples || []).map(item => item.trim()).filter(Boolean)
  const workContext = reachable?.work_context || agent?.work_context
  return { team, agent, reachable, line, state, hidden, privateLine, place, purpose, examples, workContext }
}

/** The same one header line as a teammate's app agent (owner, 20 Nov): back, the agent, where and its state, Fork as an icon. */
export function TerminalConversationHeader({ selection, close }: { selection: TerminalConversationSelection; close: () => void }) {
  const { agent, state, hidden, place, line, purpose, workContext } = useNativeIdentity(selection)
  const name = agent?.name || selection.agent.name
  return <div data-agent-header className="flex min-w-0 flex-1 items-center gap-2 text-sm">
    <button type="button" aria-label="Back to app chat" onClick={close} className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted"><ArrowLeft className="h-4 w-4" /></button>
    <span className="flex min-w-0 flex-col">
      <span className="flex min-w-0 items-center gap-2">
        <span className="min-w-0 shrink truncate font-semibold" title={line}>{name}</span>
        <span className="min-w-0 truncate text-xs text-muted-foreground">{place}{state && <> · <span className={state === 'Working' ? 'text-emerald-600 dark:text-emerald-400' : undefined}>{state}</span></>}{hidden && <> · <span className="rounded-full bg-muted/70 px-1.5 py-0.5 text-[10px] font-medium">Agent only</span></>}</span>
      </span>
      {purpose && <span className="min-w-0 truncate text-[11px] leading-tight text-muted-foreground" title={purpose}>{purpose}</span>}
    </span>
    {workContext && <WorkContextChip workContext={workContext} interactive />}
    {!selection.owner && agent?.can_fork && <ForkTeammateAgent compact target={selection.target} agent={selection.agent.id} name={name} />}
  </div>
}

/** Conversation above, one Ask box below. When the chat can't be shown (a private chat, or its Mac offline) the Ask thread
 * takes the whole space, with the note in it, instead of a 288px box under an empty note. */
export function TerminalConversation({ selection }: { selection: TerminalConversationSelection }) {
  const { team: { view, error }, agent, reachable, hidden, privateLine, place, state, purpose, examples, workContext } = useNativeIdentity(selection)
  const name = agent?.name || selection.agent.name
  const viewer = useAuthStore(state => state.user?.id)
  const address = reachable?.address || agent?.address || (selection.owner ? selection.agent.address : undefined)
  const enabled = selection.owner ? !!address : !!view?.team.on && !!reachable && !error
  // The chat lives on its Mac: when that Mac is offline there is nothing to read, so say so instead of a failed load.
  const online = reachable?.online ?? agent?.online
  const offline = !selection.owner && online === false
  // Keep private chats free of raw message excerpts; show only safe status labels + purpose + work context.
  const statusDetail = agent?.status_label || ''
  return <section aria-label={`${selection.agent.name} conversation`} className="flex min-h-0 flex-1 flex-col">
    {!hidden && !offline && <TerminalTranscript target={selection.target} agent={selection.agent} />}
    {hidden && (purpose || examples.length > 0 || workContext || statusDetail) && (
      <div className="mx-auto mt-6 w-full max-w-xl px-4">
        <div className="space-y-2.5 rounded-xl border border-border/70 bg-muted/20 p-4 text-xs">
          <div className="flex flex-wrap items-center gap-2 text-muted-foreground">
            <span className={`inline-flex items-center gap-1.5 font-medium ${state === 'Working' ? 'text-emerald-600 dark:text-emerald-400' : 'text-foreground'}`}>
              <span aria-hidden="true" className={`h-2 w-2 rounded-full ${state === 'Working' ? 'bg-emerald-500' : online === false ? 'bg-muted-foreground/50' : 'bg-muted-foreground/80'}`} />
              {state || (online === false ? 'Offline' : 'Idle')}
            </span>
            <span>·</span>
            <span>{place}</span>
            {workContext && <WorkContextChip workContext={workContext} interactive />}
          </div>
          {purpose && <p className="text-sm leading-relaxed text-foreground">{purpose}</p>}
          {statusDetail && <p className="text-xs text-muted-foreground">{statusDetail}</p>}
          {examples.length > 0 && (
            <div className="space-y-1 pt-0.5">
              <p className="text-[10.5px] font-medium uppercase tracking-wide text-muted-foreground">Good things to ask</p>
              <ul className="space-y-0.5 text-muted-foreground">
                {examples.slice(0, 3).map((example, idx) => <li key={idx}>• {example}</li>)}
              </ul>
            </div>
          )}
        </div>
      </div>
    )}
    <TeammateAsk target={selection.target} address={address} name={name} person={agent?.owner_name || reachable?.person || ''} self={selection.owner} own={selection.owner ? undefined : rankOwnAskAgents(view?.agents, viewer)} where={place} online={online} enabled={enabled} agent={{cli:reachable?.cli||agent?.cli,engine:reachable?.engine||agent?.engine,model_id:reachable?.model_id||agent?.model_id,reasoning_effort:reachable?.reasoning_effort||agent?.reasoning_effort}} scope={`${selection.identity}:${selection.target.connection}:${selection.target.project}:${selection.agent.id}`}
      note={hidden ? privateLine : offline ? `${place} is offline, so this chat can't be shown right now. It shows here again when it's back.` : undefined} />
  </section>
}
