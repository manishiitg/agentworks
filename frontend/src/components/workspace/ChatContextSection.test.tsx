// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { describe, expect, it, vi } from 'vitest'
import { renderToStaticMarkup } from 'react-dom/server'
import { agentApi } from '../../services/api'
import { cacheText, compactingSummary, ContextSummary, CostBlock, costHeading, isFocusedChat, MessageLimitBlock, PartsBlock, PlanBlock, SettingsBlock, tokenShare } from './ChatContextSection'
import { ContextMeter } from '../chat/ContextMeter'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

// Real failure mode: subscription-equivalent spend shown as one plain dollar figure, as if the person was charged it.
describe('costHeading', () => {
  const tokens = { new_input: 0, cache_read: 0, cache_write: 0, output: 0, thinking: 0 }
  const period = { providers: ['claude-code'], apps: ['Claude'], from: '2026-11-18T10:00:00Z', to: '2026-11-21T10:00:00Z', total_usd: 1.2, helper_usd: 0, calls: 3, tokens, models: [], cache_percent: 0, unpriced_calls: 0 }
  const base = { total_usd: 9.2, current: period, unpriced_calls: 0, today_usd: 0 }
  it('shows a provider figure as plain cost', () => {
    expect(costHeading({ ...base, basis: 'actual' })).toEqual({ label: 'Cost so far', value: '$1.20' })
  })
  it('labels subscription-equivalent spend as an estimate you are not charged', () => {
    const heading = costHeading({ ...base, basis: 'estimate' })
    expect(heading.value).toBe('about $1.20')
    expect(heading.note).toMatch(/not charged/i)
  })
  it('says mixed spend is partly estimated', () => {
    expect(costHeading({ ...base, basis: 'mixed' }).label).toMatch(/partly estimated/)
  })
  // Real report: a chat moved from Codex to Claude showed the GPT spend as its cost; the heading is the current app only.
  it('heads a chat that moved apps with the spend since the move', () => {
    const heading = costHeading({ ...base, basis: 'actual', earlier: { ...period, providers: ['codex-cli'], apps: ['Codex'], total_usd: 8 } })
    expect(heading.label).toMatch(/^Cost since /)
    expect(heading.value).toBe('$1.20')
  })
})

// Real report: "saved $786" next to "$71 spent" read as nonsense without what it would have cost.
describe('cacheText', () => {
  const tokens = { new_input: 0, cache_read: 0, cache_write: 0, output: 0, thinking: 0 }
  const period = { providers: ['claude-code'], from: '', to: '', total_usd: 71, helper_usd: 0, calls: 3, tokens, models: [], cache_percent: 98, unpriced_calls: 0 }
  it('says what the chat would have cost without the cache', () => {
    expect(cacheText({ ...period, cache_saved_usd: 786 })).toMatch(/would have cost about \$857\.00.*saved about \$786\.00/)
    expect(cacheText(period)).toBe('98% of input came from cache.')
    expect(cacheText({ ...period, cache_percent: 0 })).toBe('')
  })
})

// Real failure mode: a real but tiny share of tokens shown as 0%.
describe('tokenShare', () => {
  it('never shows a real share as 0%', () => {
    expect(tokenShare(4, 1000)).toBe('under 1%')
    expect(tokenShare(500, 1000)).toBe('50%')
    expect(tokenShare(0, 1000)).toBe('')
  })
})

// Real failure mode: estimated parts shown as exact figures.
describe('PartsBlock', () => {
  it('labels the breakdown as an estimate and lists every part', () => {
    const html = renderToStaticMarkup(<PartsBlock parts={[{ key: 'tools', label: 'Tools', tokens: 2000 }, { key: 'resent', label: 'Instructions sent again', tokens: 3000, note: 'Sent twice.' }, { key: 'messages', label: 'Conversation', tokens: 8000 }]} />)
    expect(html).toContain('(estimate)')
    expect(html).toContain('Tools')
    expect(html).toContain('Conversation')
    expect(html).toContain('about')
    expect(html).toContain('Sent twice.')
  })
  // #4181: closed <details> must not mount PartItems or fetch transcripts until expanded.
  it('fetches an openable part only after the person expands it', async () => {
    const spy = vi.spyOn(agentApi, 'getChatContextPart').mockResolvedValue({ items: [{ label: 'AGENTS.md', text: 'rules', tokens: 120 }] })
    const host = document.createElement('div')
    document.body.append(host)
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(<PartsBlock sessionId="sess-1" parts={[{ key: 'skills', label: 'Skills list', tokens: 500, openable: true }]} />)
      })
      expect(spy).not.toHaveBeenCalled()
      const details = host.querySelector('details')!
      await act(async () => {
        details.open = true
        details.dispatchEvent(new Event('toggle'))
      })
      expect(spy).toHaveBeenCalledTimes(1)
      expect(spy).toHaveBeenCalledWith('sess-1', 'skills')
    } finally {
      await act(async () => root.render(null))
      host.remove()
      spy.mockRestore()
    }
  })
})
describe('isFocusedChat', () => {
  it('shows only the chat the person is in', () => {
    expect(isFocusedChat('a', 'a')).toBe(true)
    expect(isFocusedChat('a', 'b')).toBe(false)
    expect(isFocusedChat('a', null)).toBe(false)
    expect(isFocusedChat('', '')).toBe(false)
  })
})

