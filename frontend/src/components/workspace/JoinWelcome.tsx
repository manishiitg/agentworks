import { useEffect, useState } from 'react'
import { Avatar } from '../ui/Avatar'
import { reportClientEvent } from '../../services/clientEvents'
import { useTeamTab } from '../../products/work/teamApi'
import { CatchUpSheet } from '../../products/work/CatchUpSheet'
import { HandoverSheet } from '../../products/work/HandoverSheet'
import { handoverPeople } from '../../products/work/handoverDraft'
import { teamCanReadChat } from '../../products/work/catchUpDraft'
import { InviteShareList } from '../../products/work/InviteShareList'
import { applyInviteShares, shareableAgents, useInviteShareTicks } from '../../products/work/inviteShares'
import { fillOpenChatDraft } from '../../utils/agentPurposeDraft'

/** What the welcome needs from the join: the project opened, where it lives, and whether it joined one the person had. */
export type JoinWelcomeInfo = { project: string; connection?: string; inviter: string; team: string; folder?: string; existing?: string }

/** Welcome after joining (owner, 12 Dec, #7510): who is here, three things to try, and where the project lives.
 * Shown once, right after Join, until dismissed. */
export function JoinWelcome({ info, onClose }: { info: JoinWelcomeInfo; onClose: () => void }) {
  const state = useTeamTab(info.project, info.connection)
  const { view, target } = state
  const [sheet, setSheet] = useState<'catchup' | 'handover' | null>(null)
  const [note, setNote] = useState(''), [sharing, setSharing] = useState(false), [shared, setShared] = useState(false)
  // Joining into a project they already have: its existing chats get the same "Share your agents" list once.
  const shares = useInviteShareTicks(info.existing ? shareableAgents(view?.agents) : [])
  useEffect(() => { reportClientEvent('team_join', { project: info.project, detail: `welcome_shown,mode=${info.existing ? 'existing_project' : info.folder ? 'new_folder' : 'online'}` }) }, [info.project]) // eslint-disable-line react-hooks/exhaustive-deps -- once per join
  const people = (view?.people || []).filter(person => person.note !== 'invited')
  const lines = new Map(handoverPeople(view).map(person => [person.user_id, person.line]))
  const othersShared = (view?.agents || []).some(agent => !agent.mine && agent.in_team)
  const inviter = info.inviter.split('@')[0]
  const teamName = view?.team?.name || info.team
  const ask = () => { if (!fillOpenChatDraft(info.project, `#${inviter} `)) setNote(`Open one of your agents here, then type #${inviter} to ask them.`) }
  const share = async () => {
    if (!target) return
    setSharing(true); setNote('')
    const failure = await applyInviteShares(target, shares.agents, shares.ticked, info.project)
    setSharing(false); setShared(!failure); setNote(failure)
  }
  const button = 'rounded-lg border border-border bg-background px-3 py-1.5 text-[13px] hover:bg-muted'
  return <section aria-label={`Welcome to ${info.existing || teamName}`} className="relative border-b border-border bg-muted/30 px-4 py-3">
    <button type="button" aria-label="Close welcome" onClick={onClose} className="absolute right-3 top-2 rounded p-1 text-muted-foreground hover:bg-muted">✕</button>
    <div className="max-w-2xl pr-8">
      <p className="text-xs text-muted-foreground">You joined {inviter}'s team</p>
      <h2 className="text-lg font-semibold">Welcome to {info.existing || teamName}</h2>
      {info.existing && <p className="text-[13px] text-muted-foreground">The {teamName} team is now part of your {info.existing} project. Nothing in it moved.</p>}
      {people.length > 0 && <ul aria-label="People here" className="my-2.5 flex flex-wrap gap-2">{people.map(person => <li key={person.user_id} className="flex items-center gap-2 rounded-lg border border-border bg-background px-2.5 py-1 text-[13px]">
        <Avatar {...person} name={person.name} connection={target?.connection} className="h-6 w-6 text-[10px]" />
        <span className="min-w-0"><span className="flex items-center gap-1.5">{person.name}{person.active && <span aria-label="online" className="inline-block h-1.5 w-1.5 rounded-full bg-emerald-500" />}</span>
          {lines.get(person.user_id) && <span className="block max-w-[16rem] truncate text-[11px] text-muted-foreground">{lines.get(person.user_id)}</span>}</span>
      </li>)}</ul>}
      {view && !othersShared && <p className="my-2 rounded-lg border border-dashed border-border px-3 py-2 text-[13px]"><b>{inviter} hasn't shared any agents yet.</b> <span className="text-muted-foreground">You can still ask {inviter} directly; it reaches them as a card.</span></p>}
      <p className="mb-1.5 mt-2 text-[13px] font-semibold">Try one of these</p>
      <div className="flex flex-wrap gap-2">
        <button type="button" disabled={!view} onClick={() => setSheet('catchup')} className={button}>☀ Catch me up on {teamName}</button>
        <button type="button" onClick={ask} className={button}># Ask {inviter} what to start with</button>
        <button type="button" disabled={!view} onClick={() => setSheet('handover')} className={button}>↗ Hand off a bug</button>
      </div>
      {info.existing && !shared && shares.agents.length > 0 && <div className="mt-2 max-w-md">
        <InviteShareList agents={shares.agents} ticked={shares.ticked} toggle={shares.toggle} disabled={sharing} />
        <button type="button" disabled={sharing || !target} onClick={() => void share()} className="mt-1.5 rounded-md bg-primary px-3 py-1 text-[13px] text-primary-foreground disabled:opacity-50">Share</button>
      </div>}
      {note && <p role="note" className="mt-2 text-xs text-muted-foreground">{note}</p>}
      <p className="mt-3 border-t border-border pt-2 text-xs text-muted-foreground">{info.folder ? <>On this Mac: <code className="font-mono">{info.folder}</code> · pinned in your menu</> : 'Runs online, nothing on your Mac.'}</p>
    </div>
    {sheet === 'handover' && <HandoverSheet projectId={info.project} people={handoverPeople(view)} tracker={view?.trackers?.[0]?.name} onClose={() => setSheet(null)} />}
    {sheet === 'catchup' && <CatchUpSheet projectId={info.project} here={teamName} initialKind="me" onClose={() => setSheet(null)}
      teams={[{ name: teamName, people }]} isShared={tab => teamCanReadChat(state, tab)} sharedWith={view?.team?.name} />}
  </section>
}
