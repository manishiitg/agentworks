import { expect, it, vi } from 'vitest'
import { readProjectMemory } from './readProjectMemory'

const file = (content: string) => ({ success: true, message: 'OK', data: { content, filepath: 'MEMORY.md' } })
const root = 'Crew/example'
const folder = root + '/_files'

it('reads the issued project folder first, even for an intentionally blank file', async () => {
  for (const content of ['project notes', '']) {
    const readFile = vi.fn().mockResolvedValue(file(content))
    expect(await readProjectMemory({ readFile }, root, folder)).toMatchObject({ root: folder, content })
    expect(readFile).toHaveBeenCalledExactlyOnceWith(folder + '/MEMORY.md')
  }
})

it('retains legacy resource memory when the documents service returns an empty missing-file envelope', async () => {
  const readFile = vi.fn().mockResolvedValueOnce({ success: true, message: 'File does not exist', data: {} }).mockResolvedValueOnce(file('legacy'))
  expect(await readProjectMemory({ readFile }, root, folder)).toMatchObject({ root, content: 'legacy' })
  expect(readFile).toHaveBeenLastCalledWith(root + '/MEMORY.md')
})

it('does not try another path after a failed read', async () => {
  const readFile = vi.fn().mockRejectedValue({ response: { status: 503 } })
  await expect(readProjectMemory({ readFile }, root, folder)).rejects.toBeDefined()
  expect(readFile).toHaveBeenCalledTimes(1)
})
