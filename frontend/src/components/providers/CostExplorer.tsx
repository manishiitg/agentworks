import CostConversations from './CostConversations'
import { AccountCostList } from './AccountCosts'
import { useMemo, useState } from 'react'
import type {
  CostAggregate,
  CostOverview,
  CostOverviewAggregate,
  CostOverviewBot,
  CostOverviewItem,
  CostOverviewMCP,
  CostOverviewUser,
} from '../../services/api-types'
import {
  billedPerUseUSD,
  cacheHitPercent,
  costBasisText,
  inputBreakdown,
  newTokens,
  planEquivalentUSD,
  pricingCoverageText,
  tokenSummary,
} from '../../utils/costTokens'
import CostsScheduleSection from '../workflow/costs/CostsScheduleSection'
import { costAgentLabel } from '../workflow/costs/CostsModelSection'
import { formatTokens } from '../../utils/formatTokens'

type Group = 'user' | 'project' | 'workflow' | 'model' | 'account' | 'bot' | 'mcp' | 'other'
type SortBy = 'tokens' | 'cost' | 'calls'

type ModelRow = {
  modelId: string
  provider: string
  agentLabel: string
  usage: CostAggregate
}

type Row = {
  key: string
  title: string
  badge?: string
  subtitle: string
  ownerEmail?: string
  usage?: CostOverviewAggregate
  item?: CostOverviewItem
  user?: CostOverviewUser
  bot?: CostOverviewBot
  mcp?: CostOverviewMCP
  model?: ModelRow
}

const TABS: { value: Group; label: string }[] = [
  { value: 'user', label: 'Users' },
  { value: 'project', label: 'Projects' },
  { value: 'workflow', label: 'Workflows' },
  { value: 'model', label: 'Models' },
  { value: 'account', label: 'Accounts' },
  { value: 'bot', label: 'Bots' },
  { value: 'mcp', label: 'MCP' },
  { value: 'other', label: 'Other' },
]

const itemGroup = (item: CostOverviewItem): Group => {
  if (item.kind === 'crew' || item.kind === 'product') return 'project'
  if (item.kind === 'workflow') return 'workflow'
  return 'other'
}

const scopeNames: Record<string, string> = {
  workflow_execution: 'Runs',
  pulse: 'Past monitoring',
  builder: 'Builder',
  chat: 'Conversations',
  schedule: 'Schedules',
  tool: 'Tools',
}

const currency = (amount: number) => {
  if (amount > 0 && amount < 0.0001) return '<$0.0001'
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: amount > 0 && amount < 0.01 ? 4 : 2,
    maximumFractionDigits: amount > 0 && amount < 0.01 ? 4 : 2,
  }).format(amount)
}

const compactCostLabel = (usage: Partial<CostAggregate>) => {
  const total = usage.total_cost_usd ?? 0
  const unpriced = Math.max(usage.unpriced_call_count ?? 0, usage.missing_usage_call_count ?? 0)
  if (total === 0 && unpriced > 0) return 'Not priced'
  const basis = costBasisText(usage)
  return `${basis ? '~' : ''}${currency(total)}`
}

function sortUsageRows<T extends { usage?: CostAggregate }>(rows: T[], sortBy: SortBy): T[] {
  return [...rows].sort((a, b) => {
    const ua = a.usage
    const ub = b.usage
    if (!ua || !ub) return 0
    if (sortBy === 'cost') {
      return (ub.total_cost_usd - ua.total_cost_usd) || (newTokens(ub) - newTokens(ua)) || (ub.call_count - ua.call_count)
    }
    if (sortBy === 'calls') {
      return (ub.call_count - ua.call_count) || (newTokens(ub) - newTokens(ua))
    }
    return (newTokens(ub) - newTokens(ua)) || (ub.total_cost_usd - ua.total_cost_usd) || (ub.call_count - ua.call_count)
  })
}

function Metric({ label, value, sub }: { label: string; value: string; sub?: string }) {
  return (
    <div className="rounded-lg border border-border bg-muted/20 px-3 py-2">
      <div className="text-[11px] text-muted-foreground">{label}</div>
      <div className="mt-0.5 text-sm font-semibold tabular-nums text-foreground">{value}</div>
      {sub && <div className="mt-0.5 truncate text-[11px] text-muted-foreground">{sub}</div>}
    </div>
  )
}

