import { useCallback, useEffect, useMemo, useState } from 'react'
import { AlertCircle, ChevronDown, ChevronRight, CircleAlert, Download, Loader2, RefreshCw } from 'lucide-react'
import api, { agentApi } from '../../services/api'
import type { CostAggregate, CostOverview, CostOverviewItem } from '../../services/api-types'
import { costAgentLabel } from '../workflow/costs/CostsModelSection'
import type { WorkSession } from '../../products/work/workSessions'
import CostExplorer, { type CostTeam } from './CostExplorer'
import CostDailyChart from './CostDailyChart'
import {
  billedPerUseUSD,
  cacheHitPercent,
  inputBreakdown,
  newTokens,
  planEquivalentUSD,
} from '../../utils/costTokens'
import { formatTokens } from '../../utils/formatTokens'
import { TID } from '../../testids'

const RANGES = [
  { days: 7, label: '7 days' },
  { days: 30, label: '30 days' },
  { days: 90, label: '90 days' },
] as const

const overviewCurrency = (amount: number) => {
  if (amount > 0 && amount < 0.0001) return '<$0.0001'
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: amount > 0 && amount < 0.01 ? 4 : 2,
    maximumFractionDigits: amount > 0 && amount < 0.01 ? 4 : 2,
  }).format(amount)
}

// Use local calendar dates to match the ledger's display-timezone day buckets.
const localDate = (date: Date) => {
  const y = date.getFullYear()
  const m = String(date.getMonth() + 1).padStart(2, '0')
  const d = String(date.getDate()).padStart(2, '0')
  return `${y}-${m}-${d}`
}

const costRangeBounds = (days: number, now = new Date()) => {
  const from = new Date(now.getFullYear(), now.getMonth(), now.getDate() - (days - 1))
  return { from: localDate(from), to: localDate(now) }
}

const formatDelta = (current: number, previous?: number): string | null => {
  if (previous === undefined || previous <= 0) return null
  const pct = ((current - previous) / previous) * 100
  if (!Number.isFinite(pct) || Math.abs(pct) < 0.5) return '0% vs prev'
  return `${pct > 0 ? '+' : ''}${Math.round(pct)}% vs prev`
}

// Crew rows arrive keyed by project folder; the Crew list supplies names.
const crewProjectId = (workspacePath: string) => {
  for (const marker of ['Chats/Work/projects/', 'Crew/']) {
    const index = workspacePath.indexOf(marker)
    if (index >= 0 && (index === 0 || workspacePath[index - 1] === '/')) return workspacePath.slice(index + marker.length).split('/')[0]
  }
  return ''
}

