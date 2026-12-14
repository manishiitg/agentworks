import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { agentApi } from '../../services/api'
import { useChatStore } from '../../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../../utils/chatIdentity'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { finishRemovedTab } from '../../utils/closeWorkspaceChatTab'
import { removalDependencies } from './AgentRemovalDialog'

type Agent = { key: string; name: string }
type Preview = Agent & Awaited<ReturnType<typeof agentApi.previewAgentRemoval>>
type Choices = Record<string, Record<string, string>>
type Batch = { project: string; agents: Agent[]; identity: number; connection: string }

function current(batch: Batch) {
  return isChatIdentityCurrent(batch.identity) && batch.connection === getRawActiveWorkspaceId()
}

// Freeze the list at the click. Never expand the scope when another agent is archived.
export function RemoveArchived({ project, rows }: { project: string; rows: { key?: string; name: string }[] }) {
  const [batch, setBatch] = useState<Batch>()
  const agents = new Map<string, Agent>()
  for (const { key, name } of rows) {
    if (key && (key.startsWith(project + ':chat:') || key.startsWith(project + ':schedule:'))) agents.set(key, { key, name })
  }
  return <>
    {agents.size > 0 && <button type="button" className="shrink-0 rounded px-1.5 py-1 text-xs text-muted-foreground hover:text-destructive"
      aria-label="Remove all archived agents" onClick={() => setBatch({ project, agents: [...agents.values()], identity: captureChatIdentity(), connection: getRawActiveWorkspaceId() })}>
      Remove all…
    </button>}
    {batch && <Confirmation batch={batch} close={() => setBatch(undefined)} />}
  </>
}

async function remove(batch: Batch, previews: Preview[], choices: Choices) {
  let removed = 0
  // A linked-item update may invalidate another preview. Never retry with an
  // unseen confirmation; leave that agent for a fresh review.
  for (const item of previews) {
    if (!current(batch)) break
    const answers = choices[item.key] || {}
    const visible = removalDependencies(item.dependencies, answers)
    const selected = Object.fromEntries(visible.map(dep => [dep.id, answers[dep.id]]))
    try {
      await agentApi.closeAgentProfileSideChat('work', item.key, item.confirmation, selected, undefined, batch.project)
    } catch { continue }
    removed++
    if (!current(batch)) break
    const tab = Object.values(useChatStore.getState().chatTabs).find(t =>
      t.metadata?.agentProfileId === 'work' && t.metadata.agentProfileProjectId === batch.project &&
      t.metadata.agentProfileConversationKey === item.key && !t.metadata.isViewOnly)
    if (tab) await finishRemovedTab(tab, batch.identity).catch(() => undefined)
  }
  if (!current(batch)) return
  window.dispatchEvent(new CustomEvent('crew-agents-refresh', { detail: { projectId: batch.project } }))
  window.dispatchEvent(new CustomEvent('archive-removed', { detail: { projectId: batch.project } }))
  const skipped = batch.agents.length - removed
  useChatStore.getState().addToast(skipped
    ? `Removed ${removed}. Could not remove ${skipped}. Check for changes or running agents before trying again.`
    : `Removed ${removed} archived agent${removed === 1 ? '' : 's'}.`, skipped ? 'error' : 'success')
}

// Preview order isn't a contract. Show shared consequences once and name the
// affected agents when a consequence (e.g. a schedule move) applies to a subset.
function RemovalEffects({ plans }: { plans: Preview[] }) {
  const affected = new Map<string, string[]>()
  for (const plan of plans) {
    for (const effect of new Set(plan.effects)) {
      const names = affected.get(effect) ?? []
      names.push(plan.name)
      affected.set(effect, names)
    }
  }
  return <>
    <p className="mt-3">This can’t be undone. Removing an agent will:</p>
    <ul className="my-2 list-inside list-disc text-muted-foreground">
      {Array.from(affected, ([effect, names]) => <li key={effect} className="break-words">
        {names.length < plans.length && <strong>{names.join(', ')}: </strong>}{effect}
      </li>)}
    </ul>
  </>
}

