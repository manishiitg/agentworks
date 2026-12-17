// @vitest-environment happy-dom
import { describe, expect, it } from 'vitest'
import { openOrganizationBrainPanel, useCompanyPageStore } from './companyPageStore'

describe('Organization › Brain embedding (#8766)', () => {
  it('opens Organization directly on the Brain tab with optional view and folder', () => {
    useCompanyPageStore.setState({ open: false, tab: 'teams', brainView: '', brainFolder: '' })

    openOrganizationBrainPanel('access', 'engineering')

    const next = useCompanyPageStore.getState()
    expect(next.open).toBe(true)
    expect(next.tab).toBe('brain')
    expect(next.brainView).toBe('access')
    expect(next.brainFolder).toBe('engineering')
  })
})
