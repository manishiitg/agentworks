import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { ArrowUp, Check, MessageSquare, MessageSquarePlus, Sparkles, X } from 'lucide-react'
import api from '../../../services/api'
import { useCapabilitiesStore } from '../../../stores/useCapabilitiesStore'
import { useChatDisplayStore } from '../../../stores/useChatDisplayStore'
import type { MicButtonHandle, MicState } from '../../../voice/MicButton'
import { formatRelativeSeconds } from '../../../utils/relativeTime'
import type { CommentPlace, PageCommentAnchor, PageCommentEvent, PageComments } from './pageComments'

type Reply = { by?: string; by_name: string; agent?: boolean; text: string; at: number }
type Comment = {
  comment_id: string; status: 'new' | 'asked' | 'sent' | 'answered' | 'resolved'; by: string; by_name: string
  where?: CommentPlace; quote?: string; text: string; replies: Reply[]; created_at: number; can_resolve: boolean
}
type View = { comments: Comment[]; me: string; builder: boolean; can_send: boolean; agent?: string; notice?: string }
type Draft = { place?: CommentPlace; quote: string; speak?: boolean }
type Change = { action: 'add' | 'reply' | 'resolve' | 'reopen' | 'ask'; comment_id?: string; text?: string; quote?: string; where?: CommentPlace; ask?: boolean }
/** Where a box opens: beside the active mark in the page's frame. */
type Anchor = { frame: HTMLIFrameElement | null; at: PageCommentAnchor }

// Loaded when a box opens, so the first page load stays within its size budget.
const MicButton = lazy(() => import('../../../voice/MicButton').then(module => ({ default: module.MicButton })))

const DRAFT = 'draft'
const leaveForReview = () => false
// The list sits beside the page from this width; a narrower view gets it as a sheet from the bottom.
const BESIDE_MIN = 720
const BOX_GAP = 12

const pen = 'bg-[hsl(42_94%_54%)] text-[hsl(40_80%_10%)]'
const mainButton = 'inline-flex h-8 items-center justify-center gap-1.5 rounded-full bg-primary px-3.5 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-60'
const iconButton = 'inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-60'
const linkButton = 'text-xs text-muted-foreground underline decoration-border underline-offset-4 hover:text-foreground disabled:opacity-60'
const floating = 'border border-border bg-popover text-popover-foreground shadow-2xl'
const words = 'whitespace-pre-wrap [overflow-wrap:anywhere]'
const newBadge = 'shrink-0 rounded-full bg-primary px-1.5 text-[11px] font-semibold leading-4 text-primary-foreground'
const agentTag = 'ml-1.5 rounded-full bg-primary/15 px-1.5 text-[10px] font-semibold uppercase tracking-wide text-primary'

function Dots() {
  return <span aria-hidden="true" className="inline-flex gap-0.5">{[0, 150, 300].map(delay => <i key={delay} style={{ animationDelay: `${delay}ms` }} className="h-1 w-1 animate-pulse rounded-full bg-primary motion-reduce:animate-none" />)}</span>
}

/** When this person last saw each comment's answers (#8970): per viewer and browser, a convenience like a remembered tab.
 * A page opened for the first time starts with everything seen. */
type Seen = { since: number; at: Record<string, number> }
const seenKey = (url: string) => `aw-comment-seen:${url}`
function readSeen(url: string): Seen {
  try {
    const saved = JSON.parse(localStorage.getItem(seenKey(url)) ?? 'null') as Seen | null
    if (saved && typeof saved.since === 'number' && saved.at && typeof saved.at === 'object') return saved
  } catch { /* storage unavailable: everything counts as seen from now */ }
  return { since: Date.now(), at: {} }
}
function writeSeen(url: string, seen: Seen) {
  try { localStorage.setItem(seenKey(url), JSON.stringify(seen)) } catch { /* not kept; fine */ }
}
const lastAnswer = (comment: Comment) => comment.replies.reduce((latest, reply) => reply.agent ? Math.max(latest, reply.at) : latest, 0)

function refusal(error: unknown, fallback: string): string {
  const message = (error as { response?: { data?: { error?: { message?: string } } } })?.response?.data?.error?.message
  return message || fallback
}

