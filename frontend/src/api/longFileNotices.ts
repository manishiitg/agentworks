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

/**
 * The notices to show in this project's chats. dismiss ("Not now") hides one until the file grows another 20%;
 * asked (Tidy up) hides it in every chat while one agent works on it (#8526).
 */
export const longFileNotices = async (workspace: string, hold?: { dismiss?: string; asked?: string }): Promise<LongFileNotice[]> =>
  (await api.post('/api/project-files/long-notices', { workspace_path: workspace, ...hold })).data.notices ?? []

/** Another chat changed a hold: open notices recheck. */
export const LONG_FILE_NOTICES_CHANGED = 'agentworks:long-file-notices-changed'
