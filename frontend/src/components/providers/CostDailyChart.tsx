import { useMemo, useState } from 'react'
import { Bar, BarChart, CartesianGrid, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts'
import type { CostOverviewAggregate } from '../../services/api-types'
import { billedPerUseUSD, costDayLabel, inputBreakdown, newTokens, planEquivalentUSD } from '../../utils/costTokens'
import { formatTokens } from '../../utils/formatTokens'

type ChartMetric = 'tokens' | 'cost'

type DailyPoint = {
  date: string
  shortLabel: string
  fullLabel: string
  freshAndWrite: number
  output: number
  cached: number
  newTotal: number
  billedUsd: number
  planUsd: number
  totalUsd: number
  calls: number
  unpricedCalls: number
}

const shortAxisDate = (date: string) => {
  const day = new Date(`${date}T12:00:00`)
  return Number.isNaN(day.getTime())
    ? date.slice(5)
    : day.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })
}

const formatCompactUSD = (amount: number) => {
  if (amount <= 0) return '$0'
  if (amount < 0.01) return '<$0.01'
  if (amount >= 1000) return `$${(amount / 1000).toFixed(1)}k`
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: amount < 10 ? 2 : 0,
    maximumFractionDigits: amount < 10 ? 2 : 0,
  }).format(amount)
}

const formatExactUSD = (amount: number) => {
  if (amount > 0 && amount < 0.0001) return '<$0.0001'
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: amount > 0 && amount < 0.01 ? 4 : 2,
    maximumFractionDigits: amount > 0 && amount < 0.01 ? 4 : 2,
  }).format(amount)
}

function buildDateSeries(
  byDate: Record<string, CostOverviewAggregate> | undefined,
  from?: string,
  to?: string,
): DailyPoint[] {
  const entries = byDate ?? {}
  const keys = Object.keys(entries).sort()
  const startStr = from || keys[0]
  const endStr = to || keys[keys.length - 1]
  if (!startStr || !endStr) return []

  const start = new Date(`${startStr}T12:00:00`)
  const end = new Date(`${endStr}T12:00:00`)
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime()) || end < start) return []

  const points: DailyPoint[] = []
  const cursor = new Date(start)
  let guard = 0
  while (cursor <= end && guard < 370) {
    const y = cursor.getFullYear()
    const m = String(cursor.getMonth() + 1).padStart(2, '0')
    const d = String(cursor.getDate()).padStart(2, '0')
    const key = `${y}-${m}-${d}`
    const usage = entries[key]
    const { fresh, cached, writes } = inputBreakdown(usage)
    const out = usage?.completion_tokens ?? 0
    const billed = billedPerUseUSD(usage)
    const plan = planEquivalentUSD(usage)
    const totalUsd = usage?.total_cost_usd ?? 0
    points.push({
      date: key,
      shortLabel: shortAxisDate(key),
      fullLabel: costDayLabel(key),
      freshAndWrite: fresh + writes,
      output: out,
      cached,
      newTotal: newTokens(usage),
      billedUsd: billed,
      planUsd: plan > 0 ? plan : Math.max(0, totalUsd - billed),
      totalUsd,
      calls: usage?.call_count ?? 0,
      unpricedCalls: usage?.unpriced_call_count ?? 0,
    })
    cursor.setDate(cursor.getDate() + 1)
    guard++
  }
  return points
}

function DailyTooltip({ active, payload, metric }: {
  active?: boolean
  payload?: ReadonlyArray<{ payload?: DailyPoint }>
  metric: ChartMetric
}) {
  const point = active ? payload?.[0]?.payload : undefined
  if (!point) return null
  return (
    <div className="rounded-lg border border-border bg-popover px-3 py-2 text-xs text-popover-foreground shadow-md">
      <div className="font-semibold">{point.fullLabel}</div>
      <div className="mt-1.5 space-y-1 tabular-nums">
        {metric === 'tokens' ? (
          <>
            <div className="flex items-center justify-between gap-4">
              <span className="text-muted-foreground">New input + writes</span>
              <span className="font-medium">{formatTokens(point.freshAndWrite)}</span>
            </div>
            <div className="flex items-center justify-between gap-4">
              <span className="text-muted-foreground">Output</span>
              <span className="font-medium">{formatTokens(point.output)}</span>
            </div>
            <div className="flex items-center justify-between gap-4">
              <span className="text-muted-foreground">Cached read</span>
              <span>{formatTokens(point.cached)}</span>
            </div>
          </>
        ) : (
          <>
            {point.billedUsd > 0 && (
              <div className="flex items-center justify-between gap-4">
                <span className="text-muted-foreground">API billed</span>
                <span className="font-medium">{formatExactUSD(point.billedUsd)}</span>
              </div>
            )}
            {point.planUsd > 0 && (
              <div className="flex items-center justify-between gap-4">
                <span className="text-muted-foreground">Plan equivalent</span>
                <span className="font-medium">~{formatExactUSD(point.planUsd)}</span>
              </div>
            )}
            {point.totalUsd === 0 && (
              <div className="flex items-center justify-between gap-4">
                <span className="text-muted-foreground">Recorded cost</span>
                <span>$0.00</span>
              </div>
            )}
            <div className="flex items-center justify-between gap-4 border-t border-border pt-1">
              <span className="text-muted-foreground">New tokens</span>
              <span>{formatTokens(point.newTotal)}</span>
            </div>
          </>
        )}
        <div className="flex items-center justify-between gap-4 border-t border-border pt-1 text-muted-foreground">
          <span>{point.calls.toLocaleString()} {point.calls === 1 ? 'call' : 'calls'}</span>
          {point.unpricedCalls > 0 && <span>{point.unpricedCalls.toLocaleString()} unpriced</span>}
        </div>
      </div>
    </div>
  )
}

