import api from '../services/api'

/** Show in Finder (File Explorer on Windows) needs the desktop app. */
export const canRevealInFinder = () => typeof window !== 'undefined' && typeof window.electronAPI?.openEditor === 'function'
export const revealLabel = () => /Windows/i.test(navigator.userAgent) ? 'Show in File Explorer' : 'Show in Finder'

/** The server resolves a folder (or a file's folder) inside this project; the desktop app opens it.
 * Throws with the server's refusal, which says what to do instead. */
export async function revealInFinder(workspacePath: string, path: string) {
  let data: { launch?: { reveal?: string }; request_id?: string }
  try {
    ({ data } = await api.post<{ launch?: { reveal?: string }; request_id?: string }>('/api/workspace-editor', { workspace_path: workspacePath, op: 'reveal', file: path }, { skipSessionContext: true }))
  } catch (cause) {
    throw new Error((cause as { response?: { data?: { error?: { message?: string } } } })?.response?.data?.error?.message || 'This folder could not be opened.')
  }
  if (!data.launch?.reveal || !data.request_id || !window.electronAPI?.openEditor) throw new Error('This folder could not be opened.')
  const result = await window.electronAPI.openEditor({ reveal: data.launch.reveal, requestId: data.request_id })
  if (!result.ok) throw new Error(result.error)
}
