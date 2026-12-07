import { useAppearanceStore } from '../../stores/useAppearanceStore'
import { useChatDisplayStore } from '../../stores/useChatDisplayStore'
import { AppearanceAgentButton } from './AppearanceAgentButton'
import { AppearanceThemePicker } from './AppearanceThemePicker'

export default function AppearanceSettings() {
  const current = useAppearanceStore(state => state.current)
  const change = useAppearanceStore(state => state.change)
  const saving = useAppearanceStore(state => state.saving)
  const error = useAppearanceStore(state => state.error)
  const showTurnRail = useChatDisplayStore(state => state.showTurnRail)
  const setShowTurnRail = useChatDisplayStore(state => state.setShowTurnRail)
  const currentLabel = current.name === 'Default' ? (current.follow_system ? 'Match system' : current.mode === 'light' ? 'Light' : 'Dark') : current.name
  return <div className="max-w-md space-y-4">
    <p className="text-sm text-muted-foreground">Choose a look, or ask an agent to make it yours. This changes only your appearance.</p>
    <AppearanceThemePicker />
    <div className="flex items-center justify-between gap-3 border-t border-border pt-3">
      <div className="min-w-0">
        <div className="text-xs font-medium text-foreground">Chat jump rail</div>
        <p className="text-[11px] text-muted-foreground">Reveal quick-jump ticks on the right edge when scrolling or hovering.</p>
      </div>
      <button
        type="button"
        role="switch"
        aria-checked={showTurnRail}
        aria-label="Chat jump rail"
        onClick={() => setShowTurnRail(!showTurnRail)}
        className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${showTurnRail ? 'bg-primary' : 'bg-muted'}`}
      >
        <span
          aria-hidden="true"
          className={`pointer-events-none block h-4 w-4 rounded-full bg-background shadow-sm transition-transform ${showTurnRail ? 'translate-x-4' : 'translate-x-0.5'}`}
        />
      </button>
    </div>
    {current.background_script && <button type="button" disabled={saving} className="text-sm underline" onClick={() => void change('apply', { ...current, background_script: null })}>Disable script background</button>}
    <AppearanceAgentButton className="w-full" />
    <p className="text-xs text-muted-foreground">Current look: <span className="text-foreground">{currentLabel}</span></p>
    {error && <p role="alert" className="rounded-md bg-destructive/10 px-2.5 py-2 text-sm text-destructive">{error}</p>}
  </div>
}
