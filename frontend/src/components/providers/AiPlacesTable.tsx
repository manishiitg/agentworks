import { Check, Cloud, Laptop, Loader2, RefreshCw, Server } from 'lucide-react'
import { UseMineButton, useAiPlace, type AiPlace, type AiPlaceTool } from './UseMineButton'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'

function formatWorkedAgo(iso?: string): string {
  if (!iso) return ''
  const ms = Date.now() - Date.parse(iso)
  if (!Number.isFinite(ms) || ms < 0) return ''
  const mins = Math.floor(ms / 60000)
  if (mins < 1) return 'just now'
  if (mins < 60) return `${mins}m ago`
  const hours = Math.floor(mins / 60)
  if (hours < 24) return `${hours}h ago`
  const days = Math.floor(hours / 24)
  if (days < 30) return `${days}d ago`
  return ''
}

function formatExpiry(iso?: string): { text: string; soon: boolean; expired: boolean } | null {
  if (!iso) return null
  const ms = Date.parse(iso) - Date.now()
  if (!Number.isFinite(ms)) return null
  if (ms <= 0) return { text: 'Expired', soon: true, expired: true }
  const hours = Math.ceil(ms / 3600000)
  if (hours <= 24) return { text: `Expires in ${hours}h`, soon: true, expired: false }
  const days = Math.ceil(hours / 24)
  return { text: `${days}d left`, soon: false, expired: false }
}

function PlaceIcon({ kind }: { kind: AiPlace['kind'] }) {
  if (kind === 'mac') return <Laptop className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
  if (kind === 'online') return <Cloud className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
  return <Server className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
}

function PlaceToolCell({ place, tool }: { place: AiPlace; tool?: AiPlaceTool }) {
  if (!place.reachable) {
    return <span className="text-xs text-muted-foreground">—</span>
  }
  if (!tool) {
    return <span className="text-xs text-muted-foreground">—</span>
  }
  const ago = formatWorkedAgo(tool.last_worked_at)
  const exp = formatExpiry(tool.expires_at)

  if (tool.state === 'not_installed') {
    return <span className="whitespace-nowrap text-[11px] text-muted-foreground" title={tool.reason}>Not installed</span>
  }
  if (tool.state === 'not_allowed') {
    return <span className="whitespace-nowrap text-[11px] text-muted-foreground" title={tool.reason}>Not allowed</span>
  }
  if (tool.state === 'expired' || exp?.expired) {
    return (
      <div className="flex flex-col items-start gap-1">
        <span className="whitespace-nowrap text-[11px] font-medium text-destructive">Expired</span>
        {tool.method && (
          <UseMineButton place={place.id} provider={tool.provider} label="Sign in" variant="primary" className="px-2 py-1 text-[11px]" />
        )}
      </div>
    )
  }
  if (tool.state === 'yours') {
    return (
      <div className="flex flex-col items-start gap-0.5">
        <div className="inline-flex items-center gap-1 whitespace-nowrap text-xs font-medium text-foreground">
          <Check className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
          <span>Yours</span>
          {tool.billing === 'subscription' && (
            <span className="rounded-full bg-muted px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">Plan</span>
          )}
        </div>
        {exp?.soon ? (
          <div className="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px] text-destructive">
            <span>{exp.text}</span>
            {tool.method && <UseMineButton place={place.id} provider={tool.provider} label="Renew" variant="link" />}
          </div>
        ) : (
          (exp?.text || ago) && (
            <span className="whitespace-nowrap text-[11px] text-muted-foreground">
              {[exp?.text, ago].filter(Boolean).join(' · ')}
            </span>
          )
        )}
      </div>
    )
  }
  if (tool.state === 'company') {
    return (
      <div className="flex flex-col items-start gap-0.5">
        <div className="inline-flex items-center gap-1.5 whitespace-nowrap text-xs text-foreground">
          <span>Organization</span>
          {tool.method && (
            <UseMineButton place={place.id} provider={tool.provider} label="Use mine" variant="link" className="text-[11px]" />
          )}
        </div>
        {ago && <span className="whitespace-nowrap text-[11px] text-muted-foreground">{ago}</span>}
      </div>
    )
  }
  // missing
  return tool.method ? (
    <div title={tool.note}>
      <UseMineButton place={place.id} provider={tool.provider} label="Use mine" variant="outline" />
    </div>
  ) : (
    <span className="whitespace-nowrap text-[11px] text-muted-foreground">Not set up</span>
  )
}

