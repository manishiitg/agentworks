import type { CrewFileClient } from './sharedCrewFiles'

// A bound folder's resource root is .agentworks, not the project itself.
// Use the issued Files path, never a physical path. A missing document can
// come back as HTTP 200 with an empty document instead of HTTP 404.
export async function readProjectMemory(files: Pick<CrewFileClient, 'readFile'>, workspace: string, folder?: string) {
  const read = async (root: string) => {
    try {
      const response = await files.readFile(`${root}/MEMORY.md`)
      if (response.message === 'File does not exist') return undefined
      if (!response.success || response.data?.is_binary || typeof response.data?.content !== 'string') throw new Error('Memory unavailable')
      return response.data.content
    } catch (cause) {
      if ((cause as { response?: { status?: number } })?.response?.status === 404) return undefined
      throw cause
    }
  }
  if (folder && folder !== workspace) {
    const content = await read(folder)
    if (content !== undefined) return { root: folder, content, source: 'project' }
  }
  const content = await read(workspace)
  return { root: workspace, content: content ?? '', source: content === undefined ? 'missing' : 'resource' }
}
