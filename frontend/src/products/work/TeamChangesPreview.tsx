// Loaded only by the local development replay. No live project, chat, or account state.
import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  BookOpen, Check, ChevronDown, ChevronRight, Github, Hash, MessageCircle,
  MessagesSquare, RotateCcw, Share2, Sparkles, Users, X,
} from 'lucide-react'

const entries = ['Share', 'Catch up', 'Knowledge'] as const
type Entry = typeof entries[number]
const small = 'text-xs text-muted-foreground'
const button = 'inline-flex items-center justify-center gap-1.5 rounded-lg border border-border px-3 py-1.5 text-xs font-medium hover:bg-muted'
const primary = 'inline-flex items-center justify-center gap-1.5 rounded-lg bg-primary px-3 py-2 text-xs font-semibold text-primary-foreground hover:opacity-90'
const link = 'text-xs font-medium text-primary hover:underline'
const card = 'space-y-3 rounded-xl border border-border bg-background p-4'
const input = 'block w-full rounded-lg border border-border bg-background p-2 text-sm'
const icon = 'size-4 shrink-0'
const places = [
  { name: 'Slack', Icon: Hash, suggestion: 'Answer mentions in #launch using the latest release checklist.', example: '@Launch guide What’s left before Friday?' },
  { name: 'Team', Icon: Users, suggestion: 'Let teammates ask Launch guide about release dates and blockers without seeing your chat.', example: 'Who is reviewing the launch checklist?' },
  { name: 'GitHub', Icon: Github, suggestion: 'Review changes to the launch checklist on new pull requests.', example: 'Flag any release step that has no owner.' },
]
const updates = [
  { name: 'Alex', when: '25m ago', digest: 'Approved the launch checklist. The only open item is the mobile review.' },
  { name: 'Priya', when: '1h ago', digest: 'Finished the desktop checks and scheduled the mobile review for Thursday.' },
]

export function TeamChangesPreview() {
  const [entry, setEntry] = useState<Entry>()
  return <>
    <p className="mb-1.5 mt-3 text-xs text-muted-foreground">Try Team changes</p>
    <div className="flex flex-wrap gap-1">
      {entries.map(name => <button type="button" key={name} onClick={() => setEntry(name)}
        className="grow whitespace-nowrap rounded-md border border-border bg-background px-1 py-1.5 text-xs font-medium hover:bg-muted">{name}</button>)}
    </div>
    {entry && <PreviewDialog initial={entry} close={() => setEntry(undefined)} />}
  </>
}

