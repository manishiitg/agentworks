import { useState } from 'react'
import { ArrowRight, Check, ChevronLeft, Cloud, Laptop, Loader2, Lock, Server, Users, X } from 'lucide-react'
import { desktopLabels } from '../../utils/desktopPlatform'
import { openConnectedServers } from '../workspace/ConnectedServersMenuItem'
import { RunOnlineAccess, type OnlineAccess } from './RunOnlineAccess'
import type { Source } from './useOnlineAccessDraft'

export type Place = {
  kind: 'server' | 'ssh'; space?: 'mine' | 'team'; connection: string; team?: string; project: string
  name: string; project_name: string; problem?: string
}
export const isPersonal = (row: Place) => row.kind === 'server' && row.space === 'mine'
const primary = 'inline-flex items-center justify-center gap-2 rounded-lg bg-primary px-3 py-2 font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-60'
const secondary = 'rounded-lg px-2 py-2 text-muted-foreground hover:bg-muted hover:text-foreground disabled:opacity-60'
const link = 'inline-flex items-center gap-1 rounded font-medium text-primary hover:underline disabled:opacity-60'
const heading = 'text-xl font-semibold tracking-tight'
const note = 'mt-1.5 leading-relaxed text-muted-foreground'

// An unbound chat can reach more than one company account.
function cloudName(place: Place) {
  return isPersonal(place) && place.name && place.name !== 'Just me' ? 'Company cloud · ' + place.name : 'Company cloud'
}

function Destination({ place, combined }: { place: Place; combined: boolean }) {
  const machine = place.kind === 'ssh'
  const cloud = !machine && (combined || isPersonal(place))
  const Icon = machine ? Server : cloud ? Cloud : Users
  return <>
    <Icon aria-hidden size={18} className="shrink-0 text-primary" />
    <span className="min-w-0 flex-1">
      <span className="block font-medium">{machine ? place.name : cloud ? cloudName(place) : place.project_name}
        {cloud && <span className="ml-2 inline-block rounded-full bg-primary/10 px-2 py-0.5 text-xs text-primary">Recommended</span>}
      </span>
      <span className="mt-0.5 block text-xs text-muted-foreground">{machine ? place.project_name + ' · SSH' : combined ? 'Run privately or let your Team use the agent.' : isPersonal(place)
        ? 'Private online project · Just me' : 'Team project · Co-owners can read the new chat'}</span>
    </span>
  </>
}

