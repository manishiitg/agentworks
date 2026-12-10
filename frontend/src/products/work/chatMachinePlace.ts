import type { ChatTab } from '../../stores/useChatStore'
import { useChatStore } from '../../stores/useChatStore'
import type { DesktopConnection } from '../../services/desktopConnections'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'

export type ChatMachinePlace = {
  projectId: string
  /** Online (non-SSH) server connection ID when the chat runs on a company server project. */
  serverConnection?: string
  /** SSH connection ID, whether from a whole SSH project or a single machine chat thread (kind === 'ssh'). */
  sshConnectionId?: string
  /** SSH machine connection descriptor; synthesized from onlineProject on mobile where saved connections are not loaded. */
  sshMachine?: DesktopConnection
  /** Machine display name, available even when saved connections are not loaded (e.g. phone PWA). */
  sshMachineName?: string
  /** Connection ID to route API requests through (company server or SSH machine). */
  sourceConnection?: string
}

/**
 * Resolves where a chat tab runs: this Mac/server, an online company server project,
 * a whole SSH project, or a single SSH machine chat thread inside a Mac project (#6730, #6805).
 */
export function resolveChatMachinePlace(
  meta: ChatTab['metadata'],
  connections: readonly DesktopConnection[],
): ChatMachinePlace {
  const onlineProject = meta?.agentProfileOnlineProject
  const projectId = onlineProject?.id || meta?.agentProfileProjectId || ''
  const isOnlineSSH = onlineProject?.kind === 'ssh'
  const serverConnection = onlineProject && !isOnlineSSH ? (onlineProject.connection || undefined) : undefined
  const sshConnectionId = isOnlineSSH
    ? onlineProject.connection
    : (serverConnection ? undefined : (projectId ? remoteProjectConnection(projectId) : undefined))
  const savedSSH = sshConnectionId
    ? connections.find(entry => entry.id === sshConnectionId && entry.kind === 'ssh')
    : undefined
  const sshMachine: DesktopConnection | undefined = savedSSH ?? (
    isOnlineSSH && sshConnectionId
      ? {
          id: sshConnectionId,
          name: onlineProject.machineName || onlineProject.name || sshConnectionId,
          server: '',
          kind: 'ssh',
        }
      : undefined
  )
  const sshMachineName = sshMachine?.name || (isOnlineSSH ? (onlineProject.machineName || onlineProject.name) : undefined)
  const sourceConnection = serverConnection || sshMachine?.id || (isOnlineSSH ? onlineProject?.connection : undefined)
  return { projectId, serverConnection, sshConnectionId, sshMachine, sshMachineName, sourceConnection }
}

/** React hook resolving a chat tab's machine/server place against live connected machines. */
export function useChatMachinePlace(meta: ChatTab['metadata']): ChatMachinePlace {
  const connections = useConnectedWorkStore(state => state.connections)
  return resolveChatMachinePlace(meta, connections)
}

/** Resolves the SSH machine for a chat session ID (used by recovery notices and context panels). */
export function useSessionSSHMachine(sessionId: string | undefined): DesktopConnection | undefined {
  const meta = useChatStore(state => {
    if (!sessionId) return undefined
    for (const tab of Object.values(state.chatTabs)) {
      if (tab.sessionId === sessionId) return tab.metadata
    }
    return undefined
  })
  return useChatMachinePlace(meta).sshMachine
}
