import { useState } from 'react'
import { Check, Loader2, Wrench } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { SettingsCard } from '../../components/ui/SettingsCard'
import type { DeveloperToolsMode } from '../../services/api-types'
import type { DeveloperToolsState } from './useDeveloperTools'

const MODE_OPTIONS: Array<{ value: DeveloperToolsMode; label: string; description: string }> = [
  { value: 'auto', label: 'Auto', description: 'Detect code & Git repos' },
  { value: 'on', label: 'On', description: 'Always show dev tools' },
  { value: 'off', label: 'Off', description: 'Simpler workspace' },
]

/**
 * Per-project Developer tools visibility control (workflow.json capabilities.developer_tools).
 * Auto-detects code/Git repos on the backend and lets the owner override to On or Off (#4970).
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
      setError(err instanceof Error ? err.message : 'Could not save Developer tools setting.')
    } finally {
      setSavingMode(null)
    }
  }

  const disabled = !onChange || shared || savingMode !== null || state.loading
  const detectedReason = state.status?.reason || 'No Git repository or code project files detected'

  return (
    <SettingsCard
      icon={<Wrench aria-hidden="true" className="h-4 w-4 text-primary" />}
      title="Developer tools"
      description="Show or hide coding tools in this project. Auto keeps non-code projects uncluttered while showing full tools for software repos."
      ariaLabel="Developer tools"
      actions={
        <span
          data-testid="developer-tools-status-badge"
          className={`inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium ${
            state.loading
              ? 'border-border bg-muted text-muted-foreground'
              : state.active
                ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400'
                : 'border-border bg-muted text-muted-foreground'
          }`}
        >
          {state.loading ? 'Checking…' : state.active ? 'Currently On' : 'Currently Off'}
        </span>
      }
    >
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-3" role="radiogroup" aria-label="Developer tools mode">
        {MODE_OPTIONS.map(option => {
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

      {state.loading ? (
        <div className="rounded-md border border-border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
          Checking project folder for Git repositories and code markers…
        </div>
      ) : error ? (
        <div role="alert" className="flex items-start justify-between gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
          <div>
            <p className="font-medium">Could not save Developer tools setting.</p>
            <p className="mt-0.5 opacity-90">{error}</p>
          </div>
          {failedMode && onChange && (
            <Button size="sm" variant="outline" onClick={() => void save(failedMode)} disabled={savingMode !== null}>
              Retry
            </Button>
          )}
        </div>
      ) : shared || !onChange ? (
        <div role="note" className="rounded-md border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs">
          <p className="font-medium text-foreground">Only the project owner can change Developer tools.</p>
          <p className="mt-0.5 text-muted-foreground">Ask the project owner if you need Terminal or Preview turned on here.</p>
        </div>
      ) : (
        <div
          data-testid="developer-tools-reason"
          className={`rounded-md border px-3 py-2 text-xs ${
            state.active
              ? 'border-emerald-500/30 bg-emerald-500/10 text-foreground'
              : 'border-border bg-muted/30 text-muted-foreground'
          }`}
        >
          {state.mode === 'auto' ? (
            <>
              Auto-detected <strong className="font-semibold text-foreground">{state.active ? 'On' : 'Off'}</strong>: {detectedReason}.
            </>
          ) : (
            <>
              Manually set to <strong className="font-semibold text-foreground">{state.mode === 'on' ? 'On' : 'Off'}</strong> for this project (overrides auto-detect).
            </>
          )}
        </div>
      )}

      <ul className="space-y-1.5 text-xs text-muted-foreground">
        <li className="flex items-center gap-2">
          <span className={`min-w-11 rounded px-1.5 py-0.5 text-center text-[10px] font-semibold ${state.active ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400' : 'bg-muted text-muted-foreground'}`}>
            {state.active ? 'Shown' : 'Hidden'}
          </span>
          <span><strong className="font-medium text-foreground">Terminal</strong> &amp; <strong className="font-medium text-foreground">Preview</strong> tabs in side pane (and <code className="rounded bg-muted px-1 py-0.5 text-[11px]">Ctrl+`</code>)</span>
        </li>
        <li className="flex items-center gap-2">
          <span className={`min-w-11 rounded px-1.5 py-0.5 text-center text-[10px] font-semibold ${state.active ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400' : 'bg-muted text-muted-foreground'}`}>
            {state.active ? 'Shown' : 'Hidden'}
          </span>
          <span><strong className="font-medium text-foreground">Repositories</strong> tab (worktree setup &amp; repo scripts)</span>
        </li>
        <li className="flex items-center gap-2">
          <span className="min-w-11 rounded bg-emerald-500/15 px-1.5 py-0.5 text-center text-[10px] font-semibold text-emerald-600 dark:text-emerald-400">
            Always
          </span>
          <span><strong className="font-medium text-foreground">Changes</strong>, <strong className="font-medium text-foreground">Files</strong>, and <strong className="font-medium text-foreground">Backup &amp; history</strong></span>
        </li>
      </ul>
    </SettingsCard>
  )
}
