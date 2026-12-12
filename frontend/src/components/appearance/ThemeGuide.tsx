import { useEffect, useRef, useState } from 'react'
import { Check, X } from 'lucide-react'
import ModalPortal from '../ui/ModalPortal'

const styles = ['Ocean', 'Forest', 'Sunset', 'My own idea']
const brightness = ['Dark', 'Light']
const motion = ['Still', 'Gentle motion']

function Choices({ question, options, value, choose }: {
  question: string; options: string[]; value: string; choose: (value: string) => void
}) {
  return <fieldset className="min-w-0">
    <legend className="mb-2 font-medium">{question}</legend>
    <div className="flex flex-wrap gap-2">
      {options.map(option => <button key={option} type="button" aria-pressed={value === option}
        onClick={() => choose(option)}
        className="inline-flex items-center gap-1 rounded-lg border border-border px-3 py-2 hover:bg-muted aria-pressed:border-primary aria-pressed:bg-primary/10">
        {value === option && <Check size={14} aria-hidden />}
        {option}
      </button>)}
    </div>
  </fieldset>
}

export default function ThemeGuide({ initialIdea, onCancel, onPreview }: {
  initialIdea: string; onCancel: (idea: string) => void; onPreview: (prompt: string) => Promise<string | undefined>
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const [style, setStyle] = useState(initialIdea ? 'My own idea' : '')
  const [mode, setMode] = useState('')
  const [movement, setMovement] = useState('')
  const [idea, setIdea] = useState(initialIdea)
  const [sending, setSending] = useState(false)
  const [error, setError] = useState('')
  const custom = style === 'My own idea'
  const ready = style && mode && movement && (!custom || idea.trim())
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    return () => dialog.close()
  }, [])

  return <ModalPortal>
    <dialog ref={ref} aria-label="Create a theme" onCancel={event => {
      event.preventDefault()
      if (!sending) onCancel(idea)
    }} onKeyDown={event => event.stopPropagation()}
      className="m-auto max-h-[90dvh] w-[min(28rem,92vw)] overflow-y-auto rounded-2xl border border-border bg-card p-5 text-sm text-foreground shadow-xl backdrop:bg-black/40">
      <form className="space-y-5" onSubmit={async event => {
        event.preventDefault()
        if (!ready || sending) return
        setSending(true)
        setError('')
        try {
          const failure = await onPreview(`Design a new personal AgentWorks theme. Use settings action=appearance and the panel-settings appearance skill. Read my current appearance and guide first. Do not edit application files.

Style: ${style}. Preferred mode: ${mode}. Motion: ${movement}.
My design notes: ${idea.trim() || 'No extra preferences.'}

Keep chat readable at full width, with clear sidebar states and accessible contrast. After reading settings, use only the preview operation to propose changes. Check both light and dark, fix warnings and dropped CSS, then give me a clickable link to the 30-minute preview at /appearance/preview?mode=${mode.toLowerCase()} and ask whether to save and apply it or revise it. Leave the preview available. Wait for my explicit approval before saving or applying anything.`)
          if (failure) setError(failure)
        } catch {
          setError('Could not send the request. Try again.')
        } finally {
          setSending(false)
        }
      }}>
        <div className="flex items-center justify-between">
          <h2 className="text-lg font-semibold">Create a theme</h2>
          <button type="button" disabled={sending} aria-label="Close" className="rounded p-2 hover:bg-muted" onClick={() => onCancel(idea)}><X size={16} /></button>
        </div>
        <Choices question="Which style feels right?" options={styles} value={style} choose={setStyle} />
        <Choices question="How bright should it be?" options={brightness} value={mode} choose={setMode} />
        <Choices question="How much movement?" options={motion} value={movement} choose={setMovement} />
        <label className="block font-medium">{custom ? 'Describe your idea' : 'Extra details (optional)'}
          <textarea required={custom} rows={3} value={idea} onChange={event => setIdea(event.target.value)}
            className="mt-2 block w-full rounded-lg border border-border bg-background p-3 font-normal"
            placeholder="A deep ocean with soft light and floating jellyfish…" />
        </label>
        <p className="text-muted-foreground">Your choices go to this chat’s agent for a preview. You decide whether to save it.</p>
        {error && <p role="alert" className="text-destructive">{error}</p>}
        <button type="submit" disabled={!ready || sending} className="w-full rounded-lg bg-primary px-4 py-2 font-medium text-primary-foreground disabled:opacity-50">Ask agent for preview</button>
      </form>
    </dialog>
  </ModalPortal>
}
