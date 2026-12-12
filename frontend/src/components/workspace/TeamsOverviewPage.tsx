import { draftCatchUp } from '../../products/work/catchUpDraft'
import { useState } from 'react'
import { Sparkles, Users } from 'lucide-react'
import { WorkspacePageHeader } from './WorkspacePageHeader'
import { Avatar, type AvatarFields } from '../ui/Avatar'
import { CodingCliIcon, UsedAppChips } from '../chat/CodingCliIcon'
import { timeAgo } from '../scheduler/scheduleRuns/helpers'
import { openCrewTeam, useTeamCrews, type AdminPerson, type MonitorSource } from './TeamMonitor'
import { useTeamMonitorInHeader } from './teamMonitorPref'
import type { TeamLiveView } from './TeamLiveAgents'
import { TeamOverviewDetails, type TeamOverviewPerson } from '../../products/work/TeamOverview'
import { WorkContextChip } from '../../products/work/WorkContextChip'
import { OverlapChip } from '../../products/work/OverlapChip'
import { TeamCatchUpModal, type CatchUpMemberOption } from '../../products/work/TeamCatchUp'
import type { TeamTarget } from '../../products/work/teamApi'

// The Teams overview (owner, 25 Nov, mockup "Teams overview page"): every Team and person on every connected server
// on one page, opened from the Team menu's "Open overview". The server words every line, count and status.
type Card = { key: string; source: MonitorSource; crewId: string; live: TeamLiveView; networkId: string }

const capital = (text: string) => text.charAt(0).toUpperCase() + text.slice(1)
const short = (at?: string) => at ? timeAgo(at).replace(/ ago$/, '') : ''
const section = 'mb-2 mt-6 text-[10px] font-medium uppercase tracking-wide text-muted-foreground'
const grid = 'grid items-start gap-3 [grid-template-columns:repeat(auto-fill,minmax(20rem,1fr))]'
const card = 'min-w-0 rounded-xl border border-border bg-card p-3'
const sub = 'truncate text-[11px] text-muted-foreground'

function Segmented<T extends string>({ label, value, options, onChange }: { label: string; value: T; options: [T, string][]; onChange: (v: T) => void }) {
  return <span role="radiogroup" aria-label={label} className="inline-flex rounded-md bg-muted p-0.5 text-xs">
    {options.map(([v, text]) => <button key={v} type="button" role="radio" aria-checked={value === v} onClick={() => onChange(v)} className={`rounded px-2.5 py-1 ${value === v ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground'}`}>{text}</button>)}
  </span>
}

function Status({ working, quiet }: { working?: string; quiet?: string }) {
  if (working) return <span className="shrink-0 rounded-full bg-emerald-500/10 px-2 py-px text-[11px] font-medium text-emerald-700 dark:text-emerald-400">{working}</span>
  return quiet ? <span className="shrink-0 text-[11px] text-muted-foreground">{quiet}</span> : null
}

function Face({ name, working, avatar, connection }: { name: string; working?: boolean; avatar?: AvatarFields; connection?: string }) {
  return <span className="relative inline-flex shrink-0"><Avatar {...avatar} name={name} connection={connection} className="h-[18px] w-[18px] shrink-0 rounded-full text-[9px]" />{working && <span aria-label="Working" className="absolute -bottom-px -right-px h-1.5 w-1.5 rounded-full border border-card bg-emerald-500" />}</span>
}

function Quiet({ label, names }: { label: string; names: { key: string; name: string; open?: () => void }[] }) {
  if (!names.length) return null
  return <details className="group mt-3"><summary className="cursor-pointer list-none text-xs text-muted-foreground hover:text-foreground">{label} <span className="inline-block transition-transform group-open:rotate-90">›</span></summary>
    <div className="mt-2 flex flex-wrap gap-1.5">{names.map(n => <button key={n.key} type="button" disabled={!n.open} onClick={n.open} className="rounded-full border border-border bg-background px-2.5 py-0.5 text-xs hover:border-muted-foreground">{n.name}</button>)}</div>
  </details>
}

