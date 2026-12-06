import { useEffect, useState } from 'react'
import { shortAgo } from '../../components/chat/AgentIcon'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { useChatStore } from '../../stores/useChatStore'
import { fillLastAgentDraft, sendToOpenChat } from '../../utils/agentPurposeDraft'
import { teamRequest, type TeamTabView, type TeamTarget } from './teamApi'

/** How we ship (owner, 6 Dec, #6077; approved `team-how-we-ship-mockup`): its own Team tab, written for everyone, not
 * only developers. Four plain steps, then the Team's own page of checks and where changes go live. That page is one
 * Markdown file in the Team's shared folder (how-we-ship.md), written and kept current by a teammate's agent from the
 * Team instructions; this tab only reads it and sends the person's own asks. Nothing new on the server. */

export const HOW_WE_SHIP_FILE = 'how-we-ship.md'
const NO_CHAT = 'Open one of your own agent chats in this project, then try again. Nothing was sent.'

function writePagePrompt(path: string) {
  return `Write our Team's "How we ship" page for everyone on the Team, including people who don't code. Read TEAM_INSTRUCTIONS.md, then save a short Markdown file at ${path} in the Team's shared folder (team_sync write_file) with two sections: "## Checks in place" (5 to 8 plain bullets: what must be true before a change goes in, such as tests, review and who approves) and "## Where it goes live" (one bullet per place a change goes live: what happens there, who or which agent deploys it, and whether it ships automatically or needs someone's go). Plain words, no commands or internal names people wouldn't know. Ask me about anything the instructions don't say, then tell me what you wrote.`
}

function useTeamFile(target: TeamTarget, path: string, refreshKey: number) {
  const [state, setState] = useState<{ text?: string | null; at?: string }>({})
  useEffect(() => {
    let active = true
    const load = () => {
      void teamRequest<string>(target, `/file?path=${encodeURIComponent(path)}`, 'GET', undefined, true)
        .then(text => { if (active) setState(old => ({ ...old, text: text || null })) })
        .catch(() => { if (active) setState(old => ({ ...old, text: null })) })
      void teamRequest<{ files?: { path: string; modified_at?: string }[] }>(target, '/files')
        .then(data => { if (active) setState(old => ({ ...old, at: data.files?.find(file => file.path === path)?.modified_at })) })
        .catch(() => {})
    }
    load()
    window.addEventListener('agentworks:team-updated', load)
    return () => { active = false; window.removeEventListener('agentworks:team-updated', load) }
  }, [target.project, target.connection, path, refreshKey]) // eslint-disable-line react-hooks/exhaustive-deps
  return state
}

