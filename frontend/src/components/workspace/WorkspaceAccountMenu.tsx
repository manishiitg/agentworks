import { AccountAvatar } from '../ui/AccountAvatar'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { openSubscriptionLimits } from '../../utils/subscriptionLimitsNavigation'
import { connectedLocations, useConnectedWorkPolling, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import AppearanceControl from './AppearanceControl'
import ExperienceModeControl from './ExperienceModeControl'
import { GetApp } from './GetApp'
import { AlertCircle, Download, RotateCw, Settings, Smartphone } from 'lucide-react'
import { ProductSettingsMenu } from './ProductSettingsMenu'
import { MacRemoteControlSidebarButton } from './MacRemoteControlSidebarButton'
import { isLocalDeployment } from '../../products/productSurfaceConfig'
import NotificationsControl from '../topbar/NotificationsControl'
import AccountControl from '../topbar/AccountControl'
import { useAuthStore } from '../../stores/useAuthStore'
import { accountSignInLabel, useAccountSignInNeeded } from '../providers/AccountSignInBadge'
import {
  openUpdateReleaseNotes,
  restartDesktopToInstall,
  startDesktopUpdateDownload,
  useAppUpdateBridge,
  useAppUpdateStore,
} from '../../stores/useAppUpdateStore'
import { reloadWebApp } from '../UpdateAvailableBar'
import { TID } from '../../testids'

/** Persistent account administration with existing permission gates. */
export function WorkspaceAccountMenu() {
  const user = useAuthStore(state => state.user)
  const multiUser = useAuthStore(state => state.isMultiUserMode)
  const connections = useConnectedWorkStore(connectedLocations)
  const activeWorkspaceId = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const profiles = useWorkspaceConnectionStore(state => state.profiles)
  useConnectedWorkPolling()
  useAppUpdateBridge()
  const signInNeeded = useAccountSignInNeeded(Boolean(user))
  const updateSource = useAppUpdateStore(state => state.source)
  const updateStatus = useAppUpdateStore(state => state.status)
  const updateVersion = useAppUpdateStore(state => state.version)
  const updatePercent = useAppUpdateStore(state => state.percent)
  const updateReleaseUrl = useAppUpdateStore(state => state.releaseUrl)
  const updateMessage = useAppUpdateStore(state => state.message)
  if (!user) return null
  const name = multiUser ? user.username || user.email || 'Your account' : 'Local account'
  // Use the login returned for this exact connection, never a provider account.
  // A local window can have several saved networks; show the first plus a count.
  const networks = connections.filter(connection => connection.id !== 'local')
  const connection = activeWorkspaceId === 'local' ? networks[0] : networks.find(item => item.id === activeWorkspaceId)
  const networkName = connection?.name || (activeWorkspaceId !== 'local' ? profiles.find(profile => profile.id === activeWorkspaceId)?.name : '')
  const loginName = connection?.user?.username || connection?.user?.email || name
  const networkCount = activeWorkspaceId === 'local' && networks.length > 1 ? ` +${networks.length - 1}` : ''
  const label = networkName ? `${loginName} · ${networkName}${networkCount}` : name
  const signInLabel = accountSignInLabel(signInNeeded)

  const hasUpdate = updateSource !== null && updateStatus !== 'idle'
  const downloadPct = Math.round(Math.min(1, Math.max(0, updatePercent ?? 0)) * 100)
  const versionSuffix = updateVersion ? ` · v${updateVersion}` : ''
  const updatePillText =
    updateStatus === 'downloading'
      ? `${downloadPct}%`
      : updateStatus === 'ready'
        ? (updateSource === 'web' ? 'Reload' : 'Restart')
        : updateStatus === 'error'
          ? 'Retry'
          : 'Update'
  const updateAttention = !hasUpdate
    ? ''
    : updateStatus === 'downloading'
      ? `Downloading update${updateVersion ? ` v${updateVersion}` : ''} (${downloadPct}%)`
      : updateStatus === 'ready'
        ? (updateSource === 'web' ? 'Update ready to reload' : `Update ready to install${updateVersion ? ` (v${updateVersion})` : ''}`)
        : updateStatus === 'error'
          ? 'Update download failed'
          : `Update available${updateVersion ? ` (v${updateVersion})` : ''}`
  const attention = [signInLabel, updateAttention].filter(Boolean).join(' · ') || undefined
  const attentionTone: 'destructive' | 'primary' = signInNeeded > 0 || updateStatus === 'error' ? 'destructive' : 'primary'

  const trigger = <>
    <AccountAvatar name={loginName} accountID={connection?.user?.id || user.id} connection={connection?.id} className="h-5 w-5 text-[10px]" />
    <span className="min-w-0 flex-1 truncate text-left text-xs font-medium text-foreground" title={label}>{label}</span>
    {hasUpdate && (
      <span
        data-testid={TID.SIDEBAR_UPDATE_PILL}
        data-status={updateStatus}
        data-source={updateSource ?? undefined}
        aria-hidden="true"
        className={`inline-flex h-[18px] shrink-0 items-center rounded-full px-1.5 text-[10px] font-semibold leading-none ${
          updateStatus === 'ready'
            ? 'bg-primary text-primary-foreground'
            : updateStatus === 'error'
              ? 'border border-destructive/35 bg-destructive/10 text-destructive'
              : 'border border-primary/35 bg-primary/15 text-primary'
        }`}
      >
        {updatePillText}
      </span>
    )}
    {signInNeeded > 0 && <span data-account-sign-in-dot className="inline-flex h-4 min-w-4 shrink-0 items-center justify-center rounded-full bg-destructive px-1 text-[10px] font-semibold text-destructive-foreground" aria-hidden="true">{signInNeeded}</span>}
  </>

  const updateMenuRow = !hasUpdate ? null : updateStatus === 'available' ? (
    <div
      data-testid={TID.SIDEBAR_UPDATE_ROW}
      data-status="available"
      data-source={updateSource ?? undefined}
      className="rounded-lg border border-primary/30 bg-primary/10 px-2.5 py-2 text-primary"
    >
      <button
        type="button"
        role="menuitem"
        onClick={startDesktopUpdateDownload}
        className="flex w-full items-start gap-2 rounded text-left text-xs font-medium text-primary hover:opacity-90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <Download className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span className="min-w-0 flex-1">
          <span className="block truncate font-semibold">{`Update available${versionSuffix}`}</span>
          <span className="mt-0.5 block text-[11px] font-normal opacity-85">Click to download in background</span>
        </span>
      </button>
      {updateReleaseUrl && (
        <button
          type="button"
          onClick={openUpdateReleaseNotes}
          className="mt-1 pl-[22px] text-[11px] underline opacity-85 hover:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          What’s new
        </button>
      )}
    </div>
  ) : updateStatus === 'downloading' ? (
    <div
      data-testid={TID.SIDEBAR_UPDATE_ROW}
      data-status="downloading"
      data-source={updateSource ?? undefined}
      role="status"
      className="rounded-lg border border-primary/30 bg-primary/10 px-2.5 py-2 text-primary"
    >
      <div className="flex items-center gap-2 text-xs font-semibold">
        <Download className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate">{`Downloading${updateVersion ? ` v${updateVersion}` : ''} · ${downloadPct}%`}</span>
      </div>
      <div className="mt-1.5 pl-[22px]">
        <div className="h-1 w-full overflow-hidden rounded-full bg-primary/20">
          <div className="h-full rounded-full bg-primary transition-[width] duration-200" style={{ width: `${downloadPct}%` }} />
        </div>
        <span className="mt-1 block text-[11px] opacity-85">You can keep working</span>
      </div>
    </div>
  ) : updateStatus === 'ready' ? (
    <button
      type="button"
      role="menuitem"
      data-testid={TID.SIDEBAR_UPDATE_ROW}
      data-status="ready"
      data-source={updateSource ?? undefined}
      onClick={updateSource === 'web' ? () => reloadWebApp('tap') : restartDesktopToInstall}
      className="flex w-full items-start gap-2 rounded-lg bg-primary px-2.5 py-2 text-left text-xs font-medium text-primary-foreground hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      <RotateCw className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 flex-1">
        <span className="block truncate font-semibold">
          {updateSource === 'web' ? 'Update ready · Reload' : `Restart to update${versionSuffix}`}
        </span>
        <span className="mt-0.5 block text-[11px] font-normal opacity-90">
          {updateSource === 'web' ? 'Refreshes this tab and keeps any unsent draft' : 'Takes a few seconds and reopens the app'}
        </span>
      </span>
    </button>
  ) : (
    <button
      type="button"
      role="menuitem"
      data-testid={TID.SIDEBAR_UPDATE_ROW}
      data-status="error"
      data-source={updateSource ?? undefined}
      onClick={startDesktopUpdateDownload}
      className="flex w-full items-start gap-2 rounded-lg border border-destructive/30 bg-destructive/5 px-2.5 py-2 text-left text-xs font-medium text-destructive hover:bg-destructive/10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden="true" />
      <span className="min-w-0 flex-1">
        <span className="block truncate font-semibold">Update failed · Retry</span>
        <span className="mt-0.5 block truncate text-[11px] font-normal opacity-85">
          {updateMessage || 'Click to try downloading again'}
        </span>
      </span>
    </button>
  )

  return <ProductSettingsMenu accountTrigger={trigger} trailingTrigger={isLocalDeployment() ? <MacRemoteControlSidebarButton /> : undefined} attention={attention} attentionTone={attentionTone}>
    <AccountControl menuOnly accountLabel={label} hideVersion>
      {updateMenuRow}
      {signInNeeded > 0 && <button type="button" role="menuitem" data-product-navigation-action onClick={openSubscriptionLimits} className="rounded-lg border border-destructive/30 bg-destructive/5 font-medium text-destructive hover:bg-destructive/10"><AlertCircle className="h-4 w-4 shrink-0" aria-hidden="true" /><span className="min-w-0 flex-1 truncate">{signInLabel}</span></button>}
      {isLocalDeployment() && <button type="button" role="menuitem" data-product-navigation-action onClick={() => openWorkspaceSettings('connections', 'remote')}><Smartphone className="h-4 w-4" aria-hidden="true" /><span>Remote Control</span></button>}
      <button type="button" role="menuitem" data-product-navigation-action onClick={() => openWorkspaceSettings('connections')}><Settings className="h-4 w-4" aria-hidden="true" /><span>Settings</span></button>
      <GetApp />
      <NotificationsControl />
      <ExperienceModeControl compact />
      <AppearanceControl compact />
    </AccountControl>
  </ProductSettingsMenu>
}
