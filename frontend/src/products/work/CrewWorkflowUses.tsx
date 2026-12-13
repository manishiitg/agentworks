import { useEffect, useState } from 'react'
import { crewWorkflowUsesApi, type CrewWorkflowUses, type CrewWorkflowUsesItem } from '../../api/crewWorkflowUses'

/** Reads what a workflow uses. Undefined while loading or when it could not be read (the page then shows no Uses rows). */
export function useCrewWorkflowUses(workspacePath: string): CrewWorkflowUses | undefined {
  const [state, setState] = useState<{ workspacePath: string; uses?: CrewWorkflowUses }>()
  useEffect(() => {
    let current = true
    crewWorkflowUsesApi.get(workspacePath)
      .then(uses => { if (current) setState({ workspacePath, uses }) })
      .catch(() => { if (current) setState({ workspacePath }) })
    return () => { current = false }
  }, [workspacePath])
  return state?.workspacePath === workspacePath ? state.uses : undefined
}

function Chip({ item, dot }: { item: CrewWorkflowUsesItem; dot?: boolean }) {
  return <span className="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border border-border px-2.5 py-0.5 text-xs text-foreground">
    {dot && <span aria-hidden="true" className={`h-2 w-2 rounded-full ${item.ready ? 'bg-emerald-500' : 'bg-red-500'}`} />}
    {item.value !== undefined ? <><span className="text-muted-foreground">{item.name}</span> {item.value}</> : item.name}
    {dot && !item.ready && <span className="text-muted-foreground">· missing</span>}
  </span>
}

/**
 * What the workflow uses: its inputs, the keys its script needs (names only), the apps and skills a run gets. The server
 * says whether each key and app is there; a missing key gets one line and a way to add it through the Crew chat.
 */
export function CrewWorkflowUsesBlock({ uses, onAsk, collapsible = false }: {
  uses: CrewWorkflowUses
  onAsk: (task: string) => void | Promise<void>
  /** When true, collapse Inputs/Services/Skills behind a single summary bar while still surfacing missing-key warnings (#7648). */
  collapsible?: boolean
}) {
  // Filter internal sentinel tokens that aren't real connected services.
  const visibleApps = uses.apps.filter(app => app.name && app.name !== 'NO_SERVERS')
  const rows: Array<[string, CrewWorkflowUsesItem[], boolean]> = [
    ['Inputs', [...uses.inputs, ...uses.presets.map(name => ({ name: 'Preset', value: name, ready: true }))], false],
    ['Keys', uses.keys, true],
    ['Services', visibleApps, true],
    ['Skills', uses.skills.map(name => ({ name, ready: true })), false],
  ].filter(([, items]) => (items as CrewWorkflowUsesItem[]).length > 0) as Array<[string, CrewWorkflowUsesItem[], boolean]>
  const missing = uses.keys.filter(key => !key.ready)
  const missingApps = visibleApps.filter(app => !app.ready)
  if (!rows.length) return null

  const grid = (
    <div className="grid grid-cols-[4.5rem_1fr] items-center gap-x-3 gap-y-2 px-4 py-3">
      {rows.map(([label, items, dot]) => <div key={label} className="contents">
        <span className="text-xs text-muted-foreground">{label}</span>
        <span className="flex flex-wrap gap-1.5">{items.map((item, index) => <Chip key={`${item.name}:${index}`} item={item} dot={dot} />)}</span>
      </div>)}
    </div>
  )

  const missingBanners = missing.map(key => <div key={key.name} role="status" className="mx-4 mb-3 flex items-center gap-3 rounded-lg border border-red-500/40 bg-red-500/10 px-3 py-2 text-xs">
    <span aria-hidden="true" className="h-2 w-2 shrink-0 rounded-full bg-red-500" />
    <span className="min-w-0 flex-1">This workflow needs <b>{key.name}</b>, which isn't in your Vault yet.</span>
    <button type="button" onClick={() => void onAsk(`Help me add the key ${key.name} to my Vault for this workflow.`)}
      className="shrink-0 rounded-full border border-border px-3 py-0.5 text-xs hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Add key</button>
  </div>)

  if (collapsible) {
    const parts = [
      uses.place,
      uses.inputs.length ? `${uses.inputs.length} input${uses.inputs.length === 1 ? '' : 's'}` : '',
      uses.presets.length ? `${uses.presets.length} preset${uses.presets.length === 1 ? '' : 's'}` : '',
      visibleApps.length ? `${visibleApps.length} service${visibleApps.length === 1 ? '' : 's'}` : '',
      uses.skills.length ? `${uses.skills.length} skill${uses.skills.length === 1 ? '' : 's'}` : '',
    ].filter(Boolean)
    const warnCount = missing.length + missingApps.length
    return (
      <div data-testid="crew-workflow-uses" className="rounded-xl border border-border bg-card">
        <details>
          <summary className="flex cursor-pointer list-none items-center justify-between gap-2 px-4 py-2.5 text-xs text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
            <span className="truncate">
              <strong className="font-medium text-foreground">Workflow details</strong>
              {parts.length > 0 ? ` · ${parts.join(' · ')}` : ''}
            </span>
            <span className="flex shrink-0 items-center gap-2">
              {warnCount > 0 && (
                <span className="rounded-full border border-destructive/40 bg-destructive/10 px-2 py-0.5 text-[11px] font-medium text-destructive">
                  {warnCount} missing
                </span>
              )}
              <span className="text-[11px] text-muted-foreground">Show / hide</span>
            </span>
          </summary>
          <div className="border-t border-border">{grid}</div>
        </details>
        {missingBanners}
      </div>
    )
  }

  return <div data-testid="crew-workflow-uses">
    {grid}
    {missingBanners}
  </div>
}
