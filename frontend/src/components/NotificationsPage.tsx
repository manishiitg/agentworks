import { useEffect, useState } from 'react'
import { Bell, Laptop, Smartphone, Volume2 } from 'lucide-react'
import { WorkspacePageHeader } from './workspace/WorkspacePageHeader'
import { SettingsEmpty } from './ui/SettingsCard'
import { ToggleRow } from './ui/ToggleRow'
import { useChatStore } from '../stores'
import {
  playAlertSound,
  useNotificationSoundPrefs,
  type NotificationSoundEvent,
  type NotificationSoundStyle,
  type NotificationSoundVolume,
} from '../utils/sound'
import {
  browserTimezone, loadNotifySettings, notifyDeviceId, notifyErrorToast, removeNotifyDevice, saveNotifyNeedsMe,
  saveNotifyPrefs, turnNotificationsOff, turnNotificationsOn, type NotifyDevice, type NotifyPhoneMode, type NotifySettings,
} from '../services/notifications'

const PHONE_MODES: readonly { id: NotifyPhoneMode; label: string; hint: string }[] = [
  { id: 'away_only', label: 'When away from Mac', hint: 'Mutes phone while you are active on Mac; escalates unanswered approvals after 45s.' },
  { id: 'approvals_only', label: 'Approvals only', hint: 'Only sends Needs-you cards and errors to your phone (skips finished turns).' },
  { id: 'always', label: 'Always', hint: 'Sends alerts to your phone even while you are active on Mac.' },
]

const isMacApp = () => !!window.electronAPI?.getDesktopConnection
const isPhoneLabel = (device: NotifyDevice) => /iPhone|iPad|Android/.test(device.label)

const SOUND_STYLES: readonly { id: NotificationSoundStyle; label: string }[] = [
  { id: 'subtle', label: 'Subtle' },
  { id: 'crisp', label: 'Crisp' },
  { id: 'warm', label: 'Warm' },
  { id: 'system', label: 'System default' },
  { id: 'off', label: 'Off' },
]

const SOUND_VOLUMES: readonly { id: NotificationSoundVolume; label: string }[] = [
  { id: 'low', label: 'Low' },
  { id: 'medium', label: 'Medium' },
  { id: 'high', label: 'High' },
]

const SOUND_EVENTS: readonly { id: NotificationSoundEvent; label: string; description: string }[] = [
  { id: 'needs_you', label: 'Needs you / approvals', description: 'Questions, approvals, and Needs-you cards' },
  { id: 'finished', label: 'Finished turns', description: 'When an agent completes a turn' },
  { id: 'failed', label: 'Errors', description: 'When an agent could not finish' },
]

/**
 * Notification & alert sound controls rendered inside Settings › Notifications
 * (and standalone fallback page).
 */
