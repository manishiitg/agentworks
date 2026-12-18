import { useState, type ReactNode } from 'react'
import { Bot, ChevronDown, Clock, CornerLeftUp, Eye, Network, Webhook } from 'lucide-react'
import { AgentMessageIdentity } from './AgentMessageIdentity'
import ConnectionIcon from './connectors/ConnectionIcon'
import { ConversationMarkdownRenderer } from './ui/MarkdownRenderer'
import { ShowFullContentButton, useChatArtifactText, type ChatArtifactRef } from './ChatArtifactExpander'

// Who sent an incoming message, as the server stamped it (sender_origin, #8880). A row without the stamp shows the
// neutral agent card; the browser never guesses the origin from the label or the text.
export type AgentInboxOrigin = 'watcher' | 'own_agent' | 'team_agent' | 'agent' | 'parent' | AutomationOrigin
// Schedule, webhook and worker hand-up turns the server stamped (source automation).
type AutomationOrigin = 'schedule' | 'webhook' | 'worker'
const AUTOMATION_ORIGINS: readonly string[] = ['schedule', 'webhook', 'worker']

// The apps a Watcher can name (server watcherApp); slugs are connectors/brandMarks.ts names.
const WATCHER_APPS: Record<string, string> = {
  slack: 'Slack', gmail: 'Gmail', googlesheets: 'Google Sheets', googledocs: 'Google Docs', googledrive: 'Google Drive',
  googlecalendar: 'Google Calendar', notion: 'Notion', linear: 'Linear', github: 'GitHub',
}

// Only server-stamped delivery metadata selects this presentation. Unmarked
// saved rows and typed envelope text remain ordinary messages.
export function agentInboxMessage(metadata?: Record<string, unknown>) {
  if (metadata?.source === 'automation') return automationInboxMessage(metadata)
  if (metadata?.source !== 'agent_message') return null
  const { sender_label: sender, agent_message_inbox: inboxID, message_id: messageID, agent_message_instructions: instructions, display_content: body } = metadata
  if ([sender, body].some(value => typeof value !== 'string' || !value.trim())) return null
  const stamped = metadata.sender_origin
  // A message between a chat and the chat it sits under (sender_relation) shows as Parent or Worker.
  const relation = metadata.sender_relation
  const origin: AgentInboxOrigin = stamped === 'own_agent' && (relation === 'parent' || relation === 'worker') ? relation as 'parent' | 'worker'
    : stamped === 'watcher' || stamped === 'own_agent' || stamped === 'team_agent' ? stamped : 'agent'
  const app = typeof metadata.watcher_app === 'string' && WATCHER_APPS[metadata.watcher_app] ? metadata.watcher_app : ''
  return { sender: sender as string, kind: typeof metadata.sender_kind === 'string' ? metadata.sender_kind : typeof metadata.sender_channel === 'string' ? metadata.sender_channel : '', inboxID: typeof inboxID === 'string' ? inboxID : '', messageID: typeof messageID === 'string' ? messageID : '', instructions: typeof instructions === 'string' ? instructions : '', body: body as string,
    bodyTruncated: typeof metadata.display_content_truncated === 'boolean' ? metadata.display_content_truncated : undefined, origin, watcherApp: app, detail: '', automation: false }
}

function automationInboxMessage(metadata: Record<string, unknown>) {
  const { sender_label: sender, display_content: body, automation_kind: kind, automation_detail: detail } = metadata
  if (typeof kind !== 'string' || !AUTOMATION_ORIGINS.includes(kind)) return null
  if ([sender, body].some(value => typeof value !== 'string' || !value.trim())) return null
  return { sender: sender as string, kind, inboxID: '', messageID: '', instructions: '', body: body as string, bodyTruncated: undefined as boolean | undefined,
    origin: kind as AgentInboxOrigin, watcherApp: '', detail: typeof detail === 'string' ? detail : '', automation: true }
}

type AgentInboxContent = NonNullable<ReturnType<typeof agentInboxMessage>>
const BODY_ARTIFACT_KEYS = ['metadata.display_content'] as const

