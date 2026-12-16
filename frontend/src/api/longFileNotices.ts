import api from '../services/api'
import type { LongFileNotice, LongFileNoticesRequest, LongFileNoticesResponse } from '../generated/long-file-notices'

/** A project file past the recommended size (#8483). The server measures the files and writes the request the agent gets. */
export type { LongFileNotice, LongFileNoticeKind } from '../generated/long-file-notices'

/**
 * The notices to show in this project's chats. dismiss ("Not now") hides one until the file grows another 20%;
 * asked (Tidy up) hides it in every chat while one agent works on it (#8526).
 */
export const longFileNotices = async (workspace: string, hold?: Pick<LongFileNoticesRequest, 'dismiss' | 'asked'>): Promise<LongFileNotice[]> => {
  const body: LongFileNoticesRequest = { workspace_path: workspace, ...hold }
  return (await api.post<LongFileNoticesResponse>('/api/project-files/long-notices', body)).data.notices
}

/** Another chat changed a hold: open notices recheck. */
export const LONG_FILE_NOTICES_CHANGED = 'agentworks:long-file-notices-changed'
