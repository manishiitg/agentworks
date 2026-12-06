import { useEffect, useState, type ReactNode } from 'react'
import { KeyRound, ListChecks, Plug, ScrollText, Sparkles } from 'lucide-react'
import { shortAgo } from '../../components/chat/AgentIcon'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { changeTeamWay, teamFailure, teamKit, teamRequest, type TeamKitItem, type TeamKitView, type TeamTarget } from './teamApi'
import { TeamSetups, type TeamSetupList } from './TeamSetups'
import { TeamCommands } from './TeamCommands'
import { TeamSkills } from './TeamSkills'
import { TeamSchedules } from './TeamSchedules'
import { TeamThemes } from './TeamThemes'
import { TID } from '../../testids'

/** The Team kit (#3141, owner 18 Nov; #6077, owner 6 Dec): grouped by what the person has to do, not by type. "Your
 * agent sets up" holds the setup steps and the tools, skills, keys and sign-ins they ask for; "Already yours" holds what
 * reaches every agent by itself (Team instructions, the project's skills, the Team's apps and keys); "Add if you want"
 * holds the optional copies (themes, schedules, shared skills, commands). The server builds the kit (setup_kit); this
 * only shows it and sends the person's own requests. How we ship has its own Team tab. */

const sectionIcon: Record<TeamKitItem['section'], typeof Plug> = { instructions: ScrollText, skills: Sparkles, tools: Plug, steps: ListChecks }
const mineLabel: Record<string, [string, string]> = {
  auto: ['Everyone has it', 'text-muted-foreground'],
  have: ['✓ You have it', 'text-emerald-500'],
  missing: ['You need it', 'text-amber-500'],
  skipped: ['Skipped', 'text-muted-foreground'],
  unknown: ['Not checked yet', 'text-muted-foreground'],
}
const kindLabel: Record<string, string> = { mcp: 'MCP tool', app: 'Team app', key: 'Key', sign_in: 'Sign-in', skill: 'Skill' }

/** The server's kit, read again whenever the Team or its setups change. */
function useTeamKit(target: TeamTarget, refreshKey: number) {
  const [state, setState] = useState<{ view?: TeamKitView; error?: string }>({})
  useEffect(() => {
    let active = true
    const load = () => { void teamKit(target).then(view => { if (active && view) setState({ view }) }).catch(e => { if (active) setState(old => ({ ...old, error: teamFailure(e).message })) }) }
    load()
    window.addEventListener('agentworks:team-updated', load)
    return () => { active = false; window.removeEventListener('agentworks:team-updated', load) }
  }, [target.project, target.connection, refreshKey]) // eslint-disable-line react-hooks/exhaustive-deps
  return state
}

/** Small faces of the people an item is for; faded until they have it. */
function Faces({ item, names }: { item: TeamKitItem; names: Record<string, string> }) {
  if (item.everyone) return <span className="shrink-0 text-xs text-muted-foreground">Everyone</span>
  const people = item.people ?? []
  if (!people.length) return null
  const have = people.filter(p => p.state === 'have').length
  return <span className="flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground" aria-label={`${have} of ${people.length} have it`}>
    <span className="flex" aria-hidden="true">{people.slice(0, 6).map(p => <span key={p.person_id} title={names[p.person_id]} className={`-ml-1.5 grid h-5 w-5 place-items-center rounded-full border-2 border-background bg-muted text-[10px] text-foreground first:ml-0 ${p.state === 'have' ? '' : 'opacity-35'}`}>{(names[p.person_id] || '?').charAt(0).toUpperCase()}</span>)}</span>
    {have} of {people.length}
  </span>
}

function InstructionsText({ target }: { target: TeamTarget }) {
  const [text, setText] = useState<string | null>()
  useEffect(() => {
    let active = true
    void teamRequest<string>(target, `/file?path=${encodeURIComponent('TEAM_INSTRUCTIONS.md')}`, 'GET', undefined, true).then(value => { if (active) setText(value) }).catch(() => { if (active) setText(null) })
    return () => { active = false }
  }, [target.project, target.connection]) // eslint-disable-line react-hooks/exhaustive-deps
  if (text === undefined) return <p className="text-muted-foreground">Loading…</p>
  return text ? <pre className="max-h-80 overflow-auto whitespace-pre-wrap rounded-lg bg-muted p-3 text-[11px]">{text}</pre> : <p className="text-muted-foreground">None yet. Anyone in the Team can add them by asking their agent.</p>
}

