import { Profiler, type ProfilerOnRenderCallback, type ReactNode } from 'react'
import { FrontendPerfCollector } from './frontendPerfCore'

let activeCollector: FrontendPerfCollector | null = null

/**
 * Strictly gated on Vite dev mode AND explicit `VITE_FRONTEND_PERF_LOG=1`
 * from `./run_agentworks`. In production builds (`vite build`), Vite replaces
 * `import.meta.env.DEV` with `false` so Rollup dead-code-eliminates all
 * collector/observer code with zero runtime cost.
 */
export function isFrontendPerfLogEnabled(): boolean {
  return Boolean(import.meta.env.DEV && import.meta.env.VITE_FRONTEND_PERF_LOG === '1')
}

function getOrCreateCollector(): FrontendPerfCollector {
  if (!activeCollector) {
    activeCollector = new FrontendPerfCollector()
  }
  return activeCollector
}

const handleProfilerRender: ProfilerOnRenderCallback = (
  id,
  phase,
  actualDuration,
  baseDuration,
) => {
  if (!(import.meta.env.DEV && import.meta.env.VITE_FRONTEND_PERF_LOG === '1')) return
  getOrCreateCollector().recordRender(id, phase, actualDuration, baseDuration)
}

export function startFrontendPerfLogger(): () => void {
  if (!(import.meta.env.DEV && import.meta.env.VITE_FRONTEND_PERF_LOG === '1')) {
    return () => {}
  }
  return getOrCreateCollector().start()
}

export function stopFrontendPerfLoggerForTest(): void {
  if (activeCollector) {
    activeCollector.stop()
    activeCollector = null
  }
}

export function recordTabSwitchProfile(entry: {
  overlayMs: number
  pushStateMs: number
  activateMs: number
  notifyMs: number
  handlerMs: number
  postFlushMs?: number
  clickToRafMs: number
  targetEvents: number
}): void {
  if (!(import.meta.env.DEV && import.meta.env.VITE_FRONTEND_PERF_LOG === '1')) return
  getOrCreateCollector().recordTabSwitchProfile(entry)
}

export function PerfProfiler({ id, children }: { id: string; children: ReactNode }) {
  if (!(import.meta.env.DEV && import.meta.env.VITE_FRONTEND_PERF_LOG === '1')) {
    return <>{children}</>
  }
  return (
    <Profiler id={id} onRender={handleProfilerRender}>
      {children}
    </Profiler>
  )
}
