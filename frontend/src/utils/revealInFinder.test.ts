import { describe, expect, it } from 'vitest'
import { revealRelPath } from './revealInFinder'

describe('revealRelPath', () => {
  it('turns a workspace path into a project-relative path', () => {
    expect(revealRelPath('Crew/p-1', 'Crew/p-1/.artifacts/shot.png')).toBe('.artifacts/shot.png')
    expect(revealRelPath('/Crew/p-1/', '/Crew/p-1/.artifacts')).toBe('.artifacts')
  })
  it('reveals the project folder itself', () => {
    expect(revealRelPath('Crew/p-1', 'Crew/p-1')).toBe('')
  })
  it('refuses paths outside the project or without one', () => {
    expect(revealRelPath('Crew/p-1', 'Crew/p-10/file.md')).toBeNull()
    expect(revealRelPath('', 'Crew/p-1/file.md')).toBeNull()
    expect(revealRelPath(null, 'Crew/p-1/file.md')).toBeNull()
  })
})
