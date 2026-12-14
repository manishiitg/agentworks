import { useState } from 'react'
import { NeedCard } from './ActivitySection'
import type { TeamNeedAnswer } from './TeamActivity'
import type { TaskFileContent } from './TaskAttachments'
import { crewPairRequest, teamChanged, teamError, teamRequest, type TeamPairRequest, type TeamTabView, type TeamTarget } from './teamApi'

/** What waits on this viewer, as the server listed it in the Team reply: teammates asking to pair with one of your
 * chats, and cards that need your answer. The Requests tab (#7830) says when nothing waits; Catch up's "Needs you"
 * (with a title) shows nothing then. */
export function TeamRequests({ view, target, title }: { view: TeamTabView; target: TeamTarget; title?: string }) {
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const pairs = (view.pair_requests || []).filter(req => req.status === 'pending')
  const needs = (view.live?.needs || []).filter(need => need?.for_me)
  const answerPair = async (req: TeamPairRequest, action: 'approve' | 'approve_everyone' | 'decline') => {
    setBusy(req.id); setError('')
    try {
      await crewPairRequest(target, { request_id: req.id, agent_id: req.agent_id, requester_id: req.requester_id, action })
      teamChanged(target.project)
    } catch (cause) { setError(teamError(cause)) } finally { setBusy('') }
  }
  const answerNeed = async (need: string, button: string, helper?: string, comment?: string) => {
    const out = await teamRequest<TeamNeedAnswer>(target, '/work', 'POST', { op: 'work_answer', need, button, ...(helper ? { helper } : {}), ...(comment ? { comment } : {}) })
    teamChanged(target.project)
    return out
  }
  if (!pairs.length && !needs.length) return title ? null : <p className="text-xs text-muted-foreground">Nothing is waiting on you.</p>
  return <section aria-label={title || 'Requests'} className="space-y-2">
    {title && <h4 className="text-xs font-medium text-muted-foreground">{title}</h4>}
    {error && <p role="alert" className="text-xs text-destructive">{error}</p>}
    <ol className="divide-y divide-border rounded-lg border border-border">
      {pairs.map(req => <li key={req.id} className="p-2.5 text-xs">
        <p className="font-semibold text-foreground">{req.requester_name || 'A teammate'} asked to pair on {req.agent_name || 'your chat'}</p>
        {req.note && <p className="mt-0.5 text-[11px] text-muted-foreground">“{req.note}”</p>}
        <div className="mt-2 flex flex-wrap items-center gap-1.5">
          <button type="button" disabled={busy === req.id} onClick={() => void answerPair(req, 'approve')} className="rounded-md bg-primary px-2 py-1 text-[11px] font-semibold text-primary-foreground disabled:opacity-50">Pair with {req.requester_name || 'them'}</button>
          <button type="button" disabled={busy === req.id} onClick={() => void answerPair(req, 'approve_everyone')} className="rounded-md border border-border bg-background px-2 py-1 text-[11px] font-medium hover:bg-muted disabled:opacity-50">Everyone</button>
          <button type="button" disabled={busy === req.id} onClick={() => void answerPair(req, 'decline')} className="rounded-md px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">Not now</button>
        </div>
      </li>)}
      {needs.map(need => <NeedCard key={need.id} need={need} onAnswer={answerNeed}
        openFile={(id, file) => teamRequest<TaskFileContent>(target, `/activity?task=${encodeURIComponent(id)}&file=${encodeURIComponent(file.id)}`)} />)}
    </ol>
  </section>
}
