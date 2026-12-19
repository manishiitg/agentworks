import { useEffect, useState, type ReactNode } from 'react'
import { X } from 'lucide-react'
import { buildShareDestinations, type CrewSharePlace } from './sharePlaces'
import { teamChanged } from './teamApi'

// The clock is presentation only. Re-read server access at the deadline; never
// write "Off" on a timer (someone may have extended the session elsewhere).
export function useShareTime(expires?: string) {
  const end = Date.parse(expires || '')
  const [now, tick] = useState(Date.now)
  useEffect(() => {
    if (!Number.isFinite(end)) return
    let timer: ReturnType<typeof setTimeout>
    function update() {
      const at = Date.now()
      tick(at)
      if (end <= at) { teamChanged(); return }
      timer = setTimeout(update, Math.min(15000, end - at))
    }
    update()
    return () => clearTimeout(timer)
  }, [end])
  return !Number.isFinite(end) ? '' : end <= now ? 'Checking expiry…' : Math.ceil((end - now) / 60000) + 'm left'
}

export function placeSummary(places: CrewSharePlace[] = []) {
  return buildShareDestinations(places).flatMap(d => {
    if (d.kind === 'google') return d.services.some(s => s.enabled) ? [d.title] : []
    return d.kind === 'place' && d.id !== 'mcp' && d.place.enabled ? [d.title] : []
  })
}

const SHARE_TABS = ['People', 'Slack & apps', 'Permissions'] as const
export type ShareTab = (typeof SHARE_TABS)[number]

export function UnifiedShare({ people, apps, permissions, ask, preference, close }: {
  /** Gets the tab switch, so who can use the agent can point to the other tabs. */
  people: (open: (tab: ShareTab) => void) => ReactNode
  apps: ReactNode
  permissions: ReactNode
  /** Telling the agent in words, under every tab. */
  ask?: (tab: ShareTab) => ReactNode
  preference?: string
  close: () => void
}) {
  const [tab, select] = useState<ShareTab>(() => {
    try {
      const last = preference && localStorage.getItem(preference)
      if (last === 'Permissions' || (last === 'Slack & apps' && apps)) return last
    } catch { /* optional */ }
    return 'People'
  })
  const open = (name: ShareTab) => {
    select(name)
    try { if (preference) localStorage.setItem(preference, name) } catch { /* optional */ }
  }
  return (
    <div className="flex min-h-0 flex-col text-xs [container-type:inline-size] [overflow-wrap:anywhere]">
      <div className="mb-3 flex shrink-0 items-center gap-4 border-b border-border">
        <div role="group" aria-label="Share options" className="flex gap-4">
          {SHARE_TABS.map(name => (
            <button
              key={name}
              type="button"
              aria-pressed={tab === name}
              className="border-b-2 border-transparent px-1 pb-2 text-sm font-medium text-muted-foreground aria-pressed:border-primary aria-pressed:text-foreground"
              onClick={() => open(name)}
            >
              {name}
            </button>
          ))}
        </div>
        <button
          type="button"
          className="mb-2 ml-auto rounded p-1 hover:bg-muted"
          aria-label="Close Share"
          onClick={close}
        >
          <X size={16} />
        </button>
      </div>
      <div hidden={tab !== 'People'} className="min-h-0 overflow-y-auto overscroll-contain">
        {people(open)}
      </div>
      <div hidden={tab !== 'Slack & apps'} className="min-h-0 overflow-y-auto overscroll-contain">
        <p className="mb-3 text-muted-foreground">
          Connect Slack or another app so this agent can watch or reply there. Nobody there can see this chat.
        </p>
        {apps || <p>No apps to connect yet.</p>}
      </div>
      <div hidden={tab !== 'Permissions'} className="min-h-0 overflow-y-auto overscroll-contain">
        {permissions}
      </div>
      {ask?.(tab)}
    </div>
  )
}
