import { useState } from 'react'
import { ArrowRight, CheckCircle2, MessageSquare, X } from 'lucide-react'
import { CoOwnerWelcomeDialog, WelcomeDialog } from './CoOwnerWelcome'

// Only the read-only presentation components are mounted, never the membership,
// storage, scheduling, chat or setup handlers. Keep examples out of the live stores.
const agents = [
  { key: 'review', name: 'Release review', access: 'view' },
  { key: 'launch', name: 'Launch checklist', access: 'type' },
]

function TeamFirstVisitPreview() {
  const [started, setStarted] = useState(false)
  return <>
    <p className="text-muted-foreground">
      Alex invited you to help launch the next release. The team uses this project to track what’s ready and who’s responsible for each task.
    </p>
    <section aria-label="Your setup">
      <h3 className="mb-2 font-semibold">Your setup</h3>
      <ul className="divide-y divide-border rounded-xl border border-border">
        <li className="flex items-start gap-3 px-4 py-3">
          <CheckCircle2 aria-hidden className="mt-0.5 h-4 w-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
          <div><strong className="font-medium">Project files are ready</strong>
            <p className="text-muted-foreground">You and your agent can open the launch checklist.</p>
          </div>
        </li>
        <li className="flex items-start gap-3 px-4 py-3">
          <MessageSquare aria-hidden className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
          <div><strong className="font-medium">Slack isn’t connected</strong>
            <p className="text-muted-foreground">Optional. Connect it later if you want to post updates.</p>
          </div>
        </li>
      </ul>
    </section>
    <section aria-label="Get started" className="rounded-xl bg-muted p-4">
      <h3 className="font-semibold">Get started</h3>
      <p className="mt-1">Ask your agent to check which launch tasks still need an owner.</p>
      <div aria-live="polite">
        {started && <div className="mt-3 rounded-lg border border-border bg-background p-3">
          <p className="mb-1 text-xs font-medium text-muted-foreground">Example reply from your agent</p>
          <p>Two tasks still need an owner: testing the sign-up page and writing the release notes.</p>
        </div>}
      </div>
      <button type="button" aria-expanded={started} onClick={() => setStarted(!started)}
        className={`mt-3 inline-flex items-center gap-2 rounded-lg px-3 py-2 font-medium ${started
          ? 'border border-border bg-background hover:bg-muted'
          : 'bg-primary text-primary-foreground hover:bg-primary/90'}`}>
        {started ? 'Hide example reply' : <>Start with my agent <ArrowRight aria-hidden className="h-4 w-4" /></>}
      </button>
    </section>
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
      <TeamFirstVisitPreview />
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
