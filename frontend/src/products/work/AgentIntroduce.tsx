import { useEffect, useId, useRef, useState } from 'react'
import { ImagePlus, Plus, X } from 'lucide-react'
import { AgentFace, shrinkAgentPicture } from './AgentFace'
import { formatAgentLimits, parseAgentLimits } from './agentLimits'
import type { AgentCard } from './teamApi'

const ICONS = ['🤖', '🚀', '📚', '🛠️', '💬']
const NAME_MAX = 40
const LINES_MAX = 5

export type AgentIntroduction = { name: string; icon: string; purpose: string; when_others_ask: string; questions?: string[] }
type Form = { name: string; icon: string; purpose: string; can: string[]; cannot: string[]; other: string }

function LineList({ label, mark, tone, lines, disabled, onChange }: {
  label: string; mark: string; tone: string; lines: string[]; disabled: boolean; onChange: (lines: string[]) => void
}) {
  const list = useRef<HTMLDivElement>(null)
  return <fieldset className="mt-4">
    <legend className="mb-1.5 font-medium">{label}</legend>
    <div ref={list} className="space-y-1.5">
      {lines.map((line, index) => <div key={index} className="flex items-center gap-2">
        <span aria-hidden="true" className={`w-3 shrink-0 text-center font-semibold ${tone}`}>{mark}</span>
        <input value={line} disabled={disabled} maxLength={120} placeholder="Add a line" aria-label={`${label}, line ${index + 1}`}
          onChange={event => onChange(lines.map((old, at) => at === index ? event.target.value : old))}
          className="h-8 min-w-0 flex-1 rounded-lg border border-border bg-background px-2.5 text-xs outline-none placeholder:text-muted-foreground focus:border-primary disabled:opacity-60" />
        <button type="button" disabled={disabled} aria-label={`Remove line ${index + 1}`} onClick={() => onChange(lines.filter((_, at) => at !== index))}
          className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50"><X aria-hidden="true" className="size-3.5" /></button>
      </div>)}
    </div>
    {lines.length < LINES_MAX && <button type="button" disabled={disabled}
      onClick={() => { onChange([...lines, '']); window.setTimeout(() => list.current?.querySelector<HTMLInputElement>('div:last-child > input')?.focus()) }}
      className="mt-1.5 inline-flex items-center gap-1 font-medium text-primary hover:underline disabled:opacity-50"><Plus aria-hidden="true" className="size-3" />Add a line</button>}
  </fieldset>
}

/**
 * What others see of an online agent (owner, 19 Dec, #9057): its icon, name, one line, and what it will and won't do for
 * them. Shown once on the first share, filled in by the agent; afterwards the person edits it from Share.
 */
