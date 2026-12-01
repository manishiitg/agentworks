import { useProductSettingsMenu } from '../workspace/ProductSettingsMenu'
import { ProductNavigationDescription, ProductNavigationLabel, useProductNavigationSidebar } from '../workspace/ProductTopBar'
import { Bell, BellOff } from 'lucide-react'
import { useEffect, useState } from 'react'
import { loadNotifySettings, notifyDeviceId, notifyDevicesChangedEvent } from '../../services/notifications'
import { useNotificationSoundPrefs } from '../../utils/sound'
import { Tooltip, TooltipContent, TooltipTrigger } from '../ui/tooltip'
import { useAuthStore } from '../../stores/useAuthStore'
import { useAppStore } from '../../stores/useAppStore'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'

/** Account menu entry for Settings › Notifications, for every signed-in person (owner, 5 Nov). */
export default function NotificationsControl() {
  const sidebar = useProductNavigationSidebar()
  const inSettings = useProductSettingsMenu()
  const user = useAuthStore(state => state.user)
  const adminPage = useAppStore(state => state.adminPage)
  const active = adminPage === 'notifications' || (adminPage === 'connections' && new URLSearchParams(window.location.search).get('section') === 'notifications')
  const [osEnabled, setOsEnabled] = useState<boolean | null>(null)
  const [soundPrefs] = useNotificationSoundPrefs()
  useEffect(() => {
    if (!user) return
    let disposed = false
    let request = 0
    const refresh = () => {
      const current = ++request
      loadNotifySettings().then(settings => {
        if (!disposed && current === request) setOsEnabled(settings.devices.some(device => device.id === notifyDeviceId()))
      }).catch(() => { if (!disposed && current === request) setOsEnabled(null) })
    }
    setOsEnabled(null)
    refresh()
    window.addEventListener(notifyDevicesChangedEvent, refresh)
    window.addEventListener('focus', refresh)
    return () => {
      disposed = true
      window.removeEventListener(notifyDevicesChangedEvent, refresh)
      window.removeEventListener('focus', refresh)
    }
  }, [user?.id])
  const computer = typeof window === 'undefined' || !window.matchMedia?.('(pointer: coarse)').matches
  const soundActive = computer && soundPrefs.enabled && soundPrefs.style !== 'off'
  const anyActive = osEnabled === true || soundActive
  const status = osEnabled === true ? 'On' : soundActive ? 'Sound' : osEnabled === false ? 'Off' : ''
  const Icon = osEnabled === false && !soundActive ? BellOff : Bell
  const statusDetail = status === 'Sound' ? 'Alert sounds on' : status ? `${status} on this device` : ''
  if (!user) return null
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          role={inSettings ? 'menuitem' : undefined}
          data-product-navigation-action
          onClick={() => openWorkspaceSettings('connections', 'notifications')}
          aria-label={`Notifications${statusDetail ? ` · ${statusDetail}` : ''}`}
          aria-pressed={active}
          className={`relative rounded-md p-1.5 transition-colors ${active ? 'bg-primary/10 text-primary' : inSettings ? 'text-foreground hover:bg-muted' : 'text-muted-foreground hover:bg-muted hover:text-foreground'}`}
        >
          <Icon className={`h-4 w-4 shrink-0 ${anyActive ? 'text-foreground' : 'text-muted-foreground'}`} aria-hidden="true" />
          <ProductNavigationLabel>Notifications</ProductNavigationLabel>
          {status && <span className="ml-auto text-[11px] font-normal text-muted-foreground">{status}</span>}
          <ProductNavigationDescription>When an agent needs you</ProductNavigationDescription>
        </button>
      </TooltipTrigger>
      <TooltipContent side={sidebar ? 'right' : 'bottom'}>Notifications{statusDetail ? ` · ${statusDetail}` : ''}</TooltipContent>
    </Tooltip>
  )
}
