import { isLocalDeployment } from '../../products/productSurfaceConfig'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { folderConnection } from '../../utils/remoteSessions'

/**
 * True when `workspacePath` runs on the same machine as this app window, so
 * `http://localhost:<port>` is directly reachable by an iframe or external browser.
 * False on hosted server deployments or when a remote server project is opened
 * in place on a Mac (#3383, #4883).
 */
export function isLocalPreviewWorkspace(workspacePath: string): boolean {
  if (getRawActiveWorkspaceId() !== 'local') return false
  const remote = folderConnection(workspacePath)
  if (remote && remote !== 'local') return false
  return isLocalDeployment()
}
