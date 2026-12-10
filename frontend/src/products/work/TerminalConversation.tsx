import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { useEffect, useRef, useState } from 'react'
import { ArrowLeft } from 'lucide-react'
import { captureChatIdentity, isChatIdentityCurrent } from '../../utils/chatIdentity'
import { teamAgentPerson } from '../../components/chat/chatTabName'
import { TeammateAsk } from './TeamAgentAsk'
import { rankOwnAskAgents } from './TeammateChatIdentity'
import { useAuthStore } from '../../stores/useAuthStore'
import { openTeammateAgent } from './openTeammateAgent'
import { ForkTeammateAgent } from './ForkTeammateAgent'
import { AskToPairButton } from './PairButton'
import { WorkContextChip } from './WorkContextChip'
import { CodingCliIcon } from '../../components/chat/CodingCliIcon'
import { LoadingIndicator } from '../../components/ui/LoadingIndicator'
import { describeToolStep } from '../../utils/describeToolStep'
import { formatToolCallArguments, formatToolCallResult } from '../../utils/toolCallFormatting'
import { teamRequest, teamFailure, useTeamTab, type TeamTarget, type TeamDigestView } from './teamApi'
import type { TerminalConversationSelection } from './terminalConversationSelection'

type Message = { native_message_id?: string; Role: string; Parts: { Text: string }[]; tool_id?: string; tool_name?: string; tool_phase?: 'call' | 'result' }
const LOAD_TIMEOUT_MS = 25_000

const textOf = (message?: Message) => message ? message.Parts.map(part => part.Text).join('\n\n') : ''
const isPerson = (message: Message) => message.Role === 'human' || message.Role === 'user'

/** Codex returns some tool output as a list of text blocks; show their text. */
function resultText(raw: string) {
  if (raw.trimStart().startsWith('[')) {
    try {
      const blocks = JSON.parse(raw)
      if (Array.isArray(blocks) && blocks.length && blocks.every(block => block && typeof block.text === 'string')) return blocks.map(block => block.text).join('\n')
    } catch { /* plain text */ }
  }
  return raw
}

type NativeToolRow = { key: string; call?: Message; result?: Message }

/** One tool step as one line, like an AgentWorks chat (owner, 7 Dec mockup): "Ran git status", "Read a.ts".
 * Clicking it shows the call and its output as plain text; never an action. */
function NativeToolLine({ row, running }: { row: NativeToolRow; running: boolean }) {
  const [open, setOpen] = useState(false)
  const call = textOf(row.call), result = resultText(textOf(row.result))
  const name = row.call?.tool_name || row.result?.tool_name || ''
  const step = describeToolStep({ name, args: call, result })
  const failed = !!row.result && formatToolCallResult(textOf(row.result)).isError
  const detail = [call && formatToolCallArguments(call).text, result].filter(Boolean).join('\n\n')
  return <div data-native-tool-step>
    <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} title={name || undefined}
      className="flex w-full min-w-0 items-center gap-1.5 py-0.5 text-left text-xs text-muted-foreground hover:text-foreground">
      {running && <LoadingIndicator role="img" aria-label="Running" className="h-3 w-3 shrink-0 text-info" />}
      <span className="min-w-0 truncate">{running ? `${step.live}…` : step.done}</span>
      {failed && <span className="shrink-0 text-red-600 dark:text-red-400">· failed</span>}
    </button>
    {open && detail && <pre className="mb-1.5 mt-1 max-h-96 overflow-auto whitespace-pre-wrap break-words rounded-md bg-muted/40 p-2 text-[11px] text-muted-foreground">{detail}</pre>}
  </div>
}

/** The native display projection is already admitted/redacted by the server.
 * Markdown is untrusted, and tool records are closed disclosures, never actions.
 * Looks like an AgentWorks chat (owner, 7 Dec mockup): consecutive tool steps are one group of short lines,
 * the person's messages are right-aligned bubbles and replies carry no name label (the header names the agent). */