function TokenCompositionStrip({ usage }: { usage: Partial<CostAggregate> }) {
  const { total: input, fresh, cached, writes } = inputBreakdown(usage)
  const out = usage.completion_tokens ?? 0
  const grandTotal = input + out
  if (grandTotal <= 0) return null
  const pct = (value: number) => `${Math.max(value > 0 ? 1.5 : 0, (value / grandTotal) * 100)}%`
  return (
    <div className="mt-3 rounded-lg border border-border bg-muted/15 px-3 py-2.5 text-xs">
      <div className="flex h-2 w-full overflow-hidden rounded-full bg-muted" role="img" aria-label="Token composition">
        {fresh > 0 && <div className="h-full bg-violet-500" style={{ width: pct(fresh) }} title={`Fresh input: ${formatTokens(fresh)}`} />}
        {writes > 0 && <div className="h-full bg-amber-400" style={{ width: pct(writes) }} title={`Cache writes: ${formatTokens(writes)}`} />}
        {cached > 0 && <div className="h-full bg-emerald-500/80" style={{ width: pct(cached) }} title={`Cached input: ${formatTokens(cached)}`} />}
        {out > 0 && <div className="h-full bg-sky-400" style={{ width: pct(out) }} title={`Output: ${formatTokens(out)}`} />}
      </div>
      <div className="mt-2 flex flex-wrap items-center gap-x-4 gap-y-1 tabular-nums text-[11px] text-muted-foreground">
        <span className="inline-flex items-center gap-1.5">
          <span className="h-2 w-2 rounded-full bg-violet-500" aria-hidden="true" />
          Fresh <strong className="font-medium text-foreground">{formatTokens(fresh)}</strong>
        </span>
        {writes > 0 && (
          <span className="inline-flex items-center gap-1.5">
            <span className="h-2 w-2 rounded-full bg-amber-400" aria-hidden="true" />
            Cache write <strong className="font-medium text-foreground">{formatTokens(writes)}</strong>
          </span>
        )}
        <span className="inline-flex items-center gap-1.5">
          <span className="h-2 w-2 rounded-full bg-emerald-500/80" aria-hidden="true" />
          Cached read <strong className="font-medium text-foreground">{formatTokens(cached)}</strong>
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="h-2 w-2 rounded-full bg-sky-400" aria-hidden="true" />
          Output <strong className="font-medium text-foreground">{formatTokens(out)}</strong>
        </span>
      </div>
    </div>
  )
}

function Breakdown({ title, rows }: {
  title: string
  rows: { key: string; label: string; usage: CostAggregate }[]
}) {
  if (rows.length === 0) return null
  return (
    <section className="mt-5">
      <h4 className="mb-2 text-sm font-semibold text-foreground">{title}</h4>
      <div className="divide-y divide-border rounded-lg border border-border">
        {rows.map(row => (
          <div key={row.key} className="flex items-start justify-between gap-3 px-3 py-2 text-sm">
            <div className="min-w-0">
              <div className="truncate text-foreground" title={row.label}>{row.label}</div>
              <div className="text-xs text-muted-foreground">
                {tokenSummary(row.usage)}
                {(row.usage.unpriced_call_count ?? 0) > 0 && ` · ${(row.usage.unpriced_call_count ?? 0).toLocaleString()} unpriced`}
              </div>
            </div>
            <div className="shrink-0 text-right tabular-nums">
              <div className="text-xs font-medium text-foreground">{formatTokens(newTokens(row.usage))} new</div>
              <div className="text-xs text-muted-foreground">{compactCostLabel(row.usage)}</div>
            </div>
          </div>
        ))}
      </div>
    </section>
  )
}

