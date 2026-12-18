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

// Calm, flat cards (ui/ux direction, 18 Dec): neutral chrome, colour only on the icon. Your own agents, parent and
// worker chats are neutral; sky for a teammate's agent (same hue as the teammate bubble), amber Watcher, emerald
// schedule/webhook.
const NEUTRAL = 'text-muted-foreground'
const ORIGIN_STYLE: Record<AgentInboxOrigin, { icon: string; label: string }> = {
  watcher: { icon: 'text-amber-600/85 dark:text-amber-400/85', label: 'Watcher' },
  own_agent: { icon: NEUTRAL, label: 'Your agent' },
  team_agent: { icon: 'text-sky-600/85 dark:text-sky-400/85', label: 'Team agent' },
  agent: { icon: NEUTRAL, label: 'Agent' },
  schedule: { icon: 'text-emerald-600/85 dark:text-emerald-400/85', label: 'Schedule' },
  webhook: { icon: 'text-emerald-600/85 dark:text-emerald-400/85', label: 'Webhook' },
  parent: { icon: NEUTRAL, label: 'Parent' },
  worker: { icon: NEUTRAL, label: 'Worker' },
}
const ORIGIN_ICON = { watcher: Eye, schedule: Clock, webhook: Webhook, worker: Network, parent: CornerLeftUp } as const

function OriginTile({ message }: { message: AgentInboxContent }) {
  const style = ORIGIN_STYLE[message.origin]
  if (message.origin === 'watcher' && message.watcherApp) {
    return <span title={WATCHER_APPS[message.watcherApp]} className="inline-flex h-5 w-5 shrink-0 items-center justify-center"><ConnectionIcon icon={message.watcherApp} size="xs" className="!h-4 !w-4 rounded-sm" /></span>
  }
  const Icon = message.origin in ORIGIN_ICON ? ORIGIN_ICON[message.origin as keyof typeof ORIGIN_ICON] : Bot
  return <span aria-hidden="true" className={`inline-flex h-5 w-5 shrink-0 items-center justify-center ${style.icon}`}><Icon className="h-4 w-4" /></span>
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
    <article data-testid="agent-inbox-message" data-origin={message.origin} className="my-1 w-[min(100%,52rem)] overflow-hidden rounded-lg border border-border/60 bg-muted/25 text-left">
      <header className="px-3 py-2 transition-colors hover:bg-muted/40">
        <div className="flex min-w-0 items-center gap-2 text-[11px] text-muted-foreground">
          <button type="button" aria-expanded={open} aria-label={open ? 'Hide message' : 'Show message'}
            className="flex min-w-0 flex-1 items-center gap-2 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            onClick={() => setOpen(value => !value)}>
            <OriginTile message={message} />
            <span className="min-w-0 shrink truncate text-[12.5px] font-medium text-foreground"><OriginSender message={message} sessionID={sessionID} /></span>
            <span className="shrink-0 whitespace-nowrap text-[11px] font-normal text-muted-foreground">· {style.label}</span>
            {/* The app's icon already names it (#8894); only a detail ("Needs a choice", "Run now") is written out. */}
            {message.detail && <span className="hidden min-w-0 truncate text-[11px] font-normal text-muted-foreground/80 sm:inline">· {message.detail}</span>}
          </button>
          {queueStatus}
          {timestamp && <time className="shrink-0 text-[10.5px] tabular-nums text-muted-foreground/80">{timestamp}</time>}
          <button type="button" tabIndex={-1} aria-hidden="true" className="shrink-0 hover:text-foreground" onClick={() => setOpen(value => !value)}>
            <ChevronDown className={`h-3.5 w-3.5 transition-transform ${open ? 'rotate-180' : ''}`} />
          </button>
        </div>
        {!open && preview && <button type="button" tabIndex={-1} aria-hidden="true" onClick={() => setOpen(true)}
          className="mt-1 line-clamp-2 w-full pl-7 text-left text-[length:calc(12.5px*var(--chat-scale,1))] leading-[1.45] text-muted-foreground">{preview}</button>}
      </header>
      {open && <>
        <div data-testid="agent-inbox-body" className="agent-inbox-prose min-w-0 max-w-full break-words [overflow-wrap:anywhere] border-t border-border/50 px-3.5 py-2.5 text-left text-[length:calc(13px*var(--chat-scale,1))] leading-[calc(20px*var(--chat-scale,1))] text-foreground">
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
