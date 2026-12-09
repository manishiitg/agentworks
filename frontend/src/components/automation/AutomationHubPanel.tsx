import { openCrewWorkflow } from '../../products/work/workflowRunNavigation'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { cloneElement, isValidElement, lazy, Suspense, useEffect, useMemo, useRef, useState, type ReactElement, type ReactNode } from 'react'
import { Zap } from 'lucide-react'
import api from '../../services/api'
import type { ProductTriggerScope } from '../../api/productWebhooks'
import { useWorkspaceViewTargetStore } from '../../stores/useWorkspaceViewTargetStore'
import { TriggerDeliveryHistoryPanel } from './TriggerDeliveryHistoryPanel'
import type { WorkflowScope } from '../scheduler/scheduleRuns/helpers'
import { ScheduleStatusPills, type ScheduleStatusSnapshot } from '../scheduler/scheduleRuns/ScheduleStatusPills'
import { sendWorkspacePaneMessageToChat } from '../../utils/workspacePaneChat'
import { WorkspaceViewHeader } from '../workflow/WorkspaceViewHeader'
import { AgentInboxPanel, useAgentInboxEnabled } from '../integrations/AgentInboxPanel'
import { WorkspaceViewIconButton } from '../workflow/WorkspaceViewIconButton'
import { PageCard, PageTabs } from './AutomationKit'
import { useCapabilitiesStore } from '../../stores/useCapabilitiesStore'
import { remoteProjectConnection } from '../../utils/remoteSessions'

const WorkflowScheduleRunsPanel = lazy(() => import('../scheduler/WorkflowScheduleRunsPanel'))
const WorkflowAPITriggersView = lazy(() => import('../workflow/WorkflowAPITriggersView'))
const ProductAPITriggersView = lazy(() => import('../workflow/ProductAPITriggersView'))
const CrewFunctionsView = lazy(() => import('./CrewFunctionsView'))
const WorkflowFunctionsView = lazy(() => import('../workflow/WorkflowFunctionsView'))
const ConditionTriggersView = lazy(() => import('./ConditionTriggersView'))

export type AutomationHubSection = 'chats' | 'schedules' | 'workflows' | 'triggers' | 'functions' | 'bots' | 'conditions' | 'email'

type AutomationHubPanelProps = {
  entityType: 'workflow' | 'product'
  workspacePath: string
  workflowScope?: WorkflowScope
  productTriggerScope?: ProductTriggerScope
  chatContent?: ReactNode
  botContent?: ReactNode
  workflowsContent?: ReactNode
  canManage?: boolean
  scopeNoun?: 'automation' | 'project'
  initialSection?: AutomationHubSection
  /** Chat routing override for section actions (Crew panes route to the project chat). */
  onAskAI?: (message: string) => void | Promise<void>
  /** A Crew page draws its own back arrow beside its tabs (the pane's title row is hidden). */
  onBack?: () => void
}