function TeamCard({ c, period, onCatchUp }: { c: Card; period: 'day' | 'week'; onCatchUp: (target: TeamTarget, teamName: string, members: CatchUpMemberOption[], users?: string[]) => void }) {
  const [open, setOpen] = useState(false)
  const o = c.live.overview, work = c.live.work
  const target = { project: c.live.project_id || c.crewId, connection: c.live.connection || c.source.connectionId }
  const seenMembers = new Set<string>()
  const members: CatchUpMemberOption[] = []
  for (const p of c.live.people || []) {
    if (seenMembers.has(p.user_id)) continue
    seenMembers.add(p.user_id)
    members.push({ user_id: p.user_id, name: p.name, you: p.you })
  }
  const waitingCount = (c.live.needs?.length || 0) + (c.live.agents || []).filter(a => a.activity === 'waiting').length
  // An opened card takes the whole row, so its chats and tokens have room.
  return <div className={`${card} ${open ? 'col-span-full' : ''}`}>
    <div className="flex min-w-0 items-baseline gap-2"><button type="button" onClick={() => openCrewTeam(c.source.connectionId, c.crewId)} className="min-w-0 flex-1 truncate text-left text-sm font-semibold hover:underline">{c.live.name || 'Team'}</button><Status working={work?.working ? work.label : undefined} quiet={work?.last_worked_label} /></div>
    <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-[11px] text-muted-foreground">
      <span>{members.length} {members.length === 1 ? 'person' : 'people'}</span>
      {waitingCount > 0 && <span className="rounded-full bg-amber-500/15 px-2 py-px font-medium text-amber-700 dark:text-amber-300">{waitingCount} waiting on a person</span>}
    </div>
    {o?.done && <p className={`mt-1 ${sub}`} title={o.done}>{capital(o.label)}: {o.done}</p>}
    {o?.now.map((n, i) => <p key={i} title={`${n.person} · ${n.agent}`} className="mt-1.5 flex min-w-0 items-center gap-1.5 text-xs"><Face name={n.person} working /><span className="shrink-0 font-medium">{n.person}</span><span className="min-w-0 flex-1 truncate text-muted-foreground">{n.agent}{n.title ? ` — “${n.title}”` : ''}</span>{n.work_context && <WorkContextChip workContext={n.work_context} compact />}{!!n.overlaps?.length && <OverlapChip overlaps={n.overlaps} compact />}<span className="shrink-0 text-[11px] text-muted-foreground">now</span></p>)}
    {o && !o.now.length && o.last && <p className="mt-1.5 flex min-w-0 items-center gap-1.5 text-xs"><Face name={o.last.person} /><span className="shrink-0 font-medium">{o.last.person}</span><span className="min-w-0 flex-1 truncate text-muted-foreground">{o.last.line}</span><span className="shrink-0 text-[11px] text-muted-foreground">{short(o.last.at)}</span></p>}
    <div className="mt-2 flex flex-wrap items-center justify-between gap-2">
      <button type="button" aria-expanded={open} onClick={() => setOpen(v => !v)} className="text-xs text-emerald-700 dark:text-emerald-400">{o?.now_more ? `+${o.now_more} more working · ` : ''}{open ? 'Hide details' : 'Details ›'}</button>
      <div className="flex items-center gap-1.5">
        <button type="button" onClick={() => onCatchUp(target, c.live.name || 'Team', members)} className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"><Sparkles aria-hidden="true" className="h-3 w-3 text-primary" /><span>Catch me up</span></button>
        <button type="button" onClick={() => openCrewTeam(c.source.connectionId, c.crewId)} className="rounded-md border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted">Open</button>
      </div>
    </div>
    {open && <TeamOverviewDetails target={target} period={period} />}
  </div>
}

