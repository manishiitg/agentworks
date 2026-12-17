import { useState } from 'react'
import { ArrowRight, Check, Cloud, Info, Loader2, Lock, MessageCircle, Sparkles, Users } from 'lucide-react'
import { desktopLabels } from '../../utils/desktopPlatform'
import { accessLabels, useOnlineAccessDraft, type Source } from './useOnlineAccessDraft'
import type { Place } from './RunOnlineReview'

export type OnlineAccess = { mode: 'ask' | 'collaborate' } | { mode: 'custom'; draft_ref: string }
const choices = [
  { value: 'mine', icon: Lock, title: 'Just me', detail: 'Only you can open the new chat.' },
  { value: 'ask', icon: MessageCircle, title: 'Team can ask', detail: 'Ask questions without seeing the chat.' },
  { value: 'collaborate', icon: Users, title: 'Team can collaborate', detail: 'Read the conversation and reply in it.' },
] as const
type Preset = typeof choices[number]['value']
const primary = 'inline-flex items-center gap-2 rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-60'
const link = 'inline-flex shrink-0 items-center gap-1.5 rounded py-1 font-medium text-primary hover:underline disabled:opacity-60'
const heading = 'text-xl font-semibold leading-tight tracking-tight'
const note = 'mt-1 text-sm leading-relaxed text-muted-foreground'

export function RunOnlineAccess({ source, mine, team, busy, error, change, cancel, clearError, confirm }: {
  source: Source; mine: Place; team: Place; busy: boolean; error: string
  change?: () => void; cancel: () => void; clearError: () => void
  confirm: (place: Place, access?: OnlineAccess) => void
}) {
  const [access, select] = useState<Preset>('mine')
  const [custom, customize] = useState(false)
  const [text, setText] = useState('')
  const { draft, request, waiting, problem, reset } = useOnlineAccessDraft(source)
  const here = desktopLabels()
  const inherited = <p className="mt-2 flex items-start gap-2 rounded-lg bg-muted px-3 py-2 text-xs leading-relaxed">
    <Info size={15} aria-hidden className="mt-0.5 shrink-0 text-primary" />
    The project owner and co-owners can always read this chat, including copied context.
  </p>
  const editing = custom && !draft
  function back() {
    clearError()
    if (!custom) return cancel()
    reset()
    if (!draft) customize(false)
  }
  function proceed() {
    if (waiting || busy) return
    if (editing) request(text)
    else if (draft) confirm(team, { mode: 'custom', draft_ref: draft.draft_ref })
    else if (access === 'mine') confirm(mine)
    else confirm(team, { mode: access })
  }

  return <>
    {!custom ? <>
      <h3 className={heading}>Keep working when {here.yourComputer} is off</h3>
      <p className={note}>Start a separate chat with copied context. Your original chat won’t change.</p>
      <div className="my-3 flex items-center gap-3 rounded-xl border border-border px-3 py-2">
        <Cloud aria-hidden className="shrink-0 text-primary" size={18} />
        <div className="min-w-0 flex-1">
          <div className="font-medium">Company cloud</div>
          <div className="text-xs text-muted-foreground">{access === 'mine' ? 'Your private project' : team.project_name + ' · Team project'}</div>
        </div>
        {change && <button disabled={busy} className={link} onClick={change}>Change</button>}
      </div>
      <fieldset className="min-w-0 space-y-1.5" disabled={busy}>
        <legend className="pb-1.5 font-semibold">Who can use this agent?</legend>
        {choices.map(({ icon: Icon, title, detail, value }) => (
          <label key={value} className={`flex cursor-pointer items-center gap-3 rounded-xl border px-3 py-2 has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-ring ${access === value ? 'border-primary bg-primary/10' : 'border-border hover:bg-muted'}`}>
            <input type="radio" name="online-access" value={value} checked={access === value} className="sr-only"
              onChange={() => { clearError(); select(value) }} />
            <Icon aria-hidden size={17} className={`shrink-0 ${access === value ? 'text-primary' : 'text-muted-foreground'}`} />
            <span className="min-w-0 flex-1"><span className="block font-medium">{title}</span>
              <span className="block text-xs leading-relaxed text-muted-foreground">{detail}</span>
            </span>
            <span aria-hidden className={`grid size-4 shrink-0 place-items-center rounded-full border ${access === value ? 'border-primary bg-primary text-primary-foreground' : 'border-border'}`}>
              {access === value && <Check size={13} />}
            </span>
          </label>
        ))}
      </fieldset>
      <button className={link + ' mt-2'} disabled={busy} onClick={() => { clearError(); customize(true) }}>
        <Sparkles aria-hidden size={16} />Customize with my agent
      </button>
      {access === 'mine' ? <p className="mt-1 text-xs leading-relaxed text-muted-foreground">Pairing and sharing stay on {here.thisComputer}. New replies won’t sync.</p> : inherited}
    </> : !draft ? <>
      <h3 className={heading}>Who should get access?</h3>
      <p className={note}>Your agent will draft access for {team.project_name}. Nothing changes until you review it and run online.</p>
      <label className="mt-4 block font-medium" htmlFor="online-access-request">Your request</label>
      <textarea id="online-access-request" className="mt-1 w-full resize-y rounded-lg border border-border bg-background p-3"
        placeholder="Let everyone ask, give one teammate reply access and let another just read. Include their names."
        value={text} onChange={e => { reset(); setText(e.target.value) }} maxLength={2000} rows={4} disabled={waiting} />
      <p className="text-xs leading-relaxed text-muted-foreground">Your request goes to this chat. Anyone who can read it will see your request.</p>
      {waiting && <p className={note} role="status">Waiting for your agent’s draft…</p>}
      {problem && <p className="mt-2 text-destructive" role="alert">{problem}</p>}
    </> : <>
      <h3 className={heading}>Review access</h3>
      <p className={note}>Company cloud · {team.project_name}</p>
      <p className="my-3 max-h-28 overflow-auto whitespace-pre-wrap rounded-lg bg-muted p-3">{text.trim()}</p>
      <dl className="divide-y divide-border rounded-xl border border-border">
        {[{ name: 'Everyone else on the Team', level: draft.default_level }, ...(draft.exceptions ?? [])].map(({ name, level }, i) =>
          <div key={i} className="flex items-center justify-between gap-3 p-3">
            <dt className="min-w-0">{name}</dt>
            <dd className="shrink-0 rounded-md bg-muted px-2 py-1 text-xs font-medium">{accessLabels[level]}</dd>
          </div>)}
      </dl>
      {inherited}
      <p className={note}>Ask only hides the conversation. Anyone who can read it sees copied messages. Your original chat stays unchanged.</p>
    </>}
    {error && <p role="alert" className="mt-3 text-destructive">{error} Nothing moved.</p>}
    <div className="sticky -bottom-5 mt-3 flex flex-wrap items-center justify-end gap-3 border-t border-border bg-popover py-3">
      <button className="rounded-lg px-2 py-2 text-muted-foreground hover:bg-muted" disabled={busy} onClick={back}>
        {draft ? 'Edit request' : custom ? 'Back' : 'Not now'}
      </button>
      <button className={primary} disabled={busy || waiting || (editing && !text.trim())} onClick={proceed}>
        {busy ? 'Preparing…' : editing ? 'Review access' : error ? 'Try again' : 'Run online'}
        {busy || waiting ? <Loader2 size={15} className="animate-spin" /> : <ArrowRight size={15} />}
      </button>
    </div>
  </>
}
