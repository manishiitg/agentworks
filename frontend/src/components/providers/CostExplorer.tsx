import CostConversations from './CostConversations'
import { useMemo, useState } from 'react'
import type {
  CostAggregate,
  CostOverview,
  CostOverviewAggregate,
  CostOverviewItem,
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

export type CostTeamMember = {
  user_id: string
  name: string
  email?: string
}

export type CostTeam = {
  id: string
  name: string
  people: CostTeamMember[]
}

type Group = 'project' | 'team' | 'person'
type SortBy = 'tokens' | 'cost' | 'calls'

type TeamSummary = {
  id: string
  name: string
  members: Array<{ id: string; name: string; usage: CostOverviewUser }>
  usage: CostOverviewAggregate
  byModel: Record<string, CostAggregate>
  byScope: Record<string, CostAggregate>
}

type Row = {
  key: string
  title: string
  badge?: string
  subtitle: string
  ownerEmail?: string
  usage: CostOverviewAggregate
  item?: CostOverviewItem
  user?: CostOverviewUser
  team?: TeamSummary
}

const TABS: { value: Group; label: string }[] = [
  { value: 'project', label: 'Projects' },
  { value: 'team', label: 'Teams' },
  { value: 'person', label: 'People' },
]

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

function addAggregate(target: CostAggregate, source: Partial<CostAggregate>) {
  target.prompt_tokens = (target.prompt_tokens ?? 0) + (source.prompt_tokens ?? 0)
  target.completion_tokens = (target.completion_tokens ?? 0) + (source.completion_tokens ?? 0)
  target.cache_read_tokens = (target.cache_read_tokens ?? 0) + (source.cache_read_tokens ?? 0)
  target.cache_write_tokens = (target.cache_write_tokens ?? 0) + (source.cache_write_tokens ?? 0)
  target.reasoning_tokens = (target.reasoning_tokens ?? 0) + (source.reasoning_tokens ?? 0)
  target.total_cost_usd = (target.total_cost_usd ?? 0) + (source.total_cost_usd ?? 0)
  target.provider_actual_cost_usd = (target.provider_actual_cost_usd ?? 0) + (source.provider_actual_cost_usd ?? 0)
  target.token_estimate_cost_usd = (target.token_estimate_cost_usd ?? 0) + (source.token_estimate_cost_usd ?? 0)
  target.subscription_shadow_cost_usd = (target.subscription_shadow_cost_usd ?? 0) + (source.subscription_shadow_cost_usd ?? 0)
  target.call_count = (target.call_count ?? 0) + (source.call_count ?? 0)
  target.unpriced_call_count = (target.unpriced_call_count ?? 0) + (source.unpriced_call_count ?? 0)
  target.missing_usage_call_count = (target.missing_usage_call_count ?? 0) + (source.missing_usage_call_count ?? 0)
  if (source.provider && !target.provider) target.provider = source.provider
}

function emptyAggregate(): CostOverviewAggregate {
  return {
    prompt_tokens: 0,
    completion_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    reasoning_tokens: 0,
    total_cost_usd: 0,
    provider_actual_cost_usd: 0,
    token_estimate_cost_usd: 0,
    subscription_shadow_cost_usd: 0,
    call_count: 0,
    unpriced_call_count: 0,
    missing_usage_call_count: 0,
  }
}

function sortUsageRows<T extends { usage: CostAggregate }>(rows: T[], sortBy: SortBy): T[] {
  return [...rows].sort((a, b) => {
    const ua = a.usage
    const ub = b.usage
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

export default function CostExplorer({ data, days, itemLabel, teams = [] }: {
  data: CostOverview
  days: number
  itemLabel: (item: CostOverviewItem) => string
  teams?: CostTeam[]
}) {
  const [group, setGroup] = useState<Group>('project')
  const [sortBy, setSortBy] = useState<SortBy>('tokens')
  const [selectedKey, setSelectedKey] = useState<string | null>(null)
  const [search, setSearch] = useState('')

  const projectItems = useMemo(
    () =>
      data.items.filter(
        item =>
          (item.kind === 'crew' || item.kind === 'product') &&
          (item.total_cost_usd > 0 || item.call_count > 0 || newTokens(item) > 0),
      ),
    [data.items],
  )
  const projectByID = useMemo(() => new Map(projectItems.map(item => [item.id, item])), [projectItems])

  const rowsByGroup = useMemo(() => {
    const result: Record<Group, Row[]> = {
      project: [],
      team: [],
      person: [],
    }

    const activeUsers = (data.by_user || []).filter(
      value => value.total_cost_usd > 0 || value.call_count > 0 || newTokens(value) > 0,
    )
    const userByID = new Map<string, CostOverviewUser>()

    for (const user of activeUsers) {
      if (user.kind === 'bot') continue
      if (user.kind === 'team') {
        const displayTitle = user.name.startsWith('Team · ') ? user.name.slice('Team · '.length) : user.name
        result.team.push({
          key: `team-legacy:${user.id}`,
          title: displayTitle,
          subtitle: `${formatTokens(newTokens(user))} new · ${formatTokens(user.cache_read_tokens ?? 0)} cached`,
          usage: user,
          team: {
            id: user.id,
            name: displayTitle,
            members: [],
            usage: user,
            byModel: user.by_model || {},
            byScope: user.by_scope || {},
          },
        })
        continue
      }
      userByID.set(user.id, user)
      result.person.push({
        key: `person:${user.id}`,
        title: user.name,
        subtitle: `${formatTokens(newTokens(user))} new · ${formatTokens(user.cache_read_tokens ?? 0)} cached`,
        usage: user,
        user,
      })
    }

    // Aggregate Organization Teams spend from their active members
    const existingTeamNames = new Set(result.team.map(row => row.title.toLowerCase()))
    for (const team of teams) {
      if (existingTeamNames.has(team.name.toLowerCase())) continue
      const sum = emptyAggregate()
      const byModel: Record<string, CostAggregate> = {}
      const byScope: Record<string, CostAggregate> = {}
      const members: TeamSummary['members'] = []
      const seenMembers = new Set<string>()

      for (const member of team.people || []) {
        if (!member.user_id || seenMembers.has(member.user_id)) continue
        seenMembers.add(member.user_id)
        const usage = userByID.get(member.user_id)
        if (!usage) continue
        addAggregate(sum, usage)
        for (const [modelId, modelUsage] of Object.entries(usage.by_model || {})) {
          if (!byModel[modelId]) byModel[modelId] = emptyAggregate()
          addAggregate(byModel[modelId], modelUsage)
        }
        for (const [scopeKey, scopeUsage] of Object.entries(usage.by_scope || {})) {
          if (!byScope[scopeKey]) byScope[scopeKey] = emptyAggregate()
          addAggregate(byScope[scopeKey], scopeUsage)
        }
        members.push({ id: member.user_id, name: member.name || usage.name, usage })
      }

      if (sum.call_count <= 0 && sum.total_cost_usd <= 0 && newTokens(sum) <= 0) continue
      members.sort((a, b) => newTokens(b.usage) - newTokens(a.usage) || b.usage.total_cost_usd - a.usage.total_cost_usd)

      result.team.push({
        key: `team:${team.id}`,
        title: team.name,
        badge: `${members.length} ${members.length === 1 ? 'person' : 'people'}`,
        subtitle: `${formatTokens(newTokens(sum))} new · ${formatTokens(sum.cache_read_tokens ?? 0)} cached`,
        usage: sum,
        team: {
          id: team.id,
          name: team.name,
          members,
          usage: sum,
          byModel,
          byScope,
        },
      })
    }

    for (const item of projectItems) {
      result.project.push({
        key: `project:${item.id}`,
        title: itemLabel(item),
        subtitle: `${formatTokens(newTokens(item))} new · ${formatTokens(item.cache_read_tokens ?? 0)} cached`,
        ownerEmail: item.owner_email,
        usage: item,
        item,
      })
    }

    for (const kind of ['project', 'team', 'person'] as const) {
      result[kind] = sortUsageRows(result[kind], sortBy)
    }
    return result
  }, [data.by_user, teams, projectItems, itemLabel, sortBy])

  const rows = rowsByGroup[group].filter(row =>
    `${row.title} ${row.badge ?? ''} ${row.ownerEmail ?? ''} ${row.subtitle}`.toLowerCase().includes(search.toLowerCase()),
  )
  const selected = rows.find(row => row.key === selectedKey) || rows[0]

  const openProject = (id: string) => {
    if (!projectByID.has(id)) return
    setGroup('project')
    setSelectedKey(`project:${id}`)
    setSearch('')
  }

  const openPerson = (id: string) => {
    setGroup('person')
    setSelectedKey(`person:${id}`)
    setSearch('')
  }

  const conversations = (data.by_conversation || []).filter(row => {
    if (selected?.user) return row.user_id === selected.user.id
    if (selected?.team) {
      const ids = new Set(selected.team.members.map(m => m.id))
      return Boolean(row.user_id && ids.has(row.user_id))
    }
    const work = selected?.item?.id
    if (!work) return false
    return row.workflow_id === work || row.workflow_id.startsWith(work + '/')
  })

  const usage = selected?.usage
  const rawScopeMap = selected?.item?.by_scope || selected?.user?.by_scope || selected?.team?.byScope || {}
  const scopeRows = Object.entries(rawScopeMap)
    .filter(([, value]) => value.call_count > 0 || value.total_cost_usd > 0)
    .map(([key, value]) => ({ key, label: scopeNames[key] || key, usage: value }))
    .sort((a, b) => newTokens(b.usage) - newTokens(a.usage) || b.usage.total_cost_usd - a.usage.total_cost_usd)

  const rawModelMap = selected?.item?.by_model || selected?.user?.by_model || selected?.team?.byModel || {}
  const modelRows = Object.entries(rawModelMap)
    .filter(([, value]) => value.call_count > 0 || value.total_cost_usd > 0)
    .map(([key, value]) => {
      const agent = costAgentLabel(value.provider || '', key)
      return { key, label: `${agent} · ${key}${agent === 'Cursor' ? ' · estimated' : ''}`, usage: value }
    })
    .sort((a, b) => newTokens(b.usage) - newTokens(a.usage) || b.usage.total_cost_usd - a.usage.total_cost_usd)

  const activeTabLabel = TABS.find(tab => tab.value === group)?.label.toLowerCase() ?? 'items'

  return (
    <section className="mt-5">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border pb-2">
        <div role="group" aria-label="Cost view" className="flex max-w-full gap-1 overflow-x-auto">
          {TABS.map(tab => (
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
              {tab.label} <span className="ml-1 text-xs opacity-70">{rowsByGroup[tab.value].length}</span>
            </button>
          ))}
        </div>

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
      </div>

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
                const hasUnpriced = (row.usage.unpriced_call_count ?? 0) > 0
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
                      <span className="block text-sm font-semibold text-foreground">
                        {sortBy === 'cost'
                          ? compactCostLabel(row.usage)
                          : sortBy === 'calls'
                            ? `${row.usage.call_count.toLocaleString()} calls`
                            : formatTokens(newTokens(row.usage))}
                      </span>
                      <span className="inline-flex items-center justify-end gap-1 text-[11px] text-muted-foreground">
                        {sortBy === 'cost' ? formatTokens(newTokens(row.usage)) : compactCostLabel(row.usage)}
                        {hasUnpriced && (
                          <span
                            className="inline-block h-1.5 w-1.5 rounded-full bg-amber-500"
                            title={`${row.usage.unpriced_call_count!.toLocaleString()} calls without a price`}
                          />
                        )}
                      </span>
                    </span>
                  </button>
                )
              })}
            </div>
          )}
        </div>

        {selected && usage && (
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
                  Last {days} days · {usage.call_count.toLocaleString()} {usage.call_count === 1 ? 'call' : 'calls'}
                  {selected.ownerEmail ? ` · Owner: ${selected.ownerEmail}` : ''}
                </p>
              </div>
            </div>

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

            {selected.team && selected.team.members.length > 0 && (
              <section className="mt-5">
                <h4 className="mb-2 text-sm font-semibold text-foreground">People in this team</h4>
                <div className="space-y-1">
                  {selected.team.members.map(member => (
                    <button
                      key={member.id}
                      type="button"
                      onClick={() => openPerson(member.id)}
                      className="flex w-full items-center justify-between gap-3 rounded-lg border border-border px-3 py-2 text-left text-sm hover:border-violet-300 dark:hover:border-violet-500/40"
                    >
                      <span className="min-w-0 truncate text-foreground">
                        {member.name} <span className="text-xs text-muted-foreground">· {formatTokens(newTokens(member.usage))} new</span>
                      </span>
                      <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{compactCostLabel(member.usage)}</span>
                    </button>
                  ))}
                </div>
              </section>
            )}

            {selected.user && (selected.user.by_work?.length ?? 0) > 0 && (
              <section className="mt-5">
                <h4 className="mb-2 text-sm font-semibold text-foreground">Projects</h4>
                <div className="space-y-1">
                  {selected.user.by_work
                    ?.filter(work => work.kind === 'crew' || work.kind === 'product' || projectByID.has(work.id))
                    .map(work => (
                      <button
                        key={work.id}
                        type="button"
                        onClick={() => openProject(work.id)}
                        className="flex w-full items-center justify-between gap-3 rounded-lg border border-border px-3 py-2 text-left text-sm hover:border-violet-300 dark:hover:border-violet-500/40"
                      >
                        <span className="min-w-0 truncate text-foreground">
                          {projectByID.get(work.id) ? itemLabel(projectByID.get(work.id)!) : work.name}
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
                <h4 className="mb-2 text-sm font-semibold text-foreground">People in this project</h4>
                <div className="space-y-1">
                  {selected.item.by_user?.map(actor => (
                    <button
                      key={actor.id}
                      type="button"
                      onClick={() => openPerson(actor.id)}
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

            <Breakdown title="Models" rows={modelRows} />
            <Breakdown title="Activity" rows={scopeRows} />

            {selected.item?.by_source && (
              <div className="mt-5">
                <CostsScheduleSection scopedCosts={{ by_source: selected.item.by_source }} />
              </div>
            )}

            <PricingDetail usage={usage} />
          </div>
        )}
      </div>
    </section>
  )
}