function PersonCard({ p, multi, onCatchUp }: { p: TeamOverviewPerson; multi: boolean; onCatchUp?: () => void }) {
  return <div className={card}>
    <div className="flex min-w-0 items-center gap-2"><Face name={p.person} working={p.working > 0} /><span className="min-w-0 flex-1 truncate text-sm font-semibold">{p.person}{multi && p.network ? <span className="font-normal text-muted-foreground"> · {p.network}</span> : null}</span><Status working={p.working ? 'working' : undefined} quiet={p.last ? timeAgo(p.last.at) : undefined} />{onCatchUp && <button type="button" onClick={onCatchUp} title={`Catch me up on ${p.person}'s work`} className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border bg-background px-1.5 py-0.5 text-[10.5px] font-medium text-foreground hover:bg-muted"><Sparkles aria-hidden="true" className="h-2.5 w-2.5 text-primary" /><span>Catch up</span></button>}</div>
    {(p.done || p.teams.length > 0) && <p className={`ml-6 ${sub}`}>{[p.done, p.teams.join(', ')].filter(Boolean).join(' · ')}</p>}
    {p.now.map((n, i) => <p key={i} className={`ml-6 mt-0.5 flex min-w-0 items-center gap-1.5 ${sub}`}><span className="min-w-0 truncate">{`${n.agent}${n.title ? ` — “${n.title}”` : ''}${n.team ? ` · ${n.team}` : ''}`}</span>{n.work_context && <WorkContextChip workContext={n.work_context} compact />}{!!n.overlaps?.length && <OverlapChip overlaps={n.overlaps} compact />}</p>)}
  </div>
}

function UseLines({ title, rows }: { title: string; rows?: AdminPerson['projects'] }) {
  if (!rows?.length) return null
  return <div className="ml-6 mt-1.5">
    <p className="text-[10px] font-medium uppercase tracking-wide text-muted-foreground">{title}</p>
    {rows.map(x => <p key={x.name} className={`mt-0.5 flex min-w-0 gap-2 ${sub}`}><span className="inline-flex shrink-0 items-center gap-1 font-medium text-foreground">{title === 'Agents' && <CodingCliIcon provider={x.name.replace(/\s*\(Mac app\)$/, '')} label={x.name} />}{x.name}</span><span className="min-w-0 flex-1 truncate">{x.done}</span>{x.last && <time className="shrink-0">{timeAgo(x.last)}</time>}</p>)}
  </div>
}

// Company (everyone, owner 2 Dec): one card per person on the server, with a line per project and AI program they used; people with no work this week are listed too (owner, 1 Dec).
function CompanyCard({ p, connection }: { p: AdminPerson; connection: string }) {
  return <div className={card}>
    <div className="flex min-w-0 items-center gap-2"><Face name={p.person} working={p.active} avatar={p} connection={connection} /><span className="min-w-0 flex-1 truncate text-sm font-semibold">{p.person}</span><Status working={p.active ? 'active now' : undefined} quiet={p.last ? timeAgo(p.last) : p.online ? `${p.open_app || 'Mac app'} open` : 'no work this week'} /></div>
    {p.done && <p className={`ml-6 ${sub}`}>Today: {p.done}</p>}
    <UseLines title="Projects" rows={p.projects} />
    <UseLines title="Agents" rows={p.agents} />
    {!!p.apps?.length && <p className={`ml-6 mt-1 ${sub}`}><UsedAppChips apps={p.apps} open={p.open_app} /></p>}
  </div>
}

export default function TeamsOverviewPage({ embedded = false }: { embedded?: boolean } = {}) {
  const [period, setPeriod] = useState<'day' | 'week'>('day')
  const [view, setView] = useState<'team' | 'person' | 'company'>('team')
  const [catchUp, setCatchUp] = useState<{ target: TeamTarget; teamName: string; members?: CatchUpMemberOption[]; users?: string[] } | null>(null)
  const { sources, notice, people, summary, loading } = useTeamCrews(period, view === 'company')
  const [showInHeader, setShowInHeader] = useTeamMonitorInHeader()
  const seen = new Set<string>()
  const cards: Card[] = []
  for (const source of sources) for (const crew of source.crews) {
    const live = crew.team_live
    if (!live) continue
    const networkId = (live.network_id || source.networkId).replace(/\/$/, '')
    const key = `${networkId}:${live.project_id || crew.id}`
    if (seen.has(key)) continue
    seen.add(key)
    cards.push({ key, source, crewId: crew.id, live, networkId })
  }
  const newest = (c: Card) => Date.parse(c.live.work?.last_worked_at || '') || 0
  cards.sort((a, b) => Number((b.live.work?.working || 0) > 0) - Number((a.live.work?.working || 0) > 0) || newest(b) - newest(a) || (a.live.name || '').localeCompare(b.live.name || ''))
  const servers = [...new Set(cards.map(c => c.networkId))]
  const multi = servers.length > 1
  const isQuiet = (c: Card) => !!c.live.overview?.quiet && !c.live.work?.working
  const busy = people.filter(p => p.working > 0), earlier = people.filter(p => !p.working && (p.done || p.last)), quietPeople = people.filter(p => !p.working && !p.done && !p.last)
  const company = sources.filter(s => s.company?.length)
  const hasCompany = sources.some(s => s.hasCompany || s.company?.length)
  const [lead, ...rest] = summary.split(' · ')
  const catchUpForPerson = (p: TeamOverviewPerson): (() => void) | undefined => {
    const match = cards.find(c =>
      (c.live.people || []).some(member => member.user_id === p.user_id) ||
      p.teams.includes(c.live.name || '')
    )
    if (!match) return undefined
    const target = { project: match.live.project_id || match.crewId, connection: match.live.connection || match.source.connectionId }
    const members: CatchUpMemberOption[] = (match.live.people || []).map(member => ({ user_id: member.user_id, name: member.name, you: member.you }))
    return () => setCatchUp({ target, teamName: match.live.name || 'Team', members, users: [p.user_id] })
  }
  return <section aria-label="Teams overview" className="flex h-full min-h-0 flex-col bg-background">
    {!embedded && <WorkspacePageHeader page="teams" title="Teams overview" icon={Users} showBack />}
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className="mx-auto w-full max-w-6xl p-4 sm:p-6">
        <div className="flex flex-wrap items-center gap-2">
          <p className="min-w-0 flex-1 text-sm text-muted-foreground">{summary ? <>{lead.includes('working') ? <b className="font-semibold text-emerald-700 dark:text-emerald-400">{lead}</b> : lead}{rest.map(part => ` · ${part}`).join('')}</> : loading ? 'Loading Teams…' : 'Nothing happening in your Teams.'}</p>
          {cards.length > 0 && <button type="button" onClick={() => draftCatchUp('all my Teams')} title="Ask your agent to catch you up across your Teams" className="rounded-md px-2 py-1 text-xs font-medium text-primary hover:bg-muted">Catch up</button>}
          <Segmented label="Period" value={period} onChange={setPeriod} options={[['day', 'Today'], ['week', 'This week']]} />
          <Segmented label="Group" value={view} onChange={setView} options={[['team', 'By Team'], ['person', 'By person'], ...(hasCompany ? [['company', 'Company'] as ['company', string]] : [])]} />
          <button
            type="button"
            aria-pressed={showInHeader}
            onClick={() => setShowInHeader(!showInHeader)}
            title={showInHeader ? 'Remove Team monitor pill from the top header (stays in Company › Teams)' : 'Pin Team monitor pill back to the top header'}
            className="rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            {showInHeader ? 'Hide from top bar' : 'Show in top bar'}
          </button>
        </div>
        {notice && <p role="status" className="mt-2 text-xs text-warning">{notice}</p>}
        <div className="-mt-2">
          {view === 'company' ? company.map(source => <div key={`company:${source.connectionId}`}>
            <h2 className={section}>Everyone{company.length > 1 && source.network ? ` · ${source.network}` : ''}, in Teams or not</h2>
            <div className={grid}>{source.company.map(p => <CompanyCard key={p.user_id} p={p} connection={source.connectionId} />)}</div>
          </div>) : view === 'team' ? servers.map(id => {
            const group = cards.filter(c => c.networkId === id), quiet = group.filter(isQuiet)
            return <div key={id}>
              {multi && <h2 className={section}>{group[0].source.network || 'This server'}</h2>}
              <div className={grid}>{group.filter(c => !isQuiet(c)).map(c => <TeamCard key={`${c.key}:${period}`} c={c} period={period} onCatchUp={(target, teamName, members, users) => setCatchUp({ target, teamName, members, users })} />)}</div>
              <Quiet label={`${quiet.length} quiet ${quiet.length === 1 ? 'Team' : 'Teams'}`} names={quiet.map(c => ({ key: c.key, name: `${c.live.name || 'Team'}${c.live.work?.last_worked_label ? ` · ${c.live.work.last_worked_label.replace(/ ago$/, '')}` : ''}`, open: () => openCrewTeam(c.source.connectionId, c.crewId) }))} />
            </div>
          }) : <>
            {busy.length > 0 && <><h2 className={section}>Working now</h2><div className={grid}>{busy.map(p => <PersonCard key={`${p.network || ''}:${p.user_id}`} p={p} multi={multi} onCatchUp={catchUpForPerson(p)} />)}</div></>}
            {earlier.length > 0 && <><h2 className={section}>Earlier</h2><div className={grid}>{earlier.map(p => <PersonCard key={`${p.network || ''}:${p.user_id}`} p={p} multi={multi} onCatchUp={catchUpForPerson(p)} />)}</div></>}
            <Quiet label={`${quietPeople.length} ${quietPeople.length === 1 ? 'person' : 'people'} quiet ${period === 'week' ? 'this week' : 'today'}`} names={quietPeople.map(p => ({ key: `${p.network || ''}:${p.user_id}`, name: p.person }))} />
          </>}
        </div>
      </div>
    </div>
    {catchUp && (
      <TeamCatchUpModal
        target={catchUp.target}
        teamName={catchUp.teamName}
        members={catchUp.members}
        initialUsers={catchUp.users}
        initialPeriod={period}
        autoRun={Boolean(catchUp.users?.length)}
        onClose={() => setCatchUp(null)}
      />
    )}
  </section>
}
