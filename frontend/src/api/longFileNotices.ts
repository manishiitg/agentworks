import api from '../services/api'

/** A project file past the recommended size (#8483). The server measures the files and writes the request the agent gets. */
export type LongFileNotice = {
  id: string
  kind: 'rules' | 'rules_total' | 'memory' | 'skill'
  path: string
  title: string
  detail: string
  request: string
  lines: number
  bytes: number
}

/** The notices to show in this project's chat; dismiss hides one until the file grows another 20%. */
export const longFileNotices = async (workspace: string, dismiss?: string): Promise<LongFileNotice[]> =>
  (await api.post('/api/project-files/long-notices', { workspace_path: workspace, dismiss })).data.notices ?? []
