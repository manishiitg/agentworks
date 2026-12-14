import { useCallback, useEffect, useState } from 'react'
import { ChevronDown, Plus } from 'lucide-react'
import api, { getApiBaseUrl } from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import type { GmailConnection } from '../../services/api-types'
import { Button } from '../ui/Button'
import ConnectionIcon from '../connectors/ConnectionIcon'
import { GoogleAccountConnect } from '../../products/work/GoogleAccountConnect'
import { SlackConnectForm, type SlackConnectPayload } from './SlackConnectForm'
import { SlackSignInWait } from './SlackSignInWait'
import { googleAppApi } from '../../api/googleApp'
import { changeGoogleAccountAccess, googleAccessSummary, googleAccessLevels, googleAccessShortLabel, googleGrantedAccess, googleAccessLabel, GOOGLE_ACCESS_SERVICES } from '../../products/work/googleAccountAccess'

type Provider = 'google' | 'slack'
interface Account {
  id: string; owner: string; label: string; team_name?: string; team_domain?: string; user_name?: string; mine: boolean; selected: boolean; chat_selected?: boolean; default_for_all?: boolean; connected: boolean
  can_add: boolean; can_manage: boolean; can_reconnect: boolean; can_detach: boolean
  // Why it last failed to connect, in the service's own words (Slack).
  problem?: string
  google?: GmailConnection
}
interface Accounts {
  accounts: Account[]; can_connect: boolean; notice: string; sign_in_ready?: boolean; redirect_uri?: string
  in_use?: { id: string; email: string; company_default: boolean }
  default_connection_id?: string; project_off?: boolean; project_override?: boolean; chat_connection_id?: string
}
const errorText = (cause: unknown) => {
  const data = (cause as { response?: { data?: { error?: string } | string } })?.response?.data
  return typeof data === 'string' ? data : data?.error || 'Could not update your accounts. Please try again.'
}

/** Personal records stay in their existing stores. Products only select those records. */
export default function PersonalAccountsPanel({ workspacePath, tabId, provider, onChanged, hideHeading = false, heading, compact = false, hasCompanyAccounts = false }: { heading?: string; hideHeading?: boolean; workspacePath?: string; tabId?: string; provider?: Provider; onChanged?: () => void; compact?: boolean; hasCompanyAccounts?: boolean }) {
  const actor = useAuthStore(state => state.user?.id)
  const [managementOpen, setManagementOpen] = useState(false)
  const [accountCount, setAccountCount] = useState<number | null>(null)
  const compactGoogle = compact && provider === 'google' && Boolean(workspacePath)
  const showFirstUseCard = compactGoogle && accountCount === 0 && !hasCompanyAccounts
  return <section aria-label={workspacePath ? 'Saved personal accounts' : 'Your connected accounts'} className={compact ? 'space-y-3' : 'space-y-4'}>
    {!workspacePath && !hideHeading && !compact && <div><h2 className="text-base font-semibold">Your connected accounts</h2><p className="mt-1 text-xs text-muted-foreground">Sign in once. Your default account works across all your projects automatically.</p></div>}
    {(['google', 'slack'] as Provider[]).filter(item => !provider || item === provider).map(item => (
      <ProviderAccounts
        key={`${getApiBaseUrl()}:${actor}:${item}:${workspacePath || ''}`}
        provider={item}
        workspacePath={workspacePath}
        tabId={tabId}
        onChanged={onChanged}
        heading={heading}
        compact={compact}
        hasCompanyAccounts={hasCompanyAccounts}
        onAccountsLoaded={item === 'google' ? setAccountCount : undefined}
        onOpenConnect={compactGoogle ? () => setManagementOpen(true) : undefined}
        managementOpen={managementOpen}
      />
    ))}
    {workspacePath && !showFirstUseCard && (
      <div className="space-y-3">
        {compactGoogle ? (
          <Button variant="outline" size="sm" className="w-full" aria-expanded={managementOpen} onClick={() => setManagementOpen(open => !open)}>
            <Plus className="mr-1.5 h-3.5 w-3.5" />
            {managementOpen ? 'Hide Google account manager' : 'Connect another Google account'}
          </Button>
        ) : (
          <Button variant="outline" size="sm" aria-expanded={managementOpen} onClick={() => setManagementOpen(open => !open)}>
            Connect or manage {provider === 'google' ? 'Google' : provider === 'slack' ? 'Slack' : 'your'} accounts
          </Button>
        )}
        {managementOpen && <PersonalAccountsPanel provider={provider} hideHeading compact={compact} onChanged={onChanged} />}
      </div>
    )}
    {showFirstUseCard && managementOpen && (
      <div className="space-y-2">
        <PersonalAccountsPanel provider={provider} hideHeading compact onChanged={onChanged} />
        <Button variant="ghost" size="sm" className="w-full" onClick={() => setManagementOpen(false)}>Cancel</Button>
      </div>
    )}
  </section>
}

