import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Loader2, MessageSquare, MessageSquarePlus, X } from 'lucide-react'
import api from '../../../services/api'
import { useCapabilitiesStore } from '../../../stores/useCapabilitiesStore'
import { useChatDisplayStore } from '../../../stores/useChatDisplayStore'
import type { MicButtonHandle, MicState } from '../../../voice/MicButton'
import { formatRelativeSeconds } from '../../../utils/relativeTime'
import type { CommentPlace, PageCommentEvent, PageComments } from './pageComments'

type Reply = { by?: string; by_name: string; agent?: boolean; text: string; at: number }
type Comment = {
  comment_id: string; status: 'new' | 'sent' | 'answered' | 'resolved'; by: string; by_name: string
  where?: CommentPlace; quote?: string; text: string; replies: Reply[]; created_at: number; can_resolve: boolean
}
type View = { comments: Comment[]; me: string; builder: boolean; can_send: boolean; agent?: string }
type Draft = { place?: CommentPlace; quote: string }
type Change = { action: 'add' | 'reply' | 'resolve' | 'reopen' | 'send'; comment_id?: string; comment_ids?: string[]; text?: string; quote?: string; where?: CommentPlace }

// Loaded when a box opens, so the first page load stays within its size budget.
const MicButton = lazy(() => import('../../../voice/MicButton').then(module => ({ default: module.MicButton })))

const DRAFT = 'draft'
const leaveForReview = () => false
// The panel sits beside the page from this width; a narrower view gets it as a sheet from the bottom.
const BESIDE_MIN = 720

const headerButton = 'inline-flex h-10 shrink-0 items-center gap-1.5 rounded-md border border-border px-2 py-1 text-xs font-medium hover:bg-muted md:h-auto'
const button = 'inline-flex h-8 items-center justify-center rounded-md border border-border bg-background px-3 text-xs font-medium hover:bg-muted disabled:opacity-60'
const mainButton = 'inline-flex h-8 items-center justify-center rounded-md bg-primary px-3 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-60'
const linkButton = 'py-0.5 text-muted-foreground underline decoration-border underline-offset-4 hover:text-foreground disabled:opacity-60'

function refusal(error: unknown, fallback: string): string {
  const message = (error as { response?: { data?: { error?: { message?: string } } } })?.response?.data?.error?.message
  return message || fallback
}

function Composer({ label, placeholder, action, busy, onCancel, onSubmit }: {
  label: string; placeholder: string; action: string; busy: boolean; onCancel: () => void; onSubmit: (text: string) => void
}) {
  const [text, setText] = useState('')
  const box = useRef<HTMLTextAreaElement>(null)
  // Speaking (#7179): the chat's microphone. What was said lands in the box to check; saving stays a press.
  const voiceAvailable = useCapabilitiesStore(state => state.capabilities?.voice?.available ?? false)
  const showMicrophone = useChatDisplayStore(state => state.showMicrophone)
  const mic = useRef<MicButtonHandle>(null)
  const [micState, setMicState] = useState<MicState>('idle')
  const [banner, setBanner] = useState<HTMLElement | null>(null)
  const recording = micState === 'recording'
  const speaking = micState !== 'idle'
  const heard = useCallback((words: string) => {
    setText(typed => typed && !/\s$/.test(typed) ? `${typed} ${words}` : typed + words)
    box.current?.focus()
  }, [])
  const boxIsEmpty = useCallback(() => !!box.current && document.activeElement === box.current && !box.current.value.trim(), [])
  const submit = () => {
    if (recording) mic.current?.stopDictation()
    else if (text.trim() && !busy && !speaking) onSubmit(text.trim())
  }
  return <form onSubmit={event => { event.preventDefault(); submit() }}>
    <textarea ref={box} autoFocus aria-label={label} placeholder={placeholder} value={text} maxLength={4000} onChange={event => setText(event.target.value)}
      onKeyDown={event => {
        if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) { event.preventDefault(); submit() }
        else if (event.key === 'Enter' && recording) { event.preventDefault(); mic.current?.stopDictation() }
        if (event.key === 'Escape') { event.stopPropagation(); onCancel() }
      }}
      className="mt-2 block min-h-16 w-full resize-y rounded-md border border-border bg-background px-2.5 py-2 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" />
    <div ref={setBanner} className="mt-2" />
    <div className="flex items-center justify-end gap-2">
      {voiceAvailable && (showMicrophone || speaking) && <div className="mr-auto"><Suspense fallback={null}><MicButton ref={mic} profileId="" onText={heard} onStateChange={setMicState}
        bannerHost={banner} takesShortcuts disabled={busy} autoSubmitOnStop={leaveForReview} canHoldSpace={boxIsEmpty} /></Suspense></div>}
      <button type="button" className={button} onClick={onCancel}>Cancel</button>
      <button type="submit" className={mainButton} disabled={busy || (!recording && (speaking || !text.trim()))}>{action}</button>
    </div>
  </form>
}

