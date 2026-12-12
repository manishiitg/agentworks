import { useEffect, useState } from 'react'
import { Avatar } from '../../components/ui/Avatar'
import { avatarRequest } from '../../components/workspace/avatarRequest'
import { useAuthStore } from '../../stores/useAuthStore'
import { getAccountScopedStorageKey } from '../../utils/chatIdentity'

const skipKey = (connection: string | undefined, user: string) =>
  getAccountScopedStorageKey(`picture-skipped:${connection || 'here'}:${user}`)
export async function needsPicture(connection: string | undefined, user: string) {
  if (localStorage.getItem(skipKey(connection, user))) return false
  const saved = await avatarRequest(connection, 'GET')
  return !saved.avatar_url && !saved.avatar_icon
}
const suggestions = [
  ['rocket', 'blue'],
  ['leaf', 'green'],
  ['bot', 'purple'],
  ['star', 'orange'],
]
const button = 'rounded-lg border border-border px-3 py-2 text-sm hover:bg-muted'
export default function ProfileNudge({
  connection,
  user,
  close,
}: {
  connection?: string
  user: string
  close: () => void
}) {
  const [slack, setSlack] = useState('')
  const [photo, setPhoto] = useState('')
  const [icon, setIcon] = useState<number>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    let active = true
    void avatarRequest(connection, 'GET', undefined, true)
      .then((data) => {
        if (active && data.preview) setSlack('data:image/jpeg;base64,' + data.preview)
      })
      .catch(() => {})
    return () => {
      active = false
    }
  }, [connection, user])
  const upload = (file?: File) => {
    if (!file) return
    if (file.size > 5 * 1024 * 1024 || !['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) {
      setError('Choose a JPEG, PNG or WebP up to 5 MB.')
      return
    }
    const reader = new FileReader()
    reader.onload = () => {
      setError('')
      setPhoto(String(reader.result))
    }
    reader.onerror = () => setError('Could not open that picture.')
    reader.readAsDataURL(file)
  }
  const save = async () => {
    if (!photo && icon === undefined) return
    setBusy(true)
    setError('')
    try {
      const choice = photo
        ? { image_base64: photo.split(',')[1] }
        : { icon: suggestions[icon!][0], color: suggestions[icon!][1] }
      const data = await avatarRequest(connection, 'PUT', { operation: 'set', ...choice })
      if (!connection)
        useAuthStore.setState((state) => ({
          user: state.user ? { ...state.user, avatar_url: '', avatar_icon: '', avatar_color: '', ...data } : null,
        }))
      window.dispatchEvent(new CustomEvent('agentworks:profile-updated'))
      window.dispatchEvent(new CustomEvent('agentworks:team-updated'))
      close()
    } catch {
      setError('Picture not saved. Try another or keep your initials.')
    } finally {
      setBusy(false)
    }
  }
  return (
    <fieldset disabled={busy} className="space-y-3 text-sm">
      <h3 className="pr-6 font-semibold">Agent shared · Add your picture?</h3>
      <p className="text-xs text-muted-foreground">
        Optional. This is your profile picture, not the agent’s. Teammates see it beside your name across projects.
      </p>
      {photo || icon !== undefined ? (
        <>
          <div className="flex justify-center">
            {photo ? (
              <img src={photo} alt="Your profile preview" className="h-20 w-20 rounded-full object-cover" />
            ) : (
              <Avatar
                name=""
                avatar_icon={suggestions[icon!][0]}
                avatar_color={suggestions[icon!][1]}
                className="h-20 w-20"
              />
            )}
          </div>
          <div className="flex justify-between">
            <button
              type="button"
              className={button}
              onClick={() => {
                setPhoto('')
                setIcon(undefined)
                setError('')
              }}
            >
              Back
            </button>
            <button type="button" className="rounded-lg bg-primary px-3 py-2 text-primary-foreground" onClick={save}>
              {photo ? 'Use photo' : 'Use avatar'}
            </button>
          </div>
        </>
      ) : (
        <>
          {slack && (
            <button
              type="button"
              className={button + ' flex w-full items-center gap-2'}
              onClick={() => {
                setError('')
                setPhoto(slack)
              }}
            >
              <img src={slack} alt="" className="h-8 w-8 rounded-full" />
              Use my Slack photo
            </button>
          )}
          <div className="flex items-center gap-2">
            <span className="mr-auto text-xs">Pick an avatar</span>
            {suggestions.map(([name, color], i) => (
              <button
                key={name}
                aria-label={'Preview ' + name}
                type="button"
                onClick={() => {
                  setError('')
                  setIcon(i)
                }}
              >
                <Avatar name="" avatar_icon={name} avatar_color={color} className="h-9 w-9" />
              </button>
            ))}
          </div>
          <label className={button + ' block cursor-pointer text-center focus-within:ring-2'}>
            Upload photo
            <input
              className="sr-only"
              type="file"
              accept="image/jpeg,image/png,image/webp"
              onChange={(e) => {
                upload(e.target.files?.[0])
                e.target.value = ''
              }}
            />
          </label>
        </>
      )}
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
      <button
        className="w-full py-1 text-xs text-muted-foreground"
        type="button"
        onClick={() => {
          try {
            localStorage.setItem(skipKey(connection, user), '1')
          } finally {
            close()
          }
        }}
      >
        Keep initials
      </button>
    </fieldset>
  )
}