function NativeMessages({ messages, name, working = false }: { messages: Message[]; name: string; working?: boolean }) {
  type Item = { kind: 'tools'; key: string; rows: NativeToolRow[] } | { kind: 'message'; key: string; message: Message }
  const items: Item[] = []
  const tools = new Map<string, NativeToolRow>()
  messages.forEach((message, index) => {
    const key = message.native_message_id || String(index)
    if (message.Role !== 'tool') { items.push({ kind: 'message', key, message }); return }
    const previous = message.tool_id ? tools.get(message.tool_id) : undefined
    if (message.tool_phase === 'result' && previous && !previous.result) { previous.result = message; return }
    const row: NativeToolRow = message.tool_phase === 'result' ? { key, result: message } : { key, call: message }
    if (message.tool_id) tools.set(message.tool_id, row)
    const last = items[items.length - 1]
    if (last?.kind === 'tools') last.rows.push(row)
    else items.push({ kind: 'tools', key, rows: [row] })
  })
  // The spinner only when the server says the turn is running and the last step has no result yet.
  const lastItem = items[items.length - 1]
  const lastRow = lastItem?.kind === 'tools' ? lastItem.rows[lastItem.rows.length - 1] : undefined
  const runningKey = working && lastRow?.call && !lastRow.result ? lastRow.key : undefined
  return <div className="mx-auto max-w-3xl space-y-4">{items.map(item => item.kind === 'tools'
    ? <div key={item.key} className="ml-1 border-l-2 border-border pl-3">{item.rows.map(row => <NativeToolLine key={row.key} row={row} running={row.key === runningKey} />)}</div>
    : <article key={item.key} aria-label={isPerson(item.message) ? 'Your message' : `${name} message`} className={isPerson(item.message) ? 'ml-auto w-fit max-w-[75%] rounded-2xl bg-muted px-4 py-2.5' : 'px-1'}>
        <MarkdownRenderer content={textOf(item.message)} untrustedContent disablePathLinking copyableCode />
      </article>)}</div>
}

/** A failed or timed-out read drops private text; all callbacks are identity fenced. */
export function TerminalTranscript({ target, agent, working = false }: { target: TeamTarget; agent: { id: string; name: string }; working?: boolean }) {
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
    {current?.error ? <div><p role="alert" className="text-muted-foreground">{current.error}</p><button type="button" onClick={() => retry.current()} className="mt-2 text-primary hover:underline">Try again</button></div> : !current ? <p role="status">Loading conversation…</p> : current.messages.length === 0 ? <p className="text-muted-foreground">No messages yet.</p> : <NativeMessages messages={current.messages} name={agent.name} working={working} />}
  </div>
}

function useNativeIdentity(selection: TerminalConversationSelection) {
  const team = useTeamTab(selection.projectId)
  const agent = team.view?.agents.find(row => row.id === selection.agent.id)
  const reachable = team.view?.reachable?.find(row => row.agent_id === selection.agent.id)
  const engine = agent?.engine || reachable?.engine || selection.agent.provider || ''
  const cli = agent?.cli || reachable?.cli || ''
  const provider = /codex/i.test(engine + cli) ? (/desktop/i.test(cli) ? 'Codex desktop' : 'Codex') : /claude/i.test(engine + cli) ? 'Claude Code' : selection.agent.provider_name || ''
  const owner = agent?.owner_name || reachable?.person || ''
  const person = teamAgentPerson(owner, agent?.online_project || reachable?.online_project) || 'your teammate'
  const place = (agent?.place === 'server' || agent?.online_project || reachable?.online_project) ? 'the server' : selection.owner ? 'this Mac' : `${person.split('@')[0]}'s Mac`
  const online = reachable?.online ?? agent?.online
  const state = agent?.activity === 'running' || reachable?.activity === 'running' ? 'Working' : online === true ? 'Idle' : online === false ? 'Offline' : ''
  const line = selection.kind === 'app'
    ? `${provider ? `${provider} agent` : 'Agent'} on ${place}`
    : `Native agent${provider ? ` · ${provider}` : ''} running in ${selection.owner ? 'your' : 'a'} terminal on ${place}`
  const hidden = selection.kind === 'app' || (!selection.owner && (agent?.chat_share === 'agent' || reachable?.chat_share === 'agent' || !!agent?.chat_private_line))
  // Summaries only (#6071): the chat feeds the daily Team summary but can't be read or forked; Agent only shares nothing.
  const summaries = hidden && !selection.owner && (agent?.chat_share === 'summaries' || reachable?.chat_share === 'summaries')
  const privateLine = selection.owner && selection.kind === 'app'
    ? 'Online agent on the server. Ask it directly here.'
    : agent?.chat_private_line || (summaries ? `${person.split('@')[0]} shares daily summaries of this chat, not the chat itself.` : `${person.split('@')[0]} shares this agent, not its chat.`)
  const purpose = (agent?.purpose || '').trim()
  const examples = (agent?.examples || []).map(item => item.trim()).filter(Boolean)
  const workContext = reachable?.work_context || agent?.work_context
  // The app it runs in (Claude Code or Codex), for the header's icon and subtitle.
  const program = /codex/i.test(engine + cli) ? 'codex' : /claude/i.test(engine + cli) ? 'claude' : ''
  return { team, agent, reachable, line, state, hidden, summaries, privateLine, place, purpose, examples, workContext, owner, person, provider, program }
}