export function AiPlacesTable({ onOpenProvider, embedded = false, kinds }: {
  onOpenProvider?: (provider: string) => void
  /** Inside first-time setup: no heading of its own. */
  embedded?: boolean
  /** Only these kinds of places. */
  kinds?: AiPlace['kind'][]
}) {
  const { places: allPlaces, loading, error, refresh } = useAiPlace()
  const connections = useConnectedWorkStore(state => state.connections)
  const colorById = new Map(connections.map(c => [c.id, c.accent_color]))
  const places = kinds ? allPlaces.filter(place => kinds.includes(place.kind)) : allPlaces

  const columns: Array<{ provider: string; label: string }> = []
  const seen = new Set<string>()
  for (const place of places) {
    for (const tool of place.tools) {
      if (!seen.has(tool.provider)) {
        seen.add(tool.provider)
        columns.push({ provider: tool.provider, label: tool.label })
      }
    }
  }

  return (
    <div className="mx-auto max-w-6xl">
      {!embedded && <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-xl font-semibold text-foreground">Where your AI works</h2>
          <p className="mt-1 text-sm text-muted-foreground">
            One table across this computer, online servers, and remote machines. Set an account up once and every chat there uses it.
          </p>
        </div>
        <button
          type="button"
          onClick={() => void refresh()}
          disabled={loading}
          className="inline-flex items-center gap-1.5 rounded-lg border border-border bg-card px-3 py-1.5 text-xs font-medium text-foreground hover:bg-muted disabled:opacity-50"
        >
          <RefreshCw className={`h-3.5 w-3.5 ${loading ? 'animate-spin' : ''}`} aria-hidden="true" />
          <span>Refresh</span>
        </button>
      </div>}

      {error && (
        <div className="mb-4 rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive" role="alert">
          {error}
        </div>
      )}

      {loading && places.length === 0 ? (
        <div className="flex items-center gap-2 py-8 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin" aria-hidden="true" />
          <span>Checking your places…</span>
        </div>
      ) : (
        <div className="overflow-x-auto rounded-xl border border-border bg-card">
          <table className="w-full border-collapse text-left text-sm">
            <thead>
              <tr className="border-b border-border text-xs font-medium text-muted-foreground">
                <th className="w-[180px] px-3 py-2.5">Place</th>
                {columns.map(col => (
                  <th key={col.provider} className="whitespace-nowrap px-2.5 py-2.5">
                    {onOpenProvider ? (
                      <button
                        type="button"
                        onClick={() => onOpenProvider(col.provider)}
                        className="font-medium text-muted-foreground hover:text-foreground hover:underline"
                      >
                        {col.label}
                      </button>
                    ) : (
                      col.label
                    )}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {places.map(place => {
                const byProvider = new Map(place.tools.map(t => [t.provider, t]))
                return (
                  <tr key={place.id} className="border-t border-border">
                    <td className="max-w-[180px] px-3 py-2 align-middle">
                      <div className="flex items-center gap-2 font-medium text-foreground" title={place.name}>
                        {colorById.get(place.id) && (
                          <span className="h-2 w-2 shrink-0 rounded-full" style={{ backgroundColor: colorById.get(place.id) }} aria-hidden="true" />
                        )}
                        <PlaceIcon kind={place.kind} />
                        <span className="truncate text-xs">{place.name}</span>
                        {!place.reachable && (
                          <span className="shrink-0 rounded-full border border-border px-1.5 py-0.5 text-[10px] font-normal text-muted-foreground">
                            Offline
                          </span>
                        )}
                      </div>
                    </td>
                    {columns.map(col => (
                      <td key={col.provider} className="px-2.5 py-2 align-middle">
                        <PlaceToolCell place={place} tool={byProvider.get(col.provider)} />
                      </td>
                    ))}
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  )
}

export default AiPlacesTable
