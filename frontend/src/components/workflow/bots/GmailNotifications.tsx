import { useEffect, useState, type ReactNode } from 'react'
import { prepareSignInWindow } from '../../../utils/signInWindow'
import { googleAppApi } from '../../../api/googleApp'
import { GoogleAccountConnect } from '../../../products/work/GoogleAccountConnect'
import { changeGoogleAccountAccess } from '../../../products/work/googleAccountAccess'
import type { GmailConnection } from '../../../services/api-types'
import { ChevronRight, Loader2 } from 'lucide-react'
import { agentApi } from '../../../services/api'
import { Button } from '../../ui/Button'
import { Card } from '../../ui/Card'
import { Input } from '../../ui/Input'
import { Label } from '../../ui/label'
import { Textarea } from '../../ui/Textarea'
import { ToggleRow } from '../../ui/ToggleRow'
import { READ_ONLY_TITLE } from '../../../hooks/useCanWriteWorkflow'
import type { WorkflowBots } from './useWorkflowBots'
import { StatusBanner } from './StatusBanner'
import { GoogleAccountList } from '../../../products/work/GoogleAccountList'
import PersonalAccountsPanel from '../../integrations/PersonalAccountsPanel'

type GmailNotificationsBots = Pick<WorkflowBots,
  | 'gmailConnectionsReadOnly' | 'gmailSettingsReadOnly' | 'canRemoveGmailConnection'
  | 'gmailConfig' | 'setGmailConfig' | 'gmailBlockedText' | 'setGmailBlockedText'
  | 'gmailLoading' | 'gmailSaving' | 'gmailTesting' | 'gmailError' | 'gmailSuccess' | 'gmailTestResult'
  | 'gmailBlockedDefaults' | 'gmailDefaultIsBlocked' | 'gmailCanEnable' | 'gmailHasChanges' | 'saveGmail' | 'testGmail'
  | 'gmailConnections' | 'gmailConnectionsBusy'
  | 'runGmailConnectionAction'
  | 'gmailOAuthClientError' | 'removeGmailMailboxAndClient' | 'loadGmailConnections'
>

