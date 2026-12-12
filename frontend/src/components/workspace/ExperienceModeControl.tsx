import { useState } from 'react'
import { SlidersHorizontal } from 'lucide-react'
import api, { getAuthToken, getDesktopApiBaseUrl } from '../../services/api'
import type { EffectiveExperienceMode } from '../../services/api-types'
import { DEVELOPER_TOOLS_CHANGED_EVENT } from '../../services/workspaceGit'
import { useAuthStore } from '../../stores/useAuthStore'
import { effectiveExperienceMode, useProfileExperienceMode } from '../../products/work/useDeveloperTools'

type ProfileModeResponse = { experience_mode?: string }

export async function requestProfileExperienceMode(
  connection: string | undefined,
  method: 'GET' | 'PUT',
  body?: { experience_mode: EffectiveExperienceMode },
): Promise<EffectiveExperienceMode> {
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
    if (!response.ok) {
      throw Object.assign(new Error('save failed'), { response: { status: response.status, data: await response.text().catch(() => '') } })
    }
    data = await response.json() as ProfileModeResponse
  }
  return effectiveExperienceMode(data?.experience_mode)
}

function isNotFoundError(cause: unknown): boolean {
  const status = (cause as { response?: { status?: number } })?.response?.status
  return status === 404
}

export async function updateOwnExperienceMode(
  next: EffectiveExperienceMode,
  connection?: string,
): Promise<{ mode: EffectiveExperienceMode; localOnly: boolean }> {
  const prev = useAuthStore.getState().experienceMode
  if (!connection) {
    useAuthStore.getState().setExperienceMode(next)
    window.dispatchEvent(new CustomEvent(DEVELOPER_TOOLS_CHANGED_EVENT))
  }
  try {
    const saved = await requestProfileExperienceMode(connection, 'PUT', { experience_mode: next })
    if (!connection) {
      useAuthStore.getState().setExperienceMode(saved)
      window.dispatchEvent(new CustomEvent(DEVELOPER_TOOLS_CHANGED_EVENT))
    }
    return { mode: saved, localOnly: false }
  } catch (cause) {
    // Allow immediate local preview if the local backend hasn't restarted yet to register
    // /api/account/profile; real errors (401/403/500) revert and surface to the caller.
    if (!connection && isNotFoundError(cause)) {
      return { mode: next, localOnly: true }
    }
    if (!connection) {
      useAuthStore.getState().setExperienceMode(prev)
      window.dispatchEvent(new CustomEvent(DEVELOPER_TOOLS_CHANGED_EVENT))
    }
    throw cause
  }
}

const MODE_OPTIONS: Array<{ value: EffectiveExperienceMode; label: string }> = [
  { value: 'basic', label: 'Basic' },
  { value: 'expert', label: 'Expert' },
]

/** Quick Basic / Expert profile switcher in the bottom-left account menu (#6607). */
export default function ExperienceModeControl({ compact = false }: { compact?: boolean } = {}) {
  const current = useProfileExperienceMode()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  const selectMode = async (next: EffectiveExperienceMode) => {
    if (busy || next === current) return
    setBusy(true)
    setError('')
    try {
      await updateOwnExperienceMode(next)
    } catch {
      setError('Could not save mode.')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="mt-1 border-t border-border px-3 py-2" data-testid="account-experience-mode">
      <div className="flex min-h-7 items-center gap-2 text-xs text-foreground">
        {!compact && <SlidersHorizontal aria-hidden="true" className="h-3.5 w-3.5 text-muted-foreground" />}
        <span>Mode</span>
        <div
          role="radiogroup"
          aria-label="Workspace mode"
          className="ml-auto inline-flex items-center rounded-md border border-border bg-muted/40 p-0.5"
        >
          {MODE_OPTIONS.map(option => {
            const selected = current === option.value
            return (
              <button
                key={option.value}
                type="button"
                role="radio"
                aria-checked={selected}
                disabled={busy}
                data-testid={`account-mode-${option.value}`}
                onClick={() => void selectMode(option.value)}
                className={`rounded px-2 py-0.5 text-[11px] font-medium transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60 ${
                  selected
                    ? 'bg-primary text-primary-foreground shadow-xs'
                    : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                {option.label}
              </button>
            )
          })}
        </div>
      </div>
      {error && <p role="alert" className="mt-1.5 rounded-md bg-destructive/10 px-2 py-1 text-[11px] text-destructive">{error}</p>}
    </div>
  )
}
