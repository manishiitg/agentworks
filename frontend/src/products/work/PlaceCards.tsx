import { Cloud, Laptop, Loader2, Server } from 'lucide-react'
import { TID } from '../../testids'

/** A place a chat can run, as its card shows it. */
export type PlaceCard = { id: string; kind: 'mac' | 'online' | 'ssh'; name: string; line: string; unavailable?: boolean; browser?: string }

/** Which browser an agent gets there (owner, 11 Dec, #7022): online agents never use the person's own. */
export const PLACE_BROWSER = { mac: 'Can use your Chrome', online: 'Uses the server’s browser, not yours', ssh: 'No browser' }
const ICONS = { mac: Laptop, online: Cloud, ssh: Server }

/** "Runs on": one card for each place, shown by a new agent's empty chat and by New project (#6841). */
export function PlaceCards({ places, value, busy, onPick, compact }: { compact?: boolean; places: PlaceCard[]; value?: string; busy?: string; onPick: (id: string) => void }) {
  return <div role="radiogroup" aria-label="Runs on" className={compact ? "grid grid-cols-1 gap-1" : "grid grid-cols-1 gap-2 sm:grid-cols-[repeat(auto-fit,minmax(10rem,1fr))]"}>
    {places.map(place => {
      const Icon = ICONS[place.kind]
      const on = (busy ?? value) === place.id
      if (compact) return <button key={place.id} type="button" role="radio" aria-checked={on} data-testid={TID.AGENT_PLACE} data-id={place.id}
        disabled={place.unavailable || Boolean(busy)} onClick={() => onPick(place.id)}
        className="flex min-w-0 items-start gap-2 rounded-lg px-3 py-2 text-left hover:bg-muted aria-checked:bg-muted disabled:opacity-60">
        <Icon aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0" />
        <span className="min-w-0 flex-1 text-sm">{place.name}
          <span className="block text-xs text-muted-foreground">{place.unavailable ? place.line : place.browser ?? PLACE_BROWSER[place.kind]}</span>
        </span>
        {on && <span aria-hidden="true" className="text-primary">✓</span>}
      </button>
      return <button key={place.id} type="button" role="radio" aria-checked={on} data-testid={TID.AGENT_PLACE} data-id={place.id} disabled={place.unavailable || Boolean(busy)} onClick={() => onPick(place.id)}
        className={`flex min-w-0 flex-col justify-start rounded-xl border px-3 py-2.5 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${on ? 'border-primary ring-1 ring-primary' : 'border-border hover:bg-muted'} ${place.unavailable ? 'opacity-60' : ''}`}>
        <span className="flex w-full min-w-0 items-center gap-1.5 text-sm font-medium text-foreground">
          {busy === place.id ? <Loader2 aria-hidden="true" className="h-3.5 w-3.5 shrink-0 animate-spin" /> : <Icon aria-hidden="true" className={`h-3.5 w-3.5 shrink-0 ${place.kind === 'online' ? 'text-sky-500' : 'text-muted-foreground'}`} />}
          <span className="truncate">{place.name}</span>
        </span>
        <span className="mt-0.5 text-xs text-muted-foreground">{busy === place.id ? 'Starting…' : place.line}</span>
        {!place.unavailable && busy !== place.id && <span className="text-xs text-muted-foreground">{place.browser ?? PLACE_BROWSER[place.kind]}</span>}
      </button>
    })}
  </div>
}
