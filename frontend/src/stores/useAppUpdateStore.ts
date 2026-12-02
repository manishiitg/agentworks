import { useEffect } from 'react'
import { create } from 'zustand'

export type AppUpdateSource = 'desktop' | 'web'
export type AppUpdateStatus = 'idle' | 'available' | 'downloading' | 'ready' | 'error'

export interface AppUpdateState {
  source: AppUpdateSource | null
  status: AppUpdateStatus
  version?: string
  releaseUrl?: string
  notes?: string
  percent?: number
  transferred?: number
  total?: number
  message?: string
  setDesktopUpdate: (payload: ElectronUpdateProgress | null | undefined) => void
  setWebUpdateReady: () => void
  clearUpdate: () => void
}

const initialState = {
  source: null as AppUpdateSource | null,
  status: 'idle' as AppUpdateStatus,
  version: undefined as string | undefined,
  releaseUrl: undefined as string | undefined,
  notes: undefined as string | undefined,
  percent: undefined as number | undefined,
  transferred: undefined as number | undefined,
  total: undefined as number | undefined,
  message: undefined as string | undefined,
}

export const useAppUpdateStore = create<AppUpdateState>(set => ({
  ...initialState,
  setDesktopUpdate: payload => {
    if (!payload || payload.status === 'idle') {
      set(state => (state.source === 'desktop' ? { ...initialState } : state))
      return
    }
    set({
      source: 'desktop',
      status: payload.status,
      version: payload.version,
      releaseUrl: payload.releaseUrl,
      notes: payload.notes,
      percent: payload.percent,
      transferred: payload.transferred,
      total: payload.total,
      message: payload.message,
    })
  },
  setWebUpdateReady: () => {
    set(state => (state.source === 'desktop' && state.status !== 'idle'
      ? state
      : {
          ...initialState,
          source: 'web',
          status: 'ready',
        }))
  },
  clearUpdate: () => set({ ...initialState }),
}))

/** Hydrates and subscribes to desktop Electron update events while mounted. */
export function useAppUpdateBridge() {
  useEffect(() => {
    const api = window.electronAPI
    if (!api) return
    let active = true
    if (api.getUpdateState) {
      void api.getUpdateState()
        .then(payload => {
          if (active && payload) useAppUpdateStore.getState().setDesktopUpdate(payload)
        })
        .catch(() => {})
    }
    const unsubscribe = api.onUpdateProgress?.(payload => {
      if (active) useAppUpdateStore.getState().setDesktopUpdate(payload)
    })
    return () => {
      active = false
      try { unsubscribe?.() } catch { /* noop */ }
    }
  }, [])
}

export function startDesktopUpdateDownload() {
  const api = window.electronAPI
  const version = useAppUpdateStore.getState().version
  if (api?.downloadUpdate) {
    api.downloadUpdate(version)
    return
  }
  api?.checkForUpdates?.()
}

export function restartDesktopToInstall() {
  try {
    window.electronAPI?.restartToInstall?.()
  } catch {
    /* noop */
  }
}

export function openUpdateReleaseNotes() {
  const url = useAppUpdateStore.getState().releaseUrl
  if (!url) return
  if (window.electronAPI?.openExternal) {
    window.electronAPI.openExternal(url)
    return
  }
  window.open(url, '_blank', 'noopener,noreferrer')
}
