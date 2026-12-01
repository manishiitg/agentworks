import { describe, expect, it } from 'vitest'
import { allowedModelOrFirst, filterAllowedModels, hasModelLimit, isModelAllowed } from './allowedModels'
import { accountModelLoadError } from '../products/work/useWorkModelChoices'

describe('allowedModels wildcard (#5246)', () => {
  it('treats wildcard "*" as all models allowed instead of filtering to empty', () => {
    expect(hasModelLimit(['*'])).toBe(false)
    expect(isModelAllowed('gpt-5.4', ['*'])).toBe(true)
    expect(allowedModelOrFirst('gpt-5.4', ['*'])).toBe('gpt-5.4')
    const models = [{ model_id: 'gpt-5.4' }, { model_id: 'gpt-5.3' }]
    expect(filterAllowedModels(models, ['*'])).toEqual(models)
  })
})

describe('accountModelLoadError (#5246)', () => {
  it('surfaces plain-text and JSON server refusal reasons instead of a fixed message', () => {
    expect(accountModelLoadError({ response: { data: 'Cursor is not installed on this Mac. Install it in Settings → AI accounts.\n' } }))
      .toBe('Cursor is not installed on this Mac. Install it in Settings → AI accounts.')
    expect(accountModelLoadError({ response: { data: { error: 'The company Cursor sign-in is paused.' } } }))
      .toBe('The company Cursor sign-in is paused.')
    expect(accountModelLoadError(new Error('network'))).toContain('Settings → AI accounts')
  })
})