function useVoice() {
  const available = useCapabilitiesStore(state => state.capabilities?.voice?.available ?? false)
  const shown = useChatDisplayStore(state => state.showMicrophone)
  return available && shown
}

/** The @word being typed at the end of text, if any: what the mention picker matches against. */
const typedMention = (text: string) => /(?:^|\s)@([^\s@]*)$/.exec(text)?.[1]
const squash = (value: string) => value.toLowerCase().replace(/\s+/g, '')

function Composer({ label, placeholder, action, busy, reply = false, speak = false, agent, onCancel, onSubmit }: {
  label: string; placeholder: string; action: string; busy: boolean; reply?: boolean
  /** Starts listening as it opens. */
  speak?: boolean
  /** The page's agent, offered when the person types @ (#8970). */
  agent: string
  /** ask: the words tag the agent, or the person pressed Ask agent. */
  onCancel: () => void; onSubmit: (text: string, ask: boolean) => void
}) {
  const [text, setText] = useState('')
  const tag = `@${agent}`
  const typed = typedMention(text)
  const offer = typed !== undefined && squash(agent).startsWith(squash(typed))
  const tagged = text.includes(tag)
  const pick = () => {
    setText(current => current.replace(/@[^\s@]*$/, `${tag} `))
    box.current?.focus()
  }
  const box = useRef<HTMLTextAreaElement>(null)
  // Speaking (#7179): the chat's microphone. What was said lands in the box to check; saving stays a press.
  const voice = useVoice()
  const mic = useRef<MicButtonHandle>(null)
  const toStart = useRef(speak)
  const setMic = useCallback((handle: MicButtonHandle | null) => {
    mic.current = handle
    if (!handle || !toStart.current) return
    toStart.current = false
    window.setTimeout(() => mic.current?.startDictation(), 0)
  }, [])
  const [micState, setMicState] = useState<MicState>('idle')
  const [banner, setBanner] = useState<HTMLElement | null>(null)
  const recording = micState === 'recording'
  const speaking = micState !== 'idle'
  const heard = useCallback((said: string) => {
    setText(typed => typed && !/\s$/.test(typed) ? `${typed} ${said}` : typed + said)
    box.current?.focus()
  }, [])
  const boxIsEmpty = useCallback(() => !!box.current && document.activeElement === box.current && !box.current.value.trim(), [])
  useLayoutEffect(() => {
    if (!box.current) return
    box.current.style.height = 'auto'
    box.current.style.height = `${Math.min(box.current.scrollHeight, 160)}px`
  }, [text])
  const submit = (ask = tagged) => {
    if (recording) mic.current?.stopDictation()
    else if (text.trim() && !busy && !speaking) onSubmit(text.trim(), ask)
  }
  return <form onSubmit={event => { event.preventDefault(); submit() }} className={reply ? 'rounded-xl border border-border bg-background focus-within:border-primary' : undefined}>
    <div ref={setBanner} className="p-1.5 pb-0 empty:hidden" />
    {offer && <div role="listbox" aria-label="Mention" className="m-1.5 mb-0 overflow-hidden rounded-lg border border-border bg-popover shadow-lg">
      <button type="button" role="option" aria-selected="true" onMouseDown={event => event.preventDefault()} onClick={pick}
        className="flex w-full items-center gap-2 bg-muted px-2.5 py-1.5 text-left text-sm"><Face name={agent} agent /><b className="font-semibold">{agent}</b><span className="ml-auto text-xs text-muted-foreground">changes the page</span></button>
    </div>}
    <div className={reply ? 'flex items-end' : undefined}>
      <textarea ref={box} autoFocus={!reply} rows={reply ? 1 : 2} aria-label={label} placeholder={placeholder} value={text} maxLength={4000} onChange={event => setText(event.target.value)}
        onKeyDown={event => {
          if (offer && (event.key === 'Enter' || event.key === 'Tab') && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); pick(); return }
          if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); submit() }
          if (event.key === 'Escape') { event.stopPropagation(); onCancel() }
        }}
        className={`block resize-none bg-transparent px-3 pt-2.5 text-sm outline-none placeholder:text-muted-foreground ${reply ? 'min-w-0 flex-1 pb-2.5' : 'w-full pb-1'}`} />
      <div className="flex items-center justify-end gap-1 p-1.5">
        {(voice || speaking) && <div className={reply ? undefined : 'mr-auto'}><Suspense fallback={null}><MicButton ref={setMic} profileId="" onText={heard} onStateChange={setMicState}
          bannerHost={banner} takesShortcuts disabled={busy} autoSubmitOnStop={leaveForReview} canHoldSpace={boxIsEmpty} /></Suspense></div>}
        {!reply && <button type="button" aria-label="Cancel" title="Cancel (Esc)" className={iconButton} onClick={onCancel}><X className="h-4 w-4" aria-hidden="true" /></button>}
        {!tagged && <button type="button" aria-label={`Ask ${agent}`} title={`Ask ${agent}: it changes the page and answers here`} disabled={busy || speaking || !text.trim()} onClick={() => submit(true)}
          className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full text-muted-foreground transition hover:bg-muted hover:text-foreground disabled:opacity-30"><Sparkles className="h-4 w-4" aria-hidden="true" /></button>}
        <button type="submit" aria-label={tagged ? `Ask ${agent}` : action} title={tagged ? `Ask ${agent} (Enter)` : `${action} (Enter)`} disabled={busy || (!recording && (speaking || !text.trim()))}
          className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-primary text-primary-foreground transition hover:bg-primary/90 active:scale-95 disabled:opacity-30">{tagged ? <Sparkles className="h-4 w-4" aria-hidden="true" /> : <ArrowUp className="h-4 w-4" aria-hidden="true" />}</button>
      </div>
    </div>
  </form>
}

