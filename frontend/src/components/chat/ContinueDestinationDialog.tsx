import { useEffect, useRef, useState } from 'react'
import { ArrowRight, Cloud, Terminal, X } from 'lucide-react'
import { teamFailure, teamRequest } from '../../products/work/teamApi'
import { sendToTab } from '../../utils/agentPurposeDraft'
import { CONTINUE_ONLINE_ASK } from './ContinueOnline'
import { RunOnlineReview, isPersonal, type Place } from './RunOnlineReview'
import type { OnlineAccess } from './RunOnlineAccess'

const route = '/continue-online/destinations'

class StepTimeout extends Error {
  readonly step: string
  constructor(step: string) {
    super(step)
    this.step = step
  }
}
/** A press never stays busy forever (#8041: Move to cloud hung with the rows greyed out and nothing in the log). */
function withLimit<T>(work: Promise<T>, ms: number, step: string): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  return Promise.race([work, new Promise<never>((_, reject) => { timer = setTimeout(() => reject(new StepTimeout(step)), ms) })])
    .finally(() => clearTimeout(timer))
}

export function ContinueDestinationDialog({ project, chatKey, tabId, app, close, resolveChat, onStep }: {
  project: string; chatKey: string; tabId: string; close: () => void
  /** An app's move (#8041) opens the picker before its agent's chat is open: find that chat when Move is pressed. */
  resolveChat?: () => Promise<{ tabId: string; chatKey: string } | undefined>
  /** Each step of a press, for the server log (short lowercase codes). */
  onStep?: (step: string) => void
  /** Started from an app's Online 24/7 (#8041): this agent moves online and then moves the app into the same project. */
  app?: { id: string; title: string }
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [places, setPlaces] = useState<Place[]>()
  const [choice, choose] = useState<Place>()
  const [accessSupported, setAccessSupported] = useState(false)
  // Several companies' servers could take this private chat: the person picks one, then the move starts (#9057).
  const [chooseServer, setChooseServer] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [attempt, retry] = useState(0)
  useEffect(() => {
    const node = dialog.current!
    node.showModal()
    return () => node.close()
  }, [])
  useEffect(() => {
    const request = new AbortController()
    setError('')
    setBusy(false)
    setPlaces(undefined)
    choose(undefined)
    teamRequest<{ places: Place[]; access_supported?: boolean; one_click?: boolean; choose_server?: boolean }>({ project }, route, 'GET', undefined, false, request.signal)
      .then(data => {
        if (request.signal.aborted) return
        // One-click Run online (#9057): the server decides where this chat goes and starts the move; the plan card
        // above the message box shows it. Nothing to choose here.
        setChooseServer(data.choose_server === true && !app)
        if (data.one_click && !data.choose_server && !app) {
          setBusy(true)
          console.info('[CONTINUE_ONLINE] event=one_click')
          teamRequest<{ status: string }>({ project }, '/continue-online/run', 'POST', { key: chatKey }, false, request.signal)
            .then(() => {
              if (request.signal.aborted) return
              window.dispatchEvent(new CustomEvent('agentworks:continue-preparing', { detail: { tabId } }))
              close()
            })
            .catch(e => { if (!request.signal.aborted) { setBusy(false); setPlaces([]); setError(teamFailure(e).message) } })
          return
        }
        const usable = (data.places || []).filter(row => !row.problem)
        usable.sort((a, b) => Number(a.kind === 'ssh') - Number(b.kind === 'ssh'))
        // Only the app menu has already confirmed the move. Opening the chat review is read-only.
        const direct = !!app && usable.length === 1 && isPersonal(usable[0])
        // Never infer which company to send a private chat to from list order.
        const personal = usable.filter(isPersonal)
        const initial = usable.length === 1 ? usable[0] : !app && personal.length === 1 ? personal[0] : undefined
        console.info(`[CONTINUE_ONLINE] event=destination auto=${direct} count=${usable.length} initial=${initial?.space || initial?.kind || 'none'}`)
        if (direct) {
          void confirm(usable[0], request.signal)
          return
        }
        setAccessSupported(!app && data.access_supported === true)
        setPlaces(usable)
        choose(initial)
        if (!usable.length) {
          const machine = data.places?.find(row => row.kind === 'ssh' && row.problem)
          const cloud = data.places?.find(row => row.kind === 'server' && row.problem)
          console.info('[CONTINUE_ONLINE] event=no_destination reason=' + (machine ? 'machine_unavailable' : cloud ? 'cloud_unavailable' : 'no_connection'))
          setError(machine ? machine.name + ': ' + machine.problem : cloud?.problem || 'Connect your company account or link an SSH machine to this project.')
        }
      })
      .catch(e => { if (!request.signal.aborted) setError(teamFailure(e).message) })
    return () => request.abort()
  }, [project, chatKey, tabId, attempt])

  async function confirm(place: Place, signal?: AbortSignal, access?: OnlineAccess) {
    setBusy(true)
    setError('')
    onStep?.(`confirm,place=${place.kind}-${place.space || 'none'}`)
    try {
      if (chooseServer && isPersonal(place)) {
        await teamRequest<{ status: string }>({ project }, '/continue-online/run', 'POST', { key: chatKey, place }, false, signal)
        window.dispatchEvent(new CustomEvent('agentworks:continue-preparing', { detail: { tabId } }))
        close()
        return
      }
      const chat = resolveChat ? await withLimit(resolveChat(), 15000, 'find_chat') : { tabId, chatKey }
      console.info(`[CONTINUE_ONLINE] event=send_to_chat app=${app ? 'yes' : 'no'} found=${!!chat}`)
      if (!chat) {
        setError("The app's agent chat didn't open. Open it from the left menu and try again.")
        return
      }
      const { ref } = await withLimit(teamRequest<{ ref: string }>({ project }, route, 'POST', {
        key: chat.chatKey, place, ...(app ? { app: app.id } : {}), ...(access ? { access } : {}),
      }, false, signal), 30000, 'pick')
      onStep?.('picked')
      if (signal?.aborted || !dialog.current?.open) {
        onStep?.(`stopped,aborted=${!!signal?.aborted}`)
        return
      }
      const task = place.kind === 'ssh'
        ? 'Continue this chat on the selected dev box. Use server_project_files action=continue_online_plan, review proposed files, setup and branches, then call continue_online_propose once with a handoff_note and any needed changes. Keep the dev box AI account. Only the review card can transfer selected setup. Never put credentials in messages or files. Tell me what to review, including optional schedules.'
        : CONTINUE_ONLINE_ASK
      const carry = app ? `Move this agent online and take the app "${app.title}" with it: the plan lists the app; say in the handoff note what it needs, and after the handoff move the app into the same project as the follow-up says. ` : ''
      const prompt = carry + task + ' Pass server="' + ref + '" on every continuation call. If the selection fails, stop and tell me. Never substitute another destination.'
      const sent = sendToTab(chat.tabId, prompt)
      onStep?.(`sent=${sent}`)
      if (sent) {
        window.dispatchEvent(new CustomEvent('agentworks:continue-preparing', { detail: { tabId: chat.tabId } }))
        close()
      }
      else setError('This chat closed. Reopen it and try again.')
    } catch (e) {
      onStep?.(`failed,at=${e instanceof StepTimeout ? e.step : 'error'}`)
      if (e instanceof StepTimeout) setError(e.step === 'find_chat' ? "The app's agent chat didn't open. Open it from the left menu and try again." : 'The server took too long to answer. Try again.')
      else if (!signal?.aborted) setError(teamFailure(e).message)
    } finally {
      if (!signal?.aborted) setBusy(false)
    }
  }

  if (!app) return <dialog ref={dialog} aria-labelledby="continue-title"
    className="m-auto max-h-[94dvh] w-[31.625rem] max-w-[96vw] overflow-y-auto rounded-2xl border border-border bg-popover p-4 text-sm text-popover-foreground shadow-xl backdrop:bg-background/50 sm:p-5"
    onCancel={e => { e.preventDefault(); if (!busy) close() }}>
    <RunOnlineReview key={attempt} places={places} choice={choice} busy={busy} error={error}
      choose={place => { choose(place); setError('') }} close={close} retry={() => retry(n => n + 1)}
      source={{ project, tabId, chatKey }} accessSupported={accessSupported}
      confirm={(place, access) => void confirm(place, undefined, access)} />
  </dialog>

  return <dialog ref={dialog} aria-labelledby="continue-title" className="m-auto w-[350px] max-w-[94vw] rounded-xl border border-border bg-popover p-4 text-sm text-popover-foreground shadow-xl backdrop:bg-foreground/20"
    onCancel={e => { e.preventDefault(); if (!busy) close() }}>
    <div className="mb-3 flex items-center gap-2">
      <h2 id="continue-title" className="min-w-0 flex-1 break-words font-semibold">Move to cloud</h2>
      <button disabled={busy} aria-label="Close" onClick={close}><X size={16} /></button>
    </div>
    <p className="mb-2 break-words text-sm">{app.title}</p>
    <p role="status" className="text-xs text-muted-foreground">{!places && !error ? 'Getting ready to move…' : places?.length === 1 ? choice?.name : null}</p>
    {places && places.length > 1 && <div className="max-h-[45vh] overflow-y-auto">
      {places?.map(row => {
        const Icon = row.kind === 'ssh' ? Terminal : Cloud
        return <button key={[row.kind, row.space, row.connection, row.project].join(':')} aria-pressed={choice === row} disabled={busy} onClick={() => {
            choose(row)
            setError('')
            onStep?.(`click,${row.kind}-${row.space || 'none'}`)
            if (row.kind === 'ssh' || isPersonal(row)) void confirm(row)
          }}
          className="flex w-full items-center gap-3 rounded-lg p-2 text-left enabled:hover:bg-muted aria-pressed:bg-primary/10 disabled:opacity-60">
          <Icon size={18} className="shrink-0" />
          <span className="min-w-0 break-words"><span className="block font-medium">{row.name}</span>
            <span className="text-xs text-muted-foreground">{(row.kind === 'ssh' ? 'SSH · ' : 'Organization server · ') + row.project_name}</span>
          </span>
          {row.kind === 'ssh' && <ArrowRight size={15} className="ml-auto shrink-0" />}
        </button>
      })}
    </div>}
    {busy && choice?.kind === 'ssh' && places && places.length > 1 && <p role="status" className="mt-2 text-xs text-muted-foreground">Preparing the handoff…</p>}
    {choice && !isPersonal(choice) && (choice.kind !== 'ssh' || places?.length === 1) && <>
      <div className="break-words font-medium">{choice.project_name}</div>
      <p className="my-3 text-xs leading-5 text-muted-foreground">{choice.kind === 'ssh'
        ? 'Review files, branches, apps, keys and optional schedules. The new chat uses the dev box’s AI account.'
        : 'Continue in the shared online project. Team members will be able to see the conversation.'}</p>
      <button disabled={busy} onClick={() => void confirm(choice)} className="flex w-full items-center justify-center gap-2 rounded-lg bg-primary px-3 py-2 text-primary-foreground disabled:opacity-60">
        <span className="truncate">{busy ? 'Getting ready to move…' : choice.kind === 'ssh' ? 'Continue on ' + choice.name : 'Continue · ' + choice.name}</span><ArrowRight size={15} />
      </button>
    </>}
    {error && <p role="alert" className="mt-2 text-xs text-destructive">{error} Nothing moved. This chat keeps working on your Mac.</p>}
    {!places?.length && !!error && <button className="mt-3 underline" onClick={() => retry(n => n + 1)}>Try again</button>}
  </dialog>
}
