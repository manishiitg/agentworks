import { ForkTeammateAgent } from './ForkTeammateAgent'
import { PROJECT_PAGE_BODY, ProjectPageHeader } from '../../components/workspace/ProjectPageHeader'
import { WorkContextChip } from './WorkContextChip'
import { OverlapChip } from './OverlapChip'
import { AgentDetailSection } from '../../components/chat/AgentDetailSection'
import { Avatar } from '../../components/ui/Avatar'
import { useEffect, useState, type ReactNode } from 'react'
import { openTerminalConversation } from './terminalConversationSelection'
import { ChevronDown, ChevronRight, Search, X } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { useChatStore } from '../../stores/useChatStore'
import { fillLastAgentDraft, sendAgentSetup } from '../../utils/agentPurposeDraft'
import { teamAgentChatTab } from './AgentSharingRow'
import { openTeammateAgent } from './openTeammateAgent'
import { Saving, TeamTab, teamSettlingServer, type TeamGoOnline } from './TeamTab'
import { crewSharePage, teamChanged, teamFailure, teamRequest, useTeamTab, type CrewShareAgent, type CrewSharePage, type TeamTarget } from './teamApi'
import { TID } from '../../testids'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../../utils/chatIdentity'

/** Opens the viewer's own agent they used last with the words in its chat box, not sent; nothing is saved by this page. */
const toOwnAgent = (projectId: string, draft: string) => {
  if (!fillLastAgentDraft(projectId, draft)) useChatStore.getState().addToast('Open one of your agents in this project, then ask from there.', 'error')
}

/**
 * The Team page (owner, 11 Nov: Share split into Team and Online; 12 Nov: Share agents moved into Team › Agents). It
 * prints the server's /share reply: the team option's title, line and status, the Team (the first-time wizard,
 * People, Activity, Sync), and the Agents tab: Ask per agent. With the Team off there are no tabs, so the
 * agents follow People. The server writes every line and says what this person may change; the page prints it and
 * sends their change to the existing routes. The same page for the owner and every teammate.
 */
export function ShareCrew({ projectId, onBack, goOnline, people }: { projectId: string; onBack?: () => void; goOnline?: TeamGoOnline; people?: ReactNode }) {
  const state = useTeamTab(projectId)
  const { target } = state
  const [page, setPage] = useState<CrewSharePage>()
  const [error, setError] = useState('')
  useEffect(() => {
    setPage(undefined)
    setError('')
    if (!target) return
    let active = true
    const identity = captureChatIdentity()
    // A project that just went online may not answer at once (#3797): try again while it settles, then show the error.
    let timer: ReturnType<typeof setTimeout> | undefined
    const load = () => void crewSharePage(target)
      .then(data => { if (active && isChatIdentityCurrent(identity)) { setPage(data); setError('') } })
      .catch(e => { if (!active || !isChatIdentityCurrent(identity)) return; if (teamSettlingServer(projectId)) timer = setTimeout(load, 2000); else setError(teamFailure(e).message) })
    load()
    window.addEventListener('agentworks:team-updated', load)
    return () => { active = false; clearTimeout(timer); window.removeEventListener('agentworks:team-updated', load) }
  }, [target?.project, target?.connection, target?.sshConnection]) // eslint-disable-line react-hooks/exhaustive-deps
  // The Mac app's own Crew before Mac online pairs it has no server copy yet: its Team switch.
  if (state.unbound) return <TeamTab projectId={projectId} goOnline={goOnline} onBack={onBack} />
  // Someone who can't read the Team tab still reaches who can use this online project.
  if (people && (!page || !target) && (error || state.error)) return <div><ProjectPageHeader title="People" onBack={onBack}/><div className={PROJECT_PAGE_BODY}>{people}</div></div>
  if (!page || !target) return error ? <p role="alert" className="p-4 text-xs text-muted-foreground">{error}</p> : <p role="status" className="p-4 text-sm text-muted-foreground">{teamSettlingServer(projectId) ? `Putting this project online on ${teamSettlingServer(projectId)}…` : 'Loading…'}</p>
  const option = page.options.find(item => item.key === 'team')
  if (!option) return null
  // With the Team on, the Team page starts with its tabs and the back arrow beside them, like every other side panel
  // page (owner, 11 Nov: "follow what we have everywhere"; YourComputerPanel, 4 Nov: no title row).
  const teamOn = !!state.view?.team.on
  // people: an online project, which has the page's tabs without a Team of its own.
  const teamTabs = !!people || teamOn && !state.view?.new_team
  const agents = <ShareAgents page={page} target={target} projectId={projectId} />
  return <div>
    {!teamTabs && <ProjectPageHeader title={option.title} onBack={onBack} actions={<span className={`shrink-0 whitespace-nowrap text-xs ${option.on ? 'text-emerald-600 dark:text-emerald-400' : 'text-muted-foreground'}`}>{option.status}</span>}/>}
    <div className={teamTabs ? '' : PROJECT_PAGE_BODY}>
      {!teamTabs && option.line && <p className="text-xs text-muted-foreground">{option.line}</p>}
      {error && <p role="alert" className={teamTabs ? 'px-4 pt-3 text-xs text-destructive' : 'text-xs text-destructive'}>{error}</p>}
      <TeamTab projectId={projectId} goOnline={goOnline} onBack={teamTabs ? onBack : undefined} agents={agents} people={people} />
      {!people && !teamOn && !state.view?.new_team && agents}
    </div>
  </div>
}

