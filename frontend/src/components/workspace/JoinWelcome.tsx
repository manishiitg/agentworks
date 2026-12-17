import { useEffect } from 'react'
import { reportClientEvent } from '../../services/clientEvents'
import { useTeamTab } from '../../products/work/teamApi'
import { useChatStore } from '../../stores/useChatStore'
import { TeamWelcome } from '../../products/work/TeamWelcome'

export type JoinWelcomeInfo = { project: string; connection?: string; team: string; folder?: string; existing?: string }

export function JoinWelcome({ info, onClose }: { info: JoinWelcomeInfo; onClose: () => void }) {
  const state = useTeamTab(info.project, info.connection)
  // Wait for the newly opened project's own workspace. Never borrow the chat that was open before Join.
  const workspace = useChatStore(s => {
    const tab = s.activeTabId ? s.chatTabs[s.activeTabId]?.metadata : undefined
    return tab?.agentProfileProjectId === info.project && !tab.agentProfileOnlineProject ? tab.agentProfileWorkspace : undefined
  })
  useEffect(() => { reportClientEvent('team_join', { project: info.project, detail: `welcome_shown,mode=${info.existing ? 'existing_project' : info.folder ? 'new_folder' : 'online'}` }) }, [info.project, info.existing, info.folder])
  return <TeamWelcome projectId={info.project} team={state} name={info.existing || info.team} workspacePath={workspace} onClose={onClose} />
}