describe('right-pane Context v2 blocks (#7100)', () => {
  const baseView = { session_id: 's1', can_compact: true, can_new_chat: true }

  it('renders API key spend with account label instead of empty plan copy', () => {
    const html = renderToStaticMarkup(
      <PlanBlock
        view={{ ...baseView, account_label: 'OpenRouter key', account_billing: 'api_key', account_spend: { today_usd: 1.42, week_usd: 18.6, own_share: false } }}
        projectId="proj-1"
      />,
    )
    expect(html).toContain('API key spend')
    expect(html).toContain('OpenRouter key')
    expect(html).toContain('Today $1.42 · This week $18.60')
    expect(html).not.toContain('has not reported its plan use yet')
  })

  it('renders account/bucket label and fast-pace pill on plan windows', () => {
    const html = renderToStaticMarkup(
      <PlanBlock
        view={{
          ...baseView,
          account_label: 'Google · Claude & GPT',
          account_billing: 'subscription',
          limits: [{ label: '5h', used_percent: 78, pace_label: '~2.1× pace', pace_tone: 'fast' }],
        }}
        projectId="proj-1"
      />,
    )
    expect(html).toContain('Your plan')
    expect(html).toContain('Google · Claude &amp; GPT')
    expect(html).toContain('~2.1× pace')
  })

  it('surfaces cache hit % inline and warns when cache hit drops mid-chat', () => {
    const tokens = { new_input: 1000, cache_read: 9000, cache_write: 0, output: 500, thinking: 0 }
    const html = renderToStaticMarkup(
      <CostBlock cost={{
        total_usd: 9.11,
        basis: 'estimate',
        unpriced_calls: 0,
        today_usd: 3.84,
        current: { providers: ['claude-code'], apps: ['Claude'], from: '2026-12-10T00:00:00Z', to: '2026-12-11T00:00:00Z', total_usd: 9.11, helper_usd: 0.42, calls: 8, tokens, models: [], cache_percent: 44, unpriced_calls: 0 },
      }} />,
    )
    expect(html).toContain('44% cached')
    expect(html).toContain('helpers $0.42')
    expect(html).toContain('Low cache hit (44%)')
  })

  it('collapses unset message limit to one line and folds Compacting with summary', () => {
    const limitHtml = renderToStaticMarkup(<MessageLimitBlock sessionId="s1" limit={{ usd: 0, steps: 0, steps_only: true }} />)
    expect(limitHtml).toContain('Limit per message:')
    expect(limitHtml).toContain('None')
    expect(limitHtml).toContain('Set')

    const settingsHtml = renderToStaticMarkup(
      <SettingsBlock
        view={{ ...baseView, idle_compaction: { on: true }, compact_early: { on: true } }}
        working={false}
        onAct={() => {}}
      />,
    )
    expect(settingsHtml).toContain('<details')
    expect(settingsHtml).toContain('Idle on · 400K on')
    expect(compactingSummary({ idle_compaction: { on: true } })).toBe('Idle on')
  })

  it('draws an auto-compact tick on ContextMeter when autoCompactAt is within window', () => {
    const withTick = renderToStaticMarkup(<ContextMeter used={429_000} windowTokens={1_048_576} autoCompactAt={400_000} />)
    expect(withTick).toContain('Auto-compacts around 400k')
    const withoutTick = renderToStaticMarkup(<ContextMeter used={168_000} windowTokens={272_000} />)
    expect(withoutTick).not.toContain('Auto-compacts around')
  })

  it('renders two-row collapsed Context header without clipping and collapses to one row when no plan limits exist (#7497)', () => {
    const now = Date.parse('2026-12-12T10:00:00Z')
    const twoRow = renderToStaticMarkup(
      <ContextSummary
        used={64_700}
        windowTokens={1_000_000}
        limits={[
          { label: '5h', used_percent: 7, resets_at: '2026-12-12T13:00:00Z' },
          { label: '7d', used_percent: 73, resets_at: '2026-12-12T15:30:00Z' },
        ]}
        now={now}
      />,
    )
    expect(twoRow).toContain('64.7k')
    expect(twoRow).toContain('5h 7%')
    expect(twoRow).toContain('7d 73%')
    expect(twoRow).toContain('resets in 5h')

    const apiKeyRow = renderToStaticMarkup(
      <ContextSummary
        used={51_200}
        windowTokens={128_000}
        limits={[]}
        accountBilling="api_key"
        accountSpend={{ today_usd: 1.42, week_usd: 8.65, own_share: false }}
        now={now}
      />,
    )
    expect(apiKeyRow).toContain('51.2k')
    expect(apiKeyRow).toContain('API key')
    expect(apiKeyRow).toContain('$1.42 today')

    const oneRow = renderToStaticMarkup(
      <ContextSummary used={94_500} windowTokens={1_000_000} limits={[]} now={now} />,
    )
    expect(oneRow).toContain('94.5k')
    expect(oneRow).toContain('data-testid="chat-context-summary"')
    expect(oneRow).not.toContain('resets')
    expect(oneRow).not.toContain('API key')
  })
})