function PricingDetail({ usage }: { usage: CostOverviewAggregate }) {
  const parts = [
    { label: 'API billed (provider reported)', value: usage.provider_actual_cost_usd ?? 0 },
    { label: 'API billed (estimated from tokens)', value: usage.token_estimate_cost_usd ?? 0 },
    { label: 'Plan equivalent (not billed)', value: usage.subscription_shadow_cost_usd ?? 0 },
  ].filter(part => part.value > 0)
  const hasUnpriced = (usage.unpriced_call_count ?? 0) > 0 || (usage.missing_usage_call_count ?? 0) > 0
  return (
    <details className="mt-5 rounded-lg border border-border bg-muted/15 px-3 py-2 text-xs">
      <summary className="cursor-pointer font-medium text-muted-foreground hover:text-foreground">
        Pricing details
        {hasUnpriced && <span className="ml-2 text-amber-600 dark:text-amber-400">· {(usage.unpriced_call_count ?? 0).toLocaleString()} unpriced</span>}
      </summary>
      <div className="mt-2.5 space-y-2 text-sm">
        {parts.length > 0 ? (
          <dl className="space-y-1 text-xs">
            {parts.map(part => (
              <div key={part.label} className="flex justify-between gap-3 text-muted-foreground">
                <dt>{part.label}</dt>
                <dd className="tabular-nums font-medium text-foreground">{currency(part.value)}</dd>
              </div>
            ))}
          </dl>
        ) : (
          <p className="text-xs text-muted-foreground">No priced calls recorded.</p>
        )}
        {hasUnpriced && <p className="text-xs text-muted-foreground">{pricingCoverageText(usage)}</p>}
      </div>
    </details>
  )
}

