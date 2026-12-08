import { useEffect, useState } from 'react'
import { ArrowLeft } from 'lucide-react'
import { CheckCircle2, FlaskConical, Hammer, Hand, Link2, Lock, MessageSquare, Palette, Rocket, ShieldCheck, TrafficCone, type LucideIcon } from 'lucide-react'
import { shortAgo } from '../../components/chat/AgentIcon'
import { useChatStore } from '../../stores/useChatStore'
import { fillLastAgentDraft, sendToOpenChat } from '../../utils/agentPurposeDraft'
import { teamRequest, useTeamTab, type TeamTabView, type TeamTarget } from './teamApi'
import { useTeamSetupsList } from './useTeamSetupsList'

/** Deploys (owner, 7 Dec, #6084, approved `team-how-we-ship-mockup` v2; moved out of the Team tabs into the project
 * menu and renamed from Release process on 8 Dec, `team-tabs-naming-mockup` v2): the Team's formal way of shipping, for
 * everyone. Two kinds of plain Team files in the shared folder, nothing new on the server: release-process.json (stages,
 * required checks, servers), written and kept current by any teammate's agent from TEAM_INSTRUCTIONS.md, and
 * releases/<server>.json, written by the deploy agent after each deploy. Who changed the page and when come from the
 * shared folder's own record, never from the file. Every Team member may change Team files. */

export const RELEASE_PROCESS_FILE = 'release-process.json'
export const RELEASES_DIR = 'releases'
const NO_CHAT = 'Open one of your own agent chats in this project, then try again. Nothing was sent.'

type Mode = 'you' | 'auto' | 'approval'
type Stage = { name: string; owner?: string; mode?: Mode; note?: string; kind?: string }
type Check = { text: string; enforced_by?: string; required?: boolean; when?: string; kind?: string }
type Server = { id: string; name: string; deploy?: 'auto' | 'approval'; deployed_by?: string }
export type ReleaseProcess = { version?: number; stages?: Stage[]; checks?: Check[]; servers?: Server[] }
export type ReleaseStatus = { server: string; release?: string; deployed_at?: string; by?: string; healthy?: boolean; checks?: string }
type SharedFile = { path: string; author?: string; modified_at?: string }

const FORMAT = `{"version": 1, "stages": [{"name": "Request", "owner": "You", "mode": "you|auto|approval", "note": "optional short note", "kind": "request|build|checks|approval|deploy"}], "checks": [{"text": "plain sentence", "enforced_by": "who or which agent", "required": true, "when": "only when it applies to some changes", "kind": "security|tests|review|mockup|link|deploy"}], "servers": [{"id": "test", "name": "Test server", "deploy": "auto|approval", "deployed_by": "deploy agent name"}]}`
const STATUS_FORMAT = `{"server": "<server id>", "release": "<short version>", "deployed_at": "<ISO time>", "by": "<who deployed>", "healthy": true, "checks": "<plain post-deploy checks, e.g. Health 200 · 0 crashes>"}`

function writePrompt(path: string, statusDir: string) {
  return `Write our Team's release process for everyone on the Team, including people who don't code. Read TEAM_INSTRUCTIONS.md, then save ${path} in the Team's shared folder (team_sync write_file) as JSON in this format: ${FORMAT}. Stages run in order from the request to the last place a change goes live; mode "approval" means a person must say yes. Checks are plain sentences; set required false and fill "when" for checks that apply only to some changes. List every server changes go live on. After each deploy, the deploy agent saves ${statusDir}/<server id>.json as ${STATUS_FORMAT}. Plain words, no commands. Ask me about anything the instructions don't say, then tell me what you wrote.`
}

const stageIcon: Record<string, LucideIcon> = { request: MessageSquare, build: Hammer, checks: CheckCircle2, approval: Hand, deploy: Rocket }
const checkIcon: Record<string, LucideIcon> = { security: ShieldCheck, tests: FlaskConical, review: CheckCircle2, mockup: Palette, link: Link2, deploy: TrafficCone }
const initial = (name = '') => (name.replace(/^your\s+/i, '').trim().charAt(0) || '?').toUpperCase()