/** Team › Agents: teammates first, then own sharing cards. A project's functions are offered through bots (owner, 8 Dec). */

function matchesAgentSearch(needle: string, parts: Array<string | number | undefined>): boolean {
  if (!needle) return true
  return parts.some(part => part !== undefined && String(part).toLowerCase().includes(needle))
}

function ShareAgents({ page, target, projectId }: { page: CrewSharePage; target: TeamTarget; projectId: string }) {
  const [query, setQuery] = useState('')
  const needle = query.trim().toLowerCase()
  const allShared = page.shared_with_you || []
  const totalAgents = allShared.reduce((sum, person) => sum + person.items.length, 0) + page.agents.length
  const shared = needle
    ? allShared
        .map(person => ({
          ...person,
          items: person.items.filter(item =>
            matchesAgentSearch(needle, [
              person.name,
              person.where,
              item.name,
              item.purpose,
              item.line,
              item.copy_line,
              item.work_context?.branch,
              item.work_context?.issue_ref,
              item.work_context?.pr_number ? `#${item.work_context.pr_number}` : undefined,
              item.work_context?.pr_title,
            ]),
          ),
        }))
        .filter(person => person.items.length > 0)
    : allShared
  const ownAgents = needle
    ? page.agents.filter(agent =>
        matchesAgentSearch(needle, [
          agent.name,
          agent.line,
          agent.hint,
          agent.team_name,
          agent.ask?.purpose,
          agent.row?.purpose,
          agent.row?.work_context?.branch,
          agent.row?.work_context?.issue_ref,
          agent.row?.work_context?.pr_number ? `#${agent.row.work_context.pr_number}` : undefined,
          agent.row?.work_context?.pr_title,
        ]),
      )
    : page.agents
  const matchedAgents = shared.reduce((sum, person) => sum + person.items.length, 0) + ownAgents.length
  return <div className="space-y-2.5">
    {totalAgents > 0 && (
      <div className="relative flex items-center">
        <Search className="pointer-events-none absolute left-2.5 h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
        <input
          type="text"
          value={query}
          onChange={e => setQuery(e.target.value)}
          onKeyDown={e => { if (e.key === 'Escape' && query) { e.stopPropagation(); setQuery('') } }}
          placeholder="Search agents by name, person, purpose, PR, or issue…"
          aria-label="Search agents"
          className="w-full rounded-lg border border-border bg-background py-1.5 pl-8 pr-20 text-xs text-foreground placeholder:text-muted-foreground focus:outline-none focus:ring-2 focus:ring-ring"
        />
        {query && (
          <span className="absolute right-1.5 flex items-center gap-1 text-[11px] text-muted-foreground">
            <span>{matchedAgents} of {totalAgents}</span>
            <button
              type="button"
              aria-label="Clear agent search"
              onClick={() => setQuery('')}
              className="grid h-5 w-5 place-items-center rounded hover:bg-muted hover:text-foreground"
            >
              <X className="h-3 w-3" aria-hidden="true" />
            </button>
          </span>
        )}
      </div>
    )}
    {needle && matchedAgents === 0 && (
      <p className="px-1 text-xs text-muted-foreground">No agents match “{query.trim()}”.</p>
    )}
    {/* Teammates' agents (owner, 18 Nov mock, #3084): one group per person, then one line per agent: name · state,
        Watch only when its chat is shared live, Ask through the viewer's own agent. No switches, they are the teammate's. */}
    {shared.length > 0 && <>
      <p className="px-1 pt-2 text-xs font-medium text-muted-foreground">Teammates' agents</p>
      {shared.map(person => <div key={person.name} className="rounded-xl border border-border">
        <div className="flex items-center gap-2 border-b border-border px-3 py-2"><Avatar {...person} name={person.name} connection={target.connection} className="h-6 w-6 text-xs" /><span className="text-sm font-medium">{person.name}</span>{person.where && <span className="text-xs text-muted-foreground">· {person.where}</span>}</div>
        {person.items.map(item => {
          // The row opens the agent's chat (#4730): its conversation when shared live, else its Ask box; its purpose is under the name.
          const open = item.terminal_agent_id ? () => openTerminalConversation(projectId, target, { id: item.terminal_agent_id!, name: item.name }) : item.key ? () => openTeammateAgent(projectId, item.key!, item.owner_id) : undefined
          const ask = item.address ? () => toOwnAgent(projectId, `Ask ${person.name}'s ${item.name} (${item.address}): `) : undefined
          const status = <><span className="font-medium text-foreground">{item.name}</span> <span className={`text-xs ${item.working ? 'text-emerald-600 dark:text-emerald-400' : 'text-muted-foreground'}`}>· {item.line}</span></>
          // Its chat copy on the server (the server's line: copied, size and when, or still copying): what Fork reads.
          const about = <><span className="block truncate">{status}</span>{(item.work_context?.team_issue || !!item.overlaps?.length) && <span className="mt-0.5 flex flex-wrap items-center gap-1">{item.work_context && <WorkContextChip workContext={item.work_context} compact />}{!!item.overlaps?.length && <OverlapChip overlaps={item.overlaps} compact />}</span>}{item.purpose && <span className="block truncate text-xs text-muted-foreground" title={item.purpose}>{item.purpose}</span>}{item.copy_line && <span className="block truncate text-[11px] text-muted-foreground" title={item.copy_line}>{item.copy_line}</span>}</>
          return <div key={person.name + item.name + item.line} className="flex items-center gap-2 px-3 py-1.5 text-sm hover:bg-muted/50">
            {open ? <button type="button" title={`Open ${person.name}'s ${item.name}`} onClick={open} className="min-w-0 flex-1 text-left">{about}</button> : <span className="min-w-0 flex-1">{about}</span>}
            {item.agent_id && <ForkTeammateAgent target={target} agent={item.agent_id} name={item.name} label="Fork" />}
            {ask && <button type="button" title={`Ask ${person.name}'s ${item.name} from your agent`} onClick={ask} className="shrink-0 text-xs text-primary hover:underline">Ask</button>}
          </div>
        })}
      </div>)}
    </>}
    {ownAgents.length > 0 && <div className="flex items-center gap-2 px-1"><p className="text-xs font-medium text-muted-foreground">Your agents</p>
      {page.agents_setup_ask && <button type="button" onClick={() => toOwnAgent(projectId, page.agents_setup_ask || '')} className="ml-auto text-xs text-primary hover:underline">✦ Ask AI to configure</button>}</div>}
    {ownAgents.map(agent => <ShareAgentCard key={`${agent.team || ''}:${agent.key}`} agent={agent} target={target} projectId={projectId} />)}
    {!needle && page.agents_empty && <p className="text-xs text-muted-foreground">{page.agents_empty}</p>}
  </div>
}