/** The same one header line as the app agents' (owner, 20 Nov; #6071): the agent, where and its state. Your own native
 * chat opens in place like your app agents, so it starts with the project name as theirs does, with no back arrow
 * (#6242); a teammate's agent keeps the back arrow its app chats have. Identity only: Fork and Ask to pair sit at the box. */
export function TerminalConversationHeader({ selection, close, projectName }: { selection: TerminalConversationSelection; close: () => void; projectName?: string }) {
  const { agent, state, hidden, summaries, place, line, purpose, workContext, provider, program } = useNativeIdentity(selection)
  const name = agent?.name || selection.agent.name
  // A native chat names its app (owner, 7 Dec mockup): its icon before the name, "Codex · this Mac · Working".
  const native = selection.kind === 'terminal'
  return <div data-agent-header className="flex min-w-0 shrink items-center gap-2 text-sm">
    {selection.owner
      ? projectName && <><span data-project-title title={projectName} className="min-w-0 max-w-28 shrink-0 truncate px-1 font-semibold text-muted-foreground md:max-w-40">{projectName}</span><span aria-hidden="true" className="shrink-0 text-muted-foreground/60">›</span></>
      : <button type="button" aria-label="Back to app chat" onClick={close} className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted"><ArrowLeft className="h-4 w-4" /></button>}
    <span className="flex min-w-0 flex-col">
      <span className="flex min-w-0 items-center gap-2">
        {native && program && <CodingCliIcon provider={program} label={provider || undefined} />}
        <span className="min-w-0 shrink truncate font-semibold" title={line}>{name}</span>
        <span className="min-w-0 truncate text-xs text-muted-foreground">{native && provider ? `${provider} · ` : ''}{place}{state && <> · <span className={state === 'Working' ? 'text-emerald-600 dark:text-emerald-400' : undefined}>{state}</span></>}{hidden && <> · <span className="rounded-full bg-muted/70 px-1.5 py-0.5 text-[10px] font-medium">{summaries ? 'Summaries only' : 'Agent only'}</span></>}</span>
      </span>
      {purpose && <span className="min-w-0 truncate text-[11px] leading-tight text-muted-foreground" title={purpose}>{purpose}</span>}
    </span>
    {workContext && <WorkContextChip workContext={workContext} interactive />}
  </div>
}

const STATUS_DOT: Record<string, string> = { done: 'bg-emerald-500', in_progress: 'bg-sky-500', blocked: 'bg-red-500', note: 'bg-muted-foreground/60' }

/** Today card for a Summaries-only agent (owner, 6 Dec, #6071): its lines from today's daily Team summary, matched by
 * agent name. The chat itself stays unreadable; this is the same summary every teammate already sees in Team. */
function TodayCard({ target, name, person }: { target: TeamTarget; name: string; person: string }) {
  const [state, setState] = useState<{ items: { status?: string; text: string }[]; date?: string; error?: string } | null>(null)
  useEffect(() => {
    const abort = new AbortController()
    teamRequest<TeamDigestView>(target, '/digest', 'GET', undefined, false, abort.signal).then(view => {
      // Only the owner's own section: two people's agents can share a name ("Agent"), so lines from another person's
      // section are never shown here (review of #6071).
      const wanted = name.trim().toLowerCase()
      const full = person.trim().toLowerCase(), owner = full.split('@')[0]
      const ownerSection = (label: string) => { const n = label.trim().toLowerCase(); return !!owner && (n === full || n === owner || n.startsWith(owner) || owner.startsWith(n.split(/\s+/)[0] || '\u0000')) }
      const sections = (view.digest_briefing?.people || []).filter(section => ownerSection(section.name))
      const items = sections.flatMap(section => section.items.filter(item => (item.agent || '').trim().toLowerCase() === wanted))
      setState({ items, date: view.selected_date || view.available_dates?.[0]?.date })
    }).catch(error => { if (!abort.signal.aborted) setState({ items: [], error: teamFailure(error).message || 'Could not load the daily summary.' }) })
    return () => abort.abort()
  }, [target.connection, target.project, name, person]) // eslint-disable-line react-hooks/exhaustive-deps
  return <div aria-label="Today" className="space-y-2 rounded-xl border border-border/70 bg-muted/20 p-4 text-xs">
    <p className="flex items-center gap-2 text-[10.5px] font-medium uppercase tracking-wide text-muted-foreground">Today{state?.date && <span className="normal-case tracking-normal">· from the daily Team summary</span>}</p>
    {!state ? <p role="status" className="text-muted-foreground">Loading today's summary…</p>
      : state.error ? <p className="text-muted-foreground">{state.error}</p>
      : state.items.length === 0 ? <p className="text-muted-foreground">No daily summary for {name} yet.</p>
      : <ul className="space-y-1">{state.items.slice(0, 6).map((item, idx) => <li key={idx} className="flex items-baseline gap-2 text-foreground"><span aria-hidden="true" className={`mt-1 h-1.5 w-1.5 shrink-0 rounded-full ${STATUS_DOT[item.status || 'note'] || STATUS_DOT.note}`} /><span className="min-w-0">{item.text}</span></li>)}</ul>}
  </div>
}

/** Conversation above, one Ask box below. When the chat can't be shown (Summaries only, Agent only, or its Mac offline)
 * an About card (and Today for Summaries only) sits above the Ask box instead (#6071). */
export function TerminalConversation({ selection }: { selection: TerminalConversationSelection }) {
  const { team: { view, error }, agent, reachable, hidden, summaries, privateLine, place, state, purpose, examples, workContext, owner, person } = useNativeIdentity(selection)
  const name = agent?.name || selection.agent.name
  const viewer = useAuthStore(state => state.user?.id)
  const address = reachable?.address || agent?.address || (selection.owner ? selection.agent.address : undefined)
  const enabled = selection.owner ? !!address : !!view?.team.on && !!reachable && !error
  // The chat lives on its Mac: when that Mac is offline there is nothing to read, so say so instead of a failed load.
  const online = reachable?.online ?? agent?.online
  const offline = !selection.owner && online === false
  // Keep private chats free of raw message excerpts; show only safe status labels + purpose + work context.
  // The status line above already says Working / Idle / Offline; repeat only a different detail (a wait) (#6242).
  const statusDetail = agent?.status_label && !['working', 'idle', 'offline'].includes(agent.status_label.trim().toLowerCase()) ? agent.status_label : ''
  const teammate = !selection.owner
  // Its owner just shared the chat itself: this card becomes that chat (#6794).
  const shared = teammate && selection.kind === 'app' && !!agent && !!reachable && !agent.chat_private_line
    && ![agent.chat_share, reachable.chat_share].some(share => share === 'agent' || share === 'summaries')
  const sharedKey = shared ? agent.watch_key || agent.key : ''
  const sharedOwner = agent?.owner_id
  useEffect(() => { if (sharedKey) openTeammateAgent(selection.projectId, sharedKey, sharedOwner) }, [selection.projectId, sharedKey, sharedOwner])
  const showAbout = hidden && (teammate || purpose || examples.length > 0 || workContext || statusDetail)
  const fork = teammate && agent?.can_fork ? <ForkTeammateAgent target={selection.target} agent={selection.agent.id} name={name} label="Fork" size="xs" /> : undefined
  const pair = teammate && selection.kind === 'app' && agent?.in_team && !agent?.can_pair_write
    ? <AskToPairButton compact target={selection.target} agentId={selection.agent.id} ownerName={person} request={agent?.pair_request} /> : undefined
  return <section aria-label={`${selection.agent.name} conversation`} className="flex min-h-0 flex-1 flex-col">
    {!hidden && !offline && <TerminalTranscript target={selection.target} agent={selection.agent} working={state === 'Working'} />}
    {showAbout && (
      <div className="min-h-0 flex-1 overflow-y-auto"><div className="mx-auto mt-6 w-full max-w-xl space-y-3 px-4 pb-4">
        <div aria-label="About this agent" className="space-y-2.5 rounded-xl border border-border/70 bg-muted/20 p-4 text-xs">
          {teammate && <p className="text-[10.5px] font-medium uppercase tracking-wide text-muted-foreground">About this agent</p>}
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
          {teammate && <p className="text-[11px] text-muted-foreground">{privateLine}</p>}
        </div>
        {summaries && <TodayCard target={selection.target} name={name} person={owner} />}
      </div></div>
    )}
    <TeammateAsk target={selection.target} address={address} name={name} person={owner && person} self={selection.owner} own={selection.owner ? undefined : rankOwnAskAgents(view?.agents, viewer)} where={place} online={online} enabled={enabled} agent={{cli:reachable?.cli||agent?.cli,engine:reachable?.engine||agent?.engine,model_id:reachable?.model_id||agent?.model_id,reasoning_effort:reachable?.reasoning_effort||agent?.reasoning_effort}} scope={`${selection.identity}:${selection.target.connection}:${selection.target.project}:${selection.agent.id}`}
      actions={fork} beforeSend={pair} share={hidden && teammate ? (summaries ? 'summaries' : 'private') : undefined}
      note={hidden ? (teammate ? undefined : privateLine) : offline ? `${place} is offline, so this chat can't be shown right now. It shows here again when it's back.` : undefined} />
  </section>
}