export function AutomationHubPanel({
  entityType,
  workspacePath,
  workflowScope,
  productTriggerScope,
  chatContent,
  botContent,
  workflowsContent,
  canManage,
  scopeNoun = entityType === 'product' ? 'project' : 'automation',
  initialSection = 'schedules',
  onAskAI,
  onBack,
}: AutomationHubPanelProps) {
  const [children, setChildren] = useState<Array<{ id: string; workspace_path: string; manifest: { label: string } }>>([])
  const [childrenError, setChildrenError] = useState('')
  const [childFunctionCounts, setChildFunctionCounts] = useState<Record<string, number>>({})
  const [childWebhookCounts, setChildWebhookCounts] = useState<Record<string, { active: number; paused: number }>>({})
  const [chatWebhookCounts, setChatWebhookCounts] = useState<{ active: number; paused: number }>({ active: 0, paused: 0 })
  const localMode = useCapabilitiesStore(state => state.capabilities?.local_mode ?? false)
  const activeHost = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const isRemoteServerProject = Boolean(productTriggerScope?.projectId && remoteProjectConnection(productTriggerScope.projectId))
  const localInteractive = localMode && activeHost === 'local' && !isRemoteServerProject
  const crewID = entityType === 'product' && productTriggerScope?.profileId === 'work' && canManage !== false ? productTriggerScope.projectId : undefined
  useEffect(() => {
    const controller = new AbortController()
    setChildren([]); setChildrenError(''); setChildFunctionCounts({}); setChildWebhookCounts({})
    if (crewID) void api.get('/api/crew-executables', { params: { crew_id: crewID }, signal: controller.signal }).then(response => {
      if (!controller.signal.aborted) setChildren(response.data.executables)
    }).catch(() => { if (!controller.signal.aborted) setChildrenError('Could not load workflow automations. Reopen Automations to try again.') })
    return () => controller.abort()
  }, [crewID])
  const incomingEnabled = useAgentInboxEnabled()
  const isWorkflow = entityType === 'workflow'
  const [schedulesRefreshToken, setSchedulesRefreshToken] = useState(0)
  const [schedulesStatus, setSchedulesStatus] = useState<ScheduleStatusSnapshot | null>(null)
  const [emailRefreshToken, setEmailRefreshToken] = useState(0)
  const [triggersRefreshToken, setTriggersRefreshToken] = useState(0)
  const [triggersCounts, setTriggersCounts] = useState<{ active: number; paused: number } | null>(null)
  const [chatsRefreshToken, setChatsRefreshToken] = useState(0)
  const [functionsRefreshToken, setFunctionsRefreshToken] = useState(0)
  const [functionsCounts, setFunctionsCounts] = useState<{ functions: number; running: number } | null>(null)
  const workspaceViewTarget = useWorkspaceViewTargetStore(state => state.workspaceViewTarget)
  const availableSections = useMemo(() => new Set<AutomationHubSection>([
    ...(incomingEnabled && !isWorkflow && productTriggerScope?.profileId === 'work' ? ['email' as const] : []),
    ...(chatContent ? ['chats' as const] : []),
    ...(['schedules' as const]),
    ...((isWorkflow || productTriggerScope?.profileId === 'work' || productTriggerScope?.profileId === 'work') ? ['conditions' as const] : []),
    ...(workflowsContent ? ['workflows' as const] : []),
    // Project pages also show their workflows' webhooks (owner, 2 Dec, #5396) on server projects.
    ...(!localInteractive && (entityType === 'workflow' || Boolean(productTriggerScope)) ? ['triggers' as const] : []),
    // Functions (PLAT-357): a Crew's declared functions, or a workflow's
    // function triggers plus its assistant ask.
    ...(!localInteractive && ((entityType === 'product' && productTriggerScope) || entityType === 'workflow') ? ['functions' as const] : []),
    ...(botContent ? ['bots' as const] : []),
  ]), [botContent, chatContent, workflowsContent, entityType, productTriggerScope, incomingEnabled, isWorkflow, localInteractive])
  // Watchers keep their own tab on the Automations page (owner, 19 Nov); the side menu counts them with Schedules.
  const crewPage = entityType === 'product' && productTriggerScope?.profileId === 'work'
  const fallbackSection = availableSections.has(initialSection) ? initialSection : 'schedules'
  const [section, setSection] = useState<AutomationHubSection>(fallbackSection)

  useEffect(() => {
    setSection(fallbackSection)
  }, [fallbackSection])

  // A menu row opens one tab once per click (its token). The parent passes a fresh scope object on
  // every render, which re-ran this effect and snapped the page back to the row's tab; apply each token once.
  const appliedTargetToken = useRef(0)
  useEffect(() => {
    if (workspaceViewTarget?.view !== 'workshop') return
    if (appliedTargetToken.current === workspaceViewTarget.token) return
    const target = workspaceViewTarget?.target
    const normalized = target === 'webhooks' ? 'triggers' : target
    if (normalized && availableSections.has(normalized as AutomationHubSection)) {
      appliedTargetToken.current = workspaceViewTarget.token
      setSection(normalized as AutomationHubSection)
      if (normalized === 'email') setEmailRefreshToken(token => token + 1)
    }
  }, [availableSections, workspaceViewTarget, crewPage])

  // Per-tab refresh, computed from the section. The bots tab has no
  // refreshable list, so it has no header action.
  const refreshAction = section === 'email'
    ? { label: 'Refresh inbox', run: () => setEmailRefreshToken(token => token + 1), spinning: false }
    : section === 'conditions'
    ? { label: 'Refresh watchers', run: () => setTriggersRefreshToken(token => token + 1), spinning: false }
    : section === 'schedules'
    ? { label: 'Refresh schedules', run: () => { setSchedulesRefreshToken(token => token + 1); if (crewPage) setTriggersRefreshToken(token => token + 1) }, spinning: schedulesStatus?.isLoading }
    : section === 'triggers'
      ? { label: 'Refresh webhooks', run: () => setTriggersRefreshToken(token => token + 1), spinning: false }
      : section === 'functions'
        ? { label: 'Refresh functions', run: () => setFunctionsRefreshToken(token => token + 1), spinning: false }
      : section === 'chats'
        ? { label: 'Refresh chats', run: () => setChatsRefreshToken(token => token + 1), spinning: false }
        : undefined
  const headerActions = refreshAction ? <WorkspaceViewIconButton label={refreshAction.label} onClick={refreshAction.run} spinning={refreshAction.spinning} /> : undefined

  const ask = onAskAI ?? (message => sendWorkspacePaneMessageToChat({ message, workspacePath }).then(() => undefined))
  const schedulesView = <WorkflowScheduleRunsPanel
    embedded
    active
    entityType={entityType}
    workflowScope={workflowScope}
    canManage={canManage}
    scopeNoun={scopeNoun}
    showAutomationTabs={false}
    hideHeader
    refreshToken={schedulesRefreshToken}
    onStatus={setSchedulesStatus}
    onClose={() => {}}
  />
  const watchersView = <ConditionTriggersView scope={productTriggerScope ?? { profileId: 'agentworks', projectId: workflowScope?.workflowId ?? workspacePath }} refreshToken={triggersRefreshToken} onAsk={ask} canManage={canManage} embedded={crewPage} />
  // Project chat webhooks (#5562) plus any existing workflow webhooks (#5396).
  const childWebhookActive = Object.values(childWebhookCounts).reduce((sum, count) => sum + count.active, 0)
  const childWebhookPaused = Object.values(childWebhookCounts).reduce((sum, count) => sum + count.paused, 0)
  const totalWebhookActive = chatWebhookCounts.active + childWebhookActive
  const totalWebhookPaused = chatWebhookCounts.paused + childWebhookPaused
  const totalWebhookCount = totalWebhookActive + totalWebhookPaused
  const productWebhooksView = (wrap: string) => entityType === 'product' && productTriggerScope ? <div className={wrap}>
    <ProductAPITriggersView
      scope={productTriggerScope}
      canManage={canManage !== false}
      refreshToken={triggersRefreshToken}
      onCounts={setChatWebhookCounts}
    />
    {!childrenError && totalWebhookCount === 0 && <p className="px-4 py-3 text-sm text-muted-foreground">No webhooks yet. Ask your agent to add a webhook so external apps can post directly into a chat.</p>}
    {childrenError && <p role="alert" className="p-4 text-sm text-destructive">{childrenError}</p>}
    {children.map(child => <WorkflowAPITriggersView key={child.id} workspacePath={child.workspace_path} embedded pageRows={crewPage} workflowName={child.manifest.label} onOpenWorkflow={crewID ? () => openCrewWorkflow(crewID, child.id, 'starts') : undefined} hideHeader onCounts={count => setChildWebhookCounts(previous => previous[child.id]?.active === count.active && previous[child.id]?.paused === count.paused ? previous : { ...previous, [child.id]: count })} refreshToken={triggersRefreshToken} onAsk={message => onAskAI?.(`${message}\nWorkflow: ${child.manifest.label}\nWorkspace: ${child.workspace_path}`)} />)}
  </div> : null
  const inboxView = (wrap: string) => <div className={wrap}><AgentInboxPanel workspacePath={workspacePath} refreshToken={emailRefreshToken} embedded={crewPage} /></div>

  const askMessage = section === 'triggers' ? 'Help me set up a webhook for this project so external apps can deliver events directly into a chat.' : section === 'conditions' ? 'Help me set up a watcher for this project.' : section === 'email' ? 'Help me with this project’s inbox.' : 'Help me set up a schedule for this project.'
  const cardTitle = ({ schedules: ['Schedules', crewPage ? 'Runs at set times, like every morning at 9.' : undefined], triggers: ['Webhooks', 'External apps post to a URL and wake a chat directly.'], conditions: ['Watchers', 'Runs when something happens, like a new email, a changed web page or a new row. It keeps checking for you.'], email: ['Inbox', 'Email sent to this project starts a chat.'] } as Record<string, [string, string | undefined]>)[section]
  // On a Crew page each tab's content sits in one card with its own Ask (owner-approved mock, 8 Nov & 2 Dec #5396).
  // Status pills render in `below` so a narrow right pane never squeezes the card title or hint.
  const cardBelow = section === 'schedules' && schedulesStatus
    ? <ScheduleStatusPills status={schedulesStatus} />
    : section === 'triggers' && totalWebhookCount > 0
      ? <>
          <span className="inline-flex items-center gap-1.5 rounded-full bg-emerald-500/10 px-2.5 py-0.5 text-xs font-medium text-emerald-600 dark:text-emerald-400">
            <span className="h-1.5 w-1.5 rounded-full bg-current" aria-hidden="true" />{totalWebhookActive} active
          </span>
          {totalWebhookPaused > 0 && <span className="rounded-full bg-amber-500/10 px-2.5 py-0.5 text-xs font-medium text-amber-700 dark:text-amber-300">{totalWebhookPaused} off</span>}
        </>
      : undefined
  const inCard = (content: ReactNode) => crewPage && cardTitle ? <div key={section} className="h-full overflow-y-auto p-4"><PageCard title={cardTitle[0]} hint={cardTitle[1]} onAsk={canManage === false ? undefined : () => ask(askMessage)} onRefresh={refreshAction?.run} refreshLabel={refreshAction?.label} refreshing={refreshAction?.spinning} below={cardBelow}><Suspense fallback={<p className="px-4 py-3 text-sm text-muted-foreground">Loading {cardTitle[0].toLowerCase()}…</p>}>{content}</Suspense></PageCard></div> : content

  return (
    <div
      data-testid="automation-hub-panel"
      className="flex h-full min-h-0 min-w-0 w-full max-w-none flex-1 flex-col bg-background"
    >
      {!crewPage && <WorkspaceViewHeader
        icon={Zap}
        title="Automations"
        actions={headerActions}
        context={
          section === 'schedules' && schedulesStatus ? <ScheduleStatusPills status={schedulesStatus} />
          : section === 'triggers' && triggersCounts ? (
            <span className="text-xs text-muted-foreground">{triggersCounts.active + Object.values(childWebhookCounts).reduce((sum, count) => sum + count.active, 0)} active · {triggersCounts.paused + Object.values(childWebhookCounts).reduce((sum, count) => sum + count.paused, 0)} paused</span>
          ) : section === 'functions' && functionsCounts ? (
            <span className="text-xs text-muted-foreground">{functionsCounts.functions + Object.values(childFunctionCounts).reduce((sum, count) => sum + count, 0)} functions · {functionsCounts.running} running</span>
          ) : undefined
        }

      />}

      {crewPage && <PageTabs label="Automations" value={section} onChange={setSection} onBack={onBack}
        tabs={([['schedules', 'Schedules', 'when it runs'], ['conditions', 'Watchers', 'when something happens'], ['workflows', 'Workflows', 'step-by-step runs'], ['triggers', 'Webhooks', 'when another app calls'], ['email', 'Inbox', 'mail it gets']] as const)
          .filter(([id]) => availableSections.has(id)).map(([id, label, hint]) => ({ id, label, hint }))} />}
      <div className="min-h-0 flex-1 overflow-hidden">
        <Suspense fallback={<div className="p-4 text-sm text-muted-foreground">Loading…</div>}>
        <>
        {section === 'chats' && chatContent && (
          <div data-testid="automation-hub-chats" className="flex h-full min-h-0 flex-col">
            {isValidElement(chatContent)
              ? cloneElement(chatContent as ReactElement<{ refreshToken?: number }>, { refreshToken: chatsRefreshToken })
              : chatContent}
          </div>
        )}
        {section === 'schedules' && inCard(schedulesView)}
        {section === 'triggers' && entityType === 'workflow' && <WorkflowAPITriggersView
          workspacePath={workspacePath}
          onAsk={onAskAI}
          deliveryHistory={<TriggerDeliveryHistoryPanel workspacePath={workspacePath} entityType="workflow" />}
          hideHeader
          refreshToken={triggersRefreshToken}
          onCounts={setTriggersCounts}
        />}
        {section === 'email' && inCard(inboxView(crewPage ? '' : 'h-full overflow-y-auto p-4'))}
        {section === 'conditions' && inCard(watchersView)}
        {section === 'workflows' && workflowsContent && (
          <div data-testid="automation-hub-workflows" className="h-full min-h-0 overflow-hidden">
            {workflowsContent}
          </div>
        )}

        {section === 'triggers' && inCard(productWebhooksView(crewPage ? '' : 'h-full overflow-auto'))}
        {section === 'functions' && entityType === 'workflow' && <WorkflowFunctionsView
          workspacePath={workspacePath}
          refreshToken={functionsRefreshToken}
          onCounts={setFunctionsCounts}
          onAsk={onAskAI ?? (message => sendWorkspacePaneMessageToChat({ message, workspacePath }).then(() => undefined))}
        />}
        {section === 'functions' && entityType === 'product' && productTriggerScope && <div className="h-full overflow-auto"><CrewFunctionsView
          embedded
          hideEmpty={Object.values(childFunctionCounts).some(count => count > 0)}
          scope={productTriggerScope}
          refreshToken={functionsRefreshToken}
          onCounts={setFunctionsCounts}
          onEdit={onAskAI}
        />
          {childrenError && <p role="alert" className="p-4 text-sm text-destructive">{childrenError}</p>}
          {children.map(child => <WorkflowFunctionsView key={child.id} workspacePath={child.workspace_path} embedded onCounts={count => setChildFunctionCounts(previous => previous[child.id] === count.functions ? previous : { ...previous, [child.id]: count.functions })} refreshToken={functionsRefreshToken} onAsk={message => onAskAI?.(`${message}\nWorkflow: ${child.manifest.label}\nWorkspace: ${child.workspace_path}`)} />)}
        </div>}
        {section === 'bots' && botContent}
        </>
        </Suspense>
      </div>
    </div>
  )
}
