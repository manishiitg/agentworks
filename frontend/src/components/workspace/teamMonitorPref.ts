import { useCallback, useEffect, useState } from 'react'
import { getAccountScopedStorageKey } from '../../utils/chatIdentity'

const PREF_EVENT = 'agentworks:team-monitor-header-pref'

const prefKey = () =>
  typeof getAccountScopedStorageKey === 'function'
    ? getAccountScopedStorageKey('agentworks:team-monitor-in-header')
    : 'agentworks:team-monitor-in-header'

export function readTeamMonitorInHeader(): boolean {
  try {
    return localStorage.getItem(prefKey()) !== '0'
  } catch {
    return true
  }
}

export function setTeamMonitorInHeader(show: boolean): void {
  try {
    localStorage.setItem(prefKey(), show ? '1' : '0')
  } catch {
    /* ignore storage errors */
  }
  window.dispatchEvent(new Event(PREF_EVENT))
}

/** Whether the Team monitor pill is shown in the top workspace header (always reachable in Company › Teams). */
export function useTeamMonitorInHeader(): [boolean, (show: boolean) => void] {
  const [shown, setShown] = useState<boolean>(() => readTeamMonitorInHeader())
  useEffect(() => {
    const sync = () => setShown(readTeamMonitorInHeader())
    sync()
    window.addEventListener(PREF_EVENT, sync)
    window.addEventListener('storage', sync)
    return () => {
      window.removeEventListener(PREF_EVENT, sync)
      window.removeEventListener('storage', sync)
    }
  }, [])
  const update = useCallback((next: boolean) => {
    setShown(next)
    setTeamMonitorInHeader(next)
  }, [])
  return [shown, update]
}
