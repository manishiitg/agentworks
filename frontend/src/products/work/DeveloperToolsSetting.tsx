import { useState } from 'react'
import { Check, Loader2, Wrench } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { SettingsCard } from '../../components/ui/SettingsCard'
import type { DeveloperToolsMode } from '../../services/api-types'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import type { DeveloperToolsState } from './useDeveloperTools'

const MODE_OPTIONS: Array<{ value: 'off' | 'on'; label: string; description: string }> = [
  { value: 'off', label: 'Standard', description: 'Simpler workspace (hides Git, Terminal, Preview, Workflows, DB & MCPs)' },
  { value: 'on', label: 'Developer', description: 'Full coding workspace (Terminal, Preview, Git/PRs, Workflows, DB & MCPs)' },
]

/**
 * Per-project mode control (workflow.json capabilities.developer_tools).
 * Defaults automatically from Git / linked code folders until the owner picks Standard or Developer (#4970).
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
  const [savingMode, setSavingMode] = useState<'on' | 'off' | null>(null)
  const [failedMode, setFailedMode] = useState<'on' | 'off' | null>(null)
  const [error, setError] = useState('')

  const save = async (next: 'on' | 'off') => {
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

  const profileStandard = state.profileMode === 'standard'
  const disabled = !onChange || shared || profileStandard || savingMode !== null || state.loading
  const detectedReason = state.status?.reason || 'No Git repository or code project files detected'
  const effectiveValue: 'on' | 'off' = state.active ? 'on' : 'off'

  return (
    <SettingsCard
      icon={<Wrench aria-hidden="true" className="h-4 w-4 text-primary" />}
      title="Project mode"
      description="Choose Standard for docs and everyday work, or Developer for coding tools like Terminal, Preview, and Repositories."
      ariaLabel="Project mode"
      actions={
        <span
          data-testid="developer-tools-status-badge"
          className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium ${
            state.loading
              ? 'border-border bg-muted text-muted-foreground'
              : state.active
                ? 'border-success/30 bg-success/10 text-success'
                : 'border-border bg-muted text-muted-foreground'
          }`}
        >
          {state.loading ? 'Checking…' : state.active ? 'Developer' : 'Standard'}
        </span>
      }
    >
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2" role="radiogroup" aria-label="Project mode">
        {MODE_OPTIONS.map(option => {
          const selected = effectiveValue === option.value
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

      {profileStandard ? (
        <div role="note" data-testid="developer-tools-profile-note" className="flex flex-wrap items-center justify-between gap-2 rounded-md border border-border bg-muted/40 px-3 py-2 text-xs">
          <span className="text-muted-foreground">
            Your <strong className="font-medium text-foreground">Profile</strong> is set to <strong className="font-medium text-foreground">Standard (Non-developer)</strong> across all projects.
          </span>
          <Button size="sm" variant="outline" onClick={() => openWorkspaceSettings('connections', 'profile')}>
            Change in Profile
          </Button>
        </div>
      ) : state.loading ? (
        <div className="rounded-md border border-border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
          Checking project folder…
        </div>
      ) : error ? (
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
          <p className="mt-0.5 text-muted-foreground">Ask the project owner if you need Terminal or Preview turned on here.</p>
        </div>
      ) : (
        <div
          data-testid="developer-tools-reason"
          className={`rounded-md border px-3 py-2 text-xs ${
            state.active
              ? 'border-success/30 bg-success/10 text-foreground'
              : 'border-border bg-muted/30 text-muted-foreground'
          }`}
        >
          {state.mode === 'auto' ? (
            <>
              Defaulted to <strong className="font-semibold text-foreground">{state.active ? 'Developer' : 'Standard'}</strong>: {detectedReason}.
            </>
          ) : (
            <>
              Set to <strong className="font-semibold text-foreground">{state.mode === 'on' ? 'Developer' : 'Standard'}</strong> for this project.
            </>
          )}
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