function KitRow({ item, names, target, projectId, onChanged }: { item: TeamKitItem; names: Record<string, string>; target: TeamTarget; projectId: string; onChanged: (line: string) => void }) {
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const Icon = item.kind === 'key' ? KeyRound : sectionIcon[item.section] ?? Plug
  const meta = [item.by && `${item.by_verb || 'Shared by'} ${item.by}`, shortAgo(item.at)].filter(Boolean).join(' · ')
  const [mine, tone] = mineLabel[item.mine || ''] ?? ['Not for you', 'text-muted-foreground']
  const remove = async () => {
    const [kind, id] = item.id.split(/:(.*)/s)
    setBusy(true)
    try { onChanged((await changeTeamWay(target, { op: 'remove', kind: kind === 'key' ? 'secret' : 'app', id })).notice || 'Removed from the Team.') }
    catch (e) { onChanged(teamFailure(e).message) } finally { setBusy(false) }
  }
  return <li data-testid={TID.TEAM_KIT_STEP} data-id={item.id} data-done={item.mine === 'have' || item.mine === 'auto' ? 'true' : 'false'} className={`rounded-xl border border-border bg-muted/20 ${busy ? 'opacity-60' : ''}`}>
    <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="flex w-full items-center gap-3 px-3 py-2.5 text-left">
      <Icon className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-1.5"><span className="truncate font-medium">{item.name}</span>{kindLabel[item.kind] && item.section !== 'skills' && <span className="shrink-0 rounded border border-border px-1.5 text-[10px] text-muted-foreground">{kindLabel[item.kind]}</span>}</span>
        {item.line && <span className="block truncate text-xs text-muted-foreground">{item.line}</span>}
        {meta && <span className="block text-[11px] text-muted-foreground">{meta}</span>}
      </span>
      <Faces item={item} names={names} />
      <span className={`w-24 shrink-0 text-right text-[11px] ${tone}`}>{mine}</span>
    </button>
    {open && <div className="space-y-2 border-t border-border px-3 py-2.5 text-xs">
      {item.kind === 'instructions' && <InstructionsText target={target} />}
      {!!item.people?.length && <ul className="grid grid-cols-2 gap-x-3 gap-y-0.5">{item.people.map(p => <li key={p.person_id} className={p.state === 'have' ? 'text-emerald-500' : p.state === 'missing' ? 'text-amber-500' : 'text-muted-foreground'}>
        {p.state === 'have' ? '✓' : p.state === 'missing' ? '–' : '?'} {names[p.person_id] || 'Someone'}{p.total ? ` · ${p.done ?? 0} of ${p.total}` : p.state === 'unknown' ? ' · not checked yet' : ''}</li>)}</ul>}
      <div className="flex flex-wrap gap-2">
        {item.kind === 'sign_in' && item.mine === 'missing' && <button type="button" className="rounded-lg border border-border px-2.5 py-1 hover:bg-muted" onClick={() => { if (!sendToOpenChat(projectId, `Help me connect my ${item.name} account so I can use it with this Team.`)) useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again.', 'info') }}>Connect {item.name}</button>}
        {(item.kind === 'app' || item.kind === 'key') && <button type="button" disabled={busy} className="rounded-lg border border-border px-2.5 py-1 hover:bg-muted disabled:opacity-50" aria-label={`Remove ${item.name} from the Team`} onClick={() => void remove()}>Remove from the Team</button>}
      </div>
    </div>}
  </li>
}

/** One row per person, one column per item that is not automatic: names and states only, never a value. */
function ByPerson({ view }: { view: TeamKitView }) {
  const items = view.items.filter(item => !item.everyone && item.people?.length)
  if (!items.length) return <p className="text-xs text-muted-foreground">Everything in the kit reaches every agent automatically.</p>
  const cell = (item: TeamKitItem, person: string) => item.people?.find(p => p.person_id === person)?.state
  return <div className="overflow-x-auto"><table className="w-full border-collapse text-left text-[12px]">
    <thead><tr><th className="py-1 pr-2 font-medium text-muted-foreground">Person</th>{items.map(item => <th key={item.id} className="px-2 py-1 font-medium">{item.name}</th>)}<th className="px-2 py-1 font-medium">Has</th></tr></thead>
    <tbody>{view.people.map(person => {
      const theirs = items.filter(item => cell(item, person.person_id))
      return <tr key={person.person_id} className="border-t border-border"><td className="py-1.5 pr-2">{person.you ? 'You' : person.name}</td>
        {items.map(item => { const state = cell(item, person.person_id); return <td key={item.id} className={`px-2 py-1.5 ${state === 'have' ? 'text-emerald-500' : state === 'missing' ? 'text-amber-500' : 'text-muted-foreground'}`}>{state === 'have' ? '✓' : state === 'missing' ? '–' : state === 'skipped' ? 'Skipped' : state ? '?' : ''}</td> })}
        <td className="px-2 py-1.5 text-muted-foreground">{theirs.filter(item => cell(item, person.person_id) === 'have').length} of {theirs.length}</td></tr>
    })}</tbody></table>
    <p className="mt-1 text-[11px] text-muted-foreground">✓ has it · – missing · Skipped · ? their agent has not checked yet. Names and states only; never a key's value.</p>
  </div>
}

export function TeamKit({ target, projectId, list, refreshKey, folder }: { target: TeamTarget; projectId: string; list?: TeamSetupList; refreshKey: number; folder?: string }) {
  const { view, error } = useTeamKit(target, refreshKey)
  const [byPerson, setByPerson] = useState(false)
  const [stepOpen, setStepOpen] = useState(false)
  const [line, setLine] = useState('')
  const names = Object.fromEntries((view?.people ?? []).map(p => [p.person_id, p.you ? 'You' : p.name]))
  const steps = <TeamSetups key={`${target.connection || ''}:${target.project}`} target={target} projectId={projectId} list={list} refreshKey={refreshKey} onOpen={setStepOpen} />
  if (stepOpen) return steps
  const apply = () => {
    if (!view?.apply_ask) return
    if (sendToOpenChat(projectId, view.apply_ask)) setLine('Asked your agent to set up what you are missing. It ticks each item once it has checked it.')
    else useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again. Nothing was sent.', 'info')
  }
  const items = (view?.items ?? []).filter(item => item.kind !== 'step')
  const setUp = items.filter(item => !item.everyone)
  const yours = items.filter(item => item.everyone)
  const group = 'space-y-1.5'
  const heading = (title: string, text: string, extra?: ReactNode) => <div className="flex flex-wrap items-center gap-2">
    <h4 className="text-sm font-semibold">{title}</h4>{extra}<p className="w-full text-xs text-muted-foreground">{text}</p>
  </div>
  const optional: [string, ReactNode][] = [
    ['Themes', <TeamThemes target={target} folder={folder} />],
    ['Schedules', <TeamSchedules target={target} folder={folder} />],
    ['Shared skills', <TeamSkills target={target} projectId={projectId} folder={folder} />],
    ['Commands', <TeamCommands target={target} folder={folder} />],
  ]
  return <div data-testid={TID.TEAM_KIT} className="space-y-5 text-sm">
    <section aria-label="Your agent sets up" className={group}>
      {heading('Your agent sets up', 'Steps and tools the Team asked for. Your agent does them; you only sign in or give a key by name.',
        view && view.total > 0 && (view.missing > 0
          ? <span className="rounded-full border border-amber-500/35 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-600 dark:text-amber-400">{view.missing} missing for you</span>
          : <span className="text-[11px] font-medium text-emerald-500">All set ✓</span>))}
      {error && !view && <p role="alert" className="text-xs text-destructive">{error}</p>}
      {view && byPerson ? <ByPerson view={view} /> : <>
        {setUp.length > 0 && <ul className="space-y-1.5">{setUp.map(item => <KitRow key={item.id} item={item} names={names} target={target} projectId={projectId} onChanged={setLine} />)}</ul>}
        {steps}
      </>}
      <div className="flex flex-wrap items-center gap-2 pt-1">
        {view && view.missing > 0 && <button type="button" onClick={apply} className="rounded-lg bg-primary px-2.5 py-1 text-xs font-semibold text-primary-foreground hover:opacity-90">Set me up</button>}
        {view && <button type="button" aria-pressed={byPerson} onClick={() => setByPerson(!byPerson)} className="rounded-lg border border-border px-2.5 py-1 text-xs text-muted-foreground hover:bg-muted">{byPerson ? 'Back to the list' : 'Who has what'}</button>}
      </div>
      {line && <p role="status" className="text-xs text-muted-foreground">{line}</p>}
    </section>
    {yours.length > 0 && <section aria-label="Already yours" className={group}>
      {heading('Already yours', 'Every agent in the Team has these. Nothing to do. Key values stay in the Vault.')}
      <ul className="space-y-1.5">{yours.map(item => <KitRow key={item.id} item={item} names={names} target={target} projectId={projectId} onChanged={setLine} />)}</ul>
    </section>}
    <section aria-label="Add if you want" className={group}>
      {heading('Add if you want', 'Copies for your own app. Optional.')}
      {optional.map(([title, content]) => <details key={title} className="rounded-xl border border-border bg-muted/20 px-3 py-2">
        <summary className="cursor-pointer text-sm font-medium">{title}</summary>
        <div className="pt-2">{content}</div>
      </details>)}
    </section>
  </div>
}
