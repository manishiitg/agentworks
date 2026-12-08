import { useCallback, useMemo, useState, type ComponentProps } from 'react'
import api from '../../../services/api'
import { useAuthStore } from '../../../stores/useAuthStore'
import { ReportEmbedProvider, useReportDataApi } from './reportEmbedContext'
import type { ReportTheme } from './reportTheme'
import type { ActionRequest } from './reportActionButtons'
import { installDashboardWidgetHost } from './dashboardWidgetHost'
import type { ReportDocumentBridge } from './reportDocumentBridge'
import { ReportActionDialog } from './ReportActionDialog'
import { HtmlReportFrame } from './HtmlWidgetFrame'

export type DashboardPageCapability = { can_view: boolean; can_use_functions?: boolean; reason?: string }
type Props = ComponentProps<typeof HtmlReportFrame> & {
  resourceId: string; capability: DashboardPageCapability; product: string
}

/** A published dashboard page with its function buttons. Dashboards have no chat (#6414): people ask in the project's chat. */
export function DashboardPageFrame({ resourceId, capability, product, ...frame }: Props) {
  const viewer = useAuthStore(state => state.user?.id)
  const [action, setAction] = useState<ActionRequest | null>(null)
  const [theme, setTheme] = useState<ReportTheme>({ vars: {} })
  const data = useReportDataApi()
  // Function buttons run the project's published functions as this person; the
  // server resolves the project from the dashboard record, including either Crew origin.
  const canUseFunctions = Boolean(viewer && capability.can_view && capability.can_use_functions && ['crew', 'code', 'workflow'].includes(product))
  const widgets = useCallback((bridge: ReportDocumentBridge) => {
    const binding = installDashboardWidgetHost(bridge, { functionsAvailable: canUseFunctions, openAction: setAction, themeChanged: setTheme })
    if (canUseFunctions) {
      void (async () => {
        try {
          const { data: listed } = await api.get<{ functions?: { name: string; can_call?: boolean }[] }>(`/api/dashboards/${encodeURIComponent(resourceId)}/functions`)
          binding.setBlocked((listed?.functions ?? []).filter(fn => fn.can_call === false).map(fn => fn.name))
        } catch { /* the form still says so if a function is refused */ }
      })()
    }
    return binding
  }, [canUseFunctions, viewer, resourceId])
  const runtime = useMemo(() => data ? { data, widgets } : null, [data, widgets])
  return <ReportEmbedProvider value={runtime}>
    <HtmlReportFrame key={`${viewer}:${resourceId}`} {...frame} />
    {action && canUseFunctions && <ReportActionDialog resourceId={resourceId} request={action} theme={theme} onClose={() => setAction(null)} />}
  </ReportEmbedProvider>
}
