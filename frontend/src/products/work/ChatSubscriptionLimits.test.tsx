// @vitest-environment happy-dom
import { expect, it, vi } from 'vitest'
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import * as Menu from '@radix-ui/react-dropdown-menu'
import { renderToStaticMarkup } from 'react-dom/server'
vi.mock('../../services/api', () => ({ agentApi: {} }))
vi.mock('../../stores/useChatStore', () => ({ useChatStore: Object.assign((select: (state: { activeTabId: string; chatTabs: Record<string, never> }) => unknown) => select({ activeTabId: '', chatTabs: {} }), { getState: () => ({ addToast: () => {} }) }) }))
import { ComposerDisplayMenu } from './ComposerDisplayMenu'
import { useChatDisplayStore } from '../../stores/useChatDisplayStore'
import { chatHeadlineLimits, chatLimitsPeak, chatLimitsPercent, chatLimitsResetLabel, chatLimitsText, PlanWindowRow } from './ChatContextItems'

it('shows every reported subscription window, not just the fullest, without inventing absent windows', () => {
 expect(chatLimitsPercent([{label:'5h',used_percent:40},{label:'7d',used_percent:100,resets_at:'2026-11-20T12:00:00Z'}])).toBe('5h 40% · 7d 100%')
 expect(chatLimitsPercent([{label:'5h',used_percent:0}])).toBe('5h 0%')
 expect(chatLimitsPercent(undefined)).toBe('')
})

it('keeps split and model-scoped windows out of the collapsed header while keeping them in hover text and peak', () => {
 const limits=[{label:'5h',used_percent:20},{label:'7d',used_percent:45},{label:'7d · Opus',used_percent:88}]
 expect(chatLimitsPercent(limits)).toBe('5h 20% · 7d 45%')
 expect(chatLimitsText(limits)).toBe('5h 20% · 7d 45% · 7d · Opus 88%')
 expect(chatLimitsPeak(limits)).toBe('88%')
 const cursor=[{label:'month',used_percent:42},{label:'month · Auto',used_percent:15},{label:'month · API',used_percent:60}]
 expect(chatLimitsPercent(cursor)).toBe('month 42%')
 expect(chatLimitsText(cursor)).toBe('month 42% · month · Auto 15% · month · API 60%')
})

it('adds a short reset to a collapsed-row window only once it is at least half used', () => {
 const now=Date.parse('2026-12-05T10:00:00Z')
 // Past 50%, resets under 24h: time left in its biggest unit; non-5h windows say "in".
 expect(chatLimitsPercent([{label:'5h',used_percent:62,resets_at:'2026-12-05T12:10:00Z'},{label:'7d',used_percent:80,resets_at:'2026-12-05T15:30:00Z'}],now)).toBe('5h 62% · 2h · 7d 80% · in 5h')
 expect(chatLimitsPercent([{label:'5h',used_percent:90,resets_at:'2026-12-05T10:45:30Z'}],now)).toBe('5h 90% · 45m')
 // Past 50%, resets over 24h away: the weekday.
 const reset='2026-12-08T09:00:00Z'
 expect(chatLimitsPercent([{label:'7d',used_percent:55,resets_at:reset}],now)).toBe(`7d 55% · ${new Date(reset).toLocaleDateString(undefined,{weekday:'short'})}`)
 // Under 50%, missing or past reset: just the percent.
 expect(chatLimitsPercent([{label:'5h',used_percent:49,resets_at:'2026-12-05T12:00:00Z'},{label:'7d',used_percent:70}],now)).toBe('5h 49% · 7d 70%')
 expect(chatLimitsPercent([{label:'7d',used_percent:100,resets_at:'2026-12-01T00:00:00Z'}],now)).toBe('7d 100%')
})

it('picks the tightest reset label and headline windows for the two-row collapsed header (#7497)', () => {
 const now=Date.parse('2026-12-05T10:00:00Z')
 expect(chatHeadlineLimits([{label:'5h',used_percent:7},{label:'7d',used_percent:73},{label:'7d · Opus',used_percent:90}]).map(l=>l.label)).toEqual(['5h','7d'])
 expect(chatLimitsResetLabel([{label:'5h',used_percent:7,resets_at:'2026-12-05T13:00:00Z'},{label:'7d',used_percent:73,resets_at:'2026-12-05T15:30:00Z'}],now)).toBe('resets in 5h')
 expect(chatLimitsResetLabel([{label:'5h',used_percent:92,resets_at:'2026-12-05T10:45:30Z'},{label:'7d',used_percent:78,resets_at:'2026-12-08T09:00:00Z'}],now)).toBe('resets in 45m')
 const reset='2026-12-08T09:00:00Z'
 expect(chatLimitsResetLabel([{label:'5h',used_percent:14,resets_at:'2026-12-05T14:00:00Z'},{label:'7d',used_percent:62,resets_at:reset}],now)).toBe(`resets ${new Date(reset).toLocaleDateString(undefined,{weekday:'short'})}`)
 expect(chatLimitsResetLabel([{label:'5h',used_percent:14,resets_at:'2026-12-05T14:00:00Z'},{label:'7d',used_percent:31,resets_at:reset}],now)).toBe('')
})

it('renders a plan window row with its reset', () => {
 const detail=renderToStaticMarkup(<PlanWindowRow label="7d" percent={72} resets="Friday 12:00"/>)
 expect(detail).toContain('72% used · 28% left')
 expect(detail).toContain('Resets Friday 12:00')
})


it('opens display and shortcut help together without changing a chat preference on hover', async () => {
 Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })
 const host = document.createElement('div'); document.body.append(host)
 const root = createRoot(host)
 const thinkingBefore = useChatDisplayStore.getState().showThinking
 try {
  await act(async () => root.render(<Menu.Root open modal={false}><Menu.Trigger>Chat options</Menu.Trigger>
    <Menu.Content><ComposerDisplayMenu busy={false} /></Menu.Content>
  </Menu.Root>))
  const row = host.querySelector<HTMLElement>('[role="menuitem"]')!
  expect(document.querySelector('[data-testid="composer-send-keys"]')).toBeNull()
  await act(async () => {
   row.dispatchEvent(new PointerEvent('pointermove', { pointerType: 'mouse', bubbles: true }))
   await new Promise(resolve => setTimeout(resolve, 120))
  })
  expect(row.getAttribute('aria-expanded')).toBe('true')
  expect(document.querySelector('[data-testid="composer-send-keys"]')).not.toBeNull()
  const thinking = Array.from(document.querySelectorAll<HTMLElement>('[role="menuitemcheckbox"]')).find(item => item.textContent === 'Thinking')!
  expect(thinking.getAttribute('aria-checked')).toBe(String(thinkingBefore))
  await act(async () => thinking.click())
  expect(thinking.getAttribute('aria-checked')).toBe(String(!thinkingBefore))
  expect(row.getAttribute('aria-expanded')).toBe('true')
 } finally {
  await act(async () => root.unmount()); host.remove()
  useChatDisplayStore.getState().setShowThinking(thinkingBefore)
 }
})
