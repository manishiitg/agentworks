import type { ReactNode } from 'react'
import { GmailNotifications } from './bots/GmailNotifications'
import { useWorkflowBots } from './bots/useWorkflowBots'

export default function WorkflowEmailPanel({ workspacePath, tabId, signInSetup }: { workspacePath: string | null; tabId?: string; signInSetup?: ReactNode }) {
  const settings = useWorkflowBots(workspacePath, undefined, 'email')
  return <GmailNotifications bots={settings} workspacePath={workspacePath} tabId={tabId} signInSetup={signInSetup} />
}
