/**
 * Contextual "Hide test files (N)" toggle on the Changes tab: hides automated code test files
 * (utils/hideTests) and stays hidden when the current diff has 0 test files (#4970).
 */
export function HideTestsSwitch({
  hide,
  count,
  onChange,
}: {
  hide: boolean
  count?: number
  onChange: (hide: boolean) => void
}) {
  if (count !== undefined && count <= 0) return null
  return (
    <button
      type="button"
      role="switch"
      aria-checked={hide}
      onClick={() => onChange(!hide)}
      title="Hide automated code test files (like *.test.ts or *_test.go) from this list"
      className="inline-flex items-center gap-1.5 rounded px-1.5 py-0.5 text-xs text-muted-foreground transition-colors hover:bg-muted/60 hover:text-foreground"
    >
      <span
        aria-hidden="true"
        className={`relative h-3.5 w-6 shrink-0 rounded-full transition-colors ${hide ? 'bg-primary' : 'bg-muted-foreground/40'}`}
      >
        <span
          className={`absolute top-0.5 h-2.5 w-2.5 rounded-full bg-background transition-all ${hide ? 'left-3' : 'left-0.5'}`}
        />
      </span>
      <span>Hide test files</span>
      {count !== undefined && (
        <span
          className={`rounded-full px-1.5 py-0 text-[10px] font-semibold ${
            hide ? 'bg-primary/15 text-primary' : 'bg-muted text-muted-foreground'
          }`}
        >
          {count}
        </span>
      )}
    </button>
  )
}
