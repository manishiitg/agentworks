import { useState } from 'react'
import { Check, Loader2, Wrench } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { SettingsCard } from '../../components/ui/SettingsCard'
import type { DeveloperToolsMode } from '../../services/api-types'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import type { DeveloperToolsState } from './useDeveloperTools'

/**
 * Per-project mode override (workflow.json capabilities.developer_tools).
 * Follows the user's global Basic / Expert profile by default ('auto'), or overrides
 * this specific project to Basic ('off') or Expert ('on') (#6607).
 */
export function DeveloperToolsSetting({
  state,
  onChange,
  shared = false,
}: {
  state: DeveloperToolsState
  onChange?: (mode: DeveloperToolsMode) => Promise<unknown>
  shared?: boolean
}) {
  const [savingMode, setSavingMode] = useState<DeveloperToolsMode | null>(null)
  const [failedMode, setFailedMode] = useState<DeveloperToolsMode | null>(null)
  const [error, setError] = useState('')

  const save = async (next: DeveloperToolsMode) => {
    if (!onChange || savingMode) return
    setSavingMode(next)
    setError('')
    setFailedMode(null)
    try {
      await onChange(next)
    } catch (err) {
      setFailedMode(next)
      setError(err instanceof Error ? err.message : 'Could not save project mode.')
    } finally {
      setSavingMode(null)
    }
  }

  const profileLabel = state.profileMode === 'basic' ? 'Basic' : 'Expert'
  const options: Array<{ value: DeveloperToolsMode; label: string; description: string }> = [
    { value: 'auto', label: `Follow profile (${profileLabel})`, description: 'Uses your global account mode.' },
    { value: 'off', label: 'Basic', description: 'Simpler workspace for this project only.' },
    { value: 'on', label: 'Expert', description: 'Full workspace (Git, Terminal, Preview, Workflows, DB & MCPs) for this project.' },
  ]
  const disabled = !onChange || shared || savingMode !== null
  const activeLabel = state.active ? 'Expert' : 'Basic'

  return (
    <SettingsCard
      icon={<Wrench aria-hidden="true" className="h-4 w-4 text-primary" />}
      title="Project mode"
      description="Follows your global profile mode by default. Override it here for this project only."
      ariaLabel="Project mode"
      actions={
        <span
          data-testid="developer-tools-status-badge"
          className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium ${
            state.active
              ? 'border-success/30 bg-success/10 text-success'
              : 'border-border bg-muted text-muted-foreground'
          }`}
        >
          {activeLabel}
        </span>
      }
    >
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-3" role="radiogroup" aria-label="Project mode">
        {options.map(option => {
          const selected = state.mode === option.value
          const busy = savingMode === option.value
          return (
            <button
              key={option.value}
              type="button"
              role="radio"
              aria-checked={selected}
              disabled={disabled}
              data-testid={`developer-tools-mode-${option.value}`}
              onClick={() => void save(option.value)}
              className={`flex flex-col gap-0.5 rounded-lg border px-3 py-2 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-60 ${
                selected
                  ? 'border-primary bg-primary/10 text-foreground'
                  : 'border-border bg-muted/30 text-foreground hover:bg-muted/60'
              }`}
            >
              <span className={`flex items-center justify-between text-xs font-semibold ${selected ? 'text-primary' : ''}`}>
                {option.label}
                {busy ? (
                  <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
                ) : selected ? (
                  <Check className="h-3.5 w-3.5" aria-hidden="true" />
                ) : null}
              </span>
              <span className="text-[11px] leading-snug text-muted-foreground">{option.description}</span>
            </button>
          )
        })}
      </div>

      {error ? (
        <div role="alert" className="flex items-start justify-between gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          <div>
            <p className="font-medium">Could not save project mode.</p>
            <p className="mt-0.5 opacity-90">{error}</p>
          </div>
          {failedMode && onChange && (
            <Button size="sm" variant="outline" onClick={() => void save(failedMode)} disabled={savingMode !== null}>
              Retry
            </Button>
          )}
        </div>
      ) : shared || !onChange ? (
        <div role="note" className="rounded-md border border-warning/30 bg-warning/10 px-3 py-2 text-xs">
          <p className="font-medium text-foreground">Only the project owner can change Project mode.</p>
          <p className="mt-0.5 text-muted-foreground">Ask the project owner to change this project, or update your global mode in Profile.</p>
        </div>
      ) : (
        <div
          data-testid="developer-tools-reason"
          className={`flex flex-wrap items-center justify-between gap-2 rounded-md border px-3 py-2 text-xs ${
            state.active
              ? 'border-success/30 bg-success/10 text-foreground'
              : 'border-border bg-muted/30 text-muted-foreground'
          }`}
        >
          <span>
            {state.mode === 'auto' ? (
              <>
                Following your <strong className="font-semibold text-foreground">{profileLabel}</strong> profile.
              </>
            ) : (
              <>
                Overridden to <strong className="font-semibold text-foreground">{activeLabel}</strong> for this project only.
              </>
            )}
          </span>
          <Button size="sm" variant="outline" onClick={() => openWorkspaceSettings('connections', 'profile')}>
            Change global default
          </Button>
        </div>
      )}

      <ul className="space-y-1.5 text-xs text-muted-foreground">
        <li className="flex items-center gap-2">
          <span className={`min-w-11 rounded px-1.5 py-0.5 text-center text-[10px] font-semibold ${state.active ? 'bg-success/15 text-success' : 'bg-muted text-muted-foreground'}`}>
            {state.active ? 'Shown' : 'Hidden'}
          </span>
          <span><strong className="font-medium text-foreground">Terminal</strong>, <strong className="font-medium text-foreground">Preview</strong>, <strong className="font-medium text-foreground">Workflows</strong>, <strong className="font-medium text-foreground">Database</strong> &amp; <strong className="font-medium text-foreground">MCPs</strong></span>
        </li>
        <li className="flex items-center gap-2">
          <span className={`min-w-11 rounded px-1.5 py-0.5 text-center text-[10px] font-semibold ${state.active ? 'bg-success/15 text-success' : 'bg-muted text-muted-foreground'}`}>
            {state.active ? 'Shown' : 'Hidden'}
          </span>
          <span><strong className="font-medium text-foreground">Repositories</strong>, <strong className="font-medium text-foreground">Skills</strong>, coding-CLI &amp; <strong className="font-medium text-foreground">Context tokens</strong></span>
        </li>
        <li className="flex items-center gap-2">
          <span className="min-w-11 rounded bg-success/15 px-1.5 py-0.5 text-center text-[10px] font-semibold text-success">
            Always
          </span>
          <span><strong className="font-medium text-foreground">Files</strong>, <strong className="font-medium text-foreground">Saved history</strong>, <strong className="font-medium text-foreground">Apps</strong>, <strong className="font-medium text-foreground">Watchers</strong>, <strong className="font-medium text-foreground">Autopilot</strong> &amp; <strong className="font-medium text-foreground">Team</strong></span>
        </li>
      </ul>
    </SettingsCard>
  )
}