function Avatar({ name }: { name?: string }) {
  return <span aria-hidden="true" className="grid h-4 w-4 shrink-0 place-items-center rounded-full bg-primary/20 text-[9px] font-bold text-primary">{initial(name)}</span>
}

function useReleaseFiles(target: TeamTarget, path: string, statusDir: string, refreshKey: number) {
  const [state, setState] = useState<{ loaded: boolean; text?: string | null; meta?: SharedFile; rules?: boolean; statuses: ReleaseStatus[] }>({ loaded: false, statuses: [] })
  useEffect(() => {
    let active = true
    const read = (name: string) => teamRequest<string>(target, `/file?path=${encodeURIComponent(name)}`, 'GET', undefined, true).catch(() => null)
    const load = async () => {
      const listing = await teamRequest<{ files?: SharedFile[] }>(target, '/files').catch(() => ({ files: [] as SharedFile[] }))
      const files = listing.files ?? []
      const meta = files.find(file => file.path === path)
      const [text, rules, ...statusTexts] = await Promise.all([
        meta ? read(path) : Promise.resolve(null),
        read('TEAM_INSTRUCTIONS.md'),
        ...files.filter(file => file.path.startsWith(`${statusDir}/`) && file.path.endsWith('.json')).map(file => read(file.path)),
      ])
      const statuses = statusTexts.flatMap(raw => { try { const parsed = JSON.parse(raw || '') as ReleaseStatus; return parsed?.server ? [parsed] : [] } catch { return [] } })
      if (active) setState({ loaded: true, text: text || null, meta, rules: Boolean(rules), statuses })
    }
    void load()
    window.addEventListener('agentworks:team-updated', load)
    return () => { active = false; window.removeEventListener('agentworks:team-updated', load) }
  }, [target.project, target.connection, path, statusDir, refreshKey]) // eslint-disable-line react-hooks/exhaustive-deps
  return state
}

