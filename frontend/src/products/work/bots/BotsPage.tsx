import { useEffect, useState } from 'react'
import { openProjectInPlace } from '../../../utils/openProjectInPlace'
import { getRawActiveWorkspaceId } from '../../../utils/desktopConnection'
import { remoteProjectConnection } from '../../../utils/remoteSessions'
import { BOTS_CHANGED_EVENT, botError, listBots, type Bot } from './botsApi'
import { BotAvatar } from './BotAvatar'

/** The bots shared with you, read again whenever bots change. */
export function useBots() {
  const [state, setState] = useState<{ bots: Bot[] | null; error: string }>({ bots: null, error: '' })
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    let cancelled = false
    const load = () => {
      void listBots().then(bots => { if (!cancelled) setState({ bots, error: '' }) })
        .catch(reason => { if (!cancelled) setState({ bots: [], error: botError(reason, 'Could not load bots.') }) })
    }
    load()
    window.addEventListener(BOTS_CHANGED_EVENT, load)
    return () => { cancelled = true; window.removeEventListener(BOTS_CHANGED_EVENT, load) }
  }, [retry])
  return { ...state, retry: () => setRetry(value => value + 1) }
}

/** Open your own bot's project in place: a server project on its server (from a Mac, through that server's sign-in). */
function openBotProject(projectId: string, server?: string) {
  const connection = remoteProjectConnection(projectId) ?? server ?? getRawActiveWorkspaceId()
  openProjectInPlace(connection, { surface: 'work', id: projectId }, 'bots')
}

/** On a Mac, bots grouped by the server they are on, in the order the servers come; on the website, one group. */
function byServer(bots: Bot[]): { name: string; bots: Bot[] }[] {
  const groups: { name: string; bots: Bot[] }[] = []
  for (const bot of bots) {
    const name = bot.server?.name ?? ''
    const group = groups.find(item => item.name === name)
    if (group) group.bots.push(bot); else groups.push({ name, bots: [bot] })
  }
  return groups
}

/**
 * Bots (#4545), the Company page's Bots tab: the bots shared with you. Each one is an agent of a project on the server
 * that its maker shared, with the functions the maker picked. Your agents call those functions in any project, and your
 * own AI apps over MCP (owner, 29 Nov: nothing to add to a project first). Nobody chats with a bot (#7844).
 * The server lists only the bots shared with you and decides every call.
 */
export function BotsDirectory({ bots, error, retry }: ReturnType<typeof useBots>) {
  const groups = bots ? byServer(bots) : []
  const onMac = groups.some(group => group.name)
  return <div className="min-h-0 flex-1 overflow-y-auto p-4">
      {bots === null && <p role="status" className="text-sm text-muted-foreground">Loading bots…</p>}
      {error && <div className="text-sm"><p role="alert">{error}</p><button type="button" className="mt-2 text-primary underline" onClick={retry}>Try again</button></div>}
      {bots?.length === 0 && !error && <div className="max-w-lg rounded-xl border border-border p-4 text-sm">
        <p aria-hidden="true" className="text-2xl">🤖</p>
        <p className="mt-1 font-semibold">No bots yet</p>
        <p className="mt-1 text-muted-foreground">Bots are colleagues' agents you can use without joining their project. Each one has the access and know-how for one area, like looking up orders, reading server logs or explaining the code. Your agents call its functions for set jobs in that area.</p>
        <p className="mt-2 text-xs text-muted-foreground"><span className="font-medium text-foreground">To get one:</span> ask a colleague to make their agent a bot for you.</p>
        <p className="mt-1 text-xs text-muted-foreground"><span className="font-medium text-foreground">To make yours:</span> open your agent's menu, then Bot (projects on the server).</p>
      </div>}
      {bots && bots.length > 0 && <>
        <p className="mb-3 text-sm text-muted-foreground">Your agents can call their functions in any project{onMac ? ', on this Mac too' : ''}: name one, or let them pick.</p>
        {groups.map(group => <section key={group.name} aria-label={group.name || undefined} className="mb-5">
          {group.name && <h2 className="mb-2 flex items-center gap-1.5 text-xs font-semibold">{group.name}<span className="rounded-full bg-muted px-1.5 text-[11px] font-normal text-muted-foreground">{group.bots.length}</span></h2>}
          <div className="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(260px,1fr))]">
            {group.bots.map(bot => <DirectoryCard key={bot.id} bot={bot} />)}
          </div>
        </section>)}
      </>}
  </div>
}

/** One bot in the directory: what it does, its functions, and how to use it over MCP. */
function DirectoryCard({ bot }: { bot: Bot }) {
  const [mcp, setMcp] = useState(false)
  const buttons = bot.functions
  return <div className="flex flex-col rounded-xl border border-border p-3.5">
    <div className="flex items-start gap-2.5">
      <BotAvatar bot={bot} connection={bot.server?.id} className="h-9 w-9 text-lg" />
      <div className="min-w-0 flex-1">
        <p className="flex items-center gap-1.5"><span className="truncate text-sm font-semibold">{bot.name}</span>{bot.mine && <span className="shrink-0 rounded-full bg-primary/15 px-1.5 text-[10px] font-medium text-primary">Yours</span>}</p>
        <p className="truncate text-[11px] text-muted-foreground">{bot.project_title} · {bot.mine ? 'by you' : `by ${bot.maker_name}`}</p>
        {bot.purpose && <p className="mt-1 text-xs">{bot.purpose}</p>}
      </div>
    </div>
    {buttons.length > 0 && <>
      <p className="mt-2.5 text-[11px] text-muted-foreground">Your agents can call</p>
      {/* Each function with what it does, so people and their agents know when to call it. */}
      <ul className="mt-1 space-y-1.5">
        {buttons.map(fn => <li key={fn.name} className="min-w-0">
          <code className="rounded-full bg-muted px-2 py-0.5 text-[11px]">{fn.name}</code>
          {fn.workflow && <span className="ml-1 text-[10px] text-muted-foreground">Workflow · {fn.workflow}</span>}
          {fn.description && <p className="mt-0.5 line-clamp-2 px-1 text-[11px] text-muted-foreground" title={fn.description}>{fn.description}</p>}
        </li>)}
      </ul>
    </>}
    <div className="mt-auto pt-3">
      {bot.mine && <p className="text-[11px] text-muted-foreground">Yours, from {bot.project_title}. Change it from the agent's menu there. People you shared it with see it here.</p>}
      <div className="mt-2 flex flex-wrap items-center gap-1.5">
        {bot.mine && <button type="button" onClick={() => openBotProject(bot.project_id, bot.server?.id)} className="rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted">Open in {bot.project_title}</button>}
        <McpButton open={mcp} toggle={() => setMcp(!mcp)} />
      </div>
      {mcp && <McpHelp bot={bot} />}
    </div>
  </div>
}

function McpButton({ open, toggle }: { open: boolean; toggle: () => void }) {
  return <button type="button" aria-expanded={open} onClick={toggle} title="Use it from Claude, Cursor or another AI app" className="rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">Use over MCP</button>
}

function McpHelp({ bot }: { bot: Bot }) {
  return <div className="mt-2 rounded-lg bg-muted p-2.5 text-[11px] text-muted-foreground">
    <p>Connect Claude, Cursor or another AI app to AgentWorks once, then say in plain words:</p>
    <p className="my-1.5 rounded-md bg-background px-2 py-1 text-foreground">"Use {bot.name}'s functions for this"</p>
    <p>It uses the <code>bots</code> tool: list bots, or run one of their functions by name. Your access and costs are the same as in the app.</p>
  </div>
}