// A short preview (two lines on the card): agent-to-agent updates arrive often and most need nothing from the person,
// so the full body stays closed until clicked (PLAT-746).
export function agentInboxPreview(body: string) {
  const text = body.split('\n').map(part => part.replace(/[#>*_`]/g, '').trim()).filter(Boolean).join(' ')
  return text.length > 280 ? `${text.slice(0, 280)}…` : text
}

// One colour per origin, matching the approved mockup: amber Watcher, violet own agent, teal teammate's agent.
const ORIGIN_STYLE: Record<AgentInboxOrigin, { card: string; head: string; pill: string; tile: string; label: string }> = {
  watcher: { card: 'border-amber-500/30 border-l-amber-500', head: 'from-amber-500/[0.08]', pill: 'bg-amber-500/15 text-amber-700 dark:text-amber-300', tile: 'bg-amber-500/15 text-amber-700 dark:text-amber-300', label: 'Watcher' },
  own_agent: { card: 'border-violet-500/30 border-l-violet-500', head: 'from-violet-500/[0.08]', pill: 'bg-violet-500/15 text-violet-700 dark:text-violet-300', tile: 'bg-violet-500/15 text-violet-700 dark:text-violet-300', label: 'Your agent' },
  team_agent: { card: 'border-cyan-500/30 border-l-cyan-500', head: 'from-cyan-500/[0.08]', pill: 'bg-cyan-500/15 text-cyan-700 dark:text-cyan-300', tile: 'bg-cyan-500/15 text-cyan-700 dark:text-cyan-300', label: 'Team agent' },
  agent: { card: 'border-border/70 border-l-muted-foreground/40', head: 'from-muted/40', pill: 'bg-muted text-muted-foreground', tile: 'bg-muted text-muted-foreground', label: 'Agent' },
  schedule: { card: 'border-emerald-500/30 border-l-emerald-500', head: 'from-emerald-500/[0.08]', pill: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300', tile: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300', label: 'Schedule' },
  webhook: { card: 'border-emerald-500/30 border-l-emerald-500', head: 'from-emerald-500/[0.08]', pill: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300', tile: 'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300', label: 'Webhook' },
  parent: { card: 'border-indigo-500/30 border-l-indigo-500', head: 'from-indigo-500/[0.08]', pill: 'bg-indigo-500/15 text-indigo-700 dark:text-indigo-300', tile: 'bg-indigo-500/15 text-indigo-700 dark:text-indigo-300', label: 'Parent' },
  worker: { card: 'border-fuchsia-500/30 border-l-fuchsia-500', head: 'from-fuchsia-500/[0.08]', pill: 'bg-fuchsia-500/15 text-fuchsia-700 dark:text-fuchsia-300', tile: 'bg-fuchsia-500/15 text-fuchsia-700 dark:text-fuchsia-300', label: 'Worker' },
}
const ORIGIN_ICON = { watcher: Eye, schedule: Clock, webhook: Webhook, worker: Network, parent: CornerLeftUp } as const

function OriginTile({ message }: { message: AgentInboxContent }) {
  const style = ORIGIN_STYLE[message.origin]
  if (message.origin === 'watcher' && message.watcherApp) {
    return <span title={WATCHER_APPS[message.watcherApp]}><ConnectionIcon icon={message.watcherApp} size="xs" className="!h-6 !w-6 rounded-md border border-border/70" /></span>
  }
  const Icon = message.origin in ORIGIN_ICON ? ORIGIN_ICON[message.origin as keyof typeof ORIGIN_ICON] : Bot
  return <span aria-hidden="true" className={`inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md ${style.tile}`}><Icon className="h-3.5 w-3.5" /></span>
}

function OriginSender({ message, sessionID }: { message: AgentInboxContent; sessionID?: string }) {
  if (message.origin === 'watcher') {
    // The server names a Watcher "Watcher: <name>"; the pill already says Watcher.
    return <span className="min-w-0 truncate">{message.sender.replace(/^Watcher:\s*/, '') || 'Watcher'}</span>
  }
  if (message.automation) return <span className="min-w-0 truncate">{message.sender}</span>
  // A teammate's agent keeps its person and photo; the person's own agents (and parent/worker chats) show only the agent's name.
  const own = message.origin === 'own_agent' || message.origin === 'parent' || message.origin === 'worker'
  return <AgentMessageIdentity inboxID={message.inboxID} messageID={message.messageID} sessionID={sessionID} fallback={message.sender} avatar={!own} hidePerson={own} />
}

export function AgentInboxMessage({ message, timestamp, artifact = null, queueStatus, sessionID }: { sessionID?: string; queueStatus?: ReactNode; message: AgentInboxContent; timestamp: string; artifact?: ChatArtifactRef | null }) {
  const full = useChatArtifactText(artifact, BODY_ARTIFACT_KEYS)
  const body = full.text || message.body
  const [open, setOpen] = useState(false)
  const [detailsOpen, setDetailsOpen] = useState(false)
  const hasDetails = !!(message.inboxID || message.instructions)
  const needsLoad = artifact && message.bodyTruncated !== false && !full.text
  const style = ORIGIN_STYLE[message.origin]
  const preview = agentInboxPreview(body)
  return (
    <article data-testid="agent-inbox-message" data-origin={message.origin} className={`my-1.5 w-[min(100%,52rem)] overflow-hidden rounded-xl border border-l-[3px] bg-card text-left shadow-sm ${style.card}`}>
      <header className={`bg-gradient-to-b to-transparent px-3 py-2.5 ${style.head}`}>
        <div className="flex min-w-0 items-center gap-2 text-[11px] text-muted-foreground">
          <button type="button" aria-expanded={open} aria-label={open ? 'Hide message' : 'Show message'}
            className="flex min-w-0 flex-1 items-center gap-2 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            onClick={() => setOpen(value => !value)}>
            <OriginTile message={message} />
            <span className="min-w-0 shrink truncate text-[12.5px] font-semibold text-foreground"><OriginSender message={message} sessionID={sessionID} /></span>
            <span className={`shrink-0 whitespace-nowrap rounded-full px-1.5 py-px text-[10.5px] font-semibold ${style.pill}`}>{style.label}</span>
            {(message.watcherApp || message.detail) && <span className="hidden shrink-0 items-center whitespace-nowrap rounded-md border border-border/70 bg-card/80 px-1.5 py-px text-[10.5px] font-medium sm:inline-flex">{message.watcherApp ? WATCHER_APPS[message.watcherApp] : message.detail}</span>}
          </button>
          {queueStatus}
          {timestamp && <time className="shrink-0 text-[10.5px] tabular-nums">{timestamp}</time>}
          <button type="button" tabIndex={-1} aria-hidden="true" className="shrink-0 hover:text-foreground" onClick={() => setOpen(value => !value)}>
            <ChevronDown className={`h-3.5 w-3.5 transition-transform ${open ? 'rotate-180' : ''}`} />
          </button>
        </div>
        {!open && preview && <button type="button" tabIndex={-1} aria-hidden="true" onClick={() => setOpen(true)}
          className="mt-1.5 line-clamp-2 w-full pl-8 text-left text-[length:calc(12.8px*var(--chat-scale,1))] leading-[1.48] text-foreground/80">{preview}</button>}
      </header>
      {open && <>
        <div data-testid="agent-inbox-body" className="agent-inbox-prose min-w-0 max-w-full break-words [overflow-wrap:anywhere] border-t border-border/60 px-3.5 py-2.5 text-left text-[length:calc(13px*var(--chat-scale,1))] leading-[calc(20px*var(--chat-scale,1))] text-foreground">
          <ConversationMarkdownRenderer content={body} framed={false} maxHeight="none" copyableCode />
          {/* Legacy summaries lack the body marker: retain their existing access
              to full content rather than treating an unknown body as complete. */}
          {needsLoad && artifact && <ShowFullContentButton ref_={artifact} loading={full.loading} error={full.error}
            label="Load full message" onLoad={() => { void full.load() }} />}
        </div>
        {hasDetails && <div className="border-t border-dashed border-border/70 px-3.5 py-1.5 text-[11px] text-muted-foreground">
          <button type="button" aria-expanded={detailsOpen} className="font-medium hover:text-foreground" onClick={() => setDetailsOpen(value => !value)}>
            {detailsOpen ? 'Hide details' : 'Details'}
          </button>
          {detailsOpen && <div className="mt-1 space-y-1">
            {message.inboxID && <p className="break-all">Reply address: {message.inboxID}</p>}
            {message.instructions && <p className="whitespace-pre-wrap break-words [overflow-wrap:anywhere]">{message.instructions}</p>}
          </div>}
        </div>}
      </>}
    </article>
  )
}