/** A box on the page: under the marked part, over it where there is no room, else in the page's corner. */
function PageBox({ label, container, anchor, marked, children }: { label: string; container: HTMLElement; anchor: Anchor | null; marked: boolean; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null)
  // The page says where its mark is a moment later; one that is out of sight never does.
  const [waited, setWaited] = useState(false)
  useEffect(() => { const timer = window.setTimeout(() => setWaited(true), 250); return () => window.clearTimeout(timer) }, [])
  useLayoutEffect(() => {
    const place = () => {
      const element = box.current
      if (!element) return
      const area = container.getBoundingClientRect(), width = element.offsetWidth, height = element.offsetHeight
      const page = (anchor?.frame?.isConnected ? anchor.frame : container.querySelector('iframe'))?.getBoundingClientRect()
      const right = Math.min(area.width, page ? page.right - area.left : area.width) - width - BOX_GAP
      let left = right, top = BOX_GAP
      if (page && anchor) {
        left = page.left - area.left + anchor.at.left
        const under = page.top - area.top + anchor.at.bottom + BOX_GAP, over = page.top - area.top + anchor.at.top - height - BOX_GAP
        top = under + height > area.height - BOX_GAP && over >= BOX_GAP ? over : under
      }
      element.style.left = `${Math.max(BOX_GAP, Math.min(left, right))}px`
      element.style.top = `${Math.max(BOX_GAP, Math.min(top, area.height - height - BOX_GAP))}px`
    }
    place()
    const observer = new ResizeObserver(place)
    observer.observe(container)
    if (box.current) observer.observe(box.current)
    for (const frame of container.querySelectorAll('iframe')) observer.observe(frame)
    container.addEventListener('scroll', place, { capture: true, passive: true })
    return () => { observer.disconnect(); container.removeEventListener('scroll', place, { capture: true }) }
  }, [container, anchor])
  return <div ref={box} role="dialog" aria-label={label} className={`absolute z-30 max-h-[calc(100%-24px)] w-[336px] max-w-[calc(100%-24px)] overflow-y-auto rounded-2xl animate-in fade-in-0 zoom-in-95 duration-150 motion-reduce:animate-none ${marked && !anchor && !waited ? 'opacity-0' : ''} ${floating}`}>{children}</div>
}

