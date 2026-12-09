import { useState } from 'react'
import { Check, Copy, Loader2, RefreshCw, ShieldAlert, ShieldCheck } from 'lucide-react'
import { recheckSSHSandbox, type SSHSandboxStatus } from '../../services/desktopConnections'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

function notifySandboxUpdated() {
  void useConnectedWorkStore.getState().refresh(true)
  window.dispatchEvent(new Event('provider-connections-changed'))
}

function reducedExplanation(machineName: string, reason: string): string {
  if (reason === 'failed') {
    return `Agents on ${machineName} work now with file limits only. Installing the Ubuntu command-sandbox rule failed automatically. Run this once on ${machineName} to turn on full sandboxing:`
  }
  return `Agents on ${machineName} work now with file limits only. This account couldn't install the Ubuntu command-sandbox rule automatically (no passwordless sudo). Run this once on ${machineName} to turn on full sandboxing:`
}

/** Compact pill badge rendered next to an SSH machine's name on Settings rows (#6557). */
export function SSHSandboxBadge({ sandbox }: { sandbox: SSHSandboxStatus }) {
  const isFull = sandbox.level === 'full'
  return (
    <span
      data-testid="ssh-sandbox-badge"
      className={isFull
        ? 'inline-flex items-center gap-1 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300'
        : 'inline-flex items-center gap-1 rounded-full border border-amber-500/35 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300'}
    >
      {isFull ? <ShieldCheck className="h-3 w-3 shrink-0" /> : <ShieldAlert className="h-3 w-3 shrink-0" />}
      {isFull ? 'Full sandbox' : 'Reduced sandbox'}
    </span>
  )
}

