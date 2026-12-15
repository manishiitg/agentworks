import { useEffect, useRef, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { useQueuedMessageControlsStore } from '../../stores/useQueuedMessageControlsStore'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { useSessionSSHMachine } from '../../products/work/chatMachinePlace'
import { MachineAIAccountsModal } from '../../products/work/MachineAITools'
import type { UsageLimitFallbackAccount, UsageLimitRecoveryStatus } from '../../../shared/session/types'
import { TID } from '../../testids'

/** Time left until the limit resets, as "1 h 25 min" or "4 min"; "" once it has passed. */
export function limitCountdown(ms: number): string {
  if (!Number.isFinite(ms) || ms <= 0) return ''
  const minutes = Math.ceil(ms / 60000)
  const hours = Math.floor(minutes / 60)
  return hours > 0 ? `${hours} h ${minutes % 60} min` : `${minutes} min`
}

/** Same current-chat queue projection/actions as the composer; its only timer redraws the countdown. */
export function UsageLimitRecoveryNotice({ sessionId, eventId }: { sessionId: string; eventId: string }) {
  const controls = useQueuedMessageControlsStore(state => state.bySession[sessionId])
  const sshMachine = useSessionSSHMachine(sessionId)
  const [machineAccountsOpen, setMachineAccountsOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [switching, setSwitching] = useState(false)
  const [switchedTo, setSwitchedTo] = useState<string | null>(null)
  const [menuOpen, setMenuOpen] = useState(false)
  const [error, setError] = useState('')
  const [loadedFallbacks, setLoadedFallbacks] = useState<UsageLimitRecoveryStatus | null>(null)
  const fetchedFallbacksRef = useRef<string | null>(null)
  const mountedKeyRef = useRef('')
  const currentKey = `${sessionId}:${eventId}`

  useEffect(() => {
    mountedKeyRef.current = currentKey
    setLoadedFallbacks(null)
    fetchedFallbacksRef.current = null
    return () => { mountedKeyRef.current = '' }
  }, [currentKey])

  const recovery = controls?.recovery
  // Display-only clock for the countdown to the reset; the server's queue timer does the continuing.
  const [now, setNow] = useState(() => Date.now())
  const counting = recovery?.state === 'scheduled' && !!recovery.retry_at
  useEffect(() => {
    if (!counting) return
    const timer = window.setInterval(() => setNow(Date.now()), 30000)
    return () => window.clearInterval(timer)
  }, [counting])
  const hasSwitchInfo = recovery?.can_switch !== undefined || loadedFallbacks?.can_switch !== undefined
  // When a quota error had no reset time (state === 'not_scheduled'), fetch fallback accounts once on mount
  // and keep them locally so routine queue polls (which omit fallbacks=1) never hide the switcher.
  useEffect(() => {
    if (!controls?.loadFallbacks || recovery?.state !== 'not_scheduled' || hasSwitchInfo) return
    if (fetchedFallbacksRef.current === currentKey) return
    fetchedFallbacksRef.current = currentKey
    void controls.loadFallbacks()
      .then(result => {
        if (mountedKeyRef.current === currentKey && result && result.can_switch !== undefined) {
          setLoadedFallbacks(result)
        }
      })
      .catch(() => {
        if (fetchedFallbacksRef.current === currentKey) fetchedFallbacksRef.current = null
      })
  }, [controls, recovery?.state, hasSwitchInfo, currentKey])

  if (!controls) return null // Inspectors do not host the current-chat queue.
  if (recovery?.event_id && recovery.event_id !== eventId) return null

  const reset = recovery?.retry_at ? new Date(recovery.retry_at) : null
  const resetValid = !!reset && Number.isFinite(reset.getTime())
  const resetText = resetValid ? reset.toLocaleString() : ''
  const left = resetValid ? limitCountdown(reset.getTime() - now) : ''
  const message = switchedTo
    ? `Switched to ${switchedTo} — continuing…`
    : recovery?.state === 'scheduled'
      ? left ? `Continues automatically in ${left} (${resetText}).` : `Continues automatically${resetText ? ` at ${resetText}` : ' when the limit resets'}.`
      : recovery?.state === 'started' ? 'Automatic continuation started.'
      : recovery?.state === 'not_scheduled' ? 'No automatic continuation is scheduled.'
      : 'Automatic continuation status is unavailable.'

  const effectiveCanSwitch = recovery?.can_switch !== undefined ? recovery.can_switch : loadedFallbacks?.can_switch
  const fallbacks = (recovery?.can_switch !== undefined ? recovery.fallback_accounts : loadedFallbacks?.fallback_accounts) ?? []
  const primary = fallbacks[0]
  const others = fallbacks.slice(1)
  const showSwitchSection = !switchedTo && recovery?.state !== 'started' && effectiveCanSwitch !== undefined

  const handleSwitch = async (account: UsageLimitFallbackAccount) => {
    if (!controls.switchAndContinue || switching) return
    setSwitching(true)
    setMenuOpen(false)
    setError('')
    try {
      await controls.switchAndContinue(account)
      setSwitchedTo(account.display_name)
    } catch (cause) {
      setError(cause instanceof Error && cause.message ? cause.message : 'Could not switch to that account. Try another account or open AI accounts.')
    } finally {
      setSwitching(false)
    }
  }

  return <div data-testid={TID.LIMIT_RECOVERY_NOTICE} className="mt-2 space-y-2 text-xs text-muted-foreground">
    <div className="flex flex-wrap items-center gap-2">
      <span role="status">{message}</span>
      {!switchedTo && recovery?.state === 'scheduled' && recovery.can_cancel && controls.cancelRecovery && <button type="button" disabled={busy || switching} className="underline disabled:opacity-50" onClick={async () => {
        setBusy(true); setError('')
        try { await controls.cancelRecovery?.() } catch { setError('Could not cancel automatic continuation. Refresh its status and try again.') }
        finally { setBusy(false) }
      }}>{busy ? 'Cancelling…' : 'Cancel auto-resume'}</button>}
    </div>

    {showSwitchSection && effectiveCanSwitch && controls.switchAndContinue && (
      <div className="flex flex-wrap items-center gap-2 border-t border-destructive/20 pt-2">
        {primary ? <>
          <button
            type="button"
            data-testid={TID.LIMIT_RECOVERY_CONTINUE}
            data-account-id={primary.connection_id}
            disabled={switching || busy}
            onClick={() => void handleSwitch(primary)}
            className="inline-flex max-w-full items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
          >
            {primary.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: primary.accent_color }} aria-hidden="true" />}
            <span className="truncate">{switching ? 'Switching & continuing…' : `Continue on ${primary.display_name}`}</span>
            {!switching && primary.quota_summary && <span className="shrink-0 opacity-80 tabular-nums">· {primary.quota_summary}</span>}
          </button>

          {others.length > 0 && <div className="relative">
            <button
              type="button"
              data-testid={TID.LIMIT_RECOVERY_OTHER}
              disabled={switching || busy}
              aria-expanded={menuOpen}
              onClick={() => setMenuOpen(open => !open)}
              className="inline-flex items-center gap-1 rounded-md border border-border bg-card px-2 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
            >
              Other account
              <ChevronDown className="h-3 w-3" aria-hidden="true" />
            </button>
            {menuOpen && <div role="menu" className="absolute left-0 top-full z-30 mt-1 min-w-[230px] max-w-[300px] rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-md">
              {others.map(account => <button
                key={`${account.engine}:${account.connection_id}`}
                type="button"
                role="menuitem"
                onClick={() => void handleSwitch(account)}
                className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs hover:bg-muted"
              >
                {account.accent_color && <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: account.accent_color }} aria-hidden="true" />}
                <span className="min-w-0 flex-1 truncate font-medium">{account.display_name}</span>
                {account.quota_summary && <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">{account.quota_summary}</span>}
              </button>)}
            </div>}
          </div>}

          {!primary.same_provider && <span className="text-[11px] text-muted-foreground">Switches CLI; recent context carries over.</span>}
        </> : <>
          <span>No other ready account right now.</span>
          <button
            type="button"
            onClick={() => { if (sshMachine) setMachineAccountsOpen(true); else openWorkspaceSettings('providers') }}
            className="rounded border border-border px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
          >
            {sshMachine ? `AI accounts on ${sshMachine.name}` : 'Open AI accounts'}
          </button>
        </>}
      </div>
    )}

    {showSwitchSection && effectiveCanSwitch === false && recovery?.state === 'scheduled' && (
      <div className="border-t border-destructive/20 pt-1.5 text-[11px] text-muted-foreground">
        Only this chat&apos;s owner can switch its account. Wait for the reset or ask the owner to switch accounts.
      </div>
    )}

    {error && <div role="alert" className="flex flex-wrap items-center gap-2 text-destructive">
      <span>{error}</span>
      <button type="button" onClick={() => { if (sshMachine) setMachineAccountsOpen(true); else openWorkspaceSettings('providers') }} className="underline">
        {sshMachine ? `AI accounts on ${sshMachine.name}` : 'Open AI accounts'}
      </button>
    </div>}
    {machineAccountsOpen && sshMachine && (
      <MachineAIAccountsModal
        server={sshMachine}
        onClose={() => setMachineAccountsOpen(false)}
        onChanged={() => window.dispatchEvent(new Event('provider-connections-changed'))}
      />
    )}
  </div>
}