function Face({ name, agent = false }: { name: string; agent?: boolean }) {
  return <span aria-hidden="true" className={`flex h-6 w-6 shrink-0 items-center justify-center rounded-full text-[11px] font-bold ${agent ? 'bg-primary text-primary-foreground' : pen}`}>{agent ? <Sparkles className="h-3.5 w-3.5" /> : letter(name)}</span>
}
const letter = (name: string) => (name.trim()[0] ?? '?').toUpperCase()
const ago = (at: number) => formatRelativeSeconds(at / 1000, { style: 'long' })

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
  const [anchor, setAnchor] = useState<Anchor | null>(null)
  const [missing, setMissing] = useState<string[]>([])
  const [reveal, setReveal] = useState<{ id: string; token: number }>()
  const [beside, setBeside] = useState(true)
  const [container, setContainer] = useState<HTMLElement | null>(null)
  const voice = useVoice()
  const pageBox = useRef<HTMLDivElement>(null)
  const token = useRef(0)
  const current = useRef(url)
  current.current = url

  useEffect(() => {
    setView(null); setFailed(false); setError(''); setOpen(false); setPicking(false); setDraft(null); setActive(''); setAnchor(null); setMissing([]); setReveal(undefined)
  }, [url])
  const followed = useRef('')
  useEffect(() => {
    const pin = /^#comment-([ct]-[a-f0-9]{12})$/.exec(window.location.hash)?.[1]
    if (!pin || followed.current === pin || !view?.comments.some(c => c.comment_id === pin)) return
    followed.current = pin
    setActive(pin)
    setReveal({ id: pin, token: ++token.current })
  }, [view])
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
  // New replies (#8970): an answer is new until its thread is opened, here in this browser.
  const [seen, setSeen] = useState<Seen | null>(null)
  useEffect(() => {
    if (!url) { setSeen(null); return }
    const saved = readSeen(url)
    writeSeen(url, saved)
    setSeen(saved)
  }, [url])
  const seenBefore = useCallback((id: string) => seen ? Math.max(seen.since, seen.at[id] ?? 0) : Infinity, [seen])
  const unread = useMemo(() => new Set((view?.comments ?? []).filter(comment => comment.status !== 'resolved' && comment.comment_id !== active && lastAnswer(comment) > seenBefore(comment.comment_id)).map(comment => comment.comment_id)), [view, active, seenBefore])
  // A thread's answers count as seen once it closes, so they stay marked while it is open.
  const opened = useRef('')
  useEffect(() => {
    const previous = opened.current
    opened.current = active
    if (!previous || previous === active || !url || !seen) return
    const comment = view?.comments.find(item => item.comment_id === previous)
    const at = comment ? lastAnswer(comment) : 0
    if (at <= (seen.at[previous] ?? 0)) return
    const next = { ...seen, at: { ...seen.at, [previous]: at } }
    writeSeen(url, next)
    setSeen(next)
  }, [active, url, seen, view])
  // An answer that arrives while the page is open says so.
  const [toast, setToast] = useState<{ id: string; agent: string; mine: boolean } | null>(null)
  const known = useRef<Map<string, number> | null>(null)
  useEffect(() => { known.current = null; setToast(null) }, [url])
  useEffect(() => {
    if (!view) return
    const before = known.current
    known.current = new Map(view.comments.map(comment => [comment.comment_id, lastAnswer(comment)]))
    if (!before) return
    const arrived = view.comments.find(comment => comment.comment_id !== active && lastAnswer(comment) > (before.get(comment.comment_id) ?? 0))
    if (!arrived) return
    const answer = [...arrived.replies].reverse().find(reply => reply.agent)
    setToast({ id: arrived.comment_id, agent: answer?.by_name || 'The agent', mine: arrived.by === view.me || arrived.replies.some(reply => reply.by === view.me) })
  }, [view, active])
  useEffect(() => {
    if (!toast) return
    const timer = window.setTimeout(() => setToast(null), 8000)
    return () => window.clearTimeout(timer)
  }, [toast])
  const change = async (body: Change, fallback: string): Promise<View | null> => {
    if (!url || busy) return null
    setBusy(true); setError('')
    try {
      const { data } = await api.post<View>(url, body)
      if (current.current !== url) return null
      setView(data)
      if (data.notice) setError(data.notice)
      return data
    } catch (reason) {
      if (current.current === url) setError(refusal(reason, fallback))
      return null
    } finally { setBusy(false) }
  }
  const show = (id: string) => { setActive(id); setReveal({ id, token: ++token.current }) }
  const start = (next: Draft) => { setPicking(false); setDraft(next); setActive(''); setError('') }
  const close = () => { setDraft(null); setActive(''); setError('') }
  const onComment = (event: PageCommentEvent, frame: HTMLIFrameElement | null) => {
    if (event.type === 'picked') start({ place: event.place, quote: event.quote, speak: event.speak })
    else if (event.type === 'cancel') setPicking(false)
    else if (event.type === 'open') { setDraft(null); setActive(event.id) }
    else if (event.type === 'missing') setMissing(event.ids)
    else if (event.type === 'anchor') setAnchor(event.at ? { frame, at: event.at } : null)
    // Words already typed stay, rather than go with a click on the page.
    else if (event.type === 'away' && !pageBox.current?.querySelector('textarea')?.value.trim()) close()
  }
  useEffect(() => {
    if (!picking) return
    const cancel = (event: KeyboardEvent) => { if (event.key === 'Escape') setPicking(false) }
    window.addEventListener('keydown', cancel)
    return () => window.removeEventListener('keydown', cancel)
  }, [picking])
  const comments = useMemo<PageComments | undefined>(() => view ? {
    picking, voice, reveal,
    marks: [
      ...view.comments.flatMap(comment => comment.where && (comment.status !== 'resolved' || active === comment.comment_id) ? [{ id: comment.comment_id, pin: letter(comment.by_name), place: comment.where, state: comment.status === 'resolved' ? 'answered' as const : comment.status === 'asked' ? 'sent' as const : comment.status, active: comment.comment_id === active }] : []),
      ...(draft?.place ? [{ id: DRAFT, place: draft.place, state: 'new' as const, active: true }] : []),
    ],
  } : undefined, [view, live, picking, voice, reveal, active, draft])

  if (!url || (!view && !failed)) return { container: setContainer, sidebar: false, panel: null, frame: {} }

  const name = (by: string | undefined, byName: string) => by && by === view?.me ? 'You' : byName
  const resolved = view?.comments.filter(comment => comment.status === 'resolved') ?? []
  const agent = view?.agent || 'Agent'
  const ask = (id: string) => void change({ action: 'ask', comment_id: id }, `The comment didn't reach ${agent}. Try again.`)
  const shown = view?.comments.find(comment => comment.comment_id === active)
  const working = <span className="inline-flex items-center gap-1.5 text-muted-foreground"><b className="font-semibold text-foreground">{agent}</b> is updating the page<Dots /></span>
  const waiting = view?.builder ? 'Waiting for you to ask the agent' : 'Waiting for the people who made this page'
  const fresh = (comment: Comment) => unread.has(comment.comment_id)
  const alert = error && <p role="alert" className="px-3.5 pb-2 text-xs text-destructive">{error}</p>
  const row = (comment: Comment) => <button key={comment.comment_id} type="button" aria-pressed={comment.comment_id === active} onClick={() => { setDraft(null); setError(''); if (!beside) setOpen(false); show(comment.comment_id) }}
    className={`flex w-full gap-2.5 rounded-xl p-2.5 text-left text-sm hover:bg-muted ${comment.comment_id === active ? 'bg-muted' : ''} ${comment.status === 'resolved' ? 'opacity-70' : ''}`}>
    <Face name={comment.by_name} />
    <span className="min-w-0 flex-1">
      <span className="flex items-baseline gap-2"><b className="truncate font-semibold">{name(comment.by, comment.by_name)}</b>{fresh(comment) && <b className={newBadge}>New reply</b>}<time className="ml-auto shrink-0 text-xs text-muted-foreground">{ago(comment.created_at)}</time></span>
      {(comment.quote || !comment.where) && <span className="mt-0.5 block truncate border-l-2 border-[hsl(42_94%_54%)] pl-2 text-xs text-muted-foreground">{comment.quote || 'The whole page'}</span>}
      <span className={`mt-0.5 line-clamp-3 ${words}`}>{comment.text}</span>
      <span className="mt-0.5 block text-xs text-muted-foreground">{missing.includes(comment.comment_id) ? 'This part isn’t visible in the current view' : comment.status === 'sent' ? working : comment.status === 'asked' ? waiting : comment.status === 'answered' ? <span className="text-success">Answered by {agent}</span> : comment.status === 'new' ? 'Note for people' : 'Resolved'}</span>
    </span>
  </button>
  const thread = (comment: Comment) => {
    const id = comment.comment_id
    return <>
      <div className="flex flex-col gap-3 p-3.5 pb-2.5 text-sm">
        <div className="flex gap-2.5">
          <Face name={comment.by_name} />
          <div className="min-w-0 flex-1"><b className="font-semibold">{name(comment.by, comment.by_name)}</b><time className="ml-1.5 text-xs text-muted-foreground">{ago(comment.created_at)}</time><p className={words}>{comment.text}</p></div>
          <span className="-mr-1.5 -mt-1 flex shrink-0">
            {comment.can_resolve && comment.status !== 'resolved' && <button type="button" aria-label="Resolve" title="Resolve" className={iconButton} disabled={busy} onClick={() => void change({ action: 'resolve', comment_id: id }, 'The comment was not resolved. Try again.').then(saved => { if (saved) close() })}><Check className="h-4 w-4" aria-hidden="true" /></button>}
            <button type="button" aria-label="Close" title="Close" className={iconButton} onClick={close}><X className="h-4 w-4" aria-hidden="true" /></button>
          </span>
        </div>
        {comment.replies.map((reply, index) => <div key={index} className={`flex gap-2.5 ${reply.agent && reply.at > seenBefore(id) ? '-mx-1.5 rounded-lg bg-primary/10 px-1.5 py-1' : ''}`}>
          <Face name={reply.by_name} agent={reply.agent} />
          <div className="min-w-0 flex-1"><b className="font-semibold">{name(reply.by, reply.by_name)}</b>{reply.agent && <span className={agentTag}>Agent</span>}<time className="ml-1.5 text-xs text-muted-foreground">{ago(reply.at)}</time><p className={words}>{reply.text}</p></div>
        </div>)}
        {missing.includes(id) && <p className="text-xs text-muted-foreground">This part isn’t visible in the current view.</p>}
        {comment.status === 'sent' && <p className="text-xs">{working}</p>}
        {comment.status === 'asked' && <p className="text-xs text-muted-foreground">{waiting}</p>}
        {(comment.status === 'new' || comment.status === 'answered' || comment.status === 'asked' && view?.builder) && <button type="button" className={`${linkButton} inline-flex items-center gap-1 self-start`} disabled={busy} onClick={() => ask(id)}><Sparkles className="h-3 w-3" aria-hidden="true" />Ask {agent}</button>}
        {comment.can_resolve && comment.status === 'resolved' && <button type="button" className={`${linkButton} self-start`} disabled={busy} onClick={() => void change({ action: 'reopen', comment_id: id }, 'The comment was not reopened. Try again.')}>Reopen</button>}
      </div>
      {alert}
      {comment.status !== 'resolved' && <div className="p-2 pt-0"><Composer key={`${id}:${comment.replies.filter(mine => mine.by === view?.me).length}`} reply label="Reply" placeholder={`Reply, or @ to ask ${agent}`} action="Reply" busy={busy} agent={agent} onCancel={close}
        onSubmit={(text, tagged) => void change({ action: 'reply', comment_id: id, text, ask: tagged }, 'The reply was not saved. Try again.')} /></div>}
    </>
  }

  const add = view && <button type="button" aria-label="Add comment" title="Add comment" onClick={() => { close(); setPicking(true) }} className="inline-flex h-10 w-10 items-center justify-center rounded-full hover:bg-muted"><MessageSquarePlus className="h-4 w-4" aria-hidden="true" /></button>

  return {
    /** The element the page and the list share. */
    container: setContainer,
    sidebar: open && beside,
    frame: { comments, onComment },
    panel: <>
      {!open && !picking && !draft && !shown && <div role="group" aria-label="Page comments" className={`absolute bottom-[max(1rem,env(safe-area-inset-bottom))] right-4 z-10 flex items-center rounded-full p-1 ${floating}`}>
        {add}
        <button type="button" title="Comments" aria-label={live.length ? `Comments (${live.length})` : 'Comments'} onClick={() => setOpen(true)} className="inline-flex h-10 min-w-10 items-center justify-center gap-1.5 rounded-full px-2 hover:bg-muted">
          <MessageSquare className="h-4 w-4" aria-hidden="true" />
          {unread.size > 0 ? <b className={newBadge}>{unread.size} new</b> : live.length > 0 && <b className={`min-w-4 rounded-full px-1 text-center text-[11px] leading-4 ${pen}`}>{live.length}</b>}
        </button>
      </div>}
      {picking && <div role="status" className="absolute bottom-4 left-1/2 z-30 flex max-w-[calc(100%-1.25rem)] -translate-x-1/2 items-center gap-1 rounded-lg bg-foreground py-2 pl-3.5 pr-2 text-xs text-background shadow-lg">
        Click what you want to comment on
        <button type="button" className="shrink-0 px-2 py-1 underline" onClick={() => start({ quote: '' })}>Whole page</button>
        <button type="button" className="shrink-0 px-2 py-1 underline" onClick={() => setPicking(false)}>Cancel</button>
      </div>}
      {container && (draft || shown) && <div ref={pageBox} className="contents"><PageBox key={draft ? JSON.stringify(draft) : active} label={draft ? 'New comment' : 'Comment'} container={container} anchor={anchor} marked={Boolean(draft ? draft.place : shown?.where)}>
        {draft ? <div className="p-1">
          <Composer label="Comment" placeholder={`${draft.quote || draft.place ? 'What should change?' : 'What should change on the page?'} Type @ to ask ${agent}.`} action="Comment" busy={busy} speak={draft.speak} agent={agent} onCancel={close}
            onSubmit={(text, tagged) => void change({ action: 'add', text, quote: draft.quote, where: draft.place, ask: tagged }, 'The comment was not saved. Try again.').then(saved => { if (saved && !saved.notice) close() })} />
          {alert}
        </div> : shown && thread(shown)}
      </PageBox></div>}
      {toast && !shown && !picking && !draft && <div role="status" className={`absolute top-3 z-20 flex max-w-[calc(100%-1.25rem)] -translate-x-1/2 items-center gap-2.5 rounded-full bg-foreground py-1.5 pl-2 pr-1.5 text-xs text-background shadow-lg ${open && beside ? 'left-[calc(50%-150px)]' : 'left-1/2'}`}>
        <Face name={agent} agent /><span className="truncate"><b>{toast.agent}</b> replied to {toast.mine ? 'your comment' : 'a comment'}</span>
        <button type="button" className="shrink-0 rounded-full bg-background px-2.5 py-1 font-medium text-foreground" onClick={() => { setToast(null); setDraft(null); show(toast.id) }}>View</button>
      </div>}
      {error && !shown && !draft && <p role="alert" className={`absolute bottom-20 left-1/2 z-20 max-w-[calc(100%-1.25rem)] -translate-x-1/2 rounded-lg px-3 py-1.5 text-xs text-destructive ${floating}`}>{error}</p>}
      {open && !(picking && !beside) && <aside aria-label="Comments" className={`flex min-h-0 flex-col bg-background ${beside ? 'w-[300px] shrink-0 border-l border-border' : 'absolute inset-x-0 bottom-0 z-20 h-3/5 border-t border-border shadow-xl'}`}>
        <header className="flex shrink-0 items-center py-2 pl-4 pr-2">
          <h3 className="flex-1 text-sm font-semibold">Comments</h3>
          {unread.size > 0 && <b className={`${newBadge} mr-1`}>{unread.size === 1 ? '1 new reply' : `${unread.size} new replies`}</b>}
          {!picking && add}
          <button type="button" aria-label="Hide comments" onClick={() => setOpen(false)} className={iconButton}><X className="h-4 w-4" aria-hidden="true" /></button>
        </header>
        <div className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto px-2 pb-3">
          {failed && !view && <p role="alert" className="py-6 text-center text-sm text-muted-foreground">Comments could not be loaded. <button type="button" className="underline" onClick={() => void load()}>Try again</button></p>}
          {view && !view.comments.length && <p className="px-2 py-6 text-center text-sm text-muted-foreground"><b className="mb-1 block font-semibold text-foreground">No comments yet</b>Select words on the page, or press Add comment and click any part.</p>}
          {live.map(row)}
          {resolved.length > 0 && <details><summary className="cursor-pointer px-2.5 py-2 text-xs text-muted-foreground">Resolved ({resolved.length})</summary>{resolved.map(row)}</details>}
        </div>
        {view && !view.builder && live.some(comment => comment.status === 'asked') && <p className="shrink-0 border-t border-border p-3 text-center text-xs text-muted-foreground">The people who made this page send what you ask to {agent}.</p>}
      </aside>}
    </>,
  }
}
