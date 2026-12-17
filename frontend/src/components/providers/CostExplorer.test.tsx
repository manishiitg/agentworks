// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot } from 'react-dom/client'
import { beforeEach, expect, it } from 'vitest'
import type { CostOverview } from '../../services/api-types'
import CostExplorer from './CostExplorer'

beforeEach(() => {
  ;(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true
})

const sampleOverview: CostOverview = {
  from: '2026-12-01',
  to: '2026-12-17',
  total: {
    prompt_tokens: 1000,
    completion_tokens: 200,
    reasoning_tokens: 0,
    cache_read_tokens: 500,
    cache_write_tokens: 0,
    total_cost_usd: 1.5,
    provider_actual_cost_usd: 1.5,
    call_count: 10,
  },
  items: [
    {
      id: 'Crew/alpha',
      name: 'Alpha Project',
      kind: 'crew',
      prompt_tokens: 800,
      completion_tokens: 150,
      reasoning_tokens: 0,
      cache_read_tokens: 400,
      cache_write_tokens: 0,
      total_cost_usd: 1.2,
      provider_actual_cost_usd: 1.2,
      call_count: 8,
    },
    {
      id: 'wf-legacy',
      name: 'Legacy Workflow',
      kind: 'workflow',
      prompt_tokens: 200,
      completion_tokens: 50,
      reasoning_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
      total_cost_usd: 0.3,
      call_count: 2,
    },
  ],
  by_user: [
    {
      id: 'u-priya',
      name: 'Priya Nair',
      kind: 'user',
      prompt_tokens: 700,
      completion_tokens: 100,
      reasoning_tokens: 0,
      cache_read_tokens: 300,
      cache_write_tokens: 0,
      total_cost_usd: 1.0,
      provider_actual_cost_usd: 1.0,
      call_count: 7,
    },
    {
      id: 'u-sam',
      name: 'Sam Chen',
      kind: 'user',
      prompt_tokens: 300,
      completion_tokens: 100,
      reasoning_tokens: 0,
      cache_read_tokens: 200,
      cache_write_tokens: 0,
      total_cost_usd: 0.5,
      provider_actual_cost_usd: 0.5,
      call_count: 3,
    },
  ],
  by_provider: {},
  by_model: {},
  includes_other: false,
  by_mcp: [{ server: 'notion', calls: 12, unpriced_calls: 0, recorded_cost_usd: 0 }],
  by_bot: [],
  by_account: [],
}

it('shows only Projects, Teams, and People tabs and aggregates Organization Teams spend', async () => {
  const host = document.createElement('div')
  document.body.appendChild(host)
  const root = createRoot(host)
  await act(async () => {
    root.render(
      <CostExplorer
        data={sampleOverview}
        days={30}
        itemLabel={item => item.name}
        teams={[
          {
            id: 'cteam_eng',
            name: 'Engineering',
            people: [
              { user_id: 'u-priya', name: 'Priya Nair' },
              { user_id: 'u-sam', name: 'Sam Chen' },
            ],
          },
        ]}
      />,
    )
  })

  const tabButtons = Array.from(host.querySelectorAll('[aria-label="Cost view"] button')).map(b => b.textContent?.trim())
  expect(tabButtons).toEqual(['Projects 1', 'Teams 1', 'People 2'])
  // Legacy tabs and legacy workflow rows are gone
  expect(host.textContent).not.toContain('Workflows')
  expect(host.textContent).not.toContain('Accounts')
  expect(host.textContent).not.toContain('Legacy Workflow')
  expect(host.textContent).toContain('Alpha Project')

  // Switch to Teams and verify aggregated spend + member drilldown
  const teamsBtn = Array.from(host.querySelectorAll('[aria-label="Cost view"] button')).find(b => b.textContent?.includes('Teams')) as HTMLButtonElement
  await act(async () => {
    teamsBtn.click()
  })
  expect(host.textContent).toContain('Engineering')
  expect(host.textContent).toContain('2 people')
  expect(host.textContent).toContain('People in this team')
  expect(host.textContent).toContain('Priya Nair')
  expect(host.textContent).toContain('Sam Chen')

  // Clicking a person in the team jumps to the People tab
  const priyaBtn = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('Priya Nair')) as HTMLButtonElement
  await act(async () => {
    priyaBtn.click()
  })
  const peopleTab = Array.from(host.querySelectorAll('[aria-label="Cost view"] button')).find(b => b.textContent?.includes('People')) as HTMLButtonElement
  expect(peopleTab.getAttribute('aria-pressed')).toBe('true')

  await act(async () => { root.unmount() })
  host.remove()
})