export function NotificationsPageContent() {
  const [settings, setSettings] = useState<NotifySettings | null>(null)
  const [failed, setFailed] = useState(false)
  const [busy, setBusy] = useState(false)
  const addToast = useChatStore(state => state.addToast)
  const [soundPrefs, updateSoundPrefs] = useNotificationSoundPrefs()

  const load = () => {
    setFailed(false)
    loadNotifySettings().then(setSettings).catch(() => setFailed(true))
  }
  useEffect(() => { load() }, [])

  const thisDevice = notifyDeviceId()
  const device = settings?.devices.find(item => item.id === thisDevice)
  const on = !!device
  const computer = !window.matchMedia?.('(pointer: coarse)').matches

  const run = async (change: (current: NotifySettings) => Promise<void>) => {
    if (busy || !settings) return
    setBusy(true)
    try { await change(settings) } catch (error) { addToast(...notifyErrorToast(error)) }
    finally { setBusy(false) }
  }

  const setOn = (value: boolean) => run(async current => {
    const soundActive = soundPrefs.enabled && soundPrefs.style !== 'off'
    const devices = value ? await turnNotificationsOn(current, soundActive) : await turnNotificationsOff()
    setSettings({ ...current, devices })
  })
  const setNeedsMe = (needsMe: boolean) => run(async () => setSettings(await saveNotifyNeedsMe(needsMe)))
  const setPhoneMode = (phone_mode: NotifyPhoneMode) => run(async () => setSettings(await saveNotifyPrefs({ phone_mode })))
  const setQuietHours = (enabled: boolean, start?: string, end?: string) => run(async () => {
    const quiet_start = enabled ? (start || settings?.quiet_start || '23:00') : ''
    const quiet_end = enabled ? (end || settings?.quiet_end || '08:00') : ''
    setSettings(await saveNotifyPrefs({ quiet_start, quiet_end, timezone: browserTimezone() }))
  })
  const remove = (id: string) => run(async current => setSettings({ ...current, devices: await removeNotifyDevice(id) }))

  // Keep server device sound flag in sync when OS notifications are also enabled on this device.
  const syncDeviceSoundIfRegistered = (soundActive: boolean) => {
    if (!on || !settings || busy || !!device?.sound === soundActive) return
    void run(async current => {
      setSettings({ ...current, devices: await turnNotificationsOn(current, soundActive) })
    })
  }

  const setSoundEnabled = (enabled: boolean) => {
    const nextStyle = enabled && soundPrefs.style === 'off' ? 'subtle' : soundPrefs.style
    updateSoundPrefs(cur => ({ ...cur, enabled, style: nextStyle }))
    syncDeviceSoundIfRegistered(enabled && nextStyle !== 'off')
    if (enabled) playAlertSound('needs_you', { preview: { style: nextStyle, volume: soundPrefs.volume } })
  }

  const setSoundStyle = (style: NotificationSoundStyle) => {
    const enabled = style !== 'off'
    updateSoundPrefs(cur => ({ ...cur, enabled, style }))
    syncDeviceSoundIfRegistered(enabled)
    if (style !== 'off') playAlertSound('needs_you', { preview: { style, volume: soundPrefs.volume } })
  }

  const setSoundVolume = (volume: NotificationSoundVolume) => {
    updateSoundPrefs(cur => ({ ...cur, volume }))
    const previewStyle = soundPrefs.style === 'off' ? 'subtle' : soundPrefs.style
    playAlertSound('finished', { preview: { style: previewStyle, volume } })
  }

  const setSoundEvent = (eventId: NotificationSoundEvent, enabled: boolean) => {
    updateSoundPrefs(cur => ({ ...cur, events: { ...cur.events, [eventId]: enabled } }))
    if (enabled && soundPrefs.enabled && soundPrefs.style !== 'off') {
      playAlertSound(eventId, { preview: { style: soundPrefs.style, volume: soundPrefs.volume } })
    }
  }

  const soundActive = soundPrefs.enabled && soundPrefs.style !== 'off'

  return (
    <div className="max-w-2xl space-y-4">
      {computer && (
        <section aria-label="Alert sounds" className="space-y-3 rounded-lg border border-border p-4 text-xs">
          <div className="divide-y divide-border">
            <div className="pb-3">
              <ToggleRow
                label="Play alert sounds"
                description="Works in-app on this device even without OS notifications"
                checked={soundActive}
                onCheckedChange={setSoundEnabled}
              />
            </div>

            {soundActive && (
              <>
                <div className="flex flex-wrap items-center justify-between gap-2 py-3">
                  <span className="text-sm font-medium text-foreground">Sound style</span>
                  <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Sound style">
                    {SOUND_STYLES.map(opt => (
                      <button
                        key={opt.id}
                        type="button"
                        onClick={() => setSoundStyle(opt.id)}
                        aria-pressed={soundPrefs.style === opt.id}
                        className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                          soundPrefs.style === opt.id
                            ? 'bg-foreground text-background'
                            : 'border border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                        }`}
                      >
                        {opt.label}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-2 py-3">
                  <span className="text-sm font-medium text-foreground">Volume</span>
                  <div className="flex items-center gap-1" role="group" aria-label="Sound volume">
                    {SOUND_VOLUMES.map(opt => (
                      <button
                        key={opt.id}
                        type="button"
                        onClick={() => setSoundVolume(opt.id)}
                        aria-pressed={soundPrefs.volume === opt.id}
                        className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                          soundPrefs.volume === opt.id
                            ? 'bg-foreground text-background'
                            : 'border border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                        }`}
                      >
                        {opt.label}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="space-y-2.5 py-3">
                  <p className="text-muted-foreground">Play a chime for</p>
                  {SOUND_EVENTS.map(item => (
                    <div key={item.id} className="flex items-center gap-2">
                      <div className="min-w-0 flex-1">
                        <ToggleRow
                          label={item.label}
                          description={item.description}
                          checked={soundPrefs.events[item.id]}
                          onCheckedChange={checked => setSoundEvent(item.id, checked)}
                        />
                      </div>
                      <button
                        type="button"
                        onClick={() => playAlertSound(item.id, { preview: { style: soundPrefs.style, volume: soundPrefs.volume } })}
                        aria-label={`Preview ${item.label} sound`}
                        title={`Preview ${item.label} sound`}
                        className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border px-2 py-1 text-[11px] font-medium text-muted-foreground hover:bg-muted hover:text-foreground"
                      >
                        <Volume2 className="h-3 w-3" aria-hidden="true" />
                        <span>Preview</span>
                      </button>
                    </div>
                  ))}
                </div>
              </>
            )}
          </div>
          <p className="text-muted-foreground">
            {isMacApp()
              ? 'Plays when AgentWorks is hidden or minimized. Always silent while the app window is visible.'
              : "Plays while you're in another app or browser tab. Always silent while AgentWorks is in front."}
          </p>
        </section>
      )}

      {!settings ? (
        failed
          ? <p role="alert" className="text-sm text-muted-foreground">Notification settings could not be loaded. <button type="button" onClick={load} className="text-primary hover:underline">Try again</button></p>
          : <p className="text-sm text-muted-foreground">Loading…</p>
      ) : <section aria-label="Notification settings" className="space-y-3 rounded-lg border border-border p-4 text-xs">
        <div className="divide-y divide-border">
          <div className="pb-3">
            <ToggleRow label="Show OS notifications" description="Banners on this device" checked={on} disabled={busy} onCheckedChange={setOn} />
          </div>
          <div className="py-3">
            <ToggleRow label="Also tell me when an agent needs me (a question or approval)" checked={settings.needs_me} disabled={busy} onCheckedChange={setNeedsMe} />
          </div>
          <div className="space-y-2 py-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-sm font-medium text-foreground">Phone delivery</span>
              <div className="flex flex-wrap items-center gap-1" role="group" aria-label="Phone delivery mode">
                {PHONE_MODES.map(opt => {
                  const active = (settings.phone_mode || 'away_only') === opt.id
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      disabled={busy}
                      onClick={() => setPhoneMode(opt.id)}
                      aria-pressed={active}
                      className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors disabled:opacity-50 ${
                        active
                          ? 'bg-foreground text-background'
                          : 'border border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                      }`}
                    >
                      {opt.label}
                    </button>
                  )
                })}
              </div>
            </div>
            <p className="text-muted-foreground">
              {PHONE_MODES.find(m => m.id === (settings.phone_mode || 'away_only'))?.hint}
            </p>
          </div>
          <div className="space-y-2 py-3">
            <ToggleRow
              label="Quiet hours on phone"
              description="Pause non-urgent phone push alerts while you sleep"
              checked={Boolean(settings.quiet_start && settings.quiet_end)}
              disabled={busy}
              onCheckedChange={checked => setQuietHours(checked)}
            />
            {Boolean(settings.quiet_start && settings.quiet_end) && (
              <div className="flex flex-wrap items-center gap-2 pt-1">
                <label className="inline-flex items-center gap-1.5 text-muted-foreground">
                  <span>From</span>
                  <input
                    type="time"
                    value={settings.quiet_start || '23:00'}
                    disabled={busy}
                    onChange={e => setQuietHours(true, e.target.value, settings.quiet_end || '08:00')}
                    className="rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground"
                  />
                </label>
                <label className="inline-flex items-center gap-1.5 text-muted-foreground">
                  <span>to</span>
                  <input
                    type="time"
                    value={settings.quiet_end || '08:00'}
                    disabled={busy}
                    onChange={e => setQuietHours(true, settings.quiet_start || '23:00', e.target.value)}
                    className="rounded-md border border-border bg-background px-2 py-1 text-xs text-foreground"
                  />
                </label>
                <span className="text-[11px] text-muted-foreground">
                  ({settings.timezone || browserTimezone()})
                </span>
              </div>
            )}
          </div>
          <div className="pt-3">
            <p className="mb-1.5 text-muted-foreground">Your devices</p>
            {settings.devices.length === 0 ? <SettingsEmpty>No devices yet. Turn on notifications above.</SettingsEmpty> : <ul className="space-y-1">
              {settings.devices.map(item => <li key={item.id} className="flex items-center gap-2 py-1 text-sm">
                {isPhoneLabel(item) ? <Smartphone className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" /> : <Laptop className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />}
                <span className="min-w-0 truncate">{item.label}</span>
                {item.id === thisDevice && <span className="shrink-0 text-xs text-muted-foreground">· this device</span>}
                <button type="button" disabled={busy} onClick={() => remove(item.id)} aria-label={`Remove ${item.label}`}
                  className="ml-auto shrink-0 rounded px-2 py-0.5 text-xs text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-50">Remove</button>
              </li>)}
            </ul>}
          </div>
        </div>
        <p className="text-muted-foreground">{isMacApp() ? 'Mac banners appear only while AgentWorks is hidden or minimized.' : 'Not sent for a chat you have open in front of you.'} The notification says which agent and project, never the chat&apos;s text.</p>
      </section>}
    </div>
  )
}

export default function NotificationsPage() {
  return (
    <section aria-label="Notifications" className="flex h-full min-h-0 flex-col bg-background">
      <WorkspacePageHeader page="notifications" title="Notifications" icon={Bell} />
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-2xl p-4 sm:p-6">
          <NotificationsPageContent />
        </div>
      </div>
    </section>
  )
}
