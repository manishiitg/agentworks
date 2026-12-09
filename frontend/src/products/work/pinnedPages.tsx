import { registerSidebarPage } from './sidebarPageRegistry'
import { ProjectTasksPage } from './ProjectTasksPage'
import { TeamTab } from './TeamTab'
import { CrewWorkflowPage } from './CrewWorkflowPage'

// Pages people can pin to the left menu (owner approved the mockup, 9 Dec, #6619). Each renders its normal
// full-screen page; its header goes in the app top bar because the chat is hidden while a pin is open (#6618).
registerSidebarPage({ page: 'autopilot', defaultTitle: 'Autopilot', render: ctx => <ProjectTasksPage wide projectId={ctx.projectId} workspacePath={ctx.workspacePath} onBack={ctx.onBack}/> })
registerSidebarPage({ page: 'team', defaultTitle: 'Team', render: ctx => <TeamTab projectId={ctx.projectId} onBack={ctx.onBack}/> })
registerSidebarPage({ page: 'deploys', defaultTitle: 'Ship it', render: ctx => <TeamTab projectId={ctx.projectId} onBack={ctx.onBack} initialTab="deploys"/> })
registerSidebarPage({ page: 'workflows', defaultTitle: 'Workflows', render: ctx => <CrewWorkflowPage projectId={ctx.projectId} chatTabId={ctx.tabId || ''} onBack={ctx.onBack}/> })
