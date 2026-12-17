import { useState } from 'react'
import { ArrowRight, CheckCircle2, Circle, X } from 'lucide-react'
import { CoOwnerWelcomeDialog, WelcomeDialog } from './CoOwnerWelcome'

// Only the read-only presentation components are mounted, never the membership,
// storage, scheduling, chat or setup handlers. Keep examples out of the live stores.
const agents = [
  { key: 'review', name: 'Release review', access: 'view' },
  { key: 'launch', name: 'Launch checklist', access: 'type' },
]

const members = [
  { name: 'Alex', online: true },
  { name: 'Sam', online: false },
  { name: 'You', online: true },
]

function TeamFirstVisitPreview({ close }: { close: () => void }) {
  const [ready, setReady] = useState(false)
  return <>
    <section aria-label="Your team">
      <div className="flex flex-wrap items-baseline gap-x-3">
        <h3 className="font-semibold">Your team</h3>
        <span className="text-xs text-muted-foreground">
          {members.length} members · {members.filter(member => member.online).length} online
        </span>
      </div>
      <ul className="mt-3 flex flex-wrap gap-x-6 gap-y-3">
        {members.map(({ name, online }) => <li key={name} className="flex items-center gap-2">
          <span aria-hidden className="relative grid h-8 w-8 place-items-center rounded-full bg-muted font-medium">
            {name[0]}
            {online && <span className="absolute bottom-0 right-0 h-2.5 w-2.5 rounded-full bg-emerald-500 ring-2 ring-background" />}
          </span>
          {name}<span className="sr-only">{online ? ' online' : ' offline'}</span>
        </li>)}
      </ul>
    </section>
    <section aria-label="Your setup">
      <h3 className="mb-2 font-semibold">Your setup</h3>
      <ul aria-live="polite" className="divide-y divide-border rounded-xl border border-border">
        {['GitHub connected', '3 skills available', ready ? '3 integrations connected' : '2 integrations connected'].map(item =>
          <li key={item} className="flex items-center gap-3 px-4 py-3">
            <CheckCircle2 aria-hidden className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
            {item}
          </li>)}
        <li className="flex items-center gap-3 px-4 py-3 font-medium">
          {ready ? <CheckCircle2 aria-hidden className="h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
            : <Circle aria-hidden className="h-4 w-4 shrink-0 text-muted-foreground" />}
          {ready ? 'Setup complete' : '1 setup step remaining · Connect Slack'}
        </li>
      </ul>
    </section>
    <div className="flex justify-end">
      <button type="button" onClick={() => ready ? close() : setReady(true)}
        className="inline-flex w-full items-center justify-center gap-2 rounded-lg bg-primary px-4 py-2 font-medium text-primary-foreground hover:bg-primary/90 sm:w-auto">
        {ready ? 'Open project' : 'Continue setup'} <ArrowRight aria-hidden className="h-4 w-4" />
      </button>
    </div>
  </>
}

export default function LocalWelcomeReplay() {
  const [screen, setScreen] = useState<'team' | 'co-owner' | 'hidden'>()
  const [note, setNote] = useState('')
  const close = () => { setNote(''); setScreen(undefined) }
  const openChat = (key: string) => {
    const agent = agents.find(item => item.key === key)
    if (!agent) return
    setNote(agent.name + (agent.access === 'type' ? ' would open with a message box.' : ' would open for reading only.'))
  }
  if (screen === 'hidden') return null
  const banner = <div role="status" className="sticky top-0 z-10 rounded-lg border border-border bg-muted px-3 py-2 text-xs">
    Local preview · Example project · Nothing is sent or saved.
    {note && <p className="mt-1 font-medium text-primary">{note}</p>}
  </div>
  const button = 'flex-1 rounded-md border border-border bg-background px-2 py-1.5 text-xs font-medium hover:bg-muted'
  return <div className="mx-1 mb-3 shrink-0 rounded-lg border border-dashed border-border p-2" aria-label="Try onboarding">
    <div className="mb-1.5 flex items-center justify-between text-xs text-muted-foreground">
      Try onboarding
      <button type="button" aria-label="Hide previews until reload" title="Hide until reload" onClick={() => setScreen('hidden')}><X className="h-4 w-4" /></button>
    </div>
    <div className="flex gap-1.5">
      <button type="button" className={button} aria-label="Try Team welcome" onClick={() => setScreen('team')}>Team</button>
      <button type="button" className={button} aria-label="Try co-owner welcome" onClick={() => setScreen('co-owner')}>Co-owner</button>
    </div>
    {screen === 'team' && <WelcomeDialog titleId="try-team-title" dismiss={close}>
      {banner}
      <div className="flex items-center justify-between gap-2">
        <h2 id="try-team-title" className="text-lg font-semibold">Welcome to Product launch</h2>
        <button type="button" aria-label="Close welcome" onClick={close}><X className="h-4 w-4" /></button>
      </div>
      <TeamFirstVisitPreview close={close} />
    </WelcomeDialog>}
    {screen === 'co-owner' && <CoOwnerWelcomeDialog name="Product launch" loaded
      info={{ enabled: true, owner: 'Alex', author: 'You', github: 'example',
        schedules: [{ name: 'Daily launch summary', made_by: 'Alex', runs_as: 'Alex', next: new Date(Date.now() + 3600000).toISOString() }] }}
      repos={[{ root: 'launch', branch: 'main', files: [{ path: 'checklist.md', status: 'modified' }] }]}
      tools={['Slack', 'Google Sheets']}
      chats={agents.map(agent => ({ conversation_key: agent.key, name: agent.name }))}
      canType={key => agents.some(agent => agent.key === key && agent.access === 'type')}
      dismiss={close} openChat={openChat} openPersonal={() => setNote('A new chat would open for you. You decide what to send.')}>
      {banner}
    </CoOwnerWelcomeDialog>}
  </div>
}
