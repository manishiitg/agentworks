import { useEffect, useRef, useState } from 'react'
import api, { getAuthToken, getDesktopApiBaseUrl } from '../../services/api'
import type { UserExperienceMode } from '../../services/api-types'
import { DEVELOPER_TOOLS_CHANGED_EVENT } from '../../services/workspaceGit'
import { useAuthStore } from '../../stores/useAuthStore'
import { connectedLocations, useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { useWorkspaceConnectionStore } from '../../stores/useWorkspaceConnectionStore'
import { Avatar, type AvatarFields } from '../ui/Avatar'
import LinkedAccounts from './LinkedAccounts'

type ProfileModeResponse = { experience_mode?: '' | 'standard' | 'developer' }

async function profileModeRequest(connection: string | undefined, method: 'GET' | 'PUT', body?: { experience_mode: 'standard' | 'developer' | 'auto' }): Promise<UserExperienceMode> {
  let data: ProfileModeResponse
  if (!connection) {
    data = (method === 'GET'
      ? await api.get<ProfileModeResponse>('/api/account/profile', { skipSessionContext: true })
      : await api.put<ProfileModeResponse>('/api/account/profile', body, { skipSessionContext: true })
    ).data
  } else {
    const response = await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connection)}/api/account/profile`, {
      method,
      headers: { Authorization: `Bearer ${getAuthToken() || ''}`, 'Content-Type': 'application/json' },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    })
    if (!response.ok) throw Object.assign(new Error('save failed'), { response: { data: await response.text().catch(() => '') } })
    data = await response.json() as ProfileModeResponse
  }
  return data?.experience_mode === 'standard' || data?.experience_mode === 'developer' ? data.experience_mode : ''
}

const EXPERIENCE_MODE_OPTIONS: Array<{ value: 'standard' | 'developer' | 'auto'; label: string; description: string }> = [
  { value: 'standard', label: 'Standard (Non-developer)', description: 'Clean workspace for chats, docs, connected apps, Watchers, Autopilot, and Team. Hides Git, Terminal, Workflows, Database, and MCPs.' },
  { value: 'developer', label: 'Developer', description: 'Full coding workspace with Git/PR diffs, Terminal, Dev Previews, Python Workflows, Database, and MCP servers.' },
  { value: 'auto', label: 'Automatic (per project)', description: 'Choose Standard or Developer per project based on whether it has code or Git.' },
]

/** The caller's own picture on this app's server, or, with `connection`, on the server that hosts a Team (its
 * account is the one teammates see). Same route either way, through the saved-connection proxy. */
async function avatarRequest(connection: string | undefined, method: 'GET' | 'PUT', body?: unknown): Promise<AvatarFields> {
  if (!connection) return (method === 'GET' ? await api.get<AvatarFields>('/api/account/avatar', { skipSessionContext: true }) : await api.put<AvatarFields>('/api/account/avatar', body, { skipSessionContext: true })).data
  const response = await fetch(`${getDesktopApiBaseUrl()}/api/connections/${encodeURIComponent(connection)}/api/account/avatar`, { method, headers: { Authorization: `Bearer ${getAuthToken() || ''}`, 'Content-Type': 'application/json' }, ...(body === undefined ? {} : { body: JSON.stringify(body) }) })
  if (!response.ok) throw Object.assign(new Error('save failed'), { response: { data: await response.text().catch(() => '') } })
  return await response.json() as AvatarFields
}

/** Personal account only. The server revalidates every photo, crop and write. */
export default function ProfileSettings({ connection }: { connection?: string } = {}) {
  const user = useAuthStore(state => state.user)
  const multiUser = useAuthStore(state => state.isMultiUserMode)
  const connections = useConnectedWorkStore(connectedLocations)
  const activeWorkspaceId = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  const networks = connections.filter(item => item.id !== 'local')
  const activeNet = connection
    ? networks.find(item => item.id === connection)
    : !multiUser
      ? (activeWorkspaceId === 'local' ? networks[0] : networks.find(item => item.id === activeWorkspaceId))
      : undefined
  const fallbackConnection = !connection && !multiUser ? activeNet?.id : undefined
  const displayName = activeNet?.user?.username || activeNet?.user?.email || (multiUser ? user?.username || user?.email : '') || 'Your account'
  const [saved, setSaved] = useState<AvatarFields>({})
  const [avatarConnection, setAvatarConnection] = useState<string | undefined>(connection)
  const [icon, setIcon] = useState('person'), [colour, setColour] = useState('blue')
  const [photo, setPhoto] = useState<{ bytes: string; url: string }>()
  const [zoom, setZoom] = useState(1), [x, setX] = useState(.5), [y, setY] = useState(.5)
  const [busy, setBusy] = useState(false), [error, setError] = useState(''), [notice, setNotice] = useState('')
  const [loaded, setLoaded] = useState(false)
  const storedMode = useAuthStore(state => state.user?.experience_mode || state.experienceMode || '')
  const [experienceMode, setExperienceMode] = useState<UserExperienceMode>(storedMode === 'standard' || storedMode === 'developer' ? storedMode : '')
  const [modeBusy, setModeBusy] = useState(false)
  const [modeNotice, setModeNotice] = useState('')
  const [modeError, setModeError] = useState('')
  const live = useRef(true), read = useRef(0)
  const canvas = useRef<HTMLCanvasElement>(null)
  useEffect(() => {
    let active = true
    void profileModeRequest(connection, 'GET').then(mode => {
      if (!active) return
      setExperienceMode(mode)
      if (!connection) {
        useAuthStore.setState(state => ({
          experienceMode: mode,
          user: state.user ? { ...state.user, experience_mode: mode } : state.user,
        }))
      }
    }).catch(() => { /* Keep cached profile mode if offline or older server. */ })
    return () => { active = false }
  }, [connection])
  const saveExperienceMode = async (next: 'standard' | 'developer' | 'auto') => {
    setModeBusy(true); setModeError(''); setModeNotice('')
    try {
      const savedMode = await profileModeRequest(connection, 'PUT', { experience_mode: next })
      if (!live.current) return
      setExperienceMode(savedMode)
      if (!connection) {
        useAuthStore.setState(state => ({
          experienceMode: savedMode,
          user: state.user ? { ...state.user, experience_mode: savedMode } : state.user,
        }))
        window.dispatchEvent(new CustomEvent(DEVELOPER_TOOLS_CHANGED_EVENT))
      }
      setModeNotice(
        savedMode === 'standard'
          ? 'Saved: Standard (Non-developer) mode. Switching modes never deletes your work.'
          : savedMode === 'developer'
            ? 'Saved: Developer mode. All coding tools are shown.'
            : 'Saved: Automatic mode (follows each project).',
      )
    } catch (cause) {
      if (live.current) {
        setModeError(typeof (cause as { response?: { data?: unknown } }).response?.data === 'string'
          ? String((cause as { response: { data: string } }).response.data)
          : 'Could not save your workspace mode. Try again.')
      }
    } finally { if (live.current) setModeBusy(false) }
  }
  useEffect(() => {
    live.current = true
    void avatarRequest(connection, 'GET').then(async data => {
      if (!live.current) return
      let shown = data
      let shownConnection = connection
      if (!data.avatar_url && !data.avatar_icon && fallbackConnection) {
        try {
          const remote = await avatarRequest(fallbackConnection, 'GET')
          if (!live.current) return
          if (remote.avatar_url || remote.avatar_icon) {
            shown = remote
            shownConnection = fallbackConnection
          }
        } catch { /* Keep the local state when the connected server cannot be reached. */ }
      }
      setSaved(shown); setAvatarConnection(shownConnection); setIcon(shown.avatar_icon || 'person'); setColour(shown.avatar_color || 'blue'); setLoaded(true)
    }).catch(() => { if (live.current) setError('Your current picture could not be loaded. Reopen Profile to try again.') })
    return () => { live.current = false; read.current++ }
  }, [connection, fallbackConnection])
  useEffect(() => {
    if (!photo) return
    const image = new Image(); let active = true
    image.onload = () => {
      const ctx = canvas.current?.getContext('2d'); if (!ctx || !active) return
      const side = Math.min(image.width, image.height) / zoom
      ctx.fillStyle = '#fff'; ctx.fillRect(0, 0, 256, 256)
      ctx.drawImage(image, (image.width - side) * x, (image.height - side) * y, side, side, 0, 0, 256, 256)
    }
    image.src = photo.url
    return () => { active = false }
  }, [photo, zoom, x, y])
  const choosePhoto = async (file?: File) => {
    if (!file) return
    setError(''); setNotice('')
    if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type) || file.size > 5 * 1024 * 1024) { setError('Choose a PNG, JPEG or WebP photo smaller than 5 MB.'); return }
    const version = ++read.current
    const reader = new FileReader()
    reader.onload = () => {
      if (!live.current || version !== read.current) return
      const url = String(reader.result)
      const image = new Image()
      image.onload = () => {
        if (!live.current || version !== read.current) return
        if (image.width > 8192 || image.height > 8192 || image.width * image.height > 16000000) { setError('Choose a photo up to 16 megapixels and 8192 pixels per side.'); return }
        setPhoto({ bytes: url.slice(url.indexOf(',') + 1), url }); setZoom(1); setX(.5); setY(.5)
      }
      image.onerror = () => { if (live.current) setError('This photo could not be opened.') }
      image.src = url
    }
    reader.onerror = () => setError('This photo could not be read.')
    reader.readAsDataURL(file)
  }
  const save = async (remove = false) => {
    setBusy(true); setError(''); setNotice('')
    try {
      const data = await avatarRequest(connection, 'PUT', remove ? { operation: 'remove' } : photo ? { operation: 'set', image_base64: photo.bytes, crop: { zoom, x, y } } : { operation: 'set', icon, color: colour })
      if (!live.current) return
      setSaved(data); setAvatarConnection(connection); setPhoto(undefined); setNotice(remove ? 'Picture removed.' : 'Profile picture saved.')
      if (!connection) useAuthStore.setState(state => ({ user: state.user ? { ...state.user, avatar_url: '', avatar_icon: '', avatar_color: '', ...data } : null }))
      window.dispatchEvent(new CustomEvent('agentworks:profile-updated'))
      window.dispatchEvent(new CustomEvent('agentworks:team-updated'))
    } catch (cause) {
      if (live.current) setError(typeof (cause as { response?: { data?: unknown } }).response?.data === 'string' ? String((cause as { response: { data: string } }).response.data) : 'Your picture could not be saved. Try again.')
    } finally { if (live.current) setBusy(false) }
  }
  return <div className="space-y-8"><section aria-label="Profile picture" className="max-w-xl space-y-5">
    <p className="text-sm text-muted-foreground">Your picture appears beside your name in Team, people lists, invites and agent messages. Set it once: the Mac app copies it to every server you are signed in to.</p>
    <div className="flex items-center gap-3"><Avatar name={displayName} {...saved} connection={avatarConnection} className="h-14 w-14 text-xl" /><span className="font-medium">{displayName}</span></div>
    <fieldset disabled={busy || !loaded} className="space-y-4">
      <legend className="sr-only">Choose your picture</legend>
      <label className="block space-y-2 text-sm"><span>Upload a photo</span><input type="file" accept="image/jpeg,image/png,image/webp" className="block w-full text-sm" onChange={event => { void choosePhoto(event.target.files?.[0]); event.target.value = '' }} /></label>
      {photo && <div className="space-y-2"><canvas ref={canvas} width={256} height={256} aria-label="Square photo crop preview" className="h-40 w-40 rounded-lg" />{([['Zoom', zoom, setZoom, 1, 8], ['Horizontal position', x, setX, 0, 1], ['Vertical position', y, setY, 0, 1]] as const).map(([label, value, change, min, max]) => <label key={label} className="flex items-center gap-3 text-sm">{label}<input type="range" min={min} max={max} step="0.01" value={value} onChange={event => change(Number(event.target.value))} /></label>)}</div>}
      <div><p className="mb-2 text-sm">Or choose an icon</p><div className="flex gap-2">{['person', 'rocket', 'star', 'leaf', 'bot'].map(value => <button key={value} type="button" aria-label={`Use ${value} icon`} aria-pressed={!photo && icon === value} onClick={() => { read.current++; setPhoto(undefined); setIcon(value) }} className={`rounded-full p-1 focus-visible:ring-2 ${!photo && icon === value ? 'ring-2 ring-primary' : ''}`}><Avatar name="You" avatar_icon={value} avatar_color={colour} className="h-10 w-10" /></button>)}</div></div>
      <div className="flex flex-wrap gap-2">{['blue', 'purple', 'green', 'orange'].map(value => <button key={value} type="button" aria-pressed={colour === value} onClick={() => setColour(value)} className={`rounded-md border px-3 py-1 text-sm ${colour === value ? 'border-primary' : 'border-border'}`}>{value}</button>)}</div>
      <div className="flex gap-3"><button type="button" onClick={() => void save()} className="rounded-md bg-primary px-3 py-2 text-sm text-primary-foreground">{busy ? 'Saving…' : 'Save picture'}</button><button type="button" onClick={() => void save(true)} className="rounded-md border border-border px-3 py-2 text-sm">Remove picture</button></div>
    </fieldset>
    {notice && <p role="status" className="text-sm">{notice}</p>}{error && <p role="alert" className="text-sm text-destructive">{error}</p>}
    <p className="text-xs text-muted-foreground">You can also ask your own agent: “Use the rocket icon for my profile picture”, or “Set my profile picture to this attached image”.</p>
  </section>
  <section aria-label="Workspace experience" className="max-w-xl space-y-3 border-t border-border pt-6" data-testid="profile-experience-mode">
    <div>
      <h3 className="text-sm font-semibold text-foreground">Workspace experience</h3>
      <p className="mt-1 text-xs text-muted-foreground">Choose whether you want the simpler non-developer workspace or full developer tools across all your projects (including shared repositories). You can change this anytime.</p>
    </div>
    <div className="space-y-2" role="radiogroup" aria-label="Workspace experience">
      {EXPERIENCE_MODE_OPTIONS.map(option => {
        const selected = (experienceMode || 'auto') === option.value
        return (
          <button
            key={option.value}
            type="button"
            role="radio"
            aria-checked={selected}
            disabled={modeBusy}
            data-testid={`profile-experience-mode-${option.value}`}
            onClick={() => void saveExperienceMode(option.value)}
            className={`flex w-full flex-col gap-0.5 rounded-lg border px-3 py-2.5 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60 ${
              selected ? 'border-primary bg-primary/10 text-foreground' : 'border-border bg-card text-foreground hover:bg-muted/60'
            }`}
          >
            <span className={`text-xs font-semibold ${selected ? 'text-primary' : 'text-foreground'}`}>{option.label}</span>
            <span className="text-[11px] leading-snug text-muted-foreground">{option.description}</span>
          </button>
        )
      })}
    </div>
    {modeNotice && <p role="status" className="text-xs text-foreground">{modeNotice}</p>}
    {modeError && <p role="alert" className="text-xs text-destructive">{modeError}</p>}
  </section>
  <LinkedAccounts /></div>
}
