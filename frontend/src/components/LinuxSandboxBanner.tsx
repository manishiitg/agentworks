import { useState } from 'react'
import { AlertTriangle, X } from 'lucide-react'
import { useCapabilitiesStore } from '../stores/useCapabilitiesStore'

const DEFAULT_RELEASES_URL = 'https://github.com/manishiitg/agentworks/releases'

/**
 * Calm one-line top warning shown on personal Linux desktops when ShellWrap is
 * skipped (e.g. AppImage on Ubuntu 23.10+/24.04 where AppArmor restricts user
 * namespaces). Clicking "Install .deb" opens the releases download page
 * directly; dismissing hides the bar for the current app session only (#6274).
 */
export function LinuxSandboxBanner() {
  const sandbox = useCapabilitiesStore(state => state.capabilities?.linux_sandbox)
  const [dismissed, setDismissed] = useState(false)

  if (!sandbox?.reduced || dismissed) return null

  const fixUrl = sandbox.fix_url?.trim() || DEFAULT_RELEASES_URL
  const isAppImage = sandbox.package_kind === 'appimage'

  return (
    <div
      role="status"
      aria-label="Reduced sandbox warning"
      className="flex shrink-0 items-center gap-2 border-b border-[hsl(var(--warning)/0.4)] bg-[hsl(var(--warning)/0.12)] px-3 py-1.5 text-xs text-foreground"
    >
      <AlertTriangle aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-[hsl(var(--warning))]" />
      <span className="min-w-0 flex-1 truncate">
        <strong className="font-semibold">Reduced sandbox</strong>
        {isAppImage ? ' on this Linux AppImage' : ' on this Linux install'} — install the{' '}
        <strong className="font-semibold">.deb</strong> package for full protection.
      </span>
      <a
        href={fixUrl}
        target="_blank"
        rel="noopener noreferrer"
        onClick={event => {
          if (window.electronAPI?.openExternal) {
            event.preventDefault()
            window.electronAPI.openExternal(fixUrl)
          }
        }}
        className="shrink-0 rounded-md border border-[hsl(var(--warning)/0.45)] bg-card px-2.5 py-0.5 text-xs font-medium text-foreground hover:bg-muted"
      >
        Install .deb
      </a>
      <button
        type="button"
        aria-label="Dismiss reduced sandbox warning"
        title="Dismiss for this session"
        onClick={() => setDismissed(true)}
        className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
      >
        <X className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}
