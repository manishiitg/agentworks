import { readReportTheme, type ReportTheme } from './reportTheme'
import type { ActionRequest } from './reportActionButtons'
import type { ReportDocumentBridge } from './reportDocumentBridge'

type Options = { functionsAvailable: boolean; openAction: (action: ActionRequest) => void; themeChanged: (theme: ReportTheme) => void }
const theme = (value: unknown): ReportTheme => {
  const incoming = value && typeof value === 'object' ? value as ReportTheme : { vars: {} }
  const clean = readReportTheme(name => String(incoming.vars?.[name.replace('--report-', '--')] ?? ''))
  return { ...clean, mode: incoming.mode === 'light' || incoming.mode === 'dark' ? incoming.mode : undefined }
}

/** Host side of a dashboard's function buttons: the page asks, the native form opens here. */
export function installDashboardWidgetHost(bridge: ReportDocumentBridge, options: Options) {
  let blocked: string[] = []
  const removals = [
    bridge.handle('widgets.theme', value => options.themeChanged(theme(value))),
    bridge.handle('action.open', value => {
      if (!value || typeof value !== 'object') throw new Error('Choose a published action.')
      if (!options.functionsAvailable) throw new Error('Actions are unavailable.')
      const action = value as ActionRequest
      if (typeof action.name !== 'string' || !action.name.trim() || action.name.length > 128) throw new Error('Choose a published action.')
      options.openAction({ name: action.name, label: typeof action.label === 'string' ? action.label.slice(0, 120) : action.name,
        defaults: action.defaults && typeof action.defaults === 'object' && !Array.isArray(action.defaults) ? action.defaults : undefined })
    }),
  ]
  return {
    context: () => ({ functionsAvailable: options.functionsAvailable, blockedFunctions: blocked }),
    setBlocked: (names: string[]) => { blocked = names; bridge.notify('actions.blocked', [names]) },
    dispose: () => { removals.forEach(remove => remove()) },
  }
}
