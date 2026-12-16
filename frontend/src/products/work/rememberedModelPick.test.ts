// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import {
  clearRememberedModelPicks,
  readRememberedModelPick,
  resolveDefaultModelPick,
  saveRememberedModelPick,
} from './rememberedModelPick'

afterEach(() => {
  clearRememberedModelPicks()
})

describe('rememberedModelPick (#8637)', () => {
  it('remembers and restores the last model and effort per (scope, provider, account)', () => {
    saveRememberedModelPick(
      { scope: 'local', provider: 'agy-cli', connectionId: 'global:agy-cli' },
      { modelId: 'gemini-4-neon-high', reasoningEffort: 'high' },
    )
    saveRememberedModelPick(
      { scope: 'local', provider: 'claude-code', connectionId: 'acct-work' },
      { modelId: 'claude-sonnet-5-5', reasoningEffort: 'medium' },
    )
    saveRememberedModelPick(
      { scope: 'ssh-eu-1', provider: 'agy-cli', connectionId: 'global:agy-cli' },
      { modelId: 'gemini-4-carbon-high', reasoningEffort: 'high' },
    )

    expect(readRememberedModelPick({ scope: 'local', provider: 'agy-cli' })?.modelId).toBe('gemini-4-neon-high')
    expect(readRememberedModelPick({ scope: 'local', provider: 'claude-code', connectionId: 'acct-work' })).toMatchObject({
      modelId: 'claude-sonnet-5-5',
      reasoningEffort: 'medium',
    })
    // Different account on the same CLI stays isolated.
    expect(readRememberedModelPick({ scope: 'local', provider: 'claude-code', connectionId: 'global:claude-code' })).toBeUndefined()
    // Different SSH/server scope stays isolated.
    expect(readRememberedModelPick({ scope: 'ssh-eu-1', provider: 'agy-cli' })?.modelId).toBe('gemini-4-carbon-high')
  })

  it('prefers the remembered pick when allowed and offered, and falls back when disallowed or retired', () => {
    const target = { scope: 'local', provider: 'codex-cli', connectionId: 'global:codex-cli' }
    saveRememberedModelPick(target, { modelId: 'gpt-6.2-sol', reasoningEffort: 'medium' })

    expect(resolveDefaultModelPick({
      target,
      fallbackModelId: 'gpt-6.3-astra',
      availableModelIds: ['gpt-6.3-astra', 'gpt-6.2-sol'],
      supportedEfforts: ['low', 'medium', 'high'],
      fallbackEfforts: ['high', 'low'],
    })).toEqual({ modelId: 'gpt-6.2-sol', reasoningEffort: 'medium' })

    // Falls back to manifest default when allowed_models excludes the remembered model.
    expect(resolveDefaultModelPick({
      target,
      fallbackModelId: 'gpt-6.3-astra',
      allowedModels: ['gpt-6.3-astra'],
      availableModelIds: ['gpt-6.3-astra', 'gpt-6.2-sol'],
      supportedEfforts: ['low', 'medium', 'high'],
      fallbackEfforts: ['high', 'low'],
    })).toEqual({ modelId: 'gpt-6.3-astra', reasoningEffort: 'high' })

    // Falls back when loaded account models no longer include a retired remembered model.
    expect(resolveDefaultModelPick({
      target,
      fallbackModelId: 'gpt-6.3-astra',
      availableModelIds: ['gpt-6.3-astra'],
      supportedEfforts: ['low', 'medium', 'high'],
      fallbackEfforts: ['high', 'low'],
    })).toEqual({ modelId: 'gpt-6.3-astra', reasoningEffort: 'high' })
  })

  it('falls back gracefully when localStorage contains invalid JSON', () => {
    window.localStorage.setItem('agentworks:last-model-pick:v1', '{broken')
    expect(resolveDefaultModelPick({
      target: { scope: 'local', provider: 'claude-code' },
      fallbackModelId: 'claude-opus-5-5',
      supportedEfforts: ['low', 'medium', 'high'],
      fallbackEfforts: ['high'],
    })).toEqual({ modelId: 'claude-opus-5-5', reasoningEffort: 'high' })
  })
})