const csvCell = (value: string | number) => {
  const str = String(value)
  return /[",\n\r]/.test(str) ? `"${str.replace(/"/g, '""')}"` : str
}

function downloadCostCSV(data: CostOverview, days: number) {
  const lines: string[] = [
    ['Section', 'Name', 'Provider_or_Kind', 'Calls', 'Unpriced_Calls', 'Fresh_Input', 'Cache_Write', 'Cached_Read', 'Output', 'API_Billed_USD', 'Plan_Equivalent_USD'].join(','),
  ]
  const pushRow = (section: string, name: string, meta: string, usage: Partial<CostAggregate>) => {
    const { fresh, writes, cached } = inputBreakdown(usage)
    lines.push([
      section,
      name,
      meta,
      usage.call_count ?? 0,
      usage.unpriced_call_count ?? 0,
      fresh,
      writes,
      cached,
      usage.completion_tokens ?? 0,
      billedPerUseUSD(usage).toFixed(6),
      planEquivalentUSD(usage).toFixed(6),
    ].map(csvCell).join(','))
  }
  for (const [date, usage] of Object.entries(data.by_date || {}).sort(([a], [b]) => a.localeCompare(b))) {
    pushRow('daily', date, '', usage)
  }
  for (const user of data.by_user || []) {
    pushRow('user', user.name, user.kind || 'user', user)
  }
  for (const [modelId, usage] of Object.entries(data.by_model || {})) {
    pushRow('model', modelId, usage.provider || '', usage)
  }
  const blob = new Blob([lines.join('\n') + '\n'], { type: 'text/csv;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = `agentworks-costs-${data.from || `${days}d`}-to-${data.to || 'now'}.csv`
  link.click()
  URL.revokeObjectURL(url)
}

export default function CostsOverview() {
  const [days, setDays] = useState<number>(30)
  const [data, setData] = useState<CostOverview | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [crews, setCrews] = useState<WorkSession[]>([])
  const [teams, setTeams] = useState<CostTeam[]>([])
  const [reloadKey, setReloadKey] = useState(0)
  const [showUnpriced, setShowUnpriced] = useState(false)

  useEffect(() => {
    const controller = new AbortController()
    const { from, to } = costRangeBounds(days)
    setLoading(true)
    setError(null)
    agentApi.getCostOverview(from, to, controller.signal)
      .then(result => {
        if (!result || typeof result !== 'object' || !Array.isArray(result.items)) {
          setData(null)
          setError('The server did not return cost data. Restart the AgentWorks server to enable this view.')
          return
        }
        setData(result)
      })
      .catch(err => {
        if (controller.signal.aborted) return
        setError(err instanceof Error ? err.message : 'Could not load costs')
      })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [days, reloadKey])

  useEffect(() => {
    let cancelled = false
    void import('../../products/work/workSessions')
      .then(module => module.loadWorkSessionsIncludingShared())
      .then(list => { if (!cancelled) setCrews(list) })
      .catch(() => { if (!cancelled) setCrews([]) })
    return () => { cancelled = true }
  }, [])

  useEffect(() => {
    let cancelled = false
    api
      .get<{ teams?: CostTeam[] }>('/api/company-teams', { skipSessionContext: true })
      .then(r => { if (!cancelled) setTeams(r.data?.teams || []) })
      .catch(() => { if (!cancelled) setTeams([]) })
    return () => { cancelled = true }
  }, [reloadKey])

  const crewByProject = useMemo(() => {
    const map = new Map<string, WorkSession>()
    for (const crew of crews) {
      map.set(crewProjectId(crew.workspacePath) || crew.id, crew)
    }
    return map
  }, [crews])

  const itemLabel = useCallback((item: CostOverviewItem) => {
    if (item.kind !== 'crew') return item.name
    const crew = crewByProject.get(item.name)
    return crew?.title || item.name
  }, [crewByProject])

  const unpricedModels = useMemo(() => {
    return Object.entries(data?.by_model || {})
      .filter(([, usage]) => (usage.unpriced_call_count ?? 0) > 0 || (usage.missing_usage_call_count ?? 0) > 0)
      .map(([modelId, usage]) => {
        const missing = usage.missing_usage_call_count ?? 0
        const noRate = Math.max(0, (usage.unpriced_call_count ?? 0) - missing)
        const unpricedTokens = (usage.unpriced_prompt_tokens ?? 0) + (usage.unpriced_completion_tokens ?? 0) + (usage.unpriced_cache_read_tokens ?? 0) + (usage.unpriced_cache_write_tokens ?? 0)
        return {
          modelId,
          provider: costAgentLabel(usage.provider || '', modelId) || usage.provider || 'Unknown',
          unpricedCalls: usage.unpriced_call_count ?? 0,
          missingCalls: missing,
          noRateCalls: noRate,
          unpricedTokens,
        }
      })
      .sort((a, b) => b.unpricedCalls - a.unpricedCalls || b.unpricedTokens - a.unpricedTokens)
  }, [data?.by_model])

  const total = data?.total
  const prev = data?.prev_total
  const breakdown = inputBreakdown(total)
  const hitPct = cacheHitPercent(total)
  const billed = billedPerUseUSD(total)
  const prevBilled = prev ? billedPerUseUSD(prev) : undefined
  const planEq = planEquivalentUSD(total)
  const prevPlanEq = prev ? planEquivalentUSD(prev) : undefined
  const totalNew = newTokens(total)
  const prevNew = prev ? newTokens(prev) : undefined

  const missingCalls = total?.missing_usage_call_count ?? 0
  const unpricedNoRate = Math.max(0, (total?.unpriced_call_count ?? 0) - missingCalls)
  const hasCoverageGap = missingCalls > 0 || unpricedNoRate > 0

  return (
    <div data-testid={TID.COSTS_PAGE} className="mx-auto max-w-6xl">
      <div className="mb-5 flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-2xl font-semibold tracking-tight text-foreground">Organization costs</h2>
          <p className="mt-1 text-sm text-muted-foreground">
            Organization spend and token usage across projects, teams, and people.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <div role="group" aria-label="Date range" className="inline-flex rounded-lg border border-border p-0.5">
            {RANGES.map(range => (
              <button
                type="button"
                key={range.days}
                onClick={() => setDays(range.days)}
                aria-pressed={days === range.days}
                className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                  days === range.days
                    ? 'bg-violet-50 text-violet-700 dark:bg-violet-500/20 dark:text-violet-200'
                    : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground'
                }`}
              >
                {range.label}
              </button>
            ))}
          </div>
          {data && (
            <button
              type="button"
              onClick={() => downloadCostCSV(data, days)}
              aria-label="Export CSV"
              title="Export daily, user, and model usage as CSV"
              className="inline-flex items-center gap-1.5 rounded-lg border border-border px-2.5 py-1.5 text-xs font-medium text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground"
            >
              <Download className="h-3.5 w-3.5" aria-hidden="true" />
              <span className="hidden sm:inline">CSV</span>
            </button>
          )}
          <button
            type="button"
            onClick={() => setReloadKey(key => key + 1)}
            disabled={loading}
            aria-label="Refresh costs"
            className="rounded-lg p-2 text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground disabled:opacity-50"
          >
            <RefreshCw className={`h-4 w-4 ${loading ? 'animate-spin' : ''}`} />
          </button>
        </div>
      </div>

      {error && (
        <div className="mb-4 flex items-start gap-2 rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700 dark:border-red-500/30 dark:bg-red-500/10 dark:text-red-300">
          <CircleAlert className="mt-0.5 h-4 w-4 shrink-0" />
          <span className="flex-1">{error}</span>
        </div>
      )}

      {loading && !data ? (
        <div className="flex items-center gap-2 py-10 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin" /> Loading costs…
        </div>
      ) : data && (
        <>
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <div className="rounded-xl border border-border bg-card p-3.5">
              <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span>New tokens</span>
                {formatDelta(totalNew, prevNew) && (
                  <span className="tabular-nums text-[11px]">{formatDelta(totalNew, prevNew)}</span>
                )}
              </div>
              <div className="mt-1 text-2xl font-semibold tracking-tight tabular-nums text-foreground" title={totalNew.toLocaleString()}>
                {formatTokens(totalNew)}
              </div>
              <div className="mt-1.5 text-[11px] tabular-nums text-muted-foreground">
                {formatTokens(breakdown.fresh)} fresh
                {breakdown.writes > 0 ? ` · ${formatTokens(breakdown.writes)} write` : ''}
                {` · ${formatTokens(total?.completion_tokens ?? 0)} out`}
              </div>
            </div>

            <div className="rounded-xl border border-border bg-card p-3.5">
              <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span>Cache reuse</span>
                <span className="tabular-nums text-[11px]">{formatTokens(breakdown.total)} input</span>
              </div>
              <div className="mt-1 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                {hitPct !== null ? `${hitPct.toFixed(1)}%` : '—'}
              </div>
              <div className="mt-1.5 flex items-center gap-2 text-[11px] tabular-nums text-muted-foreground">
                <span className="h-1.5 w-14 overflow-hidden rounded-full bg-muted" aria-hidden="true">
                  <span className="block h-full rounded-full bg-emerald-500/80" style={{ width: `${hitPct ?? 0}%` }} />
                </span>
                <span>{formatTokens(breakdown.cached)} cached read</span>
              </div>
            </div>

            <div className="rounded-xl border border-border bg-card p-3.5">
              <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span>API billed</span>
                {formatDelta(billed, prevBilled) && (
                  <span className="tabular-nums text-[11px]">{formatDelta(billed, prevBilled)}</span>
                )}
              </div>
              <div className="mt-1 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                {overviewCurrency(billed)}
              </div>
              <div className="mt-1.5 text-[11px] text-muted-foreground">
                {billed > 0 ? 'Pay-per-use API keys' : 'No per-use API charges'}
              </div>
            </div>

            <div className="rounded-xl border border-border bg-card p-3.5">
              <div className="flex items-center justify-between gap-2 text-xs text-muted-foreground">
                <span>Plan equivalent</span>
                {formatDelta(planEq, prevPlanEq) && (
                  <span className="tabular-nums text-[11px]">{formatDelta(planEq, prevPlanEq)}</span>
                )}
              </div>
              <div className="mt-1 text-2xl font-semibold tracking-tight tabular-nums text-foreground">
                {planEq > 0 ? `~${overviewCurrency(planEq)}` : '$0.00'}
              </div>
              <div className="mt-1.5 text-[11px] text-muted-foreground">
                {planEq > 0 ? 'Covered by plans · not billed' : 'No subscription estimate'}
              </div>
            </div>
          </div>

          {hasCoverageGap && (
            <div className="mt-3 rounded-xl border border-amber-500/30 bg-amber-500/5 px-3.5 py-2.5 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2 text-foreground">
                  <AlertCircle className="h-3.5 w-3.5 shrink-0 text-amber-500" aria-hidden="true" />
                  <span>
                    {[
                      unpricedNoRate > 0 ? `${unpricedNoRate.toLocaleString()} ${unpricedNoRate === 1 ? 'call' : 'calls'} without a model rate` : '',
                      missingCalls > 0 ? `${missingCalls.toLocaleString()} ${missingCalls === 1 ? 'call' : 'calls'} without usage data` : '',
                    ].filter(Boolean).join(' · ')}
                    {' — tokens are counted; their dollar estimate is omitted.'}
                  </span>
                </div>
                {unpricedModels.length > 0 && (
                  <button
                    type="button"
                    onClick={() => setShowUnpriced(open => !open)}
                    aria-expanded={showUnpriced}
                    className="inline-flex items-center gap-1 font-medium text-amber-700 hover:underline dark:text-amber-300"
                  >
                    {showUnpriced ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
                    {showUnpriced ? 'Hide unpriced models' : `Inspect ${unpricedModels.length} ${unpricedModels.length === 1 ? 'model' : 'models'}`}
                  </button>
                )}
              </div>
              {showUnpriced && unpricedModels.length > 0 && (
                <div className="mt-2.5 overflow-x-auto border-t border-amber-500/20 pt-2">
                  <table className="w-full text-xs">
                    <thead>
                      <tr className="text-left text-muted-foreground">
                        <th className="py-1 pr-3 font-medium">Model</th>
                        <th className="py-1 pr-3 font-medium">Provider</th>
                        <th className="py-1 pr-3 text-right font-medium">Unpriced calls</th>
                        <th className="py-1 pr-3 text-right font-medium">Tokens</th>
                        <th className="py-1 text-right font-medium">Reason</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-border/60">
                      {unpricedModels.map(row => (
                        <tr key={row.modelId}>
                          <td className="py-1.5 pr-3 font-mono text-foreground">{row.modelId}</td>
                          <td className="py-1.5 pr-3 text-muted-foreground">{row.provider}</td>
                          <td className="py-1.5 pr-3 text-right tabular-nums text-foreground">{row.unpricedCalls.toLocaleString()}</td>
                          <td className="py-1.5 pr-3 text-right tabular-nums text-muted-foreground">
                            {row.unpricedTokens > 0 ? formatTokens(row.unpricedTokens) : '—'}
                          </td>
                          <td className="py-1.5 text-right text-muted-foreground">
                            {row.missingCalls > 0 && row.noRateCalls > 0
                              ? 'No rate + missing usage'
                              : row.missingCalls > 0
                                ? 'Missing usage'
                                : 'No rate card'}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}

          <CostDailyChart byDate={data.by_date} from={data.from} to={data.to} />

          <CostExplorer data={data} days={days} itemLabel={itemLabel} teams={teams} />
        </>
      )}
    </div>
  )
}