export function TeamReleaseProcess({ target, projectId, folder, view, refreshKey }: { target: TeamTarget; projectId: string; folder?: string; view: TeamTabView; refreshKey: number }) {
  const prefix = folder && folder !== '.' ? `${folder}/` : ''
  const path = `${prefix}${RELEASE_PROCESS_FILE}`
  const statusDir = `${prefix}${RELEASES_DIR}`
  const files = useReleaseFiles(target, path, statusDir, refreshKey)
  const [line, setLine] = useState('')
  const deployAgent = (view.reachable ?? []).find(agent => agent.place === 'server' || agent.online_project)?.name
    || (view.agents ?? []).find(agent => agent.place === 'server' && agent.in_team)?.name
    || view.online_projects?.[0]?.name
  const ask = (prompt: string, done: string) => {
    if (sendToOpenChat(projectId, prompt)) setLine(done)
    else useChatStore.getState().addToast(NO_CHAT, 'info')
  }
  const draft = (prompt: string) => { if (!fillLastAgentDraft(projectId, prompt)) useChatStore.getState().addToast(NO_CHAT, 'info') }
  if (!files.loaded) return <p role="status" className="text-xs text-muted-foreground">Loading…</p>
  let process: ReleaseProcess | null = null
  if (files.text) { try { process = JSON.parse(files.text) as ReleaseProcess } catch { process = null } }
  const header = (setUp: boolean) => <div className="flex flex-wrap items-start gap-3.5 border-b border-border pb-4">
    <span aria-hidden="true" className={`grid h-10 w-10 shrink-0 place-items-center rounded-xl border ${setUp ? 'border-primary/40 bg-primary/15 text-primary' : 'border-border bg-muted text-muted-foreground'}`}><ShieldCheck className="h-5 w-5" /></span>
    <div className="min-w-0 flex-1">
      <h3 className="flex flex-wrap items-center gap-2 text-lg font-semibold tracking-tight">Deploys
        {setUp ? <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 text-[10.5px] font-semibold text-emerald-600 dark:text-emerald-400">Applies to everyone in {view.team.name || 'this Team'}</span>
          : <span className="rounded-full border border-border bg-muted px-2 py-0.5 text-[10.5px] font-semibold text-muted-foreground">Not set up</span>}
      </h3>
      <p className="text-xs text-muted-foreground">{setUp
        ? [process?.version && `v${process.version}`, files.meta?.modified_at && `updated ${shortAgo(files.meta.modified_at)}${files.meta.author ? ` by ${files.meta.author}` : ''}`, 'kept current by your agents from the Team rules'].filter(Boolean).join(' · ')
        : 'How changes reach people. Anyone in the Team can set it up.'}</p>
    </div>
    {setUp && <div className="flex shrink-0 flex-wrap gap-1.5">
      <button type="button" onClick={() => ask(`Update our Team's release process at ${path} so it matches TEAM_INSTRUCTIONS.md now. Keep the same JSON format, add 1 to "version", and tell me what changed.`, 'Asked your agent to update the release process.')} className="rounded-lg border border-border px-2.5 py-1.5 text-xs hover:bg-muted">Ask my agent to update</button>
      <button type="button" onClick={() => draft(`Using our Team's release process (${path}) and TEAM_INSTRUCTIONS.md, tell me in plain words how this gets checked before it goes live: `)} className="rounded-lg border border-border px-2.5 py-1.5 text-xs hover:bg-muted">How does this get checked?</button>
      <button type="button" onClick={() => draft("Please ship this change for me, following our Team's release process: ")} className="rounded-lg bg-primary px-3 py-1.5 text-xs font-semibold text-primary-foreground hover:opacity-90">Ship a change…</button>
    </div>}
  </div>
  if (!process) {
    const rows = [
      { done: Boolean(files.rules), title: 'Team rules', text: 'What must be true before a change goes in: tests, review, who approves.', button: 'Write with my agent', prompt: "Help me write our Team's rules for shipping changes (tests, review, who approves, where changes go live) in TEAM_INSTRUCTIONS.md.", asked: 'Asked your agent to help write the Team rules.' },
      { done: Boolean(deployAgent), title: 'Deploy agent', text: deployAgent ? `${deployAgent} is always on.` : 'An always-on agent that checks changes, deploys them and reports server status.', button: 'Set up with my agent', prompt: `Help me set up an always-on online agent in this Team that checks teammates' changes against TEAM_INSTRUCTIONS.md, deploys them, asks the right person before anything needs a go, and after each deploy saves ${statusDir}/<server id>.json in the Team's shared folder as ${STATUS_FORMAT}.`, asked: 'Asked your agent to help set up a deploy agent.' },
      { done: false, title: 'Publish the release process', text: files.text ? 'The saved page could not be read. Your agent rewrites it in the right format.' : 'Your agent turns the rules into the pipeline, checks and servers.', button: 'Write with my agent', prompt: writePrompt(path, statusDir), asked: 'Asked your agent to write the release process.', primary: true },
    ]
    return <section aria-label="Deploys" className="space-y-4 text-sm">
      {header(false)}
      <ol className="rounded-xl border border-dashed border-border px-4">{rows.map((row, index) => <li key={row.title} className="flex items-center gap-3 border-t border-border py-3 first:border-t-0">
        <span aria-hidden="true" className={`grid h-6 w-6 shrink-0 place-items-center rounded-full text-[11px] font-bold ${row.done ? 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400' : 'bg-primary/15 text-primary'}`}>{row.done ? '✓' : index + 1}</span>
        <span className="min-w-0 flex-1"><span className="block font-medium">{row.title}</span><span className="block text-xs text-muted-foreground">{row.text}</span></span>
        {!row.done && <button type="button" onClick={() => ask(row.prompt, row.asked)} className={row.primary ? 'shrink-0 rounded-lg bg-primary px-2.5 py-1 text-xs font-semibold text-primary-foreground hover:opacity-90' : 'shrink-0 rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted'}>{row.button}</button>}
      </li>)}</ol>
      {line && <p role="status" className="text-xs text-muted-foreground">{line}</p>}
    </section>
  }
  const stages = process.stages ?? []
  const checks = process.checks ?? []
  const servers = process.servers ?? []
  const sectionTitle = (title: string) => <h4 className="flex items-center gap-2 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">{title}<span className="h-px flex-1 bg-border" /></h4>
  return <section aria-label="Deploys" className="space-y-5 text-sm">
    {header(true)}
    {line && <p role="status" className="text-xs text-muted-foreground">{line}</p>}
    {stages.length > 0 && <div className="space-y-2.5">
      {sectionTitle('Pipeline')}
      <ol aria-label="Pipeline" className="grid gap-y-4" style={{ gridTemplateColumns: `repeat(${Math.min(stages.length, 6)}, minmax(0, 1fr))` }}>{stages.map((stage, index) => {
        const Icon = stageIcon[stage.kind || ''] || (stage.mode === 'approval' ? (index === stages.length - 1 ? Lock : Hand) : stage.mode === 'you' ? MessageSquare : index === stages.length - 1 ? Rocket : CheckCircle2)
        const ring = stage.mode === 'approval' ? 'border-amber-500 bg-amber-500/10 text-amber-600 dark:text-amber-400' : stage.mode === 'auto' ? 'border-emerald-500 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400' : 'border-primary/60 bg-primary/10 text-primary'
        const badge = stage.mode === 'approval' ? ['bg-amber-500/15 text-amber-600 dark:text-amber-400', stage.note || 'Needs approval'] : stage.mode === 'auto' ? ['bg-emerald-500/15 text-emerald-600 dark:text-emerald-400', stage.note || 'Automatic'] : ['bg-primary/15 text-primary', stage.note || 'You ask']
        return <li key={index} className="relative px-1 text-center">
          {index > 0 && index % 6 !== 0 && <span aria-hidden="true" className="absolute right-1/2 top-5 h-0.5 w-full bg-border" />}
          <span aria-hidden="true" className={`relative mx-auto mb-2 grid h-10 w-10 place-items-center rounded-full border-2 ${ring}`}><Icon className="h-4 w-4" /></span>
          <span className="block text-xs font-semibold">{stage.name}</span>
          {stage.owner && <span className="mt-0.5 inline-flex items-center gap-1 text-[11px] text-muted-foreground"><Avatar name={stage.owner} />{stage.owner}</span>}
          <span className={`mt-1 block w-fit mx-auto rounded-full px-2 py-0.5 text-[10px] font-semibold ${badge[0]}`}>{badge[1]}</span>
        </li>
      })}</ol>
      <p className="flex justify-end gap-3 text-[11px] text-muted-foreground"><span className="inline-flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-emerald-500" />Automatic</span><span className="inline-flex items-center gap-1"><span className="h-2 w-2 rounded-full bg-amber-500" />A person approves</span></p>
    </div>}
    {checks.length > 0 && <div className="space-y-2">
      {sectionTitle('Required checks')}
      <table className="w-full border-collapse text-left text-[12.5px]">
        <thead><tr className="text-[10.5px] uppercase tracking-wider text-muted-foreground"><th className="w-9 pb-1.5" /><th className="pb-1.5 font-semibold">Check</th><th className="pb-1.5 font-semibold">Enforced by</th><th className="pb-1.5 font-semibold">Applies</th></tr></thead>
        <tbody>{checks.map((check, index) => {
          const Icon = checkIcon[check.kind || ''] || CheckCircle2
          return <tr key={index} className="border-t border-border">
            <td className="py-2 pr-2"><span aria-hidden="true" className="grid h-6 w-6 place-items-center rounded-md border border-border bg-muted/40"><Icon className="h-3.5 w-3.5 text-muted-foreground" /></span></td>
            <td className="py-2 pr-3">{check.text}</td>
            <td className="py-2 pr-3 text-muted-foreground">{check.enforced_by && <span className="inline-flex items-center gap-1.5"><Avatar name={check.enforced_by} />{check.enforced_by}</span>}</td>
            <td className="py-2">{check.required === false ? <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] font-semibold text-muted-foreground">{check.when || 'Some changes'}</span> : <span className="rounded bg-red-500/15 px-1.5 py-0.5 text-[10px] font-bold tracking-wide text-red-600 dark:text-red-400">REQUIRED</span>}</td>
          </tr>
        })}</tbody>
      </table>
    </div>}
    {servers.length > 0 && <div className="space-y-2">
      {sectionTitle("Where it's live")}
      <div className="grid gap-2.5 sm:grid-cols-2">{servers.map(server => {
        const status = files.statuses.find(item => item.server === server.id)
        return <div key={server.id} aria-label={server.name} className="rounded-xl border border-border bg-muted/20 px-3.5 py-3">
          <div className="mb-2 flex items-center gap-2">
            <span className="font-semibold">{server.name}</span>
            <span className={`rounded-full px-2 py-0.5 text-[10px] font-semibold ${server.deploy === 'approval' ? 'bg-amber-500/15 text-amber-600 dark:text-amber-400' : 'bg-emerald-500/15 text-emerald-600 dark:text-emerald-400'}`}>{server.deploy === 'approval' ? 'Needs approval' : 'Auto-deploy'}</span>
            {status && <span className={`ml-auto inline-flex items-center gap-1.5 text-[11px] ${status.healthy === false ? 'text-red-600 dark:text-red-400' : 'text-emerald-600 dark:text-emerald-400'}`}><span className={`h-2 w-2 rounded-full ${status.healthy === false ? 'bg-red-500' : 'bg-emerald-500'}`} />{status.healthy === false ? 'Problem' : 'Healthy'}</span>}
          </div>
          {status ? <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5 text-xs">
            <dt className="text-muted-foreground">Release</dt><dd>{status.release && <code className="rounded bg-muted px-1 text-[11px]">{status.release}</code>}{status.deployed_at && ` · deployed ${shortAgo(status.deployed_at)}`}</dd>
            <dt className="text-muted-foreground">By</dt><dd>{status.by || server.deployed_by || '—'}</dd>
            {status.checks && <><dt className="text-muted-foreground">Checks after deploy</dt><dd>{status.checks}</dd></>}
          </dl> : <p className="text-xs text-muted-foreground">No deploy reported yet{server.deployed_by ? `. ${server.deployed_by} reports here after each deploy.` : '.'}</p>}
        </div>
      })}</div>
      <p className="text-[11px] text-muted-foreground">Status comes from the deploy agent's report after each deploy.</p>
    </div>}
  </section>
}

