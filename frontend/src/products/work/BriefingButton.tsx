import { lazy, Suspense, useState } from 'react'
import type { TeamTarget } from './teamApi'

export const PersonalCatchUp = lazy(() => import('./PersonalCatchUp'))

export function BriefingButton() {
  const [open, setOpen] = useState(false)
  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        title="Catch up across my teams"
        className="shrink-0 rounded-md px-2 py-1 text-xs font-medium text-primary hover:bg-muted"
      >
        Catch up
      </button>
      {open && (
        <Suspense fallback={<span role="status">Loading…</span>}>
          <PersonalCatchUp onClose={() => setOpen(false)} />
        </Suspense>
      )}
    </>
  )
}

export function ScopedBriefing({
  target,
  name,
  onClose,
  onDeep,
}: {
  target: TeamTarget
  name: string
  onClose: () => void
  onDeep: () => void
}) {
  return (
    <Suspense fallback={<span role="status">Loading…</span>}>
      <PersonalCatchUp current={{ target, name }} onClose={onClose} onDeep={onDeep} />
    </Suspense>
  )
}
