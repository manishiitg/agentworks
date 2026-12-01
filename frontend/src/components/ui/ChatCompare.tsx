import type { ChatElement, CompareItem } from './chatElementSpec'

type Spec = Extract<ChatElement, { type: 'compare' }>

function toneClasses(tone?: CompareItem['tone']) {
  if (tone === 'positive') return { dot: 'bg-emerald-500', card: 'border-emerald-500/25 bg-emerald-500/5' }
  if (tone === 'negative') return { dot: 'bg-destructive', card: 'border-destructive/25 bg-destructive/5' }
  if (tone === 'warning') return { dot: 'bg-amber-500', card: 'border-amber-500/25 bg-amber-500/5' }
  return { dot: 'bg-muted-foreground/45', card: 'border-border/70 bg-background/60' }
}

export function ChatCompare({ spec }: { spec: Spec }) {
  const gridCols = spec.columns.length === 3 ? 'md:grid-cols-3' : 'md:grid-cols-2'
  return (
    <section
      className="not-prose my-4 overflow-hidden rounded-xl border border-border bg-card text-card-foreground shadow-sm"
      data-chat-element="compare"
      aria-label={spec.title}
    >
      <header className="border-b border-border bg-muted/35 px-4 py-2.5 text-sm font-semibold text-foreground">
        {spec.title}
      </header>
      <div className={`grid grid-cols-1 gap-3 p-3 ${gridCols}`}>
        {spec.columns.map(column => (
          <div
            key={column.id}
            data-compare-column={column.id}
            className={`flex min-w-0 flex-col rounded-xl border p-3.5 ${
              column.emphasis
                ? 'border-primary/40 bg-primary/5 shadow-xs'
                : 'border-border bg-background/40'
            }`}
          >
            <div className="flex items-start justify-between gap-2">
              <h4 className="min-w-0 flex-1 break-words text-sm font-semibold leading-5 text-foreground">
                {column.title}
              </h4>
              {column.badge && (
                <span
                  data-compare-column-badge
                  className={`shrink-0 rounded-full border px-2 py-0.5 text-[10px] font-medium leading-3 ${
                    column.emphasis
                      ? 'border-primary/40 bg-primary/15 text-primary'
                      : 'border-border/80 bg-muted/60 text-muted-foreground'
                  }`}
                >
                  {column.badge}
                </span>
              )}
            </div>
            {column.summary && (
              <p className="mt-1.5 break-words text-xs leading-4 text-muted-foreground">{column.summary}</p>
            )}
            <ul className="mt-3 flex flex-col gap-2">
              {column.items.map((item, index) => {
                const tone = toneClasses(item.tone)
                return (
                  <li
                    key={index}
                    data-compare-item-tone={item.tone ?? 'neutral'}
                    className={`rounded-lg border px-3 py-2 ${tone.card}`}
                  >
                    <div className="flex items-center gap-2">
                      <span className={`h-1.5 w-1.5 shrink-0 rounded-full ${tone.dot}`} aria-hidden="true" />
                      <span className="min-w-0 flex-1 break-words text-xs font-semibold leading-4 text-foreground">
                        {item.label}
                      </span>
                    </div>
                    {item.code && (
                      <div
                        data-compare-item-code
                        className="mt-1.5 truncate rounded bg-muted/70 px-1.5 py-0.5 font-mono text-[11px] leading-4 text-foreground/85"
                      >
                        {item.code}
                      </div>
                    )}
                    <p className="mt-1 break-words text-xs leading-4 text-muted-foreground">{item.value}</p>
                  </li>
                )
              })}
            </ul>
          </div>
        ))}
      </div>
    </section>
  )
}