export default function CostDailyChart({ byDate, from, to }: {
  byDate?: Record<string, CostOverviewAggregate>
  from?: string
  to?: string
}) {
  const [metric, setMetric] = useState<ChartMetric>('tokens')
  const points = useMemo(() => buildDateSeries(byDate, from, to), [byDate, from, to])
  const hasActivity = points.some(point => point.newTotal > 0 || point.cached > 0 || point.totalUsd > 0 || point.calls > 0)

  const stats = useMemo(() => {
    if (points.length === 0) return { avgTokens: 0, avgUsd: 0, peakLabel: '', peakTokens: 0, peakUsd: 0 }
    let sumTokens = 0
    let sumUsd = 0
    let peak = points[0]
    for (const point of points) {
      sumTokens += point.newTotal
      sumUsd += point.totalUsd
      if (metric === 'tokens' ? point.newTotal > peak.newTotal : point.totalUsd > peak.totalUsd) {
        peak = point
      }
    }
    return {
      avgTokens: Math.round(sumTokens / points.length),
      avgUsd: sumUsd / points.length,
      peakLabel: peak.fullLabel,
      peakTokens: peak.newTotal,
      peakUsd: peak.totalUsd,
    }
  }, [points, metric])

  if (!hasActivity) return null

  return (
    <section aria-label="Daily usage trend" className="mt-4 rounded-xl border border-border bg-card p-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h3 className="text-sm font-semibold text-foreground">Daily activity</h3>
          <p className="mt-0.5 text-xs tabular-nums text-muted-foreground">
            {metric === 'tokens'
              ? `Avg ${formatTokens(stats.avgTokens)} new tokens/day · Peak ${formatTokens(stats.peakTokens)} (${stats.peakLabel})`
              : `Avg ${formatExactUSD(stats.avgUsd)}/day · Peak ${formatExactUSD(stats.peakUsd)} (${stats.peakLabel})`}
          </p>
        </div>
        <div className="flex items-center gap-3">
          <div className="hidden items-center gap-3 text-[11px] text-muted-foreground sm:flex">
            {metric === 'tokens' ? (
              <>
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-2 w-2 rounded-sm bg-violet-500" aria-hidden="true" />
                  Fresh + write
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-2 w-2 rounded-sm bg-sky-400" aria-hidden="true" />
                  Output
                </span>
              </>
            ) : (
              <>
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-2 w-2 rounded-sm bg-emerald-500" aria-hidden="true" />
                  API billed
                </span>
                <span className="inline-flex items-center gap-1.5">
                  <span className="h-2 w-2 rounded-sm bg-violet-500" aria-hidden="true" />
                  Plan equivalent
                </span>
              </>
            )}
          </div>
          <div role="group" aria-label="Chart metric" className="inline-flex rounded-lg border border-border p-0.5">
            {(['tokens', 'cost'] as const).map(value => (
              <button
                key={value}
                type="button"
                onClick={() => setMetric(value)}
                aria-pressed={metric === value}
                className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${
                  metric === value
                    ? 'bg-violet-50 text-violet-700 dark:bg-violet-500/20 dark:text-violet-200'
                    : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground'
                }`}
              >
                {value === 'tokens' ? 'Tokens' : 'Est. cost'}
              </button>
            ))}
          </div>
        </div>
      </div>

      <div className="h-44 w-full min-w-0">
        <ResponsiveContainer width="100%" height="100%" minWidth={0}>
          <BarChart data={points} margin={{ top: 4, right: 4, left: -16, bottom: 0 }} barCategoryGap="22%">
            <CartesianGrid vertical={false} strokeDasharray="3 3" stroke="currentColor" className="text-border opacity-60" />
            <XAxis
              dataKey="shortLabel"
              tickLine={false}
              axisLine={false}
              interval="preserveStartEnd"
              minTickGap={28}
              tick={{ fontSize: 11, fill: 'currentColor' }}
              className="text-muted-foreground"
            />
            <YAxis
              tickLine={false}
              axisLine={false}
              width={54}
              tickFormatter={(val: number) => (metric === 'tokens' ? formatTokens(val) : formatCompactUSD(val))}
              tick={{ fontSize: 11, fill: 'currentColor' }}
              className="text-muted-foreground"
            />
            <Tooltip
              cursor={{ fill: 'currentColor', opacity: 0.06 }}
              content={<DailyTooltip metric={metric} />}
            />
            {metric === 'tokens' ? (
              <>
                <Bar dataKey="freshAndWrite" stackId="a" fill="#8b5cf6" radius={[0, 0, 0, 0]} maxBarSize={26} />
                <Bar dataKey="output" stackId="a" fill="#38bdf8" radius={[3, 3, 0, 0]} maxBarSize={26} />
              </>
            ) : (
              <>
                <Bar dataKey="billedUsd" stackId="a" fill="#10b981" radius={[0, 0, 0, 0]} maxBarSize={26} />
                <Bar dataKey="planUsd" stackId="a" fill="#8b5cf6" radius={[3, 3, 0, 0]} maxBarSize={26} />
              </>
            )}
          </BarChart>
        </ResponsiveContainer>
      </div>
    </section>
  )
}
