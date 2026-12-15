
import { ForkTeammateAgent } from './ForkTeammateAgent'
import { PROJECT_PAGE_BODY, ProjectPageHeader } from '../../components/workspace/ProjectPageHeader'
import { WorkContextChip } from './WorkContextChip'
import { AgentCardPreview } from './AgentCardPreview'
import { OverlapChip } from './OverlapChip'
import { AgentDetailSection } from '../../components/chat/AgentDetailSection'
import { Avatar } from '../../components/ui/Avatar'
import { AudiencePeoplePicker } from './AudiencePeoplePicker'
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
export function ShareCrew({ projectId, onBack, goOnline, people, workspacePath }: { projectId: string; workspacePath?: string; onBack?: () => void; goOnline?: TeamGoOnline; people?: ReactNode }) {
  const state = useTeamTab(projectId, undefined, 'sidebar')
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
  if (!target && state.error) return <div role="alert" className="p-4 text-sm text-muted-foreground">
    <p>{state.error}</p>
    <button type="button" className="mt-2 underline" onClick={state.retry}>Try again</button>
  </div>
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
      <TeamTab projectId={projectId} goOnline={goOnline} onBack={teamTabs ? onBack : undefined} agents={agents} people={people} workspacePath={workspacePath} />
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

export function ShareAgentCard({ agent, target, projectId, compact = false, defaultOpen = false, bare = false, hideShareChoice = false, onSetup, status }: { agent: CrewShareAgent; target: TeamTarget; projectId: string; compact?: boolean; defaultOpen?: boolean; onSetup?: () => void; bare?: boolean; hideShareChoice?: boolean; status?: ReactNode }) {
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
  // The people who may be chosen: everyone in this Team but you (#8197).
  const members = (!agent.team || agent.team === target.project
    ? view?.people?.filter(person => !person.you && person.note !== 'invited') : undefined) || []
  const [picking, setPicking] = useState(false)
  // Pair (who works in this chat) and Share (Let the Team ask it) are two calls (#8197, owner 15 Dec 10:03). Turning
  // Share on with no card yet returns fill_ask and the agent fills its card in its own chat (#8179).
  const save = (body: Record<string, unknown>) => run('ask', async () => {
    const saved = await teamRequest<{ fill_ask?: string }>(where, '/agent-rule', 'POST', { agent_key: key, ...body })
    setPicking(false)
    if (saved?.fill_ask) inChat(saved.fill_ask)
    updated()
  })
  const share = (value: string, people?: string[]) => save({ pair: value, ...(people ? { people } : {}) })
  const ask = agent.ask
  // The rule editor (When others ask) stays one click away, on the viewer's own agent.
  const row = agent.row || view?.agents.find(item => item.key === agent.key && item.mine)
  const busy = Boolean(pending)
  // One small card per agent (owner, 15 Nov mock): name and place with the switch on top, two compact choices, one hint
  // line that follows them. Off greys the choices and says who can still reach it.
  const choice = ask?.share_options.find(option => option.value === ask.pair)
  // Purpose and limits are set up in the agent's own chat, never typed here (owner, 29 Nov, #4715): the server writes
  // the request and refuses a share until both are saved.
  const inChat = (prompt?: string) => {
    const tab = teamAgentChatTab(team, projectId, agent.key)
    if (tab && prompt && sendAgentSetup(tab.tabId, prompt)) { setSetupFor(''); onSetup?.(); return }
    useChatStore.getState().addToast(`Open ${agent.name}'s own chat and ask it to set up its purpose and limits.`, 'info')
  }
  const choose = (value: string) => {
    if (value === 'chosen') { setPicking(true); return }
    if (ask?.pair === value) return
    const option = ask?.share_options.find(item => item.value === value)
    if (option?.setup_ask) setSetupFor(value)
    else void share(value)
  }
  const setupOption = ask?.share_options.find(item => item.value === setupFor && item.setup_ask)
  const segment = (on: boolean) => `max-w-full whitespace-normal px-2.5 py-1.5 text-xs ${on ? 'bg-primary font-medium text-primary-foreground' : 'text-muted-foreground hover:bg-muted'}`
  // Team page (owner, 18 Nov mock, #3084): one line per agent with its switch; the settings open from the row, one line
  // each. The Team menu shows the preview inline.
  const rowLine = agent.line || ''
  // An online agent has no switch: the server's fixed line says how its project shares it (#7878).
  const shareChoice = ask && (ask.can_change || !ask.fixed) && <div className={bare ? 'flex flex-wrap items-center justify-between gap-2' : 'w-full space-y-1.5'}>
    <div className="flex items-center gap-2 text-xs text-muted-foreground">{ask.title}<Saving on={pending === 'ask'}>{null}</Saving></div>
    <div role="radiogroup" data-testid={TID.AGENT_SHARING_SELECT} aria-label={ask.title} title={ask.fixed || undefined} className={`flex overflow-hidden rounded-lg border border-border ${bare ? "" : "w-full"}`}>
      {ask.share_options.map(option => <button key={option.value} type="button" role="radio" data-testid={TID.AGENT_SHARING_OPTION} data-id={option.value} data-selected={ask.pair === option.value ? 'true' : undefined} aria-checked={ask.pair === option.value} disabled={!ask.can_change || busy}
        onClick={() => choose(option.value)}
        className={`flex-1 border-r border-border last:border-r-0 disabled:cursor-not-allowed disabled:opacity-60 ${segment(ask.pair === option.value)}`}>{option.label}</button>)}
    </div>
    {choice?.line && <p className="text-[11px] leading-snug text-muted-foreground">{ask.pair === 'chosen' && ask.line ? ask.line : choice.line}</p>}
    <label className="flex w-full items-start justify-between gap-2 pt-1 text-xs">
      <span className="min-w-0"><span className="block font-medium text-foreground">Let the Team ask it</span><span className="block text-[11px] leading-snug text-muted-foreground">The whole Team and their agents can ask it.</span></span>
      <input type="checkbox" role="switch" aria-label="Let the Team ask it" checked={ask.shared} disabled={!ask.can_change || busy} onChange={event => void save({ share: event.target.checked })} className="mt-0.5 h-4 w-4 accent-primary" />
    </label>
    {picking && <AudiencePeoplePicker members={members} chosen={(ask.people || []).map(person => person.user_id)} connection={target.connection} busy={busy} onSave={people => void share('chosen', people)} onCancel={() => setPicking(false)} />}
    {setupOption && <div role="group" aria-label="Set up before sharing" className="rounded-lg border border-primary/40 bg-primary/5 p-2.5">
      <p className="text-xs font-medium text-foreground">First, tell teammates what it's for</p>
      <p className="mt-0.5 text-[11px] leading-snug text-muted-foreground">{agent.name} will suggest its purpose, features, responsibilities and example requests in this chat. Review them and set limits before sharing.</p>
      <div className="mt-2 flex items-center gap-2">
        <Button size="sm" onClick={() => inChat(setupOption.setup_ask)}>Set up in chat</Button>
        <Button size="sm" variant="ghost" onClick={() => setSetupFor('')}>Cancel</Button>
      </div>
    </div>}
  </div>
  const summary = ask?.summary && <p role="note" className={`${compact ? "mb-2 px-1" : "my-2"} text-xs leading-relaxed text-muted-foreground`}>{ask.summary}</p>
  // The card belongs only to an agent the Team can ask (#8197). The header's Team box shows its own card instead.
  const cardShown = Boolean(ask?.shared) && !hideShareChoice
  // The card teammates see, as they see it, with Edit on it (owner's person, 14 Dec: no title, no repeated purpose, no
  // folded preview). Edit opens the guided review in this chat.
  const preview = cardShown && ask?.can_edit && (ask.on || (bare && ask.purpose)) && <div className="relative rounded-lg border border-border bg-background px-2.5 py-2">
    {ask.change_ask && <button type="button" disabled={busy} className="absolute right-2 top-2 rounded-md border border-border bg-background px-2 py-1 text-[11px] hover:bg-muted" onClick={() => inChat(ask.change_ask)}>{ask.needs_setup ? 'Set up' : 'Edit'}</button>}
    <AgentCardPreview card={{ name: agent.name, purpose: ask.purpose, limits: ask.limits, features: row?.features, responsibilities: row?.responsibilities, examples: row?.examples, workContext: row?.work_context }} className={ask.change_ask ? 'pr-12' : ''} />
  </div>
  const settings = <>
    {ask && (ask.note || (!ask.can_change && ask.fixed)) && <p className="mt-1.5 text-xs text-amber-600 dark:text-amber-400">{ask.note || ask.fixed}</p>}
    {cardShown && ask?.on && !ask.purpose?.trim() && <p className="mt-1.5 text-xs text-muted-foreground">A purpose helps teammates find this agent</p>}
    {preview && (bare ? <div className="mt-2 space-y-1.5">{preview}</div> : <section aria-label="What teammates see" className="mt-3 min-w-0 space-y-1.5">
      <div className="text-xs text-muted-foreground">What teammates see</div>
      {preview}
    </section>)}
    {!ask && status}
  </>
  const failure = error && <p role="alert" className="mt-1.5 text-xs text-destructive">{error}</p>
  if (compact && bare) {
    const showPurposeNote = Boolean(cardShown && ask?.on && !ask.purpose?.trim())
    const showNote = Boolean(ask && (ask.note || (!ask.can_change && ask.fixed)))
    const showStandalonePurpose = Boolean(cardShown && !preview && ask?.purpose)
    if (hideShareChoice && !preview && !showPurposeNote && !showNote && !showStandalonePurpose && !failure && !(!ask && status)) return null
    return <div id={`header-agent-card-${agent.team ? `${agent.team}-` : ''}${agent.key}`} className={hideShareChoice ? 'pt-1 text-xs' : 'border-t border-border pt-2 text-xs'}>
      {!hideShareChoice && agent.team_name && <p className="mb-1.5 font-medium text-foreground">{agent.team_name}</p>}
      {showStandalonePurpose && <p className="mb-2 text-muted-foreground">{ask?.purpose}</p>}
      {!hideShareChoice && shareChoice}
      {settings}
      {failure}
    </div>
  }
  if (compact) return <div id={`header-agent-card-${agent.team ? `${agent.team}-` : ''}${agent.key}`} className="text-xs">
    <AgentDetailSection title={agent.team_name ? `Sharing · ${agent.team_name}` : 'Sharing'} value={choice?.label} summary={summary} defaultOpen={defaultOpen}>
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
export function HeaderAgentSharing({ projectId, agentKey, status, defaultOpen = false, bare = false, hideShareChoice = false, onSetup }: { projectId: string; agentKey: string; status?: ReactNode; defaultOpen?: boolean; onSetup?: () => void; bare?: boolean; hideShareChoice?: boolean }) {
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
  return <>{target && agents.map((agent, i) => <ShareAgentCard key={`${agent.team || ''}:${agent.key}`} agent={agent} target={target} projectId={projectId} compact defaultOpen={defaultOpen} bare={bare} hideShareChoice={hideShareChoice} onSetup={onSetup} status={i === agents.length - 1 ? status : undefined} />)}{!agents.length && status}{target && !shown && !error && <p role="status" className="border-t border-border px-1 py-2 text-xs text-muted-foreground">Loading sharing…</p>}{error && <p role="alert" className="text-xs text-destructive">{error}</p>}</>
}