export function ShareAgentCard({ agent, target, projectId, compact = false, defaultOpen = false, bare = false, status }: { agent: CrewShareAgent; target: TeamTarget; projectId: string; compact?: boolean; defaultOpen?: boolean; bare?: boolean; status?: ReactNode }) {
  const team = useTeamTab(projectId)
  const { view } = team
  const [pending, setPending] = useState('')
  const [error, setError] = useState('')
  const [setupFor, setSetupFor] = useState('')
  const [open, setOpen] = useState(false)
  // An online project's agent is shared in the Team the project is in: its changes go there, by that Team's key.
  const where: TeamTarget = { project: agent.team || target.project, connection: target.connection, ...(target.sshConnection ? { sshConnection: target.sshConnection } : {}) }
  const key = agent.team_key || agent.key
  const run = async (key: string, save: () => Promise<unknown>) => {
    setPending(key); setError('')
    try { await save(); return true } catch (e) { setError(teamFailure(e).message); return false } finally { setPending('') }
  }
  const updated = teamChanged
  // Two settings (owner, 1 Dec; layout #5126, Summaries only #5143): who can ask it (Private / Team; Private is Only me, 10 Dec #6898) and, under Team,
  // what teammates see of the chat (Whole chat / Summaries only = agent-rule chat_level).
  const share = (value: string) => run('ask', async () => { await teamRequest(where, '/agent-rule', 'POST', { agent_key: key, share: value }); updated() })
  const setChatLevel = (value: 'whole' | 'summaries' | 'private') => run('level', async () => { await teamRequest(where, '/agent-rule', 'POST', { agent_key: key, chat_level: value }); updated() })
  const rule = (field: string, change: { audience?: 'whole_team' | 'chosen'; chosen_people?: string[] }) => run(field, async () => { await teamRequest(where, '/agent-rule', 'POST', { agent_key: key, ...change }); updated() })
  const ask = agent.ask
  // The rule editor (When others ask) stays one click away, on the viewer's own agent.
  const row = agent.row || view?.agents.find(item => item.key === agent.key && item.mine)
  const busy = Boolean(pending)
  // One small card per agent (owner, 15 Nov mock): name and place with the switch on top, two compact choices, one hint
  // line that follows them. Off greys the choices and says who can still reach it.
  const choice = ask?.share_options.find(option => option.value === ask.share)
  // Who may ask: the whole Team or chosen people (the server's audience). The picker lists current members, not you;
  // chosen_people is always the complete list, and Chosen with nobody means nobody else.
  const members = (agent.members || view?.people || []).filter(person => !person.you && person.note !== 'you' && person.note !== 'invited')
  const picked = (row?.chosen_people || []).map(person => person.user_id)
  const togglePerson = (id: string) => void rule('who', { audience: 'chosen', chosen_people: picked.includes(id) ? picked.filter(item => item !== id) : [...picked, id] })
  // Purpose and limits are set up in the agent's own chat, never typed here (owner, 29 Nov, #4715): the server writes
  // the request and refuses a share until both are saved.
  const inChat = (prompt?: string) => {
    const tab = teamAgentChatTab(team, projectId, agent.key)
    if (tab && prompt && sendAgentSetup(tab.tabId, prompt)) { setSetupFor(''); return }
    useChatStore.getState().addToast(`Open ${agent.name}'s own chat and ask it to set up its purpose and limits.`, 'info')
  }
  const choose = (value: string) => {
    if (ask?.share === value) return
    const option = ask?.share_options.find(item => item.value === value)
    if (option?.setup_ask) setSetupFor(value)
    else void share(value)
  }
  const setupOption = ask?.share_options.find(item => item.value === setupFor && item.setup_ask)
  const segment = (on: boolean) => `max-w-full whitespace-normal px-2.5 py-1.5 text-xs ${on ? 'bg-primary font-medium text-primary-foreground' : 'text-muted-foreground hover:bg-muted'}`
  // Team page (owner, 18 Nov mock, #3084): one line per agent with its switch; the settings open from the row, one line
  // each. The header keeps the summary visible and groups the controls under Sharing.
  const audienceLine = row?.audience === 'chosen' ? 'chosen people' : 'everyone'
  const rowLine = [agent.line, ask ? (ask.on ? audienceLine : '') : ''].filter(Boolean).join(' · ')
  // Share card (owner-approved mockup, 1 Dec, #5143): Only me / Team first; Team opens who can ask it and what
  // teammates see of the chat (Whole chat / Summaries only / Private), then the For teammates rows. Every line is the server's.
  const chatChoice = ask?.chat_level || (ask?.chat_share === 'summaries' ? 'summaries' : ask?.chat_private ? 'private' : 'whole')
  const whoCanAsk = row?.audience && <section aria-label="Who can ask it" className="space-y-1.5">
    <div className="flex items-center gap-2 text-xs text-muted-foreground">Who can ask it<Saving on={pending === 'who'}>{null}</Saving></div>
    <span role="radiogroup" aria-label="Who can ask" className="flex w-full overflow-hidden rounded-lg border border-border">
      {([['whole_team', 'Everyone on the team'], ['chosen', 'People I pick']] as const).map(([value, label]) => <button key={value} type="button" role="radio" aria-checked={row.audience === value} disabled={busy}
        onClick={() => { if (row.audience !== value) void rule('who', value === 'chosen' ? { audience: 'chosen', chosen_people: picked } : { audience: 'whole_team' }) }}
        className={`flex-1 border-r border-border last:border-r-0 ${segment(row.audience === value)}`}>{label}</button>)}
    </span>
    {row.audience === 'chosen' && <span role="group" aria-label="Chosen people" className="flex flex-wrap items-center gap-1.5">
      {(row.chosen_people || []).map(person => <span key={person.user_id} className="inline-flex items-center gap-1 rounded-full border border-border bg-muted/60 px-2 py-0.5 text-xs">{person.name}
        <button type="button" aria-label={`Remove ${person.name}`} disabled={busy} onClick={() => togglePerson(person.user_id)} className="text-muted-foreground hover:text-foreground">✕</button></span>)}
      {members.some(person => !picked.includes(person.user_id))
        ? <select name="agent-sharing-add-person" aria-label="Add person" value="" disabled={busy} onChange={event => { if (event.target.value) togglePerson(event.target.value) }}
            className="rounded-full border border-dashed border-border bg-transparent px-2 py-0.5 text-xs text-primary">
            <option value="">+ Add person</option>
            {members.filter(person => !picked.includes(person.user_id)).map(person => <option key={person.user_id} value={person.user_id}>{person.name}</option>)}
          </select>
        : members.length === 0 && <span className="text-xs text-muted-foreground">Nobody else is on the Team yet.</span>}
    </span>}
  </section>
  const chatLevelBars: Record<string, number> = { summaries: 1, whole: 2 }
  const chatOptions = ask?.chat_options?.length ? <div role="radiogroup" aria-label="What they see of your chat" className="space-y-1">
    <div className="flex items-center gap-2 text-xs text-muted-foreground">What they see of your chat<Saving on={pending === 'level'}>{null}</Saving></div>
    {ask.chat_options.map(option => <button key={option.value} type="button" role="radio" data-testid={TID.AGENT_SHARING_OPTION} data-id={option.value} data-selected={chatChoice === option.value ? 'true' : undefined} aria-checked={chatChoice === option.value} disabled={!ask.can_change || busy}
      onClick={() => { if (chatChoice !== option.value) void setChatLevel(option.value) }}
      className={`flex w-full items-start gap-2 rounded-lg border px-2.5 py-2 text-left ${chatChoice === option.value ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted/50'} disabled:cursor-not-allowed disabled:opacity-60`}>
      <span aria-hidden className={`mt-0.5 h-3 w-3 shrink-0 rounded-full border ${chatChoice === option.value ? 'border-[3.5px] border-primary' : 'border-muted-foreground/50'}`} />
      <span className="min-w-0 flex-1"><span className="block text-xs font-medium text-foreground">{option.label}</span><span className="block text-[11px] leading-snug text-muted-foreground">{option.line}</span></span>
      {/* How much of the chat teammates get, as level bars (owner, 7 Dec, #6086). */}
      {chatLevelBars[option.value] && <span aria-hidden className="mt-0.5 flex shrink-0 gap-0.5">{[1, 2].map(bar => <span key={bar} className={`h-3 w-1.5 rounded-sm ${bar <= chatLevelBars[option.value] ? 'bg-primary' : 'bg-muted'}`} />)}</span>}
    </button>)}
    {ask.copy_line && <p className="text-[11px] text-muted-foreground">{ask.copy_line}</p>}
  </div> : null
  const shareChoice = ask && <div className="w-full space-y-1.5">
    <div className="flex items-center gap-2 text-xs text-muted-foreground">{ask.title}<Saving on={pending === 'ask'}>{null}</Saving></div>
    <div role="radiogroup" data-testid={TID.AGENT_SHARING_SELECT} aria-label={ask.title} title={ask.fixed || undefined} className="flex w-full overflow-hidden rounded-lg border border-border">
      {ask.share_options.map(option => <button key={option.value} type="button" role="radio" data-testid={TID.AGENT_SHARING_OPTION} data-id={option.value} data-selected={ask.share === option.value ? 'true' : undefined} aria-checked={ask.share === option.value} disabled={!ask.can_change || busy}
        onClick={() => choose(option.value)}
        className={`flex-1 border-r border-border last:border-r-0 disabled:cursor-not-allowed disabled:opacity-60 ${segment(ask.share === option.value)}`}>{option.label}</button>)}
    </div>
    {choice?.line && <p className="text-[11px] leading-snug text-muted-foreground">{choice.line}</p>}
    {setupOption && <div role="group" aria-label="Set up before sharing" className="rounded-lg border border-primary/40 bg-primary/5 p-2.5">
      <p className="text-xs font-medium text-foreground">First, tell teammates what it's for</p>
      <p className="mt-0.5 text-[11px] leading-snug text-muted-foreground">{agent.name} needs a purpose and limits before it's shared. It will suggest them in its own chat; you just pick.</p>
      <div className="mt-2 flex items-center gap-2">
        <Button size="sm" onClick={() => inChat(setupOption.setup_ask)}>Set up in chat</Button>
        <Button size="sm" variant="ghost" onClick={() => setSetupFor('')}>Cancel</Button>
      </div>
    </div>}
    {ask.on && ask.can_edit && <div className="ml-1 space-y-3 border-l-2 border-border pl-3 pt-1">{whoCanAsk}{chatOptions}</div>}
  </div>
  const summary = ask?.summary && <p role="note" className={`${compact ? "mb-2 px-1" : "my-2"} text-xs leading-relaxed text-muted-foreground`}>{ask.summary}</p>
  const settings = <>
    {ask && (ask.note || (!ask.can_change && ask.fixed)) && <p className="mt-1.5 text-xs text-amber-600 dark:text-amber-400">{ask.note || ask.fixed}</p>}
    {ask?.can_edit && ask.on && <section aria-label="For teammates" className="mt-3 min-w-0">
      <div className="text-xs text-muted-foreground">For teammates</div>
      <div className="min-w-0 divide-y divide-border/50">
        <div className="flex min-w-0 items-center gap-3 py-2"><span className="max-w-[45%] shrink-0 text-xs text-muted-foreground">Purpose</span><span className="min-w-0 flex-1 truncate text-right" title={ask.purpose}>{ask.purpose || 'None yet'}</span></div>
        <div className="min-w-0 space-y-0.5 py-2"><div className="flex min-w-0 items-center gap-3"><span className="max-w-[45%] shrink-0 text-xs text-muted-foreground">When others ask</span><span className="min-w-0 flex-1 truncate text-right" title={ask.limits}>{ask.limits || 'None yet'}</span></div>
          <p className="text-[11px] text-muted-foreground">Your agent follows this when asked, and it goes with every read as guidance.</p></div>
        {ask.change_ask && <div className="py-1.5"><button type="button" disabled={busy} className="text-[11px] text-primary hover:underline" onClick={() => inChat(ask.change_ask)}>{ask.needs_setup ? 'Set up in chat' : 'Change in chat'}</button></div>}
      </div>
    </section>}
    {!ask && status}
  </>
  const failure = error && <p role="alert" className="mt-1.5 text-xs text-destructive">{error}</p>
  if (compact && bare) return <div id={`header-agent-card-${agent.team ? `${agent.team}-` : ''}${agent.key}`} className="border-t border-border pt-2 text-xs">
    {agent.team_name && <p className="mb-1.5 font-medium text-foreground">{agent.team_name}</p>}
    {summary}
    <div className="mt-2">{shareChoice}</div>
    {settings}
    {failure}
  </div>
  if (compact) return <div id={`header-agent-card-${agent.team ? `${agent.team}-` : ''}${agent.key}`} className="text-xs">
    <AgentDetailSection title={agent.team_name ? `Sharing · ${agent.team_name}` : 'Sharing'} value={ask?.on && ask.needs_setup ? `${choice?.label} · Needs setup` : choice?.label} summary={summary} defaultOpen={defaultOpen}>
      {shareChoice}
      {settings}
    </AgentDetailSection>
    {failure}
  </div>
  return <div id={`team-agent-card-${agent.key}`} className="rounded-xl border border-border bg-card px-3.5 py-2 text-sm">
    <div className="flex items-center gap-2.5">
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex min-w-0 flex-1 items-center gap-2 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        {open ? <ChevronDown aria-hidden className="h-3.5 w-3.5 shrink-0 text-muted-foreground" /> : <ChevronRight aria-hidden className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />}
        <span className="shrink-0 truncate font-semibold">{agent.name}</span>
        {row?.work_context && <WorkContextChip workContext={row.work_context} compact />}
        {!!row?.overlaps?.length && <OverlapChip overlaps={row.overlaps} compact />}
        {rowLine && <span title={agent.hint || undefined} className="min-w-0 truncate text-xs text-muted-foreground">{rowLine}</span>}
      </button>
      {ask?.on && ask.needs_setup && <span title="Shared without a purpose or limits: set them up in its own chat" className="shrink-0 rounded-full bg-amber-500/15 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-400">Needs setup</span>}
      {choice && <span className="shrink-0 rounded-full bg-muted/70 px-2 py-0.5 text-[11px] font-medium text-muted-foreground">{choice.label}</span>}
    </div>
    {open && <div className="mt-1 min-w-0 pl-5 text-xs">{summary}{shareChoice}{settings}</div>}
    {failure}
  </div>
}