export function GmailNotifications({ bots, workspacePath, signInSetup }: {
  bots: GmailNotificationsBots
  workspacePath: string | null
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
    gmailConnectionsReadOnly: readOnly, gmailSettingsReadOnly, canRemoveGmailConnection,
    gmailConfig, setGmailConfig, gmailBlockedText, setGmailBlockedText,
    gmailLoading, gmailSaving, gmailTesting, gmailError, gmailSuccess, gmailTestResult,
    gmailBlockedDefaults, gmailDefaultIsBlocked, gmailCanEnable, gmailHasChanges, saveGmail, testGmail,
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
      {hasAttachedPersonal && <p className="px-0.5 text-xs font-medium text-muted-foreground">Company accounts</p>}
      <GoogleAccountList
        workspacePath={workspacePath}
        connections={companyAccounts}
        activeId={activeCompanyId}
        busyId={gmailConnectionsBusy} readOnly={readOnly} canRemove={canRemoveGmailConnection}
        onSendTest={conn => runGmailConnectionAction(conn.id, () => agentApi.testGmailConnectionById(conn.id, gmailConfig.default_to || undefined))}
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
            <div className="rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs">
              <p role="status">{tabOpened ? 'Finish signing in with Google, then return here.' : 'Your browser blocked the sign-in tab. Open Google sign-in below.'}</p>
              <a href={signInUrl} target="_blank" rel="noopener noreferrer" className="mt-1 inline-block text-primary underline">Open Google sign-in</a>
            </div>
          )}
          {(companyAccounts.length > 0 || hasAttachedPersonal) && (
            <p className="px-0.5 text-xs text-muted-foreground">Shared with people who can run or edit this project. Removing an account here leaves other projects connected.</p>
          )}
          <div className="border-t border-border/70 pt-2">
            <details className="group">
              <summary className="flex cursor-pointer list-none items-center justify-between rounded-md px-1.5 py-1.5 text-xs font-medium text-muted-foreground hover:bg-muted/60 hover:text-foreground [&::-webkit-details-marker]:hidden">
                <span className="inline-flex items-center gap-1.5">
                  <ChevronRight aria-hidden="true" className="h-3.5 w-3.5 transition-transform group-open:rotate-90" />
                  <span>Advanced</span>
                </span>
                <span className="font-normal">Delivery {gmailConfig.enabled ? 'On' : 'Off'}{gmailSettingsReadOnly ? ' · Admin managed' : signInSetup ? ' · Sign-in app' : ''}</span>
              </summary>
              <div className="mt-2 space-y-3">
                <div className="space-y-3 rounded-lg border border-border/75 bg-muted/35 p-3">
                  <div>
                    <p className="text-xs font-medium text-foreground">Company delivery defaults</p>
                    <p className="mt-0.5 text-xs text-muted-foreground">Company sender and recipients for workflow emails. Personal Google accounts work independently.</p>
                  </div>
                  {gmailSettingsReadOnly && <p className="text-xs text-muted-foreground" role="status">Company settings are managed by an administrator.</p>}
                  {gmailError && <StatusBanner tone="error">{gmailError}</StatusBanner>}
                  {gmailSuccess && <StatusBanner tone="success">{gmailSuccess}</StatusBanner>}
                  <Card className="p-3">
                    <ToggleRow
                      label="Workflow email notifications (company default)"
                      description="Use the company sender for workflow summaries."
                      checked={gmailConfig.enabled}
                      onCheckedChange={checked => setGmailConfig({ ...gmailConfig, enabled: checked })}
                      disabled={gmailSettingsReadOnly || (!gmailConfig.enabled && !gmailCanEnable)}
                      disabledTitle={gmailSettingsReadOnly ? READ_ONLY_TITLE : undefined}
                    />
                    {!gmailConfig.enabled && !gmailCanEnable && <p className="mt-2 text-xs text-warning">Company sender not ready. Personal accounts are unaffected.</p>}
                  </Card>
                  <Card className="space-y-3 p-3">
                    <div>
                      <Label className="mb-1.5 block text-xs">Default recipients</Label>
                      {/* Deliberately type="text": type="email" rejects a comma-separated
                          list, which is the whole point of this field. */}
                      <Input type="text" inputMode="email" value={gmailConfig.default_to || ''} onChange={event => setGmailConfig({ ...gmailConfig, default_to: event.target.value })} disabled={gmailSettingsReadOnly} placeholder="you@example.com, teammate@example.com" aria-label="Default recipients" />
                      <p className="mt-1 text-xs text-muted-foreground">Fallback recipients · Separate addresses with commas.</p>
                    </div>
                    <div>
                      <Label className="mb-1.5 block text-xs">Disallowed recipients</Label>
                      <Textarea value={gmailBlockedText} onChange={event => setGmailBlockedText(event.target.value)} disabled={gmailSettingsReadOnly} rows={3} placeholder="blocked@example.com, no-notify@example.com" className="font-mono" aria-label="Disallowed recipients" />
                      {gmailDefaultIsBlocked && <p className="mt-1 text-xs text-destructive">{gmailBlockedDefaults.join(', ')} {gmailBlockedDefaults.length === 1 ? 'is' : 'are'} both a default recipient and disallowed.</p>}
                    </div>
                  </Card>
                  <Button variant="outline" size="sm" onClick={testGmail} disabled={gmailSettingsReadOnly || gmailTesting || !gmailConfig.default_to || gmailDefaultIsBlocked} title={gmailSettingsReadOnly ? READ_ONLY_TITLE : undefined} className="w-full">{gmailTesting ? <><Loader2 className="mr-2 h-4 w-4 animate-spin" />Sending…</> : 'Send test email'}</Button>
                  {gmailTestResult && <Card className={`p-3 text-xs ${gmailTestResult.success ? 'border-success/35 bg-success/10 text-success' : 'border-destructive/35 bg-destructive/10 text-destructive'}`}>{gmailTestResult.message}</Card>}
                  <div className="flex justify-end">
                    <Button size="sm" onClick={saveGmail} disabled={gmailSettingsReadOnly || !gmailHasChanges || gmailSaving || gmailLoading || gmailDefaultIsBlocked || (gmailConfig.enabled && !gmailCanEnable)} title={gmailSettingsReadOnly ? READ_ONLY_TITLE : undefined}>{gmailSaving ? <><Loader2 className="mr-2 h-4 w-4 animate-spin" />Saving…</> : 'Save'}</Button>
                  </div>
                </div>
                {signInSetup}
              </div>
            </details>
          </div>
        </>
      )}
    </div>
  )
}