/** The Deploys page in the project menu (owner, 8 Dec): the same page for anyone in the project's Team, read from the
 * Team's shared folder. A project without a Team has nothing to deploy from here and says how to start one. */
export function ProjectDeploysPage({ projectId, onBack }: { projectId: string; onBack?: () => void }) {
  const { view, target, error } = useTeamTab(projectId)
  const on = Boolean(view?.team.on)
  const setups = useTeamSetupsList(target, projectId, on && !error)
  const folder = view?.team.folder.folders?.find(item => !item.file)?.path
  return <section aria-label="Deploys page" className="text-sm">
    <div className="sticky top-0 z-20 flex min-h-10 items-center gap-1.5 bg-background px-2.5">
      {onBack && <button type="button" aria-label="Back to workspace" title="Back (Esc)" onClick={onBack} className="grid h-8 w-8 shrink-0 place-items-center rounded-lg text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><ArrowLeft aria-hidden="true" className="h-4 w-4" /></button>}
      <h2 className="min-w-0 flex-1 truncate text-sm font-semibold text-foreground">Deploys</h2>
    </div>
    <div className="mx-auto max-w-6xl p-4">
      {view && target && on
        ? <TeamReleaseProcess target={target} projectId={projectId} folder={folder} view={view} refreshKey={setups.version} />
        : error ? <p role="alert" className="text-xs text-muted-foreground">{error}</p>
        : view ? <p className="text-xs text-muted-foreground">Deploys are written down by the project's Team. Start a Team on the Team page first.</p>
        : <p role="status" className="text-xs text-muted-foreground">Loading…</p>}
    </div>
  </section>
}