export default function CostExplorer({ data, days, itemLabel }: {
  data: CostOverview
  days: number
  itemLabel: (item: CostOverviewItem) => string
}) {
  const [group, setGroup] = useState<Group>('user')
  const [sortBy, setSortBy] = useState<SortBy>('tokens')
  const [selectedKey, setSelectedKey] = useState<string | null>(null)
  const [search, setSearch] = useState('')

  const workItems = useMemo(
    () => data.items.filter(item => item.total_cost_usd > 0 || item.call_count > 0 || newTokens(item) > 0),
    [data.items],
  )
  const workByID = useMemo(() => new Map(workItems.map(item => [item.id, item])), [workItems])

  const providerRows = useMemo(() => Object.entries(data.by_provider || {})
    .map(([provider, usage]) => ({
      provider,
      label: costAgentLabel(provider === 'unknown' ? '' : provider, '') || provider,
      usage,
    }))
    .filter(row => row.usage.total_cost_usd > 0 || row.usage.call_count > 0 || newTokens(row.usage) > 0)
    .sort((a, b) => newTokens(b.usage) - newTokens(a.usage) || b.usage.total_cost_usd - a.usage.total_cost_usd), [data.by_provider])

  const maxProviderTokens = Math.max(...providerRows.map(row => newTokens(row.usage)), 0)

  const rowsByGroup = useMemo(() => {
    const result: Record<Group, Row[]> = {
      user: [],
      project: [],
      workflow: [],
      model: [],
      account: [],
      bot: [],
      mcp: [],
      other: [],
    }
    for (const user of (data.by_user || []).filter(value => value.total_cost_usd > 0 || value.call_count > 0 || newTokens(value) > 0)) {
      const badge = user.kind === 'team' ? 'Team' : user.kind === 'bot' ? 'Bot' : undefined
      const displayTitle = user.kind === 'team' && user.name.startsWith('Team · ') ? user.name.slice('Team · '.length) : user.name
      result.user.push({
        key: `user:${user.id}`,
        title: displayTitle,
        badge,
        subtitle: `${formatTokens(newTokens(user))} new · ${formatTokens(user.cache_read_tokens ?? 0)} cached`,
        usage: user,
        user,
      })
    }
    for (const item of workItems) {
      result[itemGroup(item)].push({
        key: `work:${item.id}`,
        title: itemLabel(item),
        subtitle: `${formatTokens(newTokens(item))} new · ${formatTokens(item.cache_read_tokens ?? 0)} cached`,
        ownerEmail: item.owner_email,
        usage: item,
        item,
      })
    }
    for (const [modelId, modelUsage] of Object.entries(data.by_model || {})) {
      if (!modelUsage || (modelUsage.total_cost_usd <= 0 && modelUsage.call_count <= 0 && newTokens(modelUsage) <= 0)) continue
      const provider = modelUsage.provider || ''
      const agentLabel = costAgentLabel(provider, modelId)
      result.model.push({
        key: `model:${modelId}`,
        title: modelId,
        badge: agentLabel || undefined,
        subtitle: `${modelUsage.call_count.toLocaleString()} calls · ${formatTokens(modelUsage.cache_read_tokens ?? 0)} cached`,
        usage: modelUsage,
        model: { modelId, provider, agentLabel, usage: modelUsage },
      })
    }
    for (const bot of (data.by_bot || []).filter(value => value.total_cost_usd > 0 || value.call_count > 0 || newTokens(value) > 0)) {
      result.bot.push({
        key: `bot:${bot.id}`,
        title: bot.name,
        subtitle: `${formatTokens(newTokens(bot))} new · ${formatTokens(bot.cache_read_tokens ?? 0)} cached`,
        usage: bot,
        bot,
      })
    }
    for (const mcp of [...(data.by_mcp || [])].filter(value => value.calls > 0).sort((a, b) => b.calls - a.calls)) {
      result.mcp.push({
        key: `mcp:${mcp.server}`,
        title: mcp.server,
        subtitle: `${mcp.calls.toLocaleString()} tool calls`,
        mcp,
      })
    }
    for (const kind of ['user', 'project', 'workflow', 'model', 'bot', 'other'] as const) {
      result[kind] = sortUsageRows(result[kind], sortBy)
    }
    return result
  }, [data, itemLabel, workItems, sortBy])

  const accountCount = useMemo(
    () => (data.by_account || []).reduce((sum, provider) => sum + (provider.accounts?.length ?? 0), 0),
    [data.by_account],
  )

  const visibleTabs = TABS.filter(tab => {
    if (tab.value === 'other') return rowsByGroup.other.length > 0
    if (tab.value === 'account') return accountCount > 0
    return true
  })

  const tabCount = (value: Group) => (value === 'account' ? accountCount : rowsByGroup[value].length)

  const rows = rowsByGroup[group].filter(row =>
    `${row.title} ${row.badge ?? ''} ${row.ownerEmail ?? ''} ${row.subtitle}`.toLowerCase().includes(search.toLowerCase()),
  )
  const selected = rows.find(row => row.key === selectedKey) || rows[0]

  const openWork = (id: string) => {
    const item = workByID.get(id)
    if (!item) return
    setGroup(itemGroup(item))
    setSelectedKey(`work:${id}`)
    setSearch('')
  }

  const openUser = (id: string) => {
    setGroup('user')
    setSelectedKey(`user:${id}`)
    setSearch('')
  }

  const conversations = (data.by_conversation || []).filter(row => {
    if (selected?.user) return row.user_id === selected.user.id
    const work = selected?.item?.id || selected?.bot?.workflow
    if (!work) return false
    if (selected?.bot && (row.user_id !== selected.bot.user_id || row.source_platform !== selected.bot.platform)) return false
    if (work === 'other') return !data.items.some(item => item.id !== 'other' && (row.workflow_id === item.id || row.workflow_id.startsWith(item.id + '/')))
    return row.workflow_id === work || row.workflow_id.startsWith(work + '/')
  })

  const usage = selected?.usage
  const scopeRows = selected?.item || selected?.user
    ? Object.entries(selected.item?.by_scope || selected.user?.by_scope || {})
      .filter(([, value]) => value.call_count > 0 || value.total_cost_usd > 0)
      .map(([key, value]) => ({ key, label: scopeNames[key] || key, usage: value }))
      .sort((a, b) => newTokens(b.usage) - newTokens(a.usage) || b.usage.total_cost_usd - a.usage.total_cost_usd)
    : []

  const modelRows = selected?.item || selected?.user
    ? Object.entries(selected.item?.by_model || selected.user?.by_model || {})
      .filter(([, value]) => value.call_count > 0 || value.total_cost_usd > 0)
      .map(([key, value]) => {
        const agent = costAgentLabel(value.provider || '', key)
        return { key, label: `${agent} · ${key}${agent === 'Cursor' ? ' · estimated' : ''}`, usage: value }
      })
      .sort((a, b) => newTokens(b.usage) - newTokens(a.usage) || b.usage.total_cost_usd - a.usage.total_cost_usd)
    : []

  // For the Models tab: find which users and projects used the selected model.
  const modelUsers = useMemo(() => {
    if (!selected?.model) return []
    const id = selected.model.modelId
    return (data.by_user || [])
      .filter(user => user.by_model?.[id])
      .map(user => ({ id: user.id, name: user.name, usage: user.by_model![id] }))
      .sort((a, b) => newTokens(b.usage) - newTokens(a.usage))
  }, [selected, data.by_user])

  const modelWorks = useMemo(() => {
    if (!selected?.model) return []
    const id = selected.model.modelId
    return workItems
      .filter(item => item.by_model?.[id])
      .map(item => ({ id: item.id, name: itemLabel(item), kind: item.kind, usage: item.by_model![id] }))
      .sort((a, b) => newTokens(b.usage) - newTokens(a.usage))
  }, [selected, workItems, itemLabel])

  const activeTabLabel = TABS.find(tab => tab.value === group)?.label.toLowerCase() ?? 'items'

  return (
    <section className="mt-5">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border pb-2">
        <div role="group" aria-label="Cost view" className="flex max-w-full gap-1 overflow-x-auto">
          {visibleTabs.map(tab => (
            <button
              key={tab.value}
              type="button"
              onClick={() => { setGroup(tab.value); setSelectedKey(null); setSearch('') }}
              aria-pressed={group === tab.value}
              className={`shrink-0 rounded-md px-3 py-1.5 text-sm font-medium transition-colors ${
                group === tab.value
                  ? 'bg-violet-50 text-violet-700 dark:bg-violet-500/20 dark:text-violet-200'
                  : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground'
              }`}
            >
              {tab.label} <span className="ml-1 text-xs opacity-70">{tabCount(tab.value)}</span>
            </button>
          ))}
        </div>

        {group !== 'account' && group !== 'mcp' && (
          <div role="group" aria-label="Sort by" className="inline-flex items-center rounded-lg border border-border p-0.5 text-xs">
            {([
              { value: 'tokens', label: 'Tokens' },
              { value: 'cost', label: 'Cost' },
              { value: 'calls', label: 'Calls' },
            ] as const).map(option => (
              <button
                key={option.value}
                type="button"
                onClick={() => setSortBy(option.value)}
                aria-pressed={sortBy === option.value}
                className={`rounded-md px-2 py-1 font-medium transition-colors ${
                  sortBy === option.value
                    ? 'bg-muted text-foreground'
                    : 'text-muted-foreground hover:text-foreground'
                }`}
              >
                {option.label}
              </button>
            ))}
          </div>
        )}
      </div>

      {group === 'account' ? (
        <div className="mt-4 rounded-xl border border-border bg-card p-4">
          <p className="mb-3 text-xs text-muted-foreground">
            LLM usage grouped by provider account. Shared accounts you do not own show only your usage. Expand an account to see where it was used and by whom.
          </p>
          <AccountCostList providers={data.by_account ?? []} />
        </div>
      ) : (
        <>
          {group === 'model' && providerRows.length > 0 && (
            <div className="mt-4 rounded-xl border border-border bg-card p-4">
              <h4 className="mb-2.5 text-xs font-semibold uppercase tracking-wide text-muted-foreground">By provider</h4>
              <div className="space-y-2">
                {providerRows.map(row => (
                  <div key={row.provider} className="grid grid-cols-[8.5rem_minmax(0,1fr)_9.5rem] items-center gap-3 text-xs">
                    <span className="truncate font-medium text-foreground">{row.label}</span>
                    <div className="h-2 overflow-hidden rounded-full bg-muted">
                      <div
                        className="h-full rounded-full bg-violet-500/85"
                        style={{ width: `${maxProviderTokens > 0 ? Math.max(2, (newTokens(row.usage) / maxProviderTokens) * 100) : 0}%` }}
                      />
                    </div>
                    <span className="text-right tabular-nums text-muted-foreground">
                      <strong className="font-medium text-foreground">{formatTokens(newTokens(row.usage))}</strong> · {compactCostLabel(row.usage)}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          )}

          <div className="mt-4 grid gap-4 lg:grid-cols-[minmax(16rem,0.82fr)_minmax(0,1.45fr)]">
            <div className="min-w-0">
              <input
                type="search"
                value={search}
                onChange={event => setSearch(event.target.value)}
                aria-label={`Find ${activeTabLabel}`}
                placeholder={`Find ${activeTabLabel}…`}
                className="mb-2 w-full rounded-lg border border-border bg-card px-3 py-2 text-sm text-foreground outline-none focus:border-violet-400"
              />
              {rows.length === 0 ? (
                <p className="rounded-lg border border-dashed border-border px-3 py-8 text-center text-sm text-muted-foreground">
                  {search ? 'No matching entries.' : `No ${activeTabLabel} recorded in the last ${days} days.`}
                </p>
              ) : (
                <div className="max-h-[44rem] space-y-1 overflow-y-auto rounded-xl border border-border bg-card p-1.5">
                  {rows.map(row => {
                    const hasUnpriced = (row.usage?.unpriced_call_count ?? 0) > 0
                    return (
                      <button
                        key={row.key}
                        type="button"
                        onClick={() => setSelectedKey(row.key)}
                        aria-pressed={selected?.key === row.key}
                        className={`flex w-full items-start justify-between gap-3 rounded-lg px-3 py-2.5 text-left transition-colors ${
                          selected?.key === row.key
                            ? 'bg-violet-50 ring-1 ring-violet-200 dark:bg-violet-500/15 dark:ring-violet-500/30'
                            : 'hover:bg-muted/50'
                        }`}
                      >
                        <span className="min-w-0">
                          <span className="flex items-center gap-1.5">
                            <span className="truncate text-sm font-medium text-foreground" title={row.title}>{row.title}</span>
                            {row.badge && (
                              <span className="shrink-0 rounded bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
                                {row.badge}
                              </span>
                            )}
                          </span>
                          <span className="mt-0.5 block text-xs text-muted-foreground">{row.subtitle}</span>
                          {row.ownerEmail && <span className="block truncate text-[11px] text-muted-foreground">Owner: {row.ownerEmail}</span>}
                        </span>
                        <span className="shrink-0 text-right tabular-nums">
                          {row.mcp ? (
                            <>
                              <span className="block text-sm font-semibold text-foreground">{row.mcp.calls.toLocaleString()}</span>
                              <span className="block text-[11px] text-muted-foreground">
                                {row.mcp.recorded_cost_usd > 0 ? currency(row.mcp.recorded_cost_usd) : 'No charge'}
                              </span>
                            </>
                          ) : (
                            <>
                              <span className="block text-sm font-semibold text-foreground">
                                {sortBy === 'cost'
                                  ? compactCostLabel(row.usage!)
                                  : sortBy === 'calls'
                                    ? `${row.usage!.call_count.toLocaleString()} calls`
                                    : formatTokens(newTokens(row.usage!))}
                              </span>
                              <span className="inline-flex items-center justify-end gap-1 text-[11px] text-muted-foreground">
                                {sortBy === 'cost' ? formatTokens(newTokens(row.usage!)) : compactCostLabel(row.usage!)}
                                {hasUnpriced && (
                                  <span
                                    className="inline-block h-1.5 w-1.5 rounded-full bg-amber-500"
                                    title={`${row.usage!.unpriced_call_count!.toLocaleString()} calls without a price`}
                                  />
                                )}
                              </span>
                            </>
                          )}
                        </span>
                      </button>
                    )
                  })}
                </div>
              )}
            </div>

            {selected && (
              <div className="min-w-0 rounded-xl border border-border bg-card p-4 sm:p-5">
                <div className="mb-3 flex flex-wrap items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <h3 className="break-words text-lg font-semibold text-foreground">{selected.title}</h3>
                      {selected.badge && (
                        <span className="rounded bg-muted px-1.5 py-0.5 text-xs font-medium text-muted-foreground">
                          {selected.badge}
                        </span>
                      )}
                    </div>
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      Last {days} days
                      {usage ? ` · ${usage.call_count.toLocaleString()} ${usage.call_count === 1 ? 'call' : 'calls'}` : ''}
                      {selected.ownerEmail ? ` · Owner: ${selected.ownerEmail}` : ''}
                    </p>
                  </div>
                </div>

                {usage ? (
                  <>
                    <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                      <Metric
                        label="New tokens"
                        value={formatTokens(newTokens(usage))}
                        sub={`${formatTokens(usage.completion_tokens ?? 0)} out`}
                      />
                      <Metric
                        label="Cache reuse"
                        value={cacheHitPercent(usage) !== null ? `${cacheHitPercent(usage)!.toFixed(1)}%` : '—'}
                        sub={`${formatTokens(usage.cache_read_tokens ?? 0)} read`}
                      />
                      <Metric
                        label="API billed"
                        value={currency(billedPerUseUSD(usage))}
                        sub={billedPerUseUSD(usage) > 0 ? 'Pay per use' : 'None'}
                      />
                      <Metric
                        label="Plan equivalent"
                        value={planEquivalentUSD(usage) > 0 ? `~${currency(planEquivalentUSD(usage))}` : '$0.00'}
                        sub={planEquivalentUSD(usage) > 0 ? 'Not billed' : 'None'}
                      />
                    </div>

                    <TokenCompositionStrip usage={usage} />

                    <CostConversations key={selected.key} rows={conversations} />

                    {selected.model && (
                      <>
                        {modelUsers.length > 0 && (
                          <section className="mt-5">
                            <h4 className="mb-2 text-sm font-semibold text-foreground">Users on this model</h4>
                            <div className="space-y-1">
                              {modelUsers.map(actor => (
                                <button
                                  key={actor.id}
                                  type="button"
                                  onClick={() => openUser(actor.id)}
                                  className="flex w-full items-center justify-between gap-3 rounded-lg border border-border px-3 py-2 text-left text-sm hover:border-violet-300 dark:hover:border-violet-500/40"
                                >
                                  <span className="min-w-0 truncate text-foreground">
                                    {actor.name} <span className="text-xs text-muted-foreground">· {actor.usage.call_count.toLocaleString()} calls</span>
                                  </span>
                                  <span className="shrink-0 text-right text-xs tabular-nums">
                                    <span className="font-medium text-foreground">{formatTokens(newTokens(actor.usage))} new</span>
                                    <span className="ml-2 text-muted-foreground">{compactCostLabel(actor.usage)}</span>
                                  </span>
                                </button>
                              ))}
                            </div>
                          </section>
                        )}
                        {modelWorks.length > 0 && (
                          <section className="mt-5">
                            <h4 className="mb-2 text-sm font-semibold text-foreground">Projects & workflows using this model</h4>
                            <div className="space-y-1">
                              {modelWorks.map(work => (
                                <button
                                  key={work.id}
                                  type="button"
                                  onClick={() => openWork(work.id)}
                                  className="flex w-full items-center justify-between gap-3 rounded-lg border border-border px-3 py-2 text-left text-sm hover:border-violet-300 dark:hover:border-violet-500/40"
                                >
                                  <span className="min-w-0 truncate text-foreground">
                                    {work.name} <span className="text-xs text-muted-foreground">· {work.kind === 'crew' ? 'project' : work.kind}</span>
                                  </span>
                                  <span className="shrink-0 text-right text-xs tabular-nums">
                                    <span className="font-medium text-foreground">{formatTokens(newTokens(work.usage))} new</span>
                                    <span className="ml-2 text-muted-foreground">{compactCostLabel(work.usage)}</span>
                                  </span>
                                </button>
                              ))}
                            </div>
                          </section>
                        )}
                      </>
                    )}

                    <Breakdown title="Models" rows={modelRows} />
                    <Breakdown title="Activity" rows={scopeRows} />

                    {selected.item?.by_source && (
                      <div className="mt-5">
                        <CostsScheduleSection scopedCosts={{ by_source: selected.item.by_source }} />
                      </div>
                    )}

                    {selected.user && (selected.user.by_work?.length ?? 0) > 0 && (
                      <section className="mt-5">
                        <h4 className="mb-2 text-sm font-semibold text-foreground">Where this user worked</h4>
                        <div className="space-y-1">
                          {selected.user.by_work?.map(work => (
                            <button
                              key={work.id}
                              type="button"
                              onClick={() => openWork(work.id)}
                              className="flex w-full items-center justify-between gap-3 rounded-lg border border-border px-3 py-2 text-left text-sm hover:border-violet-300 dark:hover:border-violet-500/40"
                            >
                              <span className="min-w-0 truncate text-foreground">
                                {workByID.get(work.id) ? itemLabel(workByID.get(work.id)!) : work.name}
                                <span className="text-xs text-muted-foreground"> · {work.kind === 'crew' ? 'project' : work.kind}</span>
                              </span>
                              <span className="shrink-0 text-right text-xs tabular-nums">
                                <span className="font-medium text-foreground">{formatTokens(newTokens(work))} new</span>
                                <span className="ml-2 text-muted-foreground">{compactCostLabel(work)}</span>
                              </span>
                            </button>
                          ))}
                        </div>
                      </section>
                    )}

                    {selected.item && (selected.item.by_user?.length ?? 0) > 0 && (
                      <section className="mt-5">
                        <h4 className="mb-2 text-sm font-semibold text-foreground">
                          Users in this {selected.item.kind === 'workflow' ? 'workflow' : 'project'}
                        </h4>
                        <div className="space-y-1">
                          {selected.item.by_user?.map(actor => (
                            <button
                              key={actor.id}
                              type="button"
                              onClick={() => openUser(actor.id)}
                              className="flex w-full items-center justify-between gap-3 rounded-lg border border-border px-3 py-2 text-left text-sm hover:border-violet-300 dark:hover:border-violet-500/40"
                            >
                              <span className="min-w-0 truncate text-foreground">
                                {actor.name} <span className="text-xs text-muted-foreground">· {formatTokens(newTokens(actor))} new</span>
                              </span>
                              <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{compactCostLabel(actor)}</span>
                            </button>
                          ))}
                        </div>
                      </section>
                    )}

                    {selected.item && (selected.item.by_bot?.length ?? 0) > 0 && (
                      <Breakdown
                        title="Bot activity"
                        rows={(selected.item.by_bot || []).map(bot => ({ key: bot.id, label: bot.name, usage: bot }))}
                      />
                    )}
                    {selected.item && (selected.item.by_mcp?.length ?? 0) > 0 && (
                      <section className="mt-5">
                        <h4 className="mb-2 text-sm font-semibold text-foreground">MCP calls</h4>
                        <div className="space-y-1 text-sm text-muted-foreground">
                          {selected.item.by_mcp?.map(mcp => (
                            <div key={mcp.server} className="flex justify-between gap-3">
                              <span>{mcp.server} · {mcp.calls.toLocaleString()} calls</span>
                              <span className="tabular-nums text-foreground">
                                {mcp.recorded_cost_usd > 0 ? currency(mcp.recorded_cost_usd) : 'None recorded'}
                              </span>
                            </div>
                          ))}
                        </div>
                      </section>
                    )}
                    {selected.bot && <p className="mt-4 text-xs text-muted-foreground">External channel delivery fees are not included.</p>}
                    {selected.bot && (
                      <button
                        type="button"
                        onClick={() => openWork(selected.bot!.workflow)}
                        className="mt-3 text-sm font-medium text-violet-700 hover:underline dark:text-violet-300"
                      >
                        View related project or workflow →
                      </button>
                    )}

                    <PricingDetail usage={usage} />
                  </>
                ) : selected.mcp && (
                  <>
                    <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
                      <Metric label="MCP calls" value={selected.mcp.calls.toLocaleString()} />
                      <Metric label="Unpriced calls" value={selected.mcp.unpriced_calls.toLocaleString()} />
                      <Metric
                        label="Known service charge"
                        value={selected.mcp.recorded_cost_usd > 0 ? currency(selected.mcp.recorded_cost_usd) : 'None recorded'}
                      />
                    </div>
                    {(selected.mcp.by_user?.length ?? 0) > 0 && (
                      <section className="mt-5">
                        <h4 className="mb-2 text-sm font-semibold text-foreground">Users who accessed this MCP</h4>
                        <div className="divide-y divide-border rounded-lg border border-border">
                          {selected.mcp.by_user?.map(actor => (
                            <div key={actor.id} className="flex items-start justify-between gap-3 px-3 py-2 text-sm">
                              <div className="min-w-0 break-words text-foreground">
                                <div>{actor.name}</div>
                                {actor.email && actor.email !== actor.name && (
                                  <div className="break-all text-xs text-muted-foreground">{actor.email}</div>
                                )}
                                <div className="text-xs text-muted-foreground">{actor.calls.toLocaleString()} tool calls</div>
                              </div>
                              <span className="shrink-0 tabular-nums text-foreground">
                                {actor.recorded_cost_usd > 0 ? currency(actor.recorded_cost_usd) : 'None recorded'}
                              </span>
                            </div>
                          ))}
                        </div>
                      </section>
                    )}
                    <p className="mt-4 text-xs text-muted-foreground">
                      Model tokens used to process tool results remain in LLM usage totals.
                    </p>
                  </>
                )}
              </div>
            )}
          </div>
        </>
      )}
    </section>
  )
}