function ProviderAccounts({ provider, workspacePath, tabId, onChanged, heading, compact = false, hasCompanyAccounts = false, onAccountsLoaded, onOpenConnect, managementOpen = false }: { heading?: string; provider: Provider; workspacePath?: string; tabId?: string; onChanged?: () => void; compact?: boolean; hasCompanyAccounts?: boolean; onAccountsLoaded?: (count: number) => void; onOpenConnect?: () => void; managementOpen?: boolean }) {
  const [data, setData] = useState<Accounts | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState<string | null>(null)
  // An open Slack sign-in, shown inside the row of the workspace it signs in to (#7318).
  const [pending, setPending] = useState<{ id: string; url: string; workspace: string; wasConnected: boolean } | null>(null)
  const [slackAddOpen, setSlackAddOpen] = useState(false)
  const multiUser = useAuthStore(state => state.isMultiUserMode)
  const sessionId = useChatStore(state => tabId ? state.chatTabs[tabId]?.sessionId || '' : '')
  const central = !workspacePath
  const endpoint = `/api/integrations/${provider}/accounts`
  const label = provider === 'google' ? 'Google' : 'Slack'
  const refresh = useCallback(async () => {
    try {
      const params: Record<string, string> = { workspace_path: workspacePath || '' }
      if (provider === 'google' && sessionId) params.session_id = sessionId
      const response = await api.get<Accounts>(endpoint, { params })
      setData(response.data); setError(null)
      onAccountsLoaded?.(response.data.accounts.length)
    } catch (cause) { setError(errorText(cause)) }
  }, [endpoint, provider, sessionId, workspacePath, onAccountsLoaded])
  useEffect(() => { void refresh() }, [refresh])
  useEffect(() => {
    const focus = () => { void refresh(); onChanged?.() }
    window.addEventListener('focus', focus)
    return () => window.removeEventListener('focus', focus)
  }, [refresh, onChanged])
  useEffect(() => {
    if (!data?.accounts.some(account => account.google?.auth?.checking)) return
    const timer = window.setTimeout(() => { void refresh() }, 2000)
    return () => window.clearTimeout(timer)
  }, [data, refresh])
  const act = async (action: string, account?: Account, extra?: SlackConnectPayload) => {
    setBusy(true); setError(null); setMessage(null)
    try {
      const result = (await api.post(endpoint, { action, workspace_path: workspacePath || '', connection_id: account?.id, connection_owner: account?.owner, ...extra })).data
      if (result.auth_url) {
        setPending({ id: account?.id || result.connection_id || '', url: result.auth_url, workspace: account ? (account.team_name || account.label) : extra?.label || '', wasConnected: !!account?.connected })
        window.open(result.auth_url, '_blank', 'noopener,noreferrer')
      }
      if (action === 'connect') setSlackAddOpen(false)
      setMessage(result.message || result.next || null)
      await refresh(); onChanged?.()
    } catch (cause) { setError(errorText(cause)) }
    finally { setBusy(false) }
  }
  useEffect(() => {
    if (pending && !pending.wasConnected && data?.accounts.some(account => account.id === pending.id && account.connected)) setPending(null)
  }, [pending, data])
  // While a sign-in link is open, check now and then so the row updates by itself (at most ten minutes).
  useEffect(() => {
    if (!pending) return
    const started = Date.now()
    const timer = window.setInterval(() => { if (Date.now() - started > 10 * 60 * 1000) { window.clearInterval(timer); return } void refresh() }, 4000)
    return () => window.clearInterval(timer)
  }, [pending, refresh])
  // One-click Google (#7349): offered when the company's Google sign-in app is set up.
  const [googleReady, setGoogleReady] = useState<boolean | null>(null)
  const oneClickGoogle = compact && provider === 'google' && !central
  useEffect(() => {
    if (!oneClickGoogle) return
    let live = true
    googleAppApi.status().then(status => { if (live) setGoogleReady(!!status.configured) }).catch(() => { if (live) setGoogleReady(false) })
    return () => { live = false }
  }, [oneClickGoogle])
  const startGoogle = async (body: Record<string, unknown>) => {
    setBusy(true); setError(null); setMessage(null)
    try {
      const result = (await api.post(endpoint, { workspace_path: workspacePath || '', ...body })).data
      if (result.auth_url) {
        setPending({ id: result.connection_id || String(body.connection_id || ''), url: result.auth_url, workspace: '', wasConnected: false })
        window.open(result.auth_url, '_blank', 'noopener,noreferrer')
      }
      await refresh(); onChanged?.()
    } catch (cause) { setError(errorText(cause)) }
    finally { setBusy(false) }
  }
  const googleWait = (compactBox = true) => pending && <SlackSignInWait service="Google" url={pending.url} compact={compactBox} onCancel={() => setPending(null)} onCopyError={setError} />
  const hasMineSlack = provider === 'slack' && !!data?.accounts.some(account => account.mine)
  const hasSelectedMineSlack = provider === 'slack' && !!data?.accounts.some(account => account.mine && account.selected)
  const compactGoogle = compact && provider === 'google'

  if (compactGoogle && !central) {
    // In project Google apps view, hide empty wrapper/contradictory copy when a company account is already active.
    if (data && data.accounts.length === 0 && !error && !message) {
      if (hasCompanyAccounts) return null
      if (managementOpen) return null
      return (
        <div className="rounded-xl border border-border p-3.5 space-y-3" aria-label="Google accounts">
          <div className="flex items-center gap-2.5">
            <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-muted">
              <ConnectionIcon icon="google" name="Google" size="sm" />
            </div>
            <div className="min-w-0 flex-1">
              <p className="text-sm font-medium text-foreground">Google apps</p>
              <p className="mt-0.5 text-xs text-muted-foreground">Let this project use your organization Google account.</p>
            </div>
          </div>
          {pending ? googleWait(false) : googleReady ? <>
            <Button size="sm" className="w-full" disabled={busy} onClick={() => void startGoogle({ action: 'connect', everything: true })}>{busy ? 'Opening Google…' : 'Sign in with Google'}</Button>
            <p className="text-xs text-muted-foreground">You get <b className="font-medium text-foreground">Gmail, Drive, Docs, Sheets, Slides and Calendar</b>: read, edit, draft and send.{onOpenConnect && <> <button type="button" className="text-primary underline" onClick={onOpenConnect}>Choose access…</button></>}</p>
          </> : onOpenConnect && <Button size="sm" className="w-full" onClick={onOpenConnect}>Connect Google account</Button>}
        </div>
      )
    }
    const orderedAccounts = data?.accounts
      ? [...data.accounts].sort((a, b) => Number(b.selected) - Number(a.selected))
      : []
    const activeAccount = orderedAccounts.find(account => account.selected)
    const otherAccounts = orderedAccounts.filter(account => account !== activeAccount)
    const defaultAccount = orderedAccounts.find(account => account.default_for_all) || orderedAccounts.find(account => account.mine)
    const chatID = data?.chat_connection_id || ''
    const chatChoices = orderedAccounts.filter(account => account.mine && account.connected && account.id !== activeAccount?.id)
    const showChatPicker = !!sessionId && !data?.project_off && ((activeAccount?.connected && chatChoices.length > 0) || (!activeAccount && hasCompanyAccounts && !!data?.in_use?.email && chatChoices.length > 0))
    const projectLabel = activeAccount ? (activeAccount.label || activeAccount.google?.display_name || 'Your Google') : (data?.in_use?.email || 'project default')
    const chooseForChat = async (id: string) => {
      setBusy(true); setError(null); setMessage(null)
      try {
        await api.post(endpoint, { action: id ? 'attach' : 'detach', scope: 'chat', session_id: sessionId, connection_id: id || chatID })
        const picked = orderedAccounts.find(account => account.id === id)
        setMessage(picked
          ? `This chat now uses ${picked.label || picked.google?.display_name || 'that account'}. Other chats, schedules and Watchers keep ${projectLabel}.`
          : 'This chat uses the project’s Google account again.')
        await refresh(); onChanged?.()
      } catch (cause) { setError(errorText(cause)) }
      finally { setBusy(false) }
    }
    const showOtherLabel = hasCompanyAccounts && orderedAccounts.length > 0 && !activeAccount
    return (
      <div aria-label="Google accounts" className="space-y-2.5">
        {error && <div role="alert" className="rounded-lg border border-border bg-muted/40 px-3 py-2 text-xs text-foreground">{error} <Button variant="ghost" size="xs" onClick={() => void refresh()}>Retry</Button></div>}
        {message && <p role="status" className="rounded-lg border border-success/35 bg-success/10 px-3 py-2 text-xs text-foreground">{message}</p>}
        {!data && !error && !hasCompanyAccounts && <p role="status" className="text-xs text-muted-foreground">Loading accounts…</p>}
        {data?.project_off && (
          <div className="min-w-0 rounded-xl border border-border bg-muted/35 p-3.5">
            <div className="flex flex-wrap items-center gap-2.5">
              <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-muted">
                <ConnectionIcon icon="google" name="Google" size="sm" />
              </div>
              <div className="min-w-0 flex-1 basis-40">
                <p className="text-sm font-medium text-foreground">Google apps off in this project</p>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  {defaultAccount ? `Your default (${defaultAccount.label || defaultAccount.google?.display_name}) stays on in your other projects.` : 'Your other projects keep your default.'}
                </p>
              </div>
              <Button size="xs" disabled={busy} onClick={() => void act('project_on')}>Turn on</Button>
            </div>
          </div>
        )}
        {!activeAccount && showChatPicker && (
          <div className="min-w-0 rounded-xl border border-border p-3">
            <label className="flex flex-wrap items-center gap-2 text-xs">
              <span className="text-muted-foreground">This chat</span>
              <select aria-label="Google account for this chat" className="min-w-0 flex-1 rounded-md border border-input bg-background px-2 py-1 text-xs" value={chatID} disabled={busy} onChange={event => void chooseForChat(event.target.value)}>
                <option value="">Same as project ({projectLabel})</option>
                {chatChoices.map(account => <option key={`${account.owner}:${account.id}`} value={account.id}>{account.label || account.google?.display_name || 'Your Google'}</option>)}
              </select>
            </label>
            {chatID && <p className="mt-1.5 text-xs text-muted-foreground">Other chats, schedules and Watchers in this project keep {projectLabel}.</p>}
          </div>
        )}
        {showOtherLabel && <p className="px-0.5 text-xs font-medium text-muted-foreground">Other available accounts</p>}
        {!data?.project_off && activeAccount && (() => {
          const account = activeAccount
          const displayTitle = account.label || account.google?.display_name || 'Your Google'
          const statusDotClass = account.google?.enabled === false ? 'bg-muted-foreground/50' : account.connected ? 'bg-success' : 'bg-warning'
          const statusLabel = account.google?.enabled === false ? 'Paused' : account.google?.auth?.checking ? 'Checking sign-in…' : account.connected ? 'Connected' : 'Needs sign-in'
          const roleLabel = account.google?.personal === false ? 'Organization account' : 'Personal'
          const isOverride = !!data?.project_override
          return (
            <div key={`${account.owner}:${account.id}`} className="min-w-0 rounded-xl border border-border p-3.5">
              <div className="flex flex-wrap items-center gap-2.5">
                <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-muted">
                  <ConnectionIcon icon="google" name="Google" size="sm" />
                </div>
                <div className="min-w-0 flex-1 basis-40">
                  <p className="truncate text-sm font-medium text-foreground" title={displayTitle}>{displayTitle}</p>
                  <p className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                    <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${statusDotClass}`} />
                    <span>{statusLabel}</span>
                    <span aria-hidden="true">·</span>
                    <span>{roleLabel}</span>
                    {account.mine
                      ? <span className={isOverride ? 'rounded-full border border-primary/40 bg-primary/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-primary' : 'rounded-full border border-success/35 bg-success/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-success'}>{isOverride ? 'This project' : 'All projects'}</span>
                      : <span className="rounded-full border border-success/35 bg-success/10 px-1.5 py-0.5 text-[10px] font-medium leading-none text-success">Used here</span>}
                  </p>
                </div>
                <div className="ml-auto flex shrink-0 items-center gap-1.5">
                  {account.mine && isOverride && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('use_default')}>Use default</Button>}
                  {account.mine && !isOverride && <Button size="xs" variant="ghost" disabled={busy} onClick={() => void act('project_off')}>Turn off here</Button>}
                  {!account.mine && account.can_detach && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('detach', account)}>Remove here</Button>}
                </div>
              </div>
              {showChatPicker && (
                <div className="mt-3 border-t border-border pt-2.5">
                  <label className="flex flex-wrap items-center gap-2 text-xs">
                    <span className="text-muted-foreground">This chat</span>
                    <select aria-label="Google account for this chat" className="min-w-0 flex-1 rounded-md border border-input bg-background px-2 py-1 text-xs" value={chatID} disabled={busy} onChange={event => void chooseForChat(event.target.value)}>
                      <option value="">Same as project ({displayTitle})</option>
                      {chatChoices.map(choice => <option key={`${choice.owner}:${choice.id}`} value={choice.id}>{choice.label || choice.google?.display_name || 'Your Google'}</option>)}
                    </select>
                  </label>
                  {chatID && <p className="mt-1.5 text-xs text-muted-foreground">Other chats, schedules and Watchers in this project keep {displayTitle}.</p>}
                </div>
              )}
              {account.problem && <p role="alert" className="mt-2 break-words text-xs text-destructive">Not working: {account.problem}</p>}
              {account.google && <CompactGoogleChips account={account.google} />}
              {pending && pending.id === account.id ? googleWait() : account.connected && account.google && account.can_reconnect && (() => {
                const missing = googleAppsLeftOut(account.google)
                if (!missing.length) return null
                const saved = googleAccessLevels(account.google)
                const names = missing.join(', ')
                return <div role="alert" className="mt-2 rounded-md border border-warning/40 bg-warning/10 p-2.5 text-xs">
                  <b>Google didn’t allow {names}.</b> <span className="text-muted-foreground">The box for it was unticked on Google’s page.</span>
                  <div className="mt-1.5"><Button size="xs" disabled={busy} onClick={() => void startGoogle({ action: 'reconnect', connection_id: account.id,
                    services: Object.entries(saved.levels).filter(([, level]) => level !== 'off').map(([service, level]) => ({ service, write: level === 'write' })),
                    allow_read_access: saved.gmail !== 'off', allow_agent_write_access: saved.gmail === 'write' })}>Sign in again to add {names}</Button></div>
                </div>
              })()}
            </div>
          )
        })()}
        {!data?.project_off && otherAccounts.length > 0 && (
          <>
            {activeAccount && <p className="px-0.5 text-xs font-medium text-muted-foreground">{otherAccounts.length > 1 ? 'Your other Google accounts' : 'Your other Google account'}</p>}
            {otherAccounts.map(account => {
              const displayTitle = account.label || account.google?.display_name || 'Your Google'
              const statusDotClass = account.google?.enabled === false ? 'bg-muted-foreground/50' : account.connected ? 'bg-success' : 'bg-warning'
              const statusLabel = account.google?.enabled === false ? 'Paused' : account.google?.auth?.checking ? 'Checking sign-in…' : account.connected ? 'Connected' : 'Needs sign-in'
              return (
                <div key={`${account.owner}:${account.id}`} className="min-w-0 rounded-xl border border-border p-3">
                  <div className="flex flex-wrap items-center gap-2.5">
                    <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-muted">
                      <ConnectionIcon icon="google" name="Google" size="sm" />
                    </div>
                    <div className="min-w-0 flex-1 basis-40">
                      <p className="truncate text-sm font-medium text-foreground" title={displayTitle}>{displayTitle}</p>
                      <p className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${statusDotClass}`} />
                        <span>{statusLabel}</span>
                        {account.default_for_all && <><span aria-hidden="true">·</span><span>Your all-projects default</span></>}
                      </p>
                    </div>
                    <div className="ml-auto flex shrink-0 items-center gap-1.5">
                      {account.can_add && account.connected && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('attach', account)}>Use here</Button>}
                      {account.mine && account.connected && !account.default_for_all && <Button size="xs" variant="ghost" disabled={busy} onClick={() => void act('set_default', account)}>Make default</Button>}
                    </div>
                  </div>
                  {account.problem && <p role="alert" className="mt-2 break-words text-xs text-destructive">Not working: {account.problem}</p>}
                  {pending && pending.id === account.id && googleWait()}
                </div>
              )
            })}
          </>
        )}
      </div>
    )
  }

  return <div aria-label={`${label} accounts`} className={compact ? 'space-y-3 rounded-xl border border-border p-3.5' : 'space-y-3 rounded-lg border border-border p-4'}>
    {!compact && <div className="flex items-center gap-2"><ConnectionIcon icon={provider} name={label} size="sm" /><h3 className="text-sm font-medium">{heading || label}</h3></div>}
    {workspacePath && data?.notice && <p className="text-xs text-muted-foreground">{data.notice}</p>}
    {central && provider === 'slack' && <p className="text-xs text-muted-foreground">Connect as many personal Slack workspaces as you need, and choose one per Project under Integrations → Slack. Your personal Slack workspaces are only used on your own turns (your chats, schedules, Watchers, and own-agent messages).</p>}
    {error && <div role="alert" className="text-xs text-destructive">{error} <Button variant="ghost" size="xs" onClick={() => void refresh()}>Retry</Button></div>}
    {message && <p role="status" className="text-xs">{message}</p>}
    {!data && !error && <p role="status" className="text-xs text-muted-foreground">Loading accounts…</p>}
    {!central && provider === 'google' && data?.in_use && <p role="status" className="text-xs">This project uses the Google account <strong>{data.in_use.email}</strong>{data.in_use.company_default ? ' (the organization default account)' : ''} for its Google apps.</p>}
    {data?.accounts.length === 0 && !compact && <p className="text-xs text-muted-foreground">{central ? `No ${label} account saved yet.` : `No saved ${label} account available. Use Connect or manage accounts below.`}</p>}
    {data?.accounts.map(account => {
      const displayTitle = provider === 'slack'
        ? (account.team_name || account.label || `Your ${label}`)
        : (account.label || account.google?.display_name || `Your ${label}`)
      const handle = provider === 'slack' && account.user_name ? `@${account.user_name.replace(/^@/, '')}` : ''
      const statusParts = provider === 'slack'
        ? [account.team_domain, account.connected ? 'Connected' : 'Needs sign-in', !central ? (account.selected ? 'Used here' : 'Not used here') : ''].filter(Boolean).join(' · ')
        : `${account.google?.enabled === false ? 'Paused' : account.google?.auth?.checking ? 'Checking sign-in…' : account.connected ? 'Connected' : 'Needs sign-in'}${account.google?.personal === false ? ' · Organization account' : ''}${!central ? (account.selected ? ' · Used here' : ' · Not used here') : ''}`
      return <div key={`${account.owner}:${account.id}`} className="rounded-md border border-border p-3">
        <div className="flex flex-wrap items-center gap-2">
          <div className="min-w-0 flex-1"><p className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 truncate text-sm font-medium" title={displayTitle}><span>{displayTitle}</span>{handle && <span className="font-normal text-muted-foreground">{handle}</span>}</p><p className="mt-1 text-xs text-muted-foreground">{statusParts}</p></div>
          {!central && account.can_add && !account.selected && (provider !== 'slack' || account.connected) && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('attach', account)}>{hasSelectedMineSlack ? 'Switch here' : 'Use here'}</Button>}
          {!central && account.can_detach && <Button size="xs" variant="outline" disabled={busy} onClick={() => void act('detach', account)}>Remove here</Button>}
          {central && account.can_reconnect && <Button size="xs" variant="outline" disabled={busy} onClick={() => provider === 'google' && account.google ? changeGoogleAccountAccess(account.google, '') : void act('reconnect', account)}>{provider === 'google' ? 'Change access' : account.connected ? 'Reconnect' : 'Sign in again'}</Button>}
          {central && account.can_manage && <Button size="xs" variant="ghost" disabled={busy} onClick={() => void act('disconnect', account)}>Disconnect everywhere</Button>}
        </div>

        {account.problem && <p role="alert" className="mt-2 break-words text-xs text-destructive">Not working: {account.problem} {provider === 'slack' && account.can_reconnect && <Button size="xs" variant="outline" className="ml-1" disabled={busy} onClick={() => void act('refresh', account)}>Refresh</Button>}</p>}
        {account.google && <><p className="mt-2 text-xs text-muted-foreground">{googleAccessSummary(account.google)}</p><GooglePermissions account={account.google} /></>}
        {pending && pending.id === account.id && <SlackSignInWait service={provider === 'google' ? 'Google' : 'Slack'} url={pending.url} workspace={account.team_name || pending.workspace} redirectURI={data?.redirect_uri} compact onCancel={() => setPending(null)} onCopyError={setError} />}
      </div>
    })}
    {central && provider === 'google' && data && (data.can_connect || data.accounts.some(account => account.can_reconnect)) && <GoogleAccountConnect initiallyExpanded={data.accounts.length === 0} canConnect={data.can_connect} onChanged={() => { void refresh(); onChanged?.() }} />}
    {pending && !data?.accounts.some(account => account.id === pending.id) && <SlackSignInWait service={provider === 'google' ? 'Google' : 'Slack'} url={pending.url} workspace={pending.workspace} redirectURI={data?.redirect_uri} compact onCancel={() => setPending(null)} onCopyError={setError} />}
    {central && provider === 'slack' && data?.can_connect && !slackAddOpen && <Button variant="outline" size="sm" disabled={busy} onClick={() => setSlackAddOpen(true)}><Plus className="mr-1.5 h-4 w-4" />{hasMineSlack ? 'Connect another Slack' : 'Connect Slack account'}</Button>}
    {central && provider === 'slack' && data?.can_connect && slackAddOpen && <SlackConnectForm hasAccount={hasMineSlack} signInReady={data.sign_in_ready !== false} redirectURI={data.redirect_uri} busy={busy} onCancel={() => setSlackAddOpen(false)} onSubmit={payload => act('connect', undefined, payload)} />}
    {central && provider === 'slack' && data?.sign_in_ready === false && !slackAddOpen && <p className="text-xs text-muted-foreground">{multiUser ? 'The default Slack sign-in app is not set up on this server yet. You can still connect a workspace with its own Slack app above, or ask an administrator.' : 'The default Slack sign-in app is not set up on this device yet. You can connect a workspace with its own Slack app above, or set up the default app in a Project’s Slack settings.'}</p>}
  </div>
}

