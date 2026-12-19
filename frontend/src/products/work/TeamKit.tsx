import { currentConversationOverlay } from './terminalConversationSelection'
import { useEffect, useState } from 'react'
import { KeyRound, ListChecks, Plug, ScrollText, Sparkles } from 'lucide-react'
import { shortAgo } from '../../components/chat/AgentIcon'
import { fillOwnTabDraft, ownWritableTabs, sendToOpenChat } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { changeTeamWay, teamFailure, teamKit, type TeamKitItem, type TeamKitView, type TeamTarget } from './teamApi'
import { TeamSetups, type TeamSetupList } from './TeamSetups'
import { TeamSchedules } from './TeamSchedules'
import { DefaultPluginsPanel } from './DefaultPluginsPanel'
import { TeamThemes } from './TeamThemes'
import { TeamSharedPlugins } from './TeamSharedPlugins'
import { UnifiedTeamOnboardingPanel } from './UnifiedTeamOnboardingPanel'
import { TeamOnboardingPlan } from './TeamOnboardingPlan'
import { captureChatIdentity } from '../../utils/chatIdentity'
import { TID } from '../../testids'

// Setup and optional additions share a list. Only the server decides what's missing.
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
  return <li data-testid={TID.TEAM_KIT_STEP} data-id={item.id} data-done={item.mine === 'have' || item.mine === 'auto' ? 'true' : 'false'} className={`border-b border-border ${busy ? 'opacity-60' : ''}`}>
    <button type="button" aria-expanded={open} onClick={() => setOpen(!open)} className="grid w-full grid-cols-[1rem_minmax(0,1fr)] items-start gap-x-2 gap-y-1 py-2.5 text-left">
      <Icon className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      <span className="min-w-0 flex-1">
        <span className="flex flex-wrap items-center gap-1.5"><span className="font-medium [overflow-wrap:anywhere]">{item.name}</span>{kindLabel[item.kind] && item.section !== 'skills' && <span className="shrink-0 rounded border border-border px-1.5 text-[10px] text-muted-foreground">{kindLabel[item.kind]}</span>}</span>
        {item.line && <span className="block text-xs text-muted-foreground [overflow-wrap:anywhere]">{item.line}</span>}
        {meta && <span className="block text-[11px] text-muted-foreground">{meta}</span>}
      </span>
      {!item.everyone && <span className="col-start-2 flex flex-wrap items-center gap-2">
        <Faces item={item} names={names} />
        <span className={`text-[11px] ${tone}`}>{mine}</span>
      </span>}
    </button>
    {open && <div className="space-y-2 border-t border-border px-3 py-2.5 text-xs">
      {!!item.people?.length && <ul className="grid grid-cols-2 gap-x-3 gap-y-0.5">{item.people.map(p => <li key={p.person_id} className={p.state === 'have' ? 'text-emerald-500' : p.state === 'missing' ? 'text-amber-500' : 'text-muted-foreground'}>
        {p.state === 'have' ? '✓' : p.state === 'missing' ? '–' : '?'} {names[p.person_id] || 'Someone'}{p.total ? ` · ${p.done ?? 0} of ${p.total}` : p.state === 'unknown' ? ' · not checked yet' : ''}</li>)}</ul>}
      <div className="flex flex-wrap gap-2">
        {item.kind === 'sign_in' && item.mine === 'missing' && <button type="button" className="rounded-lg border border-border px-2.5 py-1 hover:bg-muted" onClick={() => { if (currentConversationOverlay(projectId) || !sendToOpenChat(projectId, `Help me connect my ${item.name} account so I can use it with this Team.`)) useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again.', 'info') }}>Connect {item.name}</button>}
        {(item.kind === 'app' || item.kind === 'key') && <button type="button" disabled={busy} className="rounded-lg border border-border px-2.5 py-1 hover:bg-muted disabled:opacity-50" aria-label={`Remove ${item.name} from the Team`} onClick={() => void remove()}>Remove from the Team</button>}
      </div>
    </div>}
  </li>
}

/** One row per person, one column per item that is not automatic: names and states only, never a value. */
function ByPerson({ view }: { view: TeamKitView }) {
  const items = view.items.filter(item => item.kind !== 'step' && !item.everyone && item.people?.length)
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

export function TeamKit({ target, projectId, list, refreshKey, folder, workspacePath, onPlugins, sharedPlugins }: { sharedPlugins?: boolean; onPlugins?: () => void; workspacePath?: string; target: TeamTarget; projectId: string; list?: TeamSetupList; refreshKey: number; folder?: string }) {
  const { view, error } = useTeamKit(target, refreshKey)
  const [line, setLine] = useState('')
  const [optionalCount, setOptionalCount] = useState(0)
  const [unifiedOnboardingEnabled, setUnifiedOnboardingEnabled] = useState(false)
  const names = Object.fromEntries((view?.people ?? []).map(p => [p.person_id, p.you ? 'You' : p.name]))
  const sharePlugin = () => {
    const prompt = `Help me share a plugin as a recommended step for Team ${target.project}. Ask which plugin and who the step is for. Check that its approved source is accessible to those people. Show me the source, included skills and commands, audience and checklist before sharing. After I confirm, use team_sync setup_share with instructions in the Team folder that reference the plugin, not copied files. Each recipient reviews and installs the plugin themselves. Do not grant access, install anything or share credentials.`
    const tab = useChatStore.getState().activeTabId
    if (currentConversationOverlay(projectId) || !tab || !ownWritableTabs(projectId).some(t=>t.tabId===tab) || !fillOwnTabDraft(tab, prompt)) setLine('Open one of your agent chats here to draft a plugin step.')
  }
  const apply = () => {
    if (!view?.apply_ask) return
    if (!currentConversationOverlay(projectId) && sendToOpenChat(projectId, view.apply_ask)) setLine('Asked your agent to set up what you are missing. It ticks each item once it has checked it.')
    else useChatStore.getState().addToast('Open one of your own agent chats in this project, then try again. Nothing was sent.', 'info')
  }
  // Steps lead the Kit. Keep shared resources and personal connections available on demand.
  const items = (view?.items ?? []).filter(item => item.kind !== 'step')
  const setUp = items.filter(item => !item.everyone)
  const yours = items.filter(item => item.everyone)
  const pluginActions = <>
    <p className="text-muted-foreground">A plugin bundles skills and commands for an agent. Each teammate chooses whether to install it.</p>
    {onPlugins ? <button type="button" className="text-left text-primary hover:underline" onClick={onPlugins}>Open plugins →</button>
      : workspacePath?.startsWith('Crew/') && <DefaultPluginsPanel workspacePath={workspacePath} />}
    <button type="button" onClick={sharePlugin} className="rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground">Draft a recommendation</button>
  </>
  const renderItems = (rows: TeamKitItem[]) => <ul className="space-y-1.5">{rows.map(item =>
    <KitRow key={item.id} item={item} names={names} target={target} projectId={projectId} onChanged={setLine} />
  )}</ul>
  const progress = view && setUp.some(item => item.people?.length)
    ? <details><summary className="cursor-pointer font-medium">Connections by person</summary><ByPerson view={view} /></details>
    : null
  return <div data-testid={TID.TEAM_KIT} className="min-w-0 text-sm">
    <TeamOnboardingPlan target={target} projectId={projectId}>
    <UnifiedTeamOnboardingPanel
      key={`unified:${captureChatIdentity()}:${target.connection || ''}:${target.project}:${workspacePath || ''}`}
      target={target}
      projectId={projectId}
      workspacePath={workspacePath}
      refreshKey={refreshKey}
      onEnabledChange={setUnifiedOnboardingEnabled}
    />
    <TeamSetups key={`${target.connection || ''}:${target.project}`} target={target} projectId={projectId} list={list} refreshKey={refreshKey} progressDetails={progress} pluginActions={pluginActions}
      optionalCount={sharedPlugins && !unifiedOnboardingEnabled ? optionalCount : 0}
      optional={sharedPlugins && !unifiedOnboardingEnabled && <TeamSharedPlugins key={[captureChatIdentity(), projectId, target.connection, target.sshConnection, target.project, workspacePath].join(':')}
        target={target} projectId={projectId} workspacePath={workspacePath} setup onCount={setOptionalCount} />}>
      {error && !view && <p role="alert" className="text-destructive">{error}</p>}
      {setUp.length > 0 && <section aria-label="Connections" className="space-y-2">
        <h4 className="font-semibold">Connections</h4>
        {view && view.missing > 0 && <p className="text-muted-foreground">{view.missing} missing for you</p>}
        {renderItems(setUp)}
        {view && view.missing > 0 && !list?.to_do && <button type="button" onClick={apply} className="rounded-lg bg-primary px-2.5 py-1 font-semibold text-primary-foreground">Set me up</button>}
      </section>}
      {line && <p role="status" className="text-muted-foreground">{line}</p>}
      {folder !== undefined && <TeamSchedules target={target} folder={folder} />}
      {yours.length > 0 && <details aria-label="Included for everyone" className="border-t border-border pt-2">
        <summary className="cursor-pointer font-medium">Included for everyone · {yours.length}</summary>
        {renderItems(yours)}
      </details>}
    </TeamSetups>
    {folder !== undefined && <TeamThemes target={target} folder={folder} />}
    </TeamOnboardingPlan>
  </div>
}