function PreviewDialog({ initial, close }: { initial: Entry; close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [revision, reset] = useState(0)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  return createPortal(<dialog ref={dialog} aria-labelledby="team-preview-title" onCancel={close}
    className="fixed inset-0 m-auto max-h-[92dvh] w-[min(66rem,96vw)] overflow-y-auto rounded-2xl border border-border bg-background p-0 text-left text-sm text-foreground shadow-2xl backdrop:bg-black/50">
    <div className="sticky top-0 z-10 flex items-center gap-3 border-b border-border bg-muted px-4 py-2 text-xs">
      <span className="mr-auto">Local preview · Example data only. Nothing is sent or saved.</span>
      <button type="button" className={link + ' flex items-center gap-1'} onClick={() => reset(revision + 1)}><RotateCcw className="size-3" />Reset</button>
      <button type="button" onClick={close} aria-label="Close Team preview"><X className={icon} /></button>
    </div>
    <Example key={revision} initial={initial} />
  </dialog>, document.body)
}

function Example({ initial }: { initial: Entry }) {
  const [page, show] = useState<Entry | 'Pairing' | 'Chat'>(initial)
  const [active, setActive] = useState(['Slack'])
  const [seen, setSeen] = useState<string[]>([])
  const [digest, setDigest] = useState<string[]>([])
  const [ask, setAsk] = useState('')
  const [answered, answer] = useState(false)
  const [knowledge, start] = useState(false)
  const [saved, setSaved] = useState('')
  const [watch, setWatch] = useState(false)
  const [review, setReview] = useState('')
  const [settings, setSettings] = useState(places.map(place => place.suggestion))
  const [rules, setRules] = useState(['Only answer release questions.', 'Alex: include dates.', 'This Mac'])
  const pending = updates.filter(row => !seen.includes(row.name))
  function catchUp(names: string[]) {
    show('Catch up')
    setDigest(names)
    setSeen([...seen, ...names])
  }
  const agentNames = active.includes('Team') ? ['Product guide', 'Launch guide'] : ['Product guide']
  return <>
    <header className="flex flex-wrap items-center gap-2 border-b border-border px-5 py-3">
      <h2 id="team-preview-title" className="mr-auto font-semibold">Product launch <span className={small}> / </span> Launch guide</h2>
      <button className={button + ' rounded-full'} onClick={() => show('Pairing')}>Pairing · Off <ChevronDown className="size-3" /></button>
      <button className={button + ' rounded-full text-emerald-700 dark:text-emerald-400'} onClick={() => show('Share')}>
        <Share2 className="size-3.5" /> Share · {active.length || 'Off'} <ChevronDown className="size-3" />
      </button>
    </header>
    <div className="grid items-start gap-4 p-4 [overflow-wrap:anywhere] md:grid-cols-[minmax(0,1fr)_18rem]">
      <main className="min-w-0 space-y-4">
        <section hidden={page !== 'Share'} className="overflow-hidden rounded-xl border border-border sm:grid sm:grid-cols-[9rem_1fr] [&[hidden]]:hidden">
          <ShareExample active={active} settings={settings} rules={rules}
            changeRule={(index, value) => setRules(rules.map((r, i) => index === i ? value : r))}
            save={(index, text) => setSettings(settings.map((s, i) => index === i ? text : s))}
            toggle={name => setActive(active.includes(name) ? active.filter(a => a !== name) : [...active, name])} />
        </section>
        {page === 'Pairing' && <div className={card}>
          <h3 className="font-semibold">Pairing is off for Launch guide</h3>
          <p>Only you can read this chat. Sharing lets someone ask the agent a question without opening your conversation.</p>
          <button className={button} onClick={() => show('Share')}>Back to Share</button>
        </div>}
        {page === 'Chat' && <div className={card}>
          <h3 className="font-semibold">Release review <span className={small}>· Alex’s chat · View only</span></h3>
          <p className="ml-auto w-fit rounded-xl bg-muted px-4 py-2">What is left to check?</p>
          <p>Mobile review is scheduled for Thursday. Desktop checks passed.</p>
          <p className={small}>You can read this conversation but can’t reply.</p>
        </div>}
        {page === 'Catch up' && <section className={card}>
          <h3 className="flex items-center gap-2 font-semibold"><Sparkles className={icon + ' text-primary'} />Catch up</h3>
          <p className={small}>Your agent summarizes chats you can read, only when you ask. Results stay here.</p>
          {pending.map(row => <div key={row.name} className="flex items-center justify-between border-t border-border pt-3">
            <span>{row.name} <span className={small}>· {row.when}</span></span>
            <button className={link} aria-label={'Catch up on ' + row.name} onClick={() => catchUp([row.name])}>Catch up</button>
          </div>)}
          {pending.length ? <button className={primary} onClick={() => catchUp(pending.map(row => row.name))}>Catch up on everyone</button>
            : <p className="flex items-center gap-2"><Check className={icon} />All caught up</p>}
          {!!digest.length && <div role="status" className="space-y-2 rounded-lg bg-muted p-4">
            <p className={small}>Your agent · Example summary</p>
            {updates.filter(row => digest.includes(row.name)).map(row => <p key={row.name}><b>{row.name}</b> · {row.digest}</p>)}
          </div>}
        </section>}
        {page === 'Knowledge' && <section className={card}>
          <h3 className="flex items-center gap-2 font-semibold"><BookOpen className={icon} />Team Knowledge</h3>
          <p>Keep useful decisions and references here for your Team. Your personal memory stays private. Team instructions stay separate.</p>
          {!knowledge ? <button className={primary} onClick={() => start(true)}>Start Team Knowledge</button> : <>
            <p className={small}>Agents will see: “Check Team Knowledge for project decisions.”</p>
            <div className="space-y-2 rounded-lg bg-muted p-3">
              <div className={small}>In your chat · Suggested by Launch guide</div>
              <p>Launches need a mobile review before release.</p>
              {saved ? <p role="status" className={small}>{saved}</p> : <div className="flex gap-2">
                <button className={primary} onClick={() => setSaved('Saved to Team Knowledge')}>Save</button>
                <button className={button} onClick={() => setSaved('Skipped · Not shared')}>Skip</button>
              </div>}
            </div>
            <label className="flex items-center gap-2"><input type="checkbox" checked={watch} onChange={() => setWatch(!watch)} />Suggest updates from merged pull requests</label>
            {watch && <div className={card}>
              <p className={small}>Online project · Proposed update from PR #42</p>
              <p>Release notes now live in the launch checklist.</p>
              {review ? <p role="status">{review}</p> : <div className="flex gap-2">
                <button className={primary} onClick={() => setReview('Approved · Added to Team Knowledge')}>Approve</button>
                <button className={button} onClick={() => setReview('Dismissed · Not shared')}>Dismiss</button>
              </div>}
            </div>}
          </>}
        </section>}
      </main>
      <aside className="space-y-4 rounded-xl border border-border p-4">
        <h3 className="font-semibold">Product launch <span className={small}>· 2 online</span></h3>
        <button className={button + ' w-full'} onClick={() => show('Catch up')}><Sparkles className={icon} />{pending.length ? 'Catch up · ' + pending.length : 'All caught up'}</button>
        <div className="space-y-2">
          <h4 className="text-xs font-semibold">Team Agents</h4>
          {agentNames.map(name => <div key={name} className="flex items-center justify-between gap-2">
            <span>{name} <span className={small}>· {name === 'Launch guide' ? 'You' : 'Alex'}</span></span>
            <button className={link} aria-label={'Ask ' + name} onClick={() => { setAsk(ask === name ? '' : name); answer(false) }}>Ask</button>
          </div>)}
          {agentNames.includes(ask) && <div className="space-y-2 rounded-lg bg-muted p-3">
            <label className={small}>Ask {ask}<textarea key={ask} className={input} defaultValue="Who reviews the launch?" onChange={() => answer(false)} /></label>
            {answered ? <p role="status">Example reply: Priya reviews the mobile release.</p> :
              <button className={primary} onClick={() => answer(true)}>Preview reply</button>}
          </div>}
        </div>
        <div className="space-y-2 border-t border-border pt-3">
          <h4 className="text-xs font-semibold">Paired chats</h4>
          <button className="flex w-full items-center gap-2 text-left" onClick={() => show('Chat')}><MessagesSquare className={icon} />Release review <span className={'ml-auto ' + small}>View only</span></button>
        </div>
        <button className="flex w-full items-center gap-2 border-t border-border pt-3 text-left" onClick={() => show('Knowledge')}>
          <BookOpen className={icon} /> Knowledge <ChevronRight className={icon + ' ml-auto'} />
        </button>
      </aside>
    </div>
  </>
}

function ShareExample({ active, settings, save, toggle, rules, changeRule }: {
  active: string[]; settings: string[]; save: (index: number, value: string) => void
  toggle: (name: string) => void; rules: string[]; changeRule: (index: number, value: string) => void
}) {
  const [index, choose] = useState(0)
  const [draft, edit] = useState<string>()
  const [advanced, expand] = useState(false)
  const { name, Icon } = places[index]
  const on = active.includes(name)
  return <>
    <nav className="flex flex-wrap content-start gap-1 bg-muted/50 p-2 sm:block">
      {places.map((p, i) => <button key={p.name} aria-pressed={index === i}
        onClick={() => { choose(i); edit(undefined); expand(false) }}
        className={'flex items-center gap-2 rounded-lg px-2 py-3 text-left sm:w-full ' + (index === i ? 'bg-primary/10 text-primary' : 'hover:bg-muted')}>
        <p.Icon className={icon} />{p.name}<span className={small + ' ml-auto'}>{active.includes(p.name) ? 'On' : 'Off'}</span>
      </button>)}
    </nav>
    <div className="min-w-0 space-y-4 p-5">
      <h3 className="flex items-center gap-2 font-semibold"><Icon className={icon} />Share with {name}</h3>
      <div className="space-y-1">
        <p className={small}>Suggestion</p>
        {draft === undefined ? <p>{settings[index]}</p> : <textarea className={input} aria-label="Change suggestion" value={draft} rows={4} onChange={e => edit(e.target.value)} />}
      </div>
      <div className="space-y-1 rounded-lg bg-muted p-3">
        <p className={small}>Example</p>
        <p className="flex gap-2"><MessageCircle className={icon + ' mt-0.5'} />{places[index].example}</p>
      </div>
      <div className="flex flex-wrap items-center gap-3">
        {draft === undefined ? <>
          <button className={on ? button : primary} onClick={() => { toggle(name); expand(false) }}>{on ? 'Turn off' : 'Turn on'}</button>
          <button className={link} onClick={() => edit(settings[index])}>Change</button>
        </> : <>
          <button className={primary} disabled={!draft.trim()} onClick={() => { save(index, draft.trim()); edit(undefined) }}>Save changes</button>
          <button className={link} onClick={() => edit(undefined)}>Cancel</button>
        </>}
      </div>
      {name === 'Team' && on && <div className="space-y-3 border-t border-border pt-3">
        <button aria-expanded={advanced} className="flex items-center gap-2 font-medium" onClick={() => expand(!advanced)}>
          Advanced <ChevronDown className={icon + (advanced ? ' rotate-180' : '')} />
        </button>
        {advanced && <>
          {['Question rules', 'Per-person instructions'].map((label, i) => <label className="block space-y-1 text-xs" key={label}>{label}
            <input className={input} value={rules[i]} onChange={e => changeRule(i, e.target.value)} />
          </label>)}
          <div className="flex gap-2">{['This Mac', 'Online 24/7'].map(mode => <button key={mode} aria-pressed={mode === rules[2]}
            onClick={() => changeRule(2, mode)} className={mode === rules[2] ? primary : button}>{mode}</button>)}</div>
        </>}
      </div>}
    </div>
  </>
}
