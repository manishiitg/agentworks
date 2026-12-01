import { describe, expect, it, vi } from 'vitest'
import { buildProfileAtFileTree, loadProfileAtFiles, profileRelativePath } from './profileAtFiles'

describe('profileAtFiles', () => {
  it('strips leading virtual _files/ prefix when listing from a Crew resource root', () => {
    expect(profileRelativePath('Crew/proj', 'Crew/proj/_files')).toBeNull()
    expect(profileRelativePath('Crew/proj', 'Crew/proj/_files/README.md')).toBe('README.md')
    expect(profileRelativePath('Crew/proj', 'Crew/proj/_files/src/app.ts')).toBe('src/app.ts')
    expect(profileRelativePath('_users/owner/Crew/proj', 'Crew/proj/_files/docs/spec.md')).toBe('docs/spec.md')
    expect(profileRelativePath('__server_project__', '__server_project__/_files/notes/todo.md')).toBe('notes/todo.md')
  })

  it('does not strip nested _files folders or double-strip when root already ends in /_files', () => {
    expect(profileRelativePath('Crew/proj/_files', 'Crew/proj/_files/README.md')).toBe('README.md')
    expect(profileRelativePath('Crew/proj/_files', 'Crew/proj/_files/_files/real.txt')).toBe('_files/real.txt')
    expect(profileRelativePath('Crew/proj', 'Crew/proj/src/_files/helper.ts')).toBe('src/_files/helper.ts')
  })

  it('builds a clean tree without a synthetic _files root folder', () => {
    const tree = buildProfileAtFileTree('Crew/proj', [
      {
        filepath: 'Crew/proj/_files',
        type: 'folder',
        children: [
          { filepath: 'Crew/proj/_files/README.md', type: 'file' },
          {
            filepath: 'Crew/proj/_files/src',
            type: 'folder',
            children: [{ filepath: 'Crew/proj/_files/src/index.ts', type: 'file' }],
          },
        ],
      },
    ])
    expect(tree).toEqual([
      {
        filepath: 'src',
        type: 'folder',
        children: [{ filepath: 'src/index.ts', type: 'file' }],
      },
      { filepath: 'README.md', type: 'file' },
    ])
  })

  it('uses primary root first and fallbackRoot when falling back to shared client', async () => {
    const primary = {
      listFiles: vi.fn().mockRejectedValue(new Error('forbidden')),
    }
    const fallback = {
      listFiles: vi.fn().mockResolvedValue({
        success: true,
        data: [
          { filepath: '_users/owner/Crew/proj/_files', type: 'folder' as const },
          { filepath: '_users/owner/Crew/proj/_files/notes/a.md', type: 'file' as const },
        ],
      }),
    }

    const result = await loadProfileAtFiles(
      '_users/owner/Crew/proj/_files',
      primary,
      fallback,
      '_users/owner/Crew/proj',
    )

    expect(primary.listFiles).toHaveBeenCalledWith('_users/owner/Crew/proj/_files', -1, 5)
    expect(fallback.listFiles).toHaveBeenCalledWith('_users/owner/Crew/proj', -1, 5)
    expect(result).toEqual([
      {
        filepath: 'notes',
        type: 'folder',
        children: [{ filepath: 'notes/a.md', type: 'file' }],
      },
    ])
  })
})
