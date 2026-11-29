import { Bot as BotIcon } from 'lucide-react'
import { WorkspaceCompactGroup } from '../../../components/workspace/WorkspaceCompactGroup'
import { WorkspaceContextRow as Row } from '../../../components/workspace/WorkspaceContextCard'
import { useProjectBots } from './useProjectBots'
import { BotAvatar } from './BotAvatar'
import { remoteProjectConnection } from '../../../utils/remoteSessions'
import { isLocalDeployment } from '../../productSurfaceConfig'
import { openAppProduct } from '../../../utils/appNavigation'

/** The right menu's "Bots made here" (#4545, owner 29 Nov): this project's own agents that are bots. Bots shared with
 * you are not listed per project: you and your agents use them anywhere, from the left menu's Bots page. */
export function ProjectBotsSection({ projectId }: { projectId: string }) {
  const bots = useProjectBots(projectId)
  if (!bots) return null
  const connection = isLocalDeployment() ? remoteProjectConnection(projectId) : undefined
  // Opens the agent itself; its header's Bot chip has the bot's settings.
  const prefix = `${projectId}:chat:`
  const open = (key: string) => { if (key.startsWith(prefix)) openAppProduct({ surface: 'work', id: projectId, agent: key.slice(prefix.length) }) }
  return <WorkspaceCompactGroup title="Bots made here" icon={BotIcon} detail={bots.length ? String(bots.length) : 'none yet'}>
    {bots.map(bot => <Row key={bot.id} icon={BotIcon} detail={bot.line} onClick={() => open(bot.id)}><BotAvatar bot={bot} connection={connection} className="mr-1 inline-grid h-4 w-4 align-[-3px] text-[10px]" />{bot.name}</Row>)}
    <p className="px-1 text-[11px] text-muted-foreground">{bots.length ? "Click one to open it; Bot in its header changes it." : "To make an agent a bot, open its menu, then Bot."}</p>
  </WorkspaceCompactGroup>
}
