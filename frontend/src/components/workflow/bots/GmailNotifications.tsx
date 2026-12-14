import { useEffect, useState, type ReactNode } from 'react'
import { prepareSignInWindow } from '../../../utils/signInWindow'
import { googleAppApi } from '../../../api/googleApp'
import { GoogleAccountConnect } from '../../../products/work/GoogleAccountConnect'
import { changeGoogleAccountAccess } from '../../../products/work/googleAccountAccess'
import type { GmailConnection } from '../../../services/api-types'
import { ChevronRight, Loader2 } from 'lucide-react'
import { agentApi } from '../../../services/api'
import type { WorkflowBots } from './useWorkflowBots'
import { StatusBanner } from './StatusBanner'
import { GoogleAccountList } from '../../../products/work/GoogleAccountList'
import PersonalAccountsPanel from '../../integrations/PersonalAccountsPanel'
import { SignInLinkRow, logGoogleConnectLinkCopied } from '../../integrations/SignInLinkRow'

type GmailNotificationsBots = Pick<WorkflowBots,
  | 'gmailConnectionsReadOnly' | 'canRemoveGmailConnection'
  | 'gmailLoading' | 'gmailError'
  | 'gmailConnections' | 'gmailConnectionsBusy'
  | 'runGmailConnectionAction'
  | 'gmailOAuthClientError' | 'removeGmailMailboxAndClient' | 'loadGmailConnections'
>

export function GmailNotifications({ bots, workspacePath, tabId, signInSetup }: {
  bots: GmailNotificationsBots
  workspacePath: string | null
  tabId?: string
  signInSetup?: ReactNode
}) {
  const [signInUrl, setSignInUrl] = useState('')
  const [tabOpened, setTabOpened] = useState(false)
  useEffect(() => {
    if (!signInUrl) return
    const refresh = () => { void bots.loadGmailConnections() }
    window.addEventListener('focus', refresh)
    return () => window.removeEventListener('focus', refresh)
  }, [signInUrl, bots.loadGmailConnections])
  const {
    gmailConnectionsReadOnly: readOnly, canRemoveGmailConnection,
    gmailLoading, gmailError,
    gmailConnections, gmailConnectionsBusy,
    runGmailConnectionAction,
    gmailOAuthClientError, removeGmailMailboxAndClient,
  } = bots

  const reconnect = (conn: GmailConnection) => {
    if (readOnly || conn.can_manage === false || conn.can_reconnect === false) return
    const signIn = prepareSignInWindow()
    setSignInUrl('')
    void runGmailConnectionAction(conn.id, async () => {
      const result = await googleAppApi.reconnect(conn.id, {
        workspace_path: workspacePath || '', services: conn.services || [],
        allow_read_access: !!conn.allow_read_access, allow_agent_write_access: !!conn.allow_agent_write_access,
      })
      setTabOpened(signIn.open(result.auth_url)); setSignInUrl(result.auth_url)
    }).then(ok => { if (!ok) signIn.close() })
  }

  const handleRemoveMailbox = (conn: { id: string; display_name: string; client_name?: string; personal?: boolean }) => {
    if (!window.confirm(conn.personal ? `Remove "${conn.display_name}" from this project? Other projects stay connected.` : `Remove "${conn.display_name}"?`)) return
    void removeGmailMailboxAndClient(conn.id, conn.client_name || '')
  }

  const companyAccounts = gmailConnections.filter(account => !account.personal)
  const hasAttachedPersonal = gmailConnections.some(account => account.personal)
  const activeCompanyId = !hasAttachedPersonal
    ? (companyAccounts.find(account => account.is_default && account.enabled)?.id
      || companyAccounts.find(account => account.enabled)?.id
      || companyAccounts[0]?.id
      || null)
    : null
  const companySection = companyAccounts.length > 0 && (
    <div className="space-y-2">
      {hasAttachedPersonal && <p className="px-0.5 text-xs font-medium text-muted-foreground">Organization accounts</p>}
      <GoogleAccountList
        workspacePath={workspacePath}
        connections={companyAccounts}
        activeId={activeCompanyId}
        busyId={gmailConnectionsBusy} readOnly={readOnly} canRemove={canRemoveGmailConnection}
        onSendTest={conn => runGmailConnectionAction(conn.id, () => agentApi.testGmailConnectionById(conn.id))}
        onSetDefault={conn => runGmailConnectionAction(conn.id, () => agentApi.setDefaultGmailConnection(conn.id))}
        onToggle={conn => runGmailConnectionAction(conn.id, () => agentApi.updateGmailConnection(conn.id, { enabled: !conn.enabled }))}
        onReconnect={reconnect} onRemove={handleRemoveMailbox} onChangeAccess={conn => changeGoogleAccountAccess(conn, workspacePath || '')}
      />
    </div>
  )
  const personalSection = workspacePath && (
    <PersonalAccountsPanel
      provider="google"
      workspacePath={workspacePath}
      tabId={tabId}
      compact
      hasCompanyAccounts={companyAccounts.length > 0}
      onChanged={bots.loadGmailConnections}
    />
  )

  return (
    <div className="space-y-3">
      {gmailLoading ? (
        <div className="flex items-center justify-center py-12"><Loader2 className="h-6 w-6 animate-spin text-primary" /></div>
      ) : (
        <>
          {gmailOAuthClientError && <StatusBanner tone="error">{gmailOAuthClientError}</StatusBanner>}
          {hasAttachedPersonal ? (
            <>
              {personalSection}
              {companySection}
            </>
          ) : (
            <>
              {companySection}
              {personalSection}
            </>
          )}
          {!readOnly && companyAccounts.some(conn => conn.can_manage !== false && conn.can_reconnect !== false) && (
            <GoogleAccountConnect workspacePath={workspacePath || ''} canConnect={false} readOnly={readOnly} onChanged={bots.loadGmailConnections} />
          )}
          {signInUrl && (
            <div className="space-y-1.5 rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs">
              <p role="status">{tabOpened ? 'Finish signing in with Google, then return here.' : 'Your browser blocked the sign-in tab. Open Google sign-in below.'}</p>
              <SignInLinkRow url={signInUrl} label="Open Google sign-in" size="xs" onCopied={() => logGoogleConnectLinkCopied('gmail_notifications')} />
            </div>
          )}
          {(companyAccounts.length > 0 || hasAttachedPersonal) && (
            <p className="px-0.5 text-xs text-muted-foreground">
              {companyAccounts.length > 0 && !hasAttachedPersonal
                ? 'Organization Google accounts are available to everyone who can run or edit this project.'
                : 'Your personal Google account works across your projects on your turns. On shared projects, teammates use their own Google account.'}
            </p>
          )}
          {gmailError && <StatusBanner tone="error">{gmailError}</StatusBanner>}
          {signInSetup && (
            <div className="border-t border-border/70 pt-2">
              <details className="group">
                <summary className="flex cursor-pointer list-none items-center justify-between rounded-md px-1.5 py-1.5 text-xs font-medium text-muted-foreground hover:bg-muted/60 hover:text-foreground [&::-webkit-details-marker]:hidden">
                  <span className="inline-flex items-center gap-1.5">
                    <ChevronRight aria-hidden="true" className="h-3.5 w-3.5 transition-transform group-open:rotate-90" />
                    <span>Google sign-in app</span>
                  </span>
                </summary>
                <div className="mt-2">{signInSetup}</div>
              </details>
            </div>
          )}
        </>
      )}
    </div>
  )
}