export function TeamHowWeShip({ target, projectId, folder, view, refreshKey }: { target: TeamTarget; projectId: string; folder?: string; view: TeamTabView; refreshKey: number }) {
  const path = `${folder && folder !== '.' ? `${folder}/` : ''}${HOW_WE_SHIP_FILE}`
  const page = useTeamFile(target, path, refreshKey)
  const rules = useTeamFile(target, 'TEAM_INSTRUCTIONS.md', refreshKey)
  const [line, setLine] = useState('')
  const deployAgent = (view.reachable ?? []).find(agent => agent.place === 'server' || agent.online_project)?.name
    || (view.agents ?? []).find(agent => agent.place === 'server' && agent.in_team)?.name
    || view.online_projects?.[0]?.name
  const ask = (prompt: string, done: string) => {
    if (sendToOpenChat(projectId, prompt)) setLine(done)
    else useChatStore.getState().addToast(NO_CHAT, 'info')
  }
  const draft = (prompt: string) => {
    if (!fillLastAgentDraft(projectId, prompt)) useChatStore.getState().addToast(NO_CHAT, 'info')
  }
  const card = 'rounded-xl border border-border bg-muted/20 p-3.5'
  if (page.text === undefined) return <p role="status" className="text-xs text-muted-foreground">Loading…</p>
  if (!page.text) {
    const rows: { done: boolean; title: string; line: string; button: string; prompt: string; asked: string }[] = [
      { done: Boolean(rules.text), title: 'Team rules', line: 'What must be true before a change goes in: tests, review, who approves.', button: 'Write with my agent', prompt: "Help me write our Team's rules for shipping changes (tests, review, who approves, where changes go live) in TEAM_INSTRUCTIONS.md.", asked: 'Asked your agent to help write the Team rules.' },
      { done: Boolean(deployAgent), title: 'A deploy agent', line: deployAgent ? `${deployAgent} is always on.` : 'An always-on agent that checks changes and puts them live.', button: 'Set up with my agent', prompt: "Help me set up an always-on online agent in this Team that checks teammates' changes against TEAM_INSTRUCTIONS.md and deploys them, asking the right person before anything needs a go.", asked: 'Asked your agent to help set up a deploy agent.' },
      { done: false, title: 'This page', line: 'The checks in place and where changes go live, in plain words for everyone.', button: 'Write with my agent', prompt: writePagePrompt(path), asked: 'Asked your agent to write the How we ship page.' },
    ]
    return <section aria-label="How we ship" className="space-y-3 text-sm">
      <div><h3 className="text-sm font-semibold">How this team ships</h3><p className="text-xs text-muted-foreground">Nothing is written down yet. Three things make shipping work for everyone:</p></div>
      <ul className={`${card} divide-y divide-border`}>{rows.map(row => <li key={row.title} className="flex items-center gap-3 py-2 first:pt-0 last:pb-0">
        <span aria-hidden="true" className={row.done ? 'text-emerald-500' : 'text-amber-500'}>{row.done ? '✓' : '○'}</span>
        <span className="min-w-0 flex-1"><span className="block font-medium">{row.title}</span><span className="block text-xs text-muted-foreground">{row.line}</span></span>
        {!row.done && <button type="button" onClick={() => ask(row.prompt, row.asked)} className="shrink-0 rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">{row.button}</button>}
      </li>)}</ul>
      {line && <p role="status" className="text-xs text-muted-foreground">{line}</p>}
      <p className="text-xs text-muted-foreground">Teammates see the plain steps and checks here once the page is written.</p>
    </section>
  }
  const steps: [string, string][] = [
    ['Ask your agent', 'Say what you want: "fix the login error", "add a filter".'],
    ['It builds and checks', 'It works in its own copy, runs the checks below and saves the change.'],
    [deployAgent ? `${deployAgent} ships it` : 'The deploy agent ships it', 'It puts the change live where the page below says.'],
    ['You hear back', 'A card reaches you only if someone has to decide.'],
  ]
  return <section aria-label="How we ship" className="space-y-3 text-sm">
    <div><h3 className="text-sm font-semibold">How this team ships</h3><p className="text-xs text-muted-foreground">From an idea to live, in plain steps. Your agent does the technical parts.</p></div>
    <ol className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">{steps.map(([title, text], index) => <li key={index} className={card}>
      <span aria-hidden="true" className="mb-1.5 grid h-5 w-5 place-items-center rounded-full bg-primary/15 text-[10.5px] font-semibold text-primary">{index + 1}</span>
      <span className="block text-xs font-semibold">{title}</span><span className="block text-xs text-muted-foreground">{text}</span>
    </li>)}</ol>
    <div className={card}>
      <div className="mb-1 flex flex-wrap items-center justify-end gap-2 text-[11px] text-muted-foreground">
        <span>From the Team rules{page.at ? ` · updated ${shortAgo(page.at)}` : ''}</span>
        <button type="button" onClick={() => ask(`Update our Team's "How we ship" page at ${path} so it matches TEAM_INSTRUCTIONS.md now. Keep it short and in plain words, with the same two sections. Tell me what changed.`, 'Asked your agent to update this page.')} className="text-primary hover:underline">Ask my agent to update</button>
      </div>
      <div data-how-we-ship-page className="text-sm"><MarkdownRenderer content={page.text} /></div>
    </div>
    {line && <p role="status" className="text-xs text-muted-foreground">{line}</p>}
    <div className="flex flex-wrap gap-2">
      <button type="button" onClick={() => draft('Please ship this change for me, following our Team\'s How we ship page: ')} className="rounded-lg bg-primary px-3 py-1.5 text-xs font-semibold text-primary-foreground hover:opacity-90">Ask my agent to ship something…</button>
      <button type="button" onClick={() => draft(`Using our Team's How we ship page (${path}) and TEAM_INSTRUCTIONS.md, tell me in plain words how this gets checked before it goes live: `)} className="rounded-lg border border-border px-3 py-1.5 text-xs hover:bg-muted">Ask how something gets checked</button>
    </div>
  </section>
}
