import { useCallback, useEffect, useRef, useState } from 'react'
import { schedulerApi } from '../api/scheduler'
import { useLiveRefetch } from './useLiveRefetch'

/**
 * Global scheduler pause for surfaces outside the Schedules panel (e.g. the
 * top-bar Schedules button). Driven by /api/live 'schedules' notices with
 * fallback polling while offline; null until the first load settles.
 */
export function useGlobalSchedulerPaused(pollMs = 30_000): boolean | null {
  const [paused, setPaused] = useState<boolean | null>(null)
  const disposedRef = useRef(false)

  const refresh = useCallback(async () => {
    try {
      const config = await schedulerApi.getConfig()
      if (!disposedRef.current) setPaused(!!config.globally_paused)
    } catch {
      // Keep the last known value.
    }
  }, [])

  useEffect(() => {
    disposedRef.current = false
    void refresh()
    return () => { disposedRef.current = true }
  }, [refresh])

  useLiveRefetch(() => { void refresh() }, {
    kinds: ['schedules'],
    fallbackMs: pollMs,
    safetyMs: 120_000,
    minIntervalMs: 2_000,
  })

  return paused
}