export function AgentIntroduce({ shareWith, saved, loadDraft, busy, onSave, onCancel }: {
  /** Who gets access when this is saved, on the first share; empty when editing. */
  shareWith?: string
  saved: AgentIntroduction
  /** The agent's own suggestion; undefined when it could not write one. */
  loadDraft?: () => Promise<AgentCard | undefined>
  busy: boolean
  onSave: (card: AgentIntroduction) => void
  onCancel: () => void
}) {
  const id = useId()
  const picture = useRef<HTMLInputElement>(null)
  const [icons, setIcons] = useState(ICONS)
  const [questions, setQuestions] = useState<string[]>()
  const [filling, setFilling] = useState(Boolean(loadDraft))
  const [failed, setFailed] = useState(false)
  const [pictureError, setPictureError] = useState('')
  const [form, setForm] = useState<Form>(() => ({ ...parseAgentLimits(saved.when_others_ask), name: saved.name, icon: saved.icon || ICONS[0], purpose: saved.purpose }))
  const patch = (next: Partial<Form>) => setForm(old => ({ ...old, ...next }))

  const load = useRef(loadDraft)
  useEffect(() => {
    if (!load.current) return
    let live = true
    void load.current().then(draft => {
      if (!live) return
      if (!draft?.ok) { setFailed(true); return }
      const choices = [...new Set([...(draft.icons || []), ...ICONS])].slice(0, 5)
      const limits = parseAgentLimits(draft.when_others_ask)
      setIcons(choices)
      setQuestions(draft.questions)
      // What the person already wrote stays; the agent fills in the rest.
      setForm(old => ({
        name: draft.name || old.name,
        icon: draft.icon || choices[0],
        purpose: old.purpose || draft.purpose,
        can: old.can.length ? old.can : limits.can,
        cannot: old.cannot.length ? old.cannot : limits.cannot,
        other: old.other,
      }))
    }).finally(() => { if (live) setFilling(false) })
    return () => { live = false }
  }, [])

  const ready = Boolean(form.name.trim() && form.purpose.trim())
  const locked = busy || filling
  const shownIcons = icons.includes(form.icon) ? icons : [form.icon, ...icons.slice(0, 4)]
  const choosePicture = async (file?: File) => {
    if (!file) return
    setPictureError('')
    try { patch({ icon: await shrinkAgentPicture(file) }) } catch { setPictureError('Could not read that picture. Choose a PNG or JPEG.') }
  }

  return <form aria-label={shareWith ? 'Introduce this agent' : 'What others see'} aria-busy={filling} className="text-xs text-foreground"
    onSubmit={event => {
      event.preventDefault()
      if (!ready || locked) return
      onSave({ name: form.name.trim(), icon: form.icon, purpose: form.purpose.trim(), when_others_ask: formatAgentLimits(form), questions })
    }}>
    <h2 className="text-sm font-semibold">{shareWith ? 'Introduce this agent' : 'What others see'}</h2>
    <p role="status" className="mt-0.5 text-muted-foreground">
      {filling ? 'The agent is writing its own card…'
        : failed ? 'The agent couldn’t write this now. Add a name and one line to continue.'
        : shareWith ? 'People see this wherever the agent is listed. Change anything you like.' : 'This shows wherever the agent is listed.'}
    </p>

    {filling ? <div aria-hidden="true" className="mt-4 space-y-3">
      <div className="size-12 animate-pulse rounded-xl bg-muted" />
      <div className="h-8 animate-pulse rounded-lg bg-muted" />
      <div className="h-14 animate-pulse rounded-lg bg-muted" />
      <div className="h-20 animate-pulse rounded-lg bg-muted" />
    </div> : <>
      <div className="mt-4 flex items-center gap-3">
        <span className="grid size-12 shrink-0 place-items-center overflow-hidden rounded-xl bg-muted"><AgentFace icon={form.icon} className={form.icon.startsWith('data:') ? 'size-12' : 'text-2xl'} /></span>
        <div role="group" aria-label="Icon" className="flex min-w-0 flex-wrap items-center gap-1">
          {shownIcons.filter(icon => !icon.startsWith('data:')).map(icon => <button key={icon} type="button" disabled={locked} aria-label={`Icon ${icon}`} aria-pressed={form.icon === icon} onClick={() => patch({ icon })}
            className="grid size-8 place-items-center rounded-lg border border-transparent text-base hover:bg-muted aria-pressed:border-primary aria-pressed:bg-primary/10">{icon}</button>)}
          <button type="button" disabled={locked} onClick={() => picture.current?.click()} className="inline-flex h-8 items-center gap-1 rounded-lg px-2 font-medium text-primary hover:bg-muted">
            <ImagePlus aria-hidden="true" className="size-3.5" />Upload a picture
          </button>
          <input ref={picture} type="file" accept="image/png,image/jpeg,image/webp" hidden onChange={event => { void choosePicture(event.target.files?.[0]); event.target.value = '' }} />
        </div>
      </div>
      {pictureError && <p role="alert" className="mt-1 text-destructive">{pictureError}</p>}

      <label htmlFor={`${id}-name`} className="mt-4 block font-medium">Name</label>
      <input id={`${id}-name`} value={form.name} maxLength={NAME_MAX} disabled={locked} placeholder="For example, Release helper" onChange={event => patch({ name: event.target.value })}
        className="mt-1 h-9 w-full rounded-lg border border-border bg-background px-2.5 text-sm outline-none placeholder:text-muted-foreground focus:border-primary disabled:opacity-60" />

      <label htmlFor={`${id}-helps`} className="mt-3 block font-medium">What it helps with</label>
      <textarea id={`${id}-helps`} value={form.purpose} rows={2} maxLength={160} disabled={locked} placeholder="One short line" onChange={event => patch({ purpose: event.target.value })}
        className="mt-1 block w-full resize-none rounded-lg border border-border bg-background px-2.5 py-2 text-xs outline-none placeholder:text-muted-foreground focus:border-primary disabled:opacity-60" />

      <LineList label="Others can ask it to" mark="✓" tone="text-success" lines={form.can} disabled={locked} onChange={can => patch({ can })} />
      <LineList label="It won’t do this for others" mark="–" tone="text-muted-foreground" lines={form.cannot} disabled={locked} onChange={cannot => patch({ cannot })} />
    </>}

    <div className="sticky bottom-0 mt-4 flex justify-end gap-2 border-t border-border bg-popover pt-3">
      <button type="button" disabled={busy} onClick={onCancel} className="rounded-lg border border-border px-3 py-2 font-medium hover:bg-muted disabled:opacity-50">Cancel</button>
      <button type="submit" disabled={!ready || locked} className="max-w-60 truncate rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50">
        {busy ? 'Saving…' : shareWith ? `Share with ${shareWith}` : 'Save'}
      </button>
    </div>
  </form>
}
