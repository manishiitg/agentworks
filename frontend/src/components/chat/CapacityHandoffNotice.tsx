import { useEffect, useRef, useState } from 'react'
import { ChevronDown } from 'lucide-react'
import { useQueuedMessageControlsStore } from '../../stores/useQueuedMessageControlsStore'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { useSessionSSHMachine } from '../../products/work/chatMachinePlace'
import { MachineAIAccountsModal } from '../../products/work/MachineAITools'
import type { UsageLimitFallbackAccount, UsageLimitRecoveryStatus } from '../../../shared/session/types'

/**
 * #6125: the model (not the account) is at capacity. Offer the server's choices — another model on the
 * same account, another account, then another app — and switch only when the person clicks. The switch
 * changes the chat's model and stays (the owner chose the simple version). Wait just closes the choices.
 */
export function CapacityHandoffNotice({ sessionId, eventId }: { sessionId: string; eventId: string }) {
  const controls = useQueuedMessageControlsStore(state => state.bySession[sessionId])
  const sshMachine = useSessionSSHMachine(sessionId)
  const [machineAccountsOpen, setMachineAccountsOpen] = useState(false)
  const [choices, setChoices] = useState<UsageLimitRecoveryStatus | null>(null)
  const [switching, setSwitching] = useState(false)
  const [switchedTo, setSwitchedTo] = useState<string | null>(null)
  const [waited, setWaited] = useState(false)
  const [menuOpen, setMenuOpen] = useState(false)
  const [error, setError] = useState('')
  const loadedRef = useRef<string | null>(null)

  useEffect(() => {
    if (!controls?.loadCapacityChoices || loadedRef.current === eventId) return
    loadedRef.current = eventId
    void controls.loadCapacityChoices().then(setChoices).catch(() => setChoices({ state: 'unavailable', can_cancel: false }))
  }, [controls, eventId])

  if (!controls || waited) return null // Inspectors do not host the current-chat queue.

  const handleSwitch = async (account: UsageLimitFallbackAccount) => {
    if (!controls.switchAndContinue || switching) return
    setSwitching(true)
    setMenuOpen(false)
    setError('')
    try {
      await controls.switchAndContinue(account, 'model_capacity')
      setSwitchedTo(account.display_name)
    } catch (cause) {
      setError(cause instanceof Error && cause.message ? cause.message : 'Could not switch. Try another choice or open AI accounts.')
    } finally {
      setSwitching(false)
    }
  }

  if (switchedTo) {
    return <div data-testid="capacity-handoff" className="mt-2 text-xs text-muted-foreground" role="status">
      Chat now runs on {switchedTo}. Change it any time from Runs on.
    </div>
  }
  if (!choices || choices.can_switch === undefined) return null
  if (choices.can_switch === false) {
    return <div data-testid="capacity-handoff" className="mt-2 text-[11px] text-muted-foreground">
      Only this chat&apos;s owner can move it to another model or account.
    </div>
  }

  const accounts = choices.fallback_accounts ?? []
  const primary = accounts[0]
  const others = accounts.slice(1)
  return <div data-testid="capacity-handoff" className="mt-2 space-y-2 text-xs text-muted-foreground">
    <div className="flex flex-wrap items-center gap-2 border-t border-destructive/20 pt-2">
      {primary ? <>
        <button
          type="button"
          data-testid="capacity-handoff-continue"
          disabled={switching}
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
            data-testid="capacity-handoff-other"
            disabled={switching}
            aria-expanded={menuOpen}
            onClick={() => setMenuOpen(open => !open)}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-card px-2 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
          >
            Other choice
            <ChevronDown className="h-3 w-3" aria-hidden="true" />
          </button>
          {menuOpen && <div role="menu" className="absolute left-0 top-full z-30 mt-1 min-w-[230px] max-w-[300px] rounded-lg border border-border bg-popover p-1 text-popover-foreground shadow-md">
            {others.map(account => <button
              key={`${account.engine}:${account.connection_id}:${account.model_id ?? ''}`}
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
      </> : <>
        <span>No other ready model or account right now.</span>
        <button type="button" onClick={() => { if (sshMachine) setMachineAccountsOpen(true); else openWorkspaceSettings('providers') }} className="rounded border border-border px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted">
          {sshMachine ? `AI accounts on ${sshMachine.name}` : 'Add an AI account'}
        </button>
      </>}
      <button type="button" data-testid="capacity-handoff-wait" disabled={switching} onClick={() => setWaited(true)} className="underline disabled:opacity-50">Wait</button>
      {primary && <span className="w-full text-[11px]">The chat switches to what you pick and stays there.</span>}
    </div>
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