/** Comments on an Artifact (#7168) or on its Team copy (#7175), read and changed at url: people mark a part of the page, the project's people send the comments to the agent
 * that made it, and its answers come back here. The server says what each person may do. */
export function useArtifactComments(url: string | undefined, refresh: number | undefined) {
  const [view, setView] = useState<View | null>(null)
  const [failed, setFailed] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [open, setOpen] = useState(false)
  const [picking, setPicking] = useState(false)
  const [draft, setDraft] = useState<Draft | null>(null)
  const [active, setActive] = useState('')
  const [replying, setReplying] = useState('')
  const [missing, setMissing] = useState<string[]>([])
  const [reveal, setReveal] = useState<{ id: string; token: number }>()
  const [beside, setBeside] = useState(true)
  const [container, setContainer] = useState<HTMLElement | null>(null)
  const chosen = useRef(false)
  const token = useRef(0)
  const current = useRef(url)
  current.current = url

  useEffect(() => {
    setView(null); setFailed(false); setError(''); setOpen(false); setPicking(false); setDraft(null); setActive(''); setReplying(''); setMissing([]); setReveal(undefined)
    chosen.current = false
  }, [url])
  const load = useCallback(async () => {
    if (!url) return
    try {
      const { data } = await api.get<View>(url)
      if (current.current === url) { setView(data); setFailed(false) }
    } catch (reason) {
      if (current.current !== url) return
      // The Team's server keeps no comments on this copy: the page shows none, rather than an error.
      const none = (reason as { response?: { data?: { error?: { code?: string } } } })?.response?.data?.error?.code === 'comments_unavailable'
      if (none) setView(null)
      setFailed(!none)
    }
  }, [url])
  useEffect(() => { void load() }, [load, refresh])
  useEffect(() => {
    if (!container) return
    const measure = () => setBeside(container.offsetWidth >= BESIDE_MIN)
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(container)
    return () => observer.disconnect()
  }, [container])
  const live = useMemo(() => view?.comments.filter(comment => comment.status !== 'resolved') ?? [], [view])
  const numbers = useMemo(() => new Map(live.filter(comment => comment.where).map((comment, index) => [comment.comment_id, index + 1])), [live])
  // A page with comments opens showing them, where there is room beside it; after that it is the person's choice.
  useEffect(() => {
    if (!view || !container || chosen.current) return
    chosen.current = true
    if (container.offsetWidth >= BESIDE_MIN && view.comments.some(comment => comment.status !== 'resolved')) setOpen(true)
  }, [view, container])

  const change = async (body: Change, fallback: string): Promise<View | null> => {
    if (!url || busy) return null
    setBusy(true); setError('')
    try {
      const { data } = await api.post<View>(url, body)
      if (current.current !== url) return null
      setView(data)
      return data
    } catch (reason) {
      if (current.current === url) setError(refusal(reason, fallback))
      return null
    } finally { setBusy(false) }
  }
  const show = (id: string) => { setActive(id); setReveal({ id, token: ++token.current }) }
  const start = (next: Draft) => { setPicking(false); setDraft(next); setActive(''); setOpen(true) }
  const onComment = (event: PageCommentEvent) => {
    if (event.type === 'picked') start({ place: event.place, quote: event.quote })
    else if (event.type === 'cancel') setPicking(false)
    else if (event.type === 'open') { setOpen(true); setActive(event.id) }
    else if (event.type === 'missing') setMissing(event.ids)
  }
  useEffect(() => {
    if (!picking) return
    const cancel = (event: KeyboardEvent) => { if (event.key === 'Escape') setPicking(false) }
    window.addEventListener('keydown', cancel)
    return () => window.removeEventListener('keydown', cancel)
  }, [picking])
  const panel = useRef<HTMLElement>(null)
  useEffect(() => { if (open && active) panel.current?.querySelector(`[data-comment="${active}"]`)?.scrollIntoView?.({ block: 'nearest' }) }, [open, active])

  const comments = useMemo<PageComments | undefined>(() => view ? {
    picking, reveal,
    marks: [
      ...live.flatMap(comment => comment.where ? [{ id: comment.comment_id, number: numbers.get(comment.comment_id)!, place: comment.where, done: comment.status === 'answered', active: comment.comment_id === active }] : []),
      ...(draft?.place ? [{ id: DRAFT, number: 0, place: draft.place, done: false, active: true }] : []),
    ],
  } : undefined, [view, live, numbers, picking, reveal, active, draft])

  if (!url || (!view && !failed)) return { container: setContainer, buttons: null, panel: null, frame: {} }

  const name = (by: string | undefined, byName: string) => by && by === view?.me ? 'You' : byName
  const ready = live.filter(comment => comment.status === 'new')
  const resolved = view?.comments.filter(comment => comment.status === 'resolved') ?? []
  const agent = view?.agent || 'The agent'
  const send = (ids: string[]) => void change({ action: 'send', comment_ids: ids }, 'The comments were not sent. Try again.')
  const item = (comment: Comment) => {
    const id = comment.comment_id, number = numbers.get(id)
    return <article key={id} data-comment={id} className={`rounded-lg border bg-card p-3 text-sm ${id === active ? 'border-primary' : 'border-border'} ${comment.status === 'resolved' ? 'opacity-80' : ''}`}>
      <div className="flex items-center gap-2 text-xs">
        <span className={`shrink-0 rounded-full px-1.5 py-0.5 text-[11px] font-bold leading-none ${!number ? 'bg-muted text-muted-foreground' : comment.status === 'answered' ? 'bg-muted-foreground text-background' : 'bg-primary text-primary-foreground'}`}>{!comment.where ? 'Page' : number ?? '✓'}</span>
        <b className="min-w-0 truncate font-semibold">{name(comment.by, comment.by_name)}</b>
        <time className="ml-auto shrink-0 text-muted-foreground">{formatRelativeSeconds(comment.created_at / 1000, { style: 'long' })}</time>
      </div>
      {comment.quote && <button type="button" onClick={() => show(id)} className="mt-1.5 block max-w-full truncate text-left text-xs text-muted-foreground hover:underline">“{comment.quote}”</button>}
      {missing.includes(id) && <p className="mt-1 text-xs text-muted-foreground">This part is no longer on the page.</p>}
      <p className="mt-1 whitespace-pre-wrap [overflow-wrap:anywhere]">{comment.text}</p>
      {comment.replies.map((reply, index) => <div key={index} className="mt-2 border-t border-border pt-2">
        <b className="block truncate text-xs font-semibold">{name(reply.by, reply.by_name)}</b>
        <p className="mt-0.5 whitespace-pre-wrap [overflow-wrap:anywhere]">{reply.text}</p>
      </div>)}
      {comment.status === 'sent' && <p className="mt-2 flex items-center gap-2 text-xs text-muted-foreground"><Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" aria-hidden="true" />{agent} is working on it</p>}
      {replying === id
        ? <Composer label="Reply" placeholder="Reply" action="Reply" busy={busy} onCancel={() => setReplying('')}
            onSubmit={text => void change({ action: 'reply', comment_id: id, text }, 'The reply was not saved. Try again.').then(saved => { if (saved) setReplying('') })} />
        : <div className="mt-2 flex flex-wrap gap-x-3.5 gap-y-1 text-xs empty:hidden">
            {comment.status !== 'resolved' && <button type="button" className={linkButton} onClick={() => setReplying(id)}>Reply</button>}
            {comment.can_resolve && (comment.status === 'resolved'
              ? <button type="button" className={linkButton} disabled={busy} onClick={() => void change({ action: 'reopen', comment_id: id }, 'The comment was not reopened. Try again.')}>Reopen</button>
              : <button type="button" className={linkButton} disabled={busy} onClick={() => void change({ action: 'resolve', comment_id: id }, 'The comment was not resolved. Try again.')}>Resolve</button>)}
            {view?.can_send && comment.status === 'new' && <button type="button" className={linkButton} disabled={busy} onClick={() => send([id])}>Send to agent</button>}
          </div>}
    </article>
  }

  return {
    /** The element the page and the panel share. */
    container: setContainer,
    frame: { comments, onComment },
    buttons: <>
      {view && <button type="button" aria-pressed={picking} onClick={() => { setDraft(null); setPicking(value => !value) }} className={`${headerButton} ${picking ? 'bg-muted' : ''}`}><MessageSquarePlus className="h-3.5 w-3.5" aria-hidden="true" />Add comment</button>}
      <button type="button" aria-expanded={open} onClick={() => { setOpen(value => !value); setPicking(false) }} className={`${headerButton} ${open ? 'bg-muted' : ''}`}><MessageSquare className="h-3.5 w-3.5" aria-hidden="true" />Comments{live.length > 0 && <b>{live.length}</b>}</button>
    </>,
    panel: <>
      {picking && <div role="status" className="absolute bottom-4 left-1/2 z-30 flex max-w-[calc(100%-1.25rem)] -translate-x-1/2 items-center gap-1 rounded-lg bg-foreground py-2 pl-3.5 pr-2 text-xs text-background shadow-lg">
        Click what you want to comment on
        <button type="button" className="shrink-0 px-2 py-1 underline" onClick={() => start({ quote: '' })}>Whole page</button>
        <button type="button" className="shrink-0 px-2 py-1 underline" onClick={() => setPicking(false)}>Cancel</button>
      </div>}
      {open && !(picking && !beside) && <aside ref={panel} aria-label="Comments" className={`flex min-h-0 flex-col bg-background ${beside ? 'w-[330px] shrink-0 border-l border-border' : 'absolute inset-x-0 bottom-0 z-20 h-3/5 border-t border-border shadow-xl'}`}>
        <header className="flex shrink-0 items-center px-3 py-2">
          <h3 className="flex-1 text-sm font-semibold">Comments</h3>
          <button type="button" aria-label="Hide comments" onClick={() => setOpen(false)} className="inline-flex h-8 w-8 items-center justify-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground"><X className="h-4 w-4" aria-hidden="true" /></button>
        </header>
        <div className="flex min-h-0 flex-1 flex-col gap-2.5 overflow-y-auto px-3 pb-3">
          {draft && <div className="rounded-lg border border-primary bg-card p-3 text-sm">
            <b className="block truncate text-xs font-semibold">{draft.quote ? `On “${draft.quote}”` : draft.place ? 'On this part of the page' : 'About the whole page'}</b>
            <Composer key={JSON.stringify(draft)} label="Comment" placeholder="What should change?" action="Comment" busy={busy} onCancel={() => setDraft(null)}
              onSubmit={text => void change({ action: 'add', text, quote: draft.quote, where: draft.place }, 'The comment was not saved. Try again.').then(saved => {
                if (!saved) return
                setDraft(null)
                setActive(saved.comments[saved.comments.length - 1]?.comment_id ?? '')
              })} />
          </div>}
          {failed && !view && <p role="alert" className="py-6 text-center text-sm text-muted-foreground">Comments could not be loaded. <button type="button" className="underline" onClick={() => void load()}>Try again</button></p>}
          {view && !view.comments.length && !draft && <p className="px-2 py-6 text-center text-sm text-muted-foreground"><b className="mb-1 block font-semibold text-foreground">No comments yet</b>Select words on the page, or press Add comment and click any part.</p>}
          {live.map(item)}
          {resolved.length > 0 && <details><summary className="cursor-pointer py-1 text-xs text-muted-foreground">Resolved ({resolved.length})</summary><div className="mt-2 flex flex-col gap-2.5">{resolved.map(item)}</div></details>}
        </div>
        {(error || (view && live.length > 0 && (view.can_send ? ready.length > 0 : !view.builder))) && <footer className="shrink-0 border-t border-border p-3">
          {error && <p role="alert" className="mb-2 text-xs text-destructive">{error}</p>}
          {view?.can_send && ready.length > 0 && <>
            <button type="button" className={`${mainButton} w-full`} disabled={busy} onClick={() => send(ready.map(comment => comment.comment_id))}>{ready.length > 1 ? `Send ${ready.length} comments to agent` : 'Send comment to agent'}</button>
            <p className="mt-1.5 text-center text-xs text-muted-foreground">{agent} updates the page and answers here.</p>
          </>}
          {view && !view.builder && live.length > 0 && <p className="text-center text-xs text-muted-foreground">The people who made this page choose what the agent changes.</p>}
        </footer>}
      </aside>}
    </>,
  }
}
