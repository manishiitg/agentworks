import React from 'react'
import * as ReactDOM from 'react-dom'
import * as ReactDOMClient from 'react-dom/client'
import * as JSXRuntime from 'react/jsx-runtime'
import * as JSXDevRuntime from 'react/jsx-dev-runtime'
import './style.css'
import * as platform from './components'
import type { platformExports } from './exports'
import * as Recharts from 'recharts'

declare global { interface Window { report: any } }

type DashboardModule = {
  default: React.ComponentType<{ data: unknown; report: any }>
  loadData?: (report: any) => unknown | Promise<unknown>
}

function showError(error: unknown) {
  document.documentElement.dataset.reportState = 'error'
  const message = error instanceof Error ? error.message : String(error)
  document.getElementById('dashboard-root')!.textContent = `Dashboard unavailable: ${message}`
  // The shared host records this error for preview and export too.
  throw error instanceof Error ? error : new Error(message)
}

class DashboardError extends React.Component<{ children: React.ReactNode; resetKey: number }, { message: string }> {
  state = { message: '' }
  static getDerivedStateFromError(error: Error) { return { message: error.message } }
  componentDidUpdate(previous: { resetKey: number }) {
    if (previous.resetKey !== this.props.resetKey && this.state.message) this.setState({ message: '' })
  }
  componentDidCatch(error: Error) {
    document.documentElement.dataset.reportState = 'error'
    window.dispatchEvent(new ErrorEvent('error', { error, message: error.message }))
  }
  render() { return this.state.message ? <p role="alert">This dashboard could not render: {this.state.message}</p> : this.props.children }
}

// The page's playback: a bare <MotionControls/> follows the latest report.motion.create on the page, so the toolbar
// works without wiring a clock (pass clock= to control a different one). Until a player exists it stays unavailable.
const pageClock = (() => {
  let player: any
  let detach: (() => void) | undefined
  const listeners = new Set<(state: any) => void>()
  return {
    getState: () => player?.getState(),
    subscribe(listener: (state: any) => void) {
      listeners.add(listener)
      if (player) listener(player.getState())
      return () => { listeners.delete(listener) }
    },
    play: () => player?.play(), pause: () => player?.pause(), replay: () => player?.replay(),
    seek: (seconds: number) => player?.seek(seconds), setSpeed: (speed: number) => player?.setSpeed(speed),
    follow(next: any) {
      detach?.()
      player = next
      detach = next.subscribe((state: any) => { for (const listener of listeners) listener(state) })
    },
  }
})()

// Never retain a bootstrap API: the host replaces it with the current authorized
// adapter and reuses the document when refreshing data or changing theme.
const report = new Proxy({}, {
  get: (_target, name) => {
    const value = window.report[name]
    return typeof value === 'function' ? value.bind(window.report) : value
  },
})

function mount(module: DashboardModule) {
  if (!module.default) { showError(new Error('index.tsx must default-export a React component.')); return }
  const root = ReactDOMClient.createRoot(document.getElementById('dashboard-root')!)
  let sequence = 0
  const refresh = async () => {
    const current = ++sequence
    try {
      const data = module.loadData ? await module.loadData(report) : undefined
      if (current !== sequence) return
      ReactDOM.flushSync(() => root.render(<DashboardError resetKey={current}><platform.DashboardProviders refresh={refresh} clock={pageClock}><module.default data={data} report={report} /></platform.DashboardProviders></DashboardError>))
    } catch (error) { if (current === sequence) showError(error) }
  }
  window.report.motion?.watch?.((player: any) => pageClock.follow(player))
  window.report.ready(refresh)
}

// Every catalog component is importable by name, as `components.Name` is (#9181).
const dashboard = { ...platform.components, ...platform, report, mount } satisfies Record<keyof typeof platform.components | (typeof platformExports)[number], unknown>

// Compiled dashboard imports resolve only to this pinned runtime or files in
// that dashboard's immutable bundle. There is a single React instance per page.
Object.assign(window, { __agentworksDashboard: { modules: {
  react: React,
  'react-dom': ReactDOM,
  'react-dom/client': ReactDOMClient,
  'react/jsx-runtime': JSXRuntime,
  'react/jsx-dev-runtime': JSXDevRuntime,
  '@agentworks/dashboard': dashboard,
  recharts: Recharts,
} } })
