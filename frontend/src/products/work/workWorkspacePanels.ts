import { WORK_PANELS } from '../productPanels'
import { isWorkWorkspaceViewEnabled } from './workViewGating'

/** Preserve the product's existing toolbar inventory for all navigation surfaces. */
export function workWorkspacePanels({
  profileId = 'work',
  readOnly = false,
  projectUser = false,
  showShell = false,
  enabledPanels,
}: {
  profileId?: 'work'
  readOnly?: boolean
  projectUser?: boolean
  showShell?: boolean
  enabledPanels?: Set<string>
} = {}) {
  const restricted = readOnly || projectUser
  return {
    views: WORK_PANELS.views
      .filter((item) =>
        restricted
          ? item.id === 'dashboard' && (!enabledPanels || enabledPanels.has('dashboard'))
          : !enabledPanels || enabledPanels.has(item.id) || item.id === 'workflow' || item.id === 'schedules' || (item.id === 'memory' && enabledPanels.has('skills'))
      )
      .filter((item) => isWorkWorkspaceViewEnabled(item.id, undefined)),
    ops: WORK_PANELS.ops
      .filter((item) => !restricted && isWorkWorkspaceViewEnabled(item.id, enabledPanels))
      .filter((item) => item.id !== 'shell' || showShell),
    setup: restricted
      ? []
      : WORK_PANELS.setup.filter((item) =>
          isWorkWorkspaceViewEnabled(item.id, enabledPanels)
        ),
  }
}
