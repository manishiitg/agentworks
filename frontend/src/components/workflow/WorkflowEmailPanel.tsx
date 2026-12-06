import type { ReactNode } from 'react'
import { GmailNotifications } from './bots/GmailNotifications'
import { useWorkflowBots } from './bots/useWorkflowBots'

export default function WorkflowEmailPanel({ workspacePath, signInSetup }: { workspacePath: string | null; signInSetup?: ReactNode }) {
  const settings = useWorkflowBots(workspacePath, undefined, 'email')
  return <GmailNotifications bots={settings} workspacePath={workspacePath} signInSetup={signInSetup} />
}