// The last Share page the server sent per Team, shown at once when the card opens again while a fresh read runs:
// the read goes through the Team's server and took ~1.7 s, so every open showed "Loading sharing…" first (1 Dec).
const lastSharePages = new Map<string, CrewSharePage>()
onChatIdentityInvalidate(() => { lastSharePages.clear() })

/** Header and right panel render the very same server-backed agent card. */
export function HeaderAgentSharing({ projectId, agentKey, status, defaultOpen = false, bare = false }: { projectId: string; agentKey: string; status?: ReactNode; defaultOpen?: boolean; bare?: boolean }) {
  const { target } = useTeamTab(projectId)
  const identity = captureChatIdentity()
  const scope = JSON.stringify([identity, projectId, agentKey, target?.project, target?.connection])
  const pageKey = JSON.stringify([identity, projectId, target?.project, target?.connection])
  const [page, setPage] = useState<{ scope: string; value: CrewSharePage }>()
  const [error, setError] = useState('')
  const kept = lastSharePages.get(pageKey)
  const shown = page?.scope === scope ? page : kept ? { scope, value: kept } : undefined
  useEffect(() => {
    setError('')
    if (!target) return
    let active = true
    const capturedIdentity = captureChatIdentity()
    const load = () => void crewSharePage(target)
      .then(value => {
        if (!active || !isChatIdentityCurrent(capturedIdentity)) return
        lastSharePages.set(pageKey, value)
        setPage({ scope, value })
        setError('')
      })
      .catch(e => { if (active && isChatIdentityCurrent(capturedIdentity)) setError(teamFailure(e).message) })
    load(); window.addEventListener('agentworks:team-updated', load)
    return () => { active = false; window.removeEventListener('agentworks:team-updated', load) }
  }, [identity, pageKey, scope, projectId, agentKey, target?.project, target?.connection])
  // An online project's agent has one card per Team that uses the project, all under the agent's own key.
  const agents = shown ? shown.value.agents.filter(item => item.key === agentKey) : []
  return <>{target && agents.map((agent, i) => <ShareAgentCard key={`${agent.team || ''}:${agent.key}`} agent={agent} target={target} projectId={projectId} compact defaultOpen={defaultOpen} bare={bare} status={i === agents.length - 1 ? status : undefined} />)}{!agents.length && status}{target && !shown && !error && <p role="status" className="border-t border-border px-1 py-2 text-xs text-muted-foreground">Loading sharing…</p>}{error && <p role="alert" className="text-xs text-destructive">{error}</p>}</>
}
