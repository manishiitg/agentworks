import { useState } from 'react'
import { Smartphone } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import type { DirectRemoteDevice, DirectRemoteMethod } from '../../services/api'

const MAC_PWA_TIP_DISMISSED_KEY = 'agentworks:mac-pwa-tip-dismissed-at'
const MAC_PWA_TIP_SNOOZE_MS = 14 * 24 * 60 * 60 * 1000

function isMacPwaTipDismissed(): boolean {
  try {
    const raw = window.localStorage.getItem(MAC_PWA_TIP_DISMISSED_KEY)
    if (!raw) return false
    const ts = Number(raw)
    if (!Number.isFinite(ts)) return false
    return Date.now() - ts < MAC_PWA_TIP_SNOOZE_MS
  } catch {
    return false
  }
}

function dismissMacPwaTip(): void {
  try {
    window.localStorage.setItem(MAC_PWA_TIP_DISMISSED_KEY, String(Date.now()))
  } catch {
    // Ignore storage failures in restricted contexts.
  }
}

export function hasDirectRemotePwaDevice(devices: DirectRemoteDevice[] | undefined): boolean {
  return Boolean(devices?.some(d => d.pwa === true))
}

interface DirectRemotePwaTipProps {
  isOn: boolean
  method: DirectRemoteMethod
  devices: DirectRemoteDevice[]
  tailscaleAvailable?: boolean
  busy?: boolean
  onUseTailscale?: () => void
  onChangeLink?: () => void
}

/**
 * Compact Home Screen app (PWA) guidance shown inside Mac Remote Control surfaces
 * when Remote Control is on and no signed-in device has reported `pwa: true` yet.
 * Disappears automatically once any phone opens AgentWorks from its Home Screen icon.
 */
export function DirectRemotePwaTip({
  isOn,
  method,
  devices,
  tailscaleAvailable = false,
  busy = false,
  onUseTailscale,
  onChangeLink,
}: DirectRemotePwaTipProps) {
  const [dismissed, setDismissed] = useState<boolean>(() => isMacPwaTipDismissed())
  const [showSteps, setShowSteps] = useState(false)

  if (!isOn || dismissed || hasDirectRemotePwaDevice(devices)) {
    return null
  }

  const handleDismiss = () => {
    dismissMacPwaTip()
    setDismissed(true)
  }

  if (method === 'instant') {
    return (
      <div
        role="note"
        data-testid="direct-remote-pwa-tip"
        data-variant="instant"
        className="rounded-xl border border-amber-500/35 bg-amber-500/10 p-2.5 text-xs"
      >
        <div className="flex items-start gap-2.5">
          <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-border bg-card text-amber-600 dark:text-amber-400">
            <Smartphone aria-hidden="true" className="h-3.5 w-3.5" />
          </div>
          <div className="min-w-0 flex-1 space-y-1.5">
            <p className="font-semibold leading-tight text-foreground">
              Want the phone Home Screen app?
            </p>
            <p className="text-[11.5px] leading-snug text-muted-foreground">
              Instant links change when your computer restarts. Switch to{' '}
              <strong className="font-semibold text-foreground">Tailscale</strong> or{' '}
              <strong className="font-semibold text-foreground">Your own domain</strong> so the Home Screen app stays connected and gets push alerts.
            </p>
            <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
              {tailscaleAvailable && onUseTailscale ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  className="h-6 rounded-full border-primary/30 bg-primary/10 px-2.5 text-[11px] text-primary hover:bg-primary/15"
                  onClick={onUseTailscale}
                >
                  Use Tailscale
                </Button>
              ) : onChangeLink ? (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy}
                  className="h-6 rounded-full border-primary/30 bg-primary/10 px-2.5 text-[11px] text-primary hover:bg-primary/15"
                  onClick={onChangeLink}
                >
                  Switch link
                </Button>
              ) : null}
              <button
                type="button"
                onClick={handleDismiss}
                className="px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground hover:text-foreground"
              >
                Not now
              </button>
            </div>
          </div>
        </div>
      </div>
    )
  }

  const subtitle =
    devices.length > 0
      ? 'Your phone is using a regular browser tab. Add AgentWorks to your Home Screen for full-screen chat and push alerts.'
      : "For the best phone experience (full-screen + push alerts), install AgentWorks to your phone's Home Screen after scanning."

  return (
    <div
      role="note"
      data-testid="direct-remote-pwa-tip"
      data-variant="fixed"
      className="space-y-2 rounded-xl border border-primary/30 bg-primary/10 p-2.5 text-xs"
    >
      <div className="flex items-start gap-2.5">
        <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg border border-border bg-card text-primary">
          <Smartphone aria-hidden="true" className="h-3.5 w-3.5" />
        </div>
        <div className="min-w-0 flex-1 space-y-1">
          <p className="font-semibold leading-tight text-foreground">
            Install the Home Screen app on your phone
          </p>
          <p className="text-[11.5px] leading-snug text-muted-foreground">
            {subtitle}
          </p>
          <div className="flex items-center gap-2 pt-0.5">
            <button
              type="button"
              onClick={() => setShowSteps(v => !v)}
              aria-expanded={showSteps}
              className="text-[11.5px] font-semibold text-primary hover:underline"
            >
              {showSteps ? 'Hide steps' : 'How to install ›'}
            </button>
            <button
              type="button"
              onClick={handleDismiss}
              className="ml-auto px-1 text-[11px] font-medium text-muted-foreground hover:text-foreground"
            >
              Hide
            </button>
          </div>
        </div>
      </div>

      {showSteps && (
        <div className="space-y-1 border-t border-border/80 pt-2 text-[11.5px] leading-snug text-muted-foreground">
          <p>
            <strong className="font-semibold text-foreground">iPhone:</strong> Open the link in Safari → tap{' '}
            <strong className="font-semibold text-foreground">Share</strong> →{' '}
            <strong className="font-semibold text-foreground">Add to Home Screen</strong>.
          </p>
          <p>
            <strong className="font-semibold text-foreground">Android:</strong> Open in Chrome → tap{' '}
            <strong className="font-semibold text-foreground">Install app</strong> in the top bar (or menu).
          </p>
          <p>
            Then open AgentWorks from your Home Screen icon and enter the 8-character code once.
          </p>
        </div>
      )}
    </div>
  )
}
