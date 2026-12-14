// @vitest-environment happy-dom
import { expect, it, vi } from 'vitest'
import { navigationProductSurfaceIDs } from './productSurfaceConfig'

it('a Mac offers the connected Brain only on a server that admits this account', () => {
  vi.stubEnv('VITE_DEPLOYMENT_MODE', 'local')
  let connection = 'local'
  vi.stubGlobal('electronAPI', { getDesktopConnection: () => connection })
  try {
    expect(navigationProductSurfaceIDs(null, true)).not.toContain('knowledgebase')
    connection = 'saved'
    expect(navigationProductSurfaceIDs(null)).not.toContain('knowledgebase')
    expect(navigationProductSurfaceIDs(['work'], true)).not.toContain('knowledgebase')
    expect(navigationProductSurfaceIDs(null, true)).toContain('knowledgebase')
  } finally {
    vi.unstubAllGlobals()
    vi.unstubAllEnvs()
  }
})