/** The Google apps this account asks for that Google did not grant (a box unticked on Google's page). */
function googleAppsLeftOut(account: GmailConnection): string[] {
  if (!account.auth?.scopes?.length) return []
  const saved = googleAccessLevels(account)
  const granted = googleGrantedAccess(account.auth.scopes)
  return GOOGLE_ACCESS_SERVICES.filter(service => {
    const want = service.key === 'gmail' ? saved.gmail : saved.levels[service.key] ?? 'off'
    const got = service.key === 'gmail' ? granted.gmail : granted.levels[service.key] ?? 'off'
    return want !== 'off' && got === 'off'
  }).map(service => service.label)
}

function CompactGoogleChips({ account }: { account: GmailConnection }) {
  const [open, setOpen] = useState(false)
  const saved = googleAccessLevels(account)
  const granted = account.auth?.scopes?.length ? googleGrantedAccess(account.auth.scopes) : null
  const enabledServices = GOOGLE_ACCESS_SERVICES.filter(service => {
    const level = service.key === 'gmail' ? saved.gmail : saved.levels[service.key] ?? 'off'
    return level !== 'off'
  })
  return (
    <>
      <div className="mt-2.5 flex flex-wrap items-center gap-1.5 border-t border-border/65 pt-2.5" aria-label="Saved AgentWorks access">
        {enabledServices.length > 0 ? enabledServices.map(service => {
          const level = service.key === 'gmail' ? saved.gmail : saved.levels[service.key] ?? 'off'
          return (
            <span key={service.key} title={`${service.label}: ${googleAccessLabel(service.key, level)}`} className="inline-flex items-center gap-1 rounded-md bg-muted/70 px-1.5 py-0.5 text-[11px] text-foreground/90">
              <ConnectionIcon icon={service.icon} name={service.label} size="xs" />
              <span>{service.label}</span>
              <span className="text-[10px] text-muted-foreground">· {googleAccessShortLabel(service.key, level)}</span>
            </span>
          )
        }) : <span className="text-xs text-muted-foreground">Notifications only</span>}
        <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className="ml-auto inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground">
          Permissions <ChevronDown aria-hidden="true" className={`h-3.5 w-3.5 transition-transform ${open ? 'rotate-180' : ''}`} />
        </button>
      </div>
      {open && (
        <div className="mt-2.5 border-t border-border/65 pt-2.5 text-xs">
          <table className="w-full table-fixed text-left">
            <thead><tr className="text-muted-foreground"><th className="w-[30%] pb-1.5 font-normal">App</th><th className="pb-1.5 pr-2 font-normal">AgentWorks</th><th className="pb-1.5 font-normal">Google</th></tr></thead>
            <tbody>
              {GOOGLE_ACCESS_SERVICES.map(service => {
                const allowed = service.key === 'gmail' ? saved.gmail : saved.levels[service.key] || 'off'
                const actual = granted ? service.key === 'gmail' ? granted.gmail : granted.levels[service.key] || 'off' : null
                const actualLabel = actual === null ? 'Not checked' : service.key === 'gmail' && actual === 'off' && !granted?.gmailSend ? 'No access' : googleAccessLabel(service.key, actual)
                return <tr key={service.key} className="border-t border-border/50"><th className="py-1.5 pr-2 font-normal text-foreground">{service.label}</th><td className="py-1.5 pr-2">{googleAccessLabel(service.key, allowed)}</td><td className="py-1.5 text-muted-foreground">{actualLabel}</td></tr>
              })}
            </tbody>
          </table>
          <p className="mt-1.5 text-muted-foreground">Use Connect another Google account below to update AgentWorks permissions and approve them with Google.</p>
        </div>
      )}
    </>
  )
}