function Confirmation({ batch, close }: { batch: Batch; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const started = useRef(false)
  const [plans, setPlans] = useState<Preview[]>()
  const [choices, setChoices] = useState<Choices>({})
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    let active = true
    const dialog = ref.current!
    dialog.showModal()
    const unsubscribe = onChatIdentityInvalidate(close)
    void (async () => {
      const ready: Preview[] = []
      for (const agent of batch.agents) {
        if (!active || !current(batch)) return
        try {
          const plan = await agentApi.previewAgentRemoval('work', agent.key, undefined, batch.project)
          if (plan.confirmation) ready.push({ ...plan, ...agent })
        } catch { /* Never submit an unchecked row. */ }
      }
      if (active && current(batch)) setPlans(ready)
    })()
    return () => { active = false; unsubscribe(); dialog.close() }
  }, [batch]) // eslint-disable-line react-hooks/exhaustive-deps
  const count = plans?.length ?? batch.agents.length
  const linked = (plans || []).flatMap(plan => removalDependencies(plan.dependencies, choices[plan.key] || {}).map(dep => ({ plan, dep })))
  const ready = plans && count > 0 && linked.every(({ plan, dep }) => choices[plan.key]?.[dep.id])
  const targets = new Set(batch.agents.map(agent => agent.key))
  return createPortal(<dialog ref={ref} aria-labelledby="archive-remove-title" onCancel={event => { event.preventDefault(); if (!busy) close() }}
    className="m-auto max-h-[85vh] w-[min(440px,94vw)] overflow-auto rounded-xl border border-border bg-popover p-5 text-sm text-foreground shadow-xl backdrop:bg-overlay/50">
    <h2 id="archive-remove-title" className="text-base font-semibold">{count ? `Remove ${count} archived agent${count === 1 ? '' : 's'}?` : 'No agents ready to remove'}</h2>
    {!plans ? <p role="status">Checking linked work…</p> : <>
      {count < batch.agents.length && <p role="alert">Couldn’t check {batch.agents.length - count} of {batch.agents.length} agents. Unchecked agents won’t be removed. Refresh and try again.</p>}
      {count > 0 && <RemovalEffects plans={plans} />}
      {count > 0 && <details open={count < batch.agents.length}><summary className="cursor-pointer">Review agents</summary>
        <ul className="my-2 max-h-40 overflow-auto">{plans.map(plan => <li key={plan.key} className="break-words">{plan.name}</li>)}</ul>
      </details>}
      {linked.map(({ plan, dep }) => <label key={JSON.stringify([plan.key, dep.id])} className="mt-3 block break-words rounded-lg border border-border p-3">
        {plan.name} · {dep.name} ({dep.kind})
        <select disabled={busy} className="mt-2 w-full rounded border border-border bg-background p-2" value={choices[plan.key]?.[dep.id] || ''}
          onChange={e => { const value = e.target.value; setChoices(old => ({ ...old, [plan.key]: { ...old[plan.key], [dep.id]: value } })) }}>
          <option value="">Choose…</option><option value="remove">Remove this item</option>
          {dep.can_reassign && (plan.destinations || []).filter(d => !targets.has(d.key)).map(d => <option key={d.key} value={d.key}>Move to {d.name}</option>)}
        </select>
      </label>)}
    </>}
    <div className="mt-5 flex flex-wrap justify-end gap-2">
      <button type="button" autoFocus disabled={busy} onClick={close} className="rounded-md px-3 py-2 hover:bg-muted">Cancel</button>
      {count > 0 && <button type="button" disabled={!ready || busy} className="rounded-md bg-destructive px-3 py-2 text-destructive-foreground disabled:opacity-50"
        onClick={() => {
          if (!plans || !ready || started.current || !current(batch)) return
          started.current = true
          setBusy(true)
          void remove(batch, plans, choices).finally(close)
        }}>{busy ? 'Removing…' : `Remove ${count} agent${count === 1 ? '' : 's'}`}</button>}
    </div>
  </dialog>, document.body)
}
