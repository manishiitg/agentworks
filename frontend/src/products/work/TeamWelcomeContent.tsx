import type { ReactNode } from 'react'
import { ArrowRight, CheckCircle2, Circle } from 'lucide-react'

export type WelcomeMember = { id: string; name: string; online: boolean; avatar?: ReactNode }
export type WelcomeSetup = { ready: string[]; remaining: number; next?: string }

// The local replay supplies examples and an in-memory click handler. The actual welcome
// supplies the signed-in viewer's state and navigation, never a fake completion.
export function TeamWelcomeContent({ members, setup, retry, proceed }: {
  members: WelcomeMember[]
  setup?: WelcomeSetup
  retry?: () => void
  proceed: () => void
}) {
  return <>
    {members.length > 0 && <section aria-label="Your team">
      <div className="flex flex-wrap items-baseline gap-x-3">
        <h3 className="font-semibold">Your team</h3>
        <span className="text-xs text-muted-foreground">
          {members.length} {members.length === 1 ? 'member' : 'members'} · {members.filter(member => member.online).length} online
        </span>
      </div>
      <ul className="mt-3 flex max-h-36 flex-wrap gap-x-6 gap-y-3 overflow-y-auto p-0.5">
        {members.map(({ id, name, online, avatar }) => <li key={id} className="flex min-w-0 items-center gap-2">
          <span aria-hidden className="relative grid h-8 w-8 shrink-0 place-items-center rounded-full bg-muted font-medium">
            {avatar ?? name[0]}
            {online && <span className="absolute bottom-0 right-0 h-2.5 w-2.5 rounded-full bg-emerald-500 ring-2 ring-background" />}
          </span>
          <span className="truncate" title={name}>{name}</span><span className="sr-only">{online ? ' online' : ' offline'}</span>
        </li>)}
      </ul>
    </section>}
    {retry ? <p role="alert">Couldn’t check your setup. Try again.</p> : setup && <section aria-label="Your setup">
      <h3 className="mb-2 font-semibold">Your setup</h3>
      <ul aria-live="polite" className="divide-y divide-border rounded-xl border border-border">
        {setup.ready.map(item => <li key={item} className="flex items-center gap-3 px-4 py-3">
          <CheckCircle2 aria-hidden className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
          {item}
        </li>)}
        <li className="flex items-center gap-3 px-4 py-3 font-medium">
          {setup.remaining === 0 ? <><CheckCircle2 aria-hidden className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />Setup complete</>
            : <><Circle aria-hidden className="h-4 w-4 shrink-0 text-muted-foreground" />
              <span>{setup.remaining} setup {setup.remaining === 1 ? 'step' : 'steps'} remaining{setup.next && ' · ' + setup.next}</span></>}
        </li>
      </ul>
    </section>}
    <div className="flex justify-end">
      <button type="button" onClick={retry ?? proceed}
        className="inline-flex w-full items-center justify-center gap-2 rounded-lg bg-primary px-4 py-2 font-medium text-primary-foreground hover:bg-primary/90 sm:w-auto">
        {retry ? 'Try again' : setup?.remaining ? 'Continue setup' : 'Open project'} <ArrowRight aria-hidden className="h-4 w-4" />
      </button>
    </div>
  </>
}
