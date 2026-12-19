import { Cloud, Laptop, Server } from 'lucide-react'
import { HeaderIconHint } from '../../components/chat/HeaderIconHint'
import { desktopLabels } from '../../utils/desktopPlatform'
import type { ChatTab } from '../../stores/useChatStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { homeFolder } from './FolderChoice'

/**
 * Where the person's own agent runs when that isn't this Mac (#4121, #6730), after the same header line every agent
 * has (#6765):
 * - Online: 'Online 24/7', with project and location details on hover and focus.
 * - SSH machine: '<machine icon> <machine> · <folder> · Online' when the machine has its own company server connection,
 *   otherwise 'Online for you only'.
 * - This Mac, for an online project's agent (#6952): 'This Mac · <folder>'.
 * The right pane follows this chat's remote project directly, so Open ↗ is not needed here.
 */
export function AgentPlacePill({ tab }: { tab: ChatTab }) {
  const online = tab.metadata?.agentProfileOnlineProject
  const sshConn = useConnectedWorkStore(state =>
    online?.kind === 'ssh' ? state.connections.find(item => item.id === online.connection && item.kind === 'ssh') : undefined,
  )
  if (!online) return null

  if (online.kind === 'ssh') {
    const machine = online.machineName || sshConn?.name || online.connection
    const where = online.folder ? homeFolder(online.folder) : online.name
    const placeText = where && where !== machine ? `${machine} · ${where}` : machine
    const offline = sshConn?.ssh_state === 'offline' || sshConn?.ssh_state === 'reconnecting' || sshConn?.ssh_state === 'connecting'
    const reach = sshConn?.company_online ? 'Online' : 'Online for you only'
    const reachLine = sshConn?.company_online
      ? `${machine} has its own connection to your company server, so this agent answers with your Mac off.`
      : `Only you can reach it, through this Mac. Connect ${machine} to your company server to let others use it.`
    return <div className={`flex items-center gap-2 text-sm ${offline ? 'min-w-0' : 'min-w-10 flex-1 max-w-max'}`} data-chat-place="ssh">
      <span
        className={`inline-flex min-w-0 shrink items-center gap-1 rounded-full px-2 py-0.5 text-[11px] ${offline ? 'bg-amber-100 text-amber-900 dark:bg-amber-950/60 dark:text-amber-200' : 'bg-muted text-muted-foreground'}`}
        title={`Runs on ${online.folder ? `${machine} · ${online.folder}` : placeText}${offline ? '' : `\n${reachLine}`}`}
      >
        {sshConn?.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: sshConn.accent_color }} aria-hidden="true" />}
        <Server aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="truncate">{placeText}</span>
        {offline && <span className="shrink-0">· {sshConn?.ssh_state === 'offline' ? 'Offline' : 'Connecting…'}</span>}
        {sshConn && !offline && <span data-testid="ssh-reach" className="shrink-0">· {reach}</span>}
      </span>
      {offline && (
        <button
          type="button"
          onClick={() => { void useConnectedWorkStore.getState().refresh(true) }}
          className="shrink-0 rounded-md border border-border px-2 py-0.5 text-xs hover:bg-muted"
        >
          Try again
        </button>
      )}
    </div>
  }

  if (online.kind === 'mac') {
    const here = desktopLabels().ThisComputer
    return <div className="flex min-w-0 items-center gap-2 text-sm" data-chat-place="mac">
      <span className="inline-flex min-w-0 shrink items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-[11px] text-muted-foreground" title={`Runs on ${online.folder ? `${here} · ${online.folder}` : here}`}>
        <Laptop aria-hidden="true" className="h-3 w-3 shrink-0" />
        <span className="truncate">{online.folder ? `${here} · ${homeFolder(online.folder)}` : here}</span>
      </span>
    </div>
  }

  return <HeaderIconHint label={`Online 24/7 · ${online.name} · Runs with your Mac closed`}
    heading="Online 24/7" description={`This agent runs in ${online.name} even when your Mac is closed.`}>
    <span data-chat-place="online" role="img" tabIndex={0}
      className="inline-flex size-6 shrink-0 items-center justify-center rounded-full border border-success/40 bg-success/10 text-success focus-visible:ring-2 focus-visible:ring-ring max-md:size-8">
      <Cloud aria-hidden="true" className="size-3.5" />
    </span>
  </HeaderIconHint>
}
