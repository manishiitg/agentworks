import { responseContent } from './plannerFiles'

interface RawFileApi {
  getPlannerFileContent: (path: string) => Promise<unknown>
  updatePlannerFile: (path: string, content: string, commitMessage?: string, options?: { createOnly?: boolean; expectedSha256?: string }) => Promise<{ success?: boolean; message?: string }>
}

/** The file's text as stored and the server's sha256 of it: what an edit starts from. */
export async function readRawFile(api: Pick<RawFileApi, 'getPlannerFileContent'>, path: string): Promise<{ content: string; sha256: string }> {
  const response = await api.getPlannerFileContent(path)
  const raw = responseContent(response)
  // The document API omits content for a real empty text file. A missing file
  // also returns 200, but has no filepath or encoding and must not be editable.
  const document = (response as { data?: { filepath?: string; encoding?: string; content?: unknown; sha256?: unknown } })?.data
  const sha256 = typeof document?.sha256 === 'string' ? document.sha256 : ''
  if (!raw && document?.filepath && document.encoding === 'utf-8' && document.content === undefined) return { content: '', sha256 }
  if (!raw) throw new Error('empty response')
  return { content: raw.content, sha256 }
}

/**
 * Saves an edit. The server refuses it ("changed") when the file is no longer the version the edit started from (an
 * agent or another tab wrote it), so the last save never silently wins; overwrite replaces that newer version on purpose.
 */
export async function saveEditedFile(api: RawFileApi, path: string, sha256: string, draft: string, overwrite = false): Promise<'saved' | 'changed'> {
  try {
    const result = await api.updatePlannerFile(path, draft, `Edit ${path.split('/').pop()}`, overwrite ? undefined : { expectedSha256: sha256 })
    if (!result?.success) throw new Error(result?.message || 'save failed')
    return 'saved'
  } catch (cause) {
    if ((cause as { response?: { status?: number } })?.response?.status === 409) return 'changed'
    throw cause
  }
}

/** A new file's name: one path segment, no hidden traversal or control characters. */
export function newFileNameProblem(name: string): string | null {
  const trimmed = name.trim()
  if (!trimmed) return 'File name is required'
  if (trimmed !== name) return 'File name cannot start or end with a space'
  if (/[/\\]/.test(trimmed)) return 'File name cannot contain / or \\ (create the folder first, then the file in it)'
  if (trimmed === '.' || trimmed === '..' || /[\u0000-\u001f]/.test(trimmed)) return 'That file name is not allowed'
  if (trimmed.length > 200) return 'File name is too long'
  return null
}

/** Creates an empty file in folder. It never overwrites: "exists" when something is already there. */
export async function createNewFile(api: RawFileApi, folder: string, name: string): Promise<'created' | 'exists'> {
  const path = `${folder.replace(/\/+$/, '')}/${name}`
  try {
    const result = await api.updatePlannerFile(path, '', `Create ${name}`, { createOnly: true })
    if (!result?.success) throw new Error(result?.message || 'create failed')
    return 'created'
  } catch (cause) {
    if ((cause as { response?: { status?: number } })?.response?.status === 409) return 'exists'
    throw cause
  }
}