function GooglePermissions({ account }: { account: GmailConnection }) {
  const saved = googleAccessLevels(account)
  const granted = account.auth?.scopes?.length ? googleGrantedAccess(account.auth.scopes) : null
  return <details className="mt-2 text-xs">
    <summary className="cursor-pointer text-muted-foreground">Permissions</summary>
    <table className="mt-2 w-full text-left"><thead><tr><th className="py-1 font-medium">Service</th><th className="py-1 font-medium">Allowed in AgentWorks</th><th className="py-1 font-medium">Granted by Google</th></tr></thead><tbody>
      {GOOGLE_ACCESS_SERVICES.map(service => {
        const allowed = service.key === 'gmail' ? saved.gmail : saved.levels[service.key] || 'off'
        const actual = granted ? service.key === 'gmail' ? granted.gmail : granted.levels[service.key] || 'off' : null
        const actualLabel = actual === null ? 'Not checked yet' : service.key === 'gmail' && actual === 'off' && !granted?.gmailSend ? 'No access' : googleAccessLabel(service.key, actual)
        return <tr key={service.key} className="border-t border-border"><th className="py-2 font-normal">{service.label}</th><td className="py-2">{googleAccessLabel(service.key, allowed)}</td><td className="py-2">{actualLabel}</td></tr>
      })}
    </tbody></table>
    <p className="mt-1 text-muted-foreground">Use Change access under Connect or manage Google accounts to update AgentWorks permissions and approve them with Google.</p>
  </details>
}