function CopyableFixCommand({ machineName, command }: { machineName: string; command: string }) {
  const [copied, setCopied] = useState(false)
  const copy = async () => {
    try {
      await navigator.clipboard?.writeText(command)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } catch {
      setCopied(false)
    }
  }
  return (
    <div className="mt-2 overflow-hidden rounded-lg border border-border bg-muted/60">
      <div className="flex items-center justify-between border-b border-border px-2.5 py-1 text-[11px] text-muted-foreground">
        <span>Run once on {machineName}</span>
        <button
          type="button"
          onClick={() => void copy()}
          className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
        >
          {copied ? <Check className="h-3 w-3 text-emerald-600 dark:text-emerald-400" /> : <Copy className="h-3 w-3" />}
          {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      <pre className="m-0 overflow-x-auto whitespace-pre-wrap break-all px-2.5 py-2 font-mono text-[11px] text-foreground">{command}</pre>
    </div>
  )
}

/** Sandbox step card shown in ConnectSSHModal after setup completes (#6557). */
export function SSHSandboxSetupCard({
  connectionId,
  machineName,
  sandbox,
  onUpdated,
}: {
  connectionId: string
  machineName: string
  sandbox: SSHSandboxStatus
  onUpdated: (next: SSHSandboxStatus) => void
}) {
  const [recheckState, setRecheckState] = useState<'idle' | 'loading' | 'still_reduced' | 'upgraded' | 'error'>('idle')
  const [errorMsg, setErrorMsg] = useState('')
  const isFull = sandbox.level === 'full'

  const runRecheck = async () => {
    setRecheckState('loading')
    setErrorMsg('')
    try {
      const res = await recheckSSHSandbox(connectionId)
      onUpdated(res.sandbox)
      if (res.sandbox.level === 'full') {
        setRecheckState('upgraded')
        notifySandboxUpdated()
      } else {
        setRecheckState('still_reduced')
      }
    } catch (cause) {
      setRecheckState('error')
      setErrorMsg(cause instanceof Error ? cause.message : `Couldn't reach ${machineName} to check. Make sure it's online and try Re-check again.`)
    }
  }

  return (
    <div
      data-testid="ssh-sandbox-step"
      className={isFull
        ? 'flex items-start gap-2.5 rounded-lg border border-emerald-500/30 bg-emerald-500/5 px-3 py-2.5 text-sm'
        : 'flex items-start gap-2.5 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2.5 text-sm'}
    >
      <span className="mt-0.5 shrink-0">
        {isFull
          ? <ShieldCheck className="h-4 w-4 text-emerald-600 dark:text-emerald-400" />
          : <ShieldAlert className="h-4 w-4 text-amber-600 dark:text-amber-400" />}
      </span>
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <p className="font-medium text-foreground">{isFull ? 'Full sandbox' : 'Reduced sandbox'}</p>
          <span
            className={isFull
              ? 'rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300'
              : 'rounded-full border border-amber-500/35 bg-amber-500/10 px-2 py-0.5 text-[11px] font-medium text-amber-700 dark:text-amber-300'}
          >
            {isFull ? 'Commands + files' : 'File limits only'}
          </span>
        </div>
        {isFull ? (
          <p className="mt-1 text-xs text-muted-foreground">
            {recheckState === 'upgraded'
              ? `System sandbox rule verified on ${machineName}. Commands and files are now fully sandboxed.`
              : `System sandbox rule is active on ${machineName}. Agents run with full command and file sandboxing.`}
          </p>
        ) : (
          <>
            <p className="mt-1 text-xs text-muted-foreground">{reducedExplanation(machineName, sandbox.reason)}</p>
            {sandbox.fix_command && <CopyableFixCommand machineName={machineName} command={sandbox.fix_command} />}
            <div className="mt-2 flex flex-wrap items-center gap-2">
              <button
                type="button"
                disabled={recheckState === 'loading'}
                onClick={() => void runRecheck()}
                className="inline-flex items-center gap-1.5 rounded-md border border-amber-500/40 bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
              >
                {recheckState === 'loading' ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
                {recheckState === 'loading' ? 'Checking…' : 'Re-check'}
              </button>
            </div>
            {recheckState === 'still_reduced' && (
              <p role="status" className="mt-1.5 text-xs text-amber-700 dark:text-amber-300">
                Still reduced — the rule isn&apos;t installed on {machineName} yet. Run the command above, then click Re-check.
              </p>
            )}
            {recheckState === 'error' && (
              <p role="alert" className="mt-1.5 text-xs text-destructive">{errorMsg}</p>
            )}
          </>
        )}
      </div>
    </div>
  )
}

/** Expandable sandbox fix drawer shown under a Reduced sandbox SSH row on Settings (#6557). */
export function SSHSandboxFixDrawer({
  connectionId,
  machineName,
  online,
  sandbox,
  onUpdated,
}: {
  connectionId: string
  machineName: string
  online: boolean
  sandbox: SSHSandboxStatus
  onUpdated: (next: SSHSandboxStatus) => void
}) {
  const [recheckState, setRecheckState] = useState<'idle' | 'loading' | 'still_reduced' | 'error'>('idle')
  const [errorMsg, setErrorMsg] = useState('')

  const runRecheck = async () => {
    if (!online) return
    setRecheckState('loading')
    setErrorMsg('')
    try {
      const res = await recheckSSHSandbox(connectionId)
      onUpdated(res.sandbox)
      if (res.sandbox.level === 'full') {
        setRecheckState('idle')
        notifySandboxUpdated()
      } else {
        setRecheckState('still_reduced')
      }
    } catch (cause) {
      setRecheckState('error')
      setErrorMsg(cause instanceof Error ? cause.message : `Re-check failed: couldn't reach ${machineName}.`)
    }
  }

  return (
    <div data-testid="ssh-sandbox-drawer" className="mt-3 border-t border-border pt-3 text-xs">
      <p className="text-muted-foreground">
        {sandbox.reason === 'failed'
          ? <>This machine runs with file limits only because installing the Ubuntu command-sandbox rule failed automatically. Run this once on <strong className="font-medium text-foreground">{machineName}</strong>:</>
          : <>This machine runs with file limits only because the Ubuntu command-sandbox rule couldn&apos;t be installed without passwordless sudo. Run this once on <strong className="font-medium text-foreground">{machineName}</strong>:</>}
      </p>
      {sandbox.fix_command && <CopyableFixCommand machineName={machineName} command={sandbox.fix_command} />}
      <div className="mt-2.5 flex flex-wrap items-center gap-2">
        <button
          type="button"
          disabled={recheckState === 'loading' || !online}
          onClick={() => void runRecheck()}
          className="inline-flex items-center gap-1.5 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
        >
          {recheckState === 'loading' ? <Loader2 className="h-3 w-3 animate-spin" /> : <RefreshCw className="h-3 w-3" />}
          {recheckState === 'loading' ? 'Checking…' : 'Re-check'}
        </button>
        {!online && (
          <span className="text-amber-700 dark:text-amber-300">
            Can&apos;t re-check while {machineName} is offline. Reconnect it first.
          </span>
        )}
      </div>
      {recheckState === 'still_reduced' && (
        <p role="status" className="mt-2 text-amber-700 dark:text-amber-300">
          Still reduced — rule not found on {machineName} yet. Run the command above, then re-check.
        </p>
      )}
      {recheckState === 'error' && (
        <p role="alert" className="mt-2 text-destructive">{errorMsg}</p>
      )}
    </div>
  )
}
