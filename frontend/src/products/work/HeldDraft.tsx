import axios from 'axios'
import { useState, type MouseEvent } from 'react'
import { conditionTriggersApi } from '../../api/conditionTriggers'
import { useChatStore } from '../../stores/useChatStore'
import type { ProjectTask } from './useCrewPanel'

// A held reply on an Autopilot task (#6961): the send gate kept a Slack or GitHub
// reply back and the task carries its draft_target. Send, Edit and Don't send call
// the server directly (approve_draft / dismiss_draft), which sends the exact held
// call once and settles the task; nothing is asked of an agent.

function errorText(err: unknown, fallback: string): string {
  if (axios.isAxiosError(err)) {
    const data = err.response?.data
    if (typeof data === 'string' && data.trim()) return data.trim()
    if (data && typeof data === 'object' && typeof (data as { error?: unknown }).error === 'string') return (data as { error: string }).error
  }
  return fallback
}

export function isHeldDraft(task: ProjectTask): boolean {
  return !task.done && !!task.draft_target?.draft_id
}

function useHeldDraft(projectId: string, task: ProjectTask) {
  const [busy, setBusy] = useState<'' | 'send' | 'skip'>('')
  const id = task.draft_target?.draft_id || ''
  const where = task.draft_target?.label || 'this reply'
  const send = async (text?: string) => {
    setBusy('send')
    try {
      await conditionTriggersApi.approveDraft(projectId, id, text)
      return true
    } catch (err) {
      useChatStore.getState().addToast(`Couldn't send the reply to ${where}: ${errorText(err, 'try again.')}`, 'error')
      return false
    } finally { setBusy('') }
  }
  const skip = async () => {
    setBusy('skip')
    try {
      await conditionTriggersApi.dismissDraft(projectId, id)
    } catch (err) {
      useChatStore.getState().addToast(`Couldn't skip the reply to ${where}: ${errorText(err, 'try again.')}`, 'error')
    } finally { setBusy('') }
  }
  return { busy, send, skip }
}

type Styles = { btn: string; primary: string; text: string }

/** The draft text (editable after Edit) and its Send / Edit / Don't send buttons. */
export function HeldDraft({ projectId, task, styles, buttonsClass = 'mt-1.5 flex flex-wrap items-center gap-1.5' }: { projectId: string; task: ProjectTask; styles: Styles; buttonsClass?: string }) {
  const { busy, send, skip } = useHeldDraft(projectId, task)
  const [edit, setEdit] = useState<string | null>(null)
  const label = task.draft_target?.label
  return <>
    {edit === null
      ? <p className={styles.text}>{task.draft}</p>
      : <textarea aria-label="Edit the reply" value={edit} onChange={e => setEdit(e.target.value)} rows={Math.min(10, Math.max(3, edit.split('\n').length + 1))} autoFocus
          className="mt-1.5 w-full resize-y rounded-md border border-border bg-background px-2 py-1.5 text-[12px] text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"/>}
    <div className={buttonsClass}>
      <button type="button" disabled={!!busy || (edit !== null && !edit.trim())} onClick={async () => { if (await send(edit ?? undefined)) setEdit(null) }}
        title={label ? `Send to ${label}` : undefined} className={`${styles.primary} disabled:opacity-60`}>{busy === 'send' ? 'Sending…' : edit === null ? 'Send' : 'Send edited'}</button>
      {edit === null
        ? <button type="button" disabled={!!busy} onClick={() => setEdit(task.draft || '')} className={styles.btn}>Edit</button>
        : <button type="button" disabled={!!busy} onClick={() => setEdit(null)} className={styles.btn}>Cancel</button>}
      <button type="button" disabled={!!busy} onClick={() => { void skip() }} className={styles.btn}>{busy === 'skip' ? 'Skipping…' : "Don't send"}</button>
    </div>
  </>
}

/** A board card's compact buttons: Send, Edit (opens the task to edit there), Don't send. */
export function HeldDraftCardButtons({ projectId, task, styles, onOpen }: { projectId: string; task: ProjectTask; styles: Omit<Styles, 'text'>; onOpen: () => void }) {
  const { busy, send, skip } = useHeldDraft(projectId, task)
  const stop = (fn: () => void) => (event: MouseEvent) => { event.stopPropagation(); fn() }
  return <>
    <button type="button" disabled={!!busy} onClick={stop(() => { void send() })} className={`${styles.primary} disabled:opacity-60`}>{busy === 'send' ? 'Sending…' : 'Send'}</button>
    <button type="button" disabled={!!busy} onClick={stop(onOpen)} className={styles.btn}>Edit</button>
    <button type="button" disabled={!!busy} onClick={stop(() => { void skip() })} className={styles.btn}>{busy === 'skip' ? 'Skipping…' : "Don't send"}</button>
  </>
}