export function RunOnlineReview({ source, accessSupported, places, choice, busy, error, choose, close, retry, confirm }: {
  source: Source; accessSupported: boolean
  places?: Place[]; choice?: Place; busy: boolean; error: string
  choose: (place: Place) => void; close: () => void; retry: () => void; confirm: (place: Place, access?: OnlineAccess) => void
}) {
  const [step, setStep] = useState<'review' | 'choose' | 'machine'>('review')
  const here = desktopLabels()
  const picking = step === 'choose' || (!choice && !!places?.length)
  const machine = choice?.kind === 'ssh'
  const team = choice && !machine && !isPersonal(choice)
  const Target = machine ? Server : Cloud
  const Audience = team ? Users : Lock
  // Both destinations use one company connection. Only combine that exact pair.
  const mine = places?.find(isPersonal)
  const shared = places?.find(row => row.kind === 'server' && row.space === 'team')
  const combined = !!(accessSupported && mine && shared && mine.team === shared.team &&
    mine.connection === shared.connection && places?.filter(row => row.kind === 'server').length === 2)
  const locations = combined ? places?.filter(row => row !== shared) : places
  const options = (kind: Place['kind']) => locations?.filter(row => row.kind === kind).map(row =>
    <button key={JSON.stringify([row.kind, row.space, row.connection, row.project])}
      aria-pressed={row === choice} className="flex w-full items-center gap-3 rounded-xl border border-border p-3 text-left hover:bg-muted aria-pressed:border-primary aria-pressed:bg-primary/5"
      onClick={() => { choose(row); setStep('review') }}>
      <Destination place={row} combined={combined} />
      {row === choice && <Check aria-hidden size={16} className="shrink-0 text-primary" />}
    </button>)
  const back = <button disabled={busy} className={link} onClick={() => setStep('review')}><ChevronLeft size={15} />Back</button>
  return <div className="break-words">
    <div className="mb-4 flex items-center gap-2">
      {picking && choice && back}
      <h2 id="continue-title" className="flex items-center gap-2 font-semibold">
        {!picking && <Target aria-hidden size={17} className="text-primary" />}
        {picking ? 'Choose a destination' : step === 'machine' ? 'Review setup' : 'Run online'}
      </h2>
      <button className="ml-auto rounded p-1 text-muted-foreground hover:bg-muted" disabled={busy} aria-label="Close" onClick={close}><X size={17} /></button>
    </div>
    {!places?.length ? error ? <>
      <h3 className={heading}>No destination available</h3>
      <p className={note} role="alert">{error}</p>
      <p className={note}>Your chat stays on {here.thisComputer}. You don’t need a Team to run privately online.</p>
      <div className="mt-5 flex flex-wrap items-center justify-between gap-2">
        <button className={secondary} onClick={retry}>Try again</button>
        <button className={primary} onClick={() => { close(); openConnectedServers() }}>Connect company cloud</button>
      </div>
    </> : <p role="status" className="flex items-center gap-2 py-4 text-muted-foreground">
      <Loader2 size={16} className="animate-spin" />Checking where your agent can run…
    </p> : picking ? <>
      <h3 className={heading}>Where should this agent run?</h3>
      <p className={note}>Choose a destination to review it. Nothing starts yet.</p>
      <div className="mt-4 space-y-2">{options('server')}</div>
      {places.some(row => row.kind === 'ssh') && <>
        <h4 className="mb-2 mt-4 font-medium">Your linked machines</h4>
        <div className="space-y-2">{options('ssh')}</div>
        <p className={note}>A linked machine needs to stay on and connected.</p>
      </>}
    </> : combined && mine && shared && choice === mine ?
      <RunOnlineAccess source={source} mine={mine} team={shared} busy={busy} error={error}
        change={locations && locations.length > 1 ? () => setStep('choose') : undefined}
        cancel={close} clearError={() => choose(mine)} confirm={confirm} />
    : choice && <>
      {step === 'machine' ? <>
        <h3 className={heading}>Continue on {choice.name}?</h3>
        <p className={note}>Keep this machine on and connected. Your agent will check what it needs before transferring.</p>
        <dl className="my-4 space-y-3 rounded-xl border border-border bg-muted/30 p-3">
          <div className="flex justify-between gap-4"><dt>Project folder</dt><dd className="min-w-0 text-right font-medium">{choice.project_name}</dd></div>
          <div className="flex justify-between gap-4"><dt>AI account</dt><dd className="font-medium">Machine’s own account</dd></div>
        </dl>
        <p className={note}>Review any proposed files, setup changes or schedules in this chat.</p>
      </> : <>
        <div aria-hidden className="mb-4 flex h-20 items-center justify-center gap-4 rounded-xl bg-primary/5 text-muted-foreground"
          style={{ backgroundImage: 'radial-gradient(hsl(var(--border)) 1px, transparent 1px)', backgroundSize: '12px 12px' }}>
          <Laptop size={29} /><ArrowRight size={18} /><Target className="text-primary" size={29} />
        </div>
        <h3 className={heading}>Keep working when {here.yourComputer} is off</h3>
        <p className={note}>Start a separate chat online with context from this conversation.</p>
        <div className="my-4 divide-y divide-border rounded-xl border border-border">
          <div className="flex items-center gap-3 p-3">
            <Target aria-hidden size={18} className="shrink-0 text-primary" />
            <div className="min-w-0 flex-1">
              <div className="text-xs text-muted-foreground">Runs on</div>
              <div className="font-medium">{machine ? choice.name : cloudName(choice)}</div>
              {(team || machine) && <div className="text-xs text-muted-foreground">{choice.project_name} · {machine ? 'Linked machine (SSH)' : 'Team project'}</div>}
            </div>
            {places.length > 1 && <button disabled={busy} className={link} onClick={() => setStep('choose')}>Change</button>}
          </div>
          <div className="flex items-center gap-3 p-3">
            <Audience aria-hidden size={18} className="shrink-0 text-muted-foreground" />
            <div><div className="text-xs text-muted-foreground">Who can open the new chat</div>
              <div className="font-medium">{team ? 'You and project co-owners' : 'Just me'}</div>
            </div>
          </div>
        </div>
        {(machine || team) && <p className="mb-3 rounded-lg bg-muted p-3 leading-relaxed">{machine
          ? 'Keep this machine on and connected. Review setup before starting.'
          : 'Project co-owners can read the new chat, including copied context.'}</p>}
        <p className={note}>Pairing, sharing and links stay with the original chat on {here.thisComputer}. New messages won’t sync between chats.</p>
      </>}
      {error && <p role="alert" className="mt-3 text-destructive">{error} Nothing moved.</p>}
      <div className="mt-4 flex flex-wrap items-center justify-between gap-2 border-t border-border pt-4">
        {step === 'machine' ? back : <button disabled={busy} className={secondary} onClick={close}>Not now</button>}
        <button disabled={busy} className={primary} onClick={() => {
          if (machine && step !== 'machine') setStep('machine')
          else confirm(choice)
        }}>
          {busy ? 'Preparing…' : machine && step !== 'machine' ? 'Review setup' : error ? 'Try again' : 'Run online'}
          {busy ? <Loader2 size={15} className="animate-spin" /> : <ArrowRight size={15} />}
        </button>
      </div>
    </>}
  </div>
}
