import { useState } from 'react'
import { TeamChangesPreview } from './TeamChangesPreview'
import { X } from 'lucide-react'
import { CoOwnerWelcomeDialog, WelcomeDialog } from './CoOwnerWelcome'
import { FirstDayActions, OnboardingCard } from './TeamOnboardingPlan'

// Only the read-only presentation components are mounted, never the membership,
// storage, scheduling, chat or setup handlers. Keep examples out of the live stores.
const agents = [
  { key: 'questions', name: 'Product guide', purpose: 'Answers questions about the product.', access: 'ask' },
  { key: 'review', name: 'Release review', purpose: 'Tracks the latest changes.', access: 'view' },
  { key: 'launch', name: 'Launch checklist', purpose: 'Coordinates the next release.', access: 'type' },
].map(agent => ({ ...agent, owner_id: 'owner', owner_name: 'Alex' }))
const plan = {
  first_task: 'Review the launch checklist and list anything that still needs an owner.',
  saved: true, can_edit: false, featured: [], agents: [],
}

export default function LocalWelcomeReplay() {
  const [screen, setScreen] = useState<'team' | 'co-owner' | 'hidden'>()
  const [note, setNote] = useState('')
  const close = () => { setNote(''); setScreen(undefined) }
  const openChat = (key: string) => {
    const agent = agents.find(item => item.key === key)
    if (!agent) return
    setNote(agent.access === 'ask' ? 'Your agent would ask Product guide without opening the owner’s chat.' :
      agent.name + (agent.access === 'type' ? ' would open with a message box.' : ' would open for reading only.'))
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
    <TeamChangesPreview />
    {screen === 'team' && <WelcomeDialog titleId="try-team-title" dismiss={close}>
      {banner}
      <div className="flex items-center justify-between gap-2">
        <h2 id="try-team-title" className="text-lg font-semibold">Welcome to Product launch</h2>
        <button type="button" aria-label="Close welcome" onClick={close}><X className="h-4 w-4" /></button>
      </div>
      <OnboardingCard compact>
        <FirstDayActions plan={plan} rows={agents} onOpen={row => openChat(row.key)}
          onStart={() => setNote('Your own agent would start the first task in your chat.')} />
      </OnboardingCard>
    </WelcomeDialog>}
    {screen === 'co-owner' && <CoOwnerWelcomeDialog name="Product launch" loaded
      info={{ enabled: true, owner: 'Alex', author: 'You', github: 'example',
        schedules: [{ name: 'Daily launch summary', made_by: 'Alex', runs_as: 'Alex', next: new Date(Date.now() + 3600000).toISOString() }] }}
      repos={[{ root: 'launch', branch: 'main', files: [{ path: 'checklist.md', status: 'modified' }] }]}
      tools={['Slack', 'Google Sheets']}
      chats={agents.filter(agent => agent.access !== 'ask').map(agent => ({ conversation_key: agent.key, name: agent.name }))}
      canType={key => agents.some(agent => agent.key === key && agent.access === 'type')}
      dismiss={close} openChat={openChat} openPersonal={() => setNote('A new chat would open for you. You decide what to send.')}>
      {banner}
    </CoOwnerWelcomeDialog>}
  </div>
}
