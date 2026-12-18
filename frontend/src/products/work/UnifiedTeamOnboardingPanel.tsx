import { useCallback, useEffect, useRef, useState } from 'react'
import { Check, ExternalLink, Lock, Plus, Sparkles } from 'lucide-react'
import { copyPersonalMcpStarterPrompt, openPersonalMcpEndpoint } from './personalMcpCatchUp'
import {
  teamOnboardingApi,
  type TeamOnboardingApplyOp,
  type TeamOnboardingItem,
  type TeamOnboardingItemKind,
  type TeamOnboardingPublishItem,
  type TeamOnboardingStateResponse,
} from '../../api/teamOnboarding'
import { sendToOpenChat } from '../../utils/agentPurposeDraft'
import { useChatStore } from '../../stores/useChatStore'
import { openCompanyAppSetup } from '../../components/integrations/CompanyAppsChatNotice'
import { claudeConnectorLink } from '../../components/integrations/HostedAiAppGuide'
import { teamFailure, type TeamTarget } from './teamApi'

const KIND_LABELS: Record<TeamOnboardingItemKind, string> = {
  plugin: 'Plugin',
  skill: 'Skill',
  command: 'Slash command',
  schedule: 'Chat schedule',
  secret: 'Vault key',
  app: 'Vault app',
  vault_mcp: 'Vault MCP',
  connect_app: 'Org app',
  mcp: 'MCP setup',
  step: 'Setup step',
}

function provenanceLabel(p?: TeamOnboardingItem['provenance']): string {
  if (p === 'org') return 'Org'
  if (p === 'org_team') return 'Org · Team'
  if (p === 'team') return 'Team'
  return ''
}

export function UnifiedTeamOnboardingPanel({
  target,
  projectId,
  workspacePath,
  refreshKey,
  onEnabledChange,
}: {
  target: TeamTarget
  projectId: string
  workspacePath?: string
  refreshKey: number
  onEnabledChange?: (enabled: boolean) => void
}) {
  const [state, setState] = useState<TeamOnboardingStateResponse | null>(null)
  const [busyKey, setBusyKey] = useState<string | null>(null)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [starterCopied, setStarterCopied] = useState(false)
  const [showPublish, setShowPublish] = useState(false)

  // Quick bulk-publish composer state (supports adding commands, schedules, MCP steps, or referencing plugins/skills).
  const [draftKind, setDraftKind] = useState<TeamOnboardingItemKind>('command')
  const [draftName, setDraftName] = useState('')
  const [draftDesc, setDraftDesc] = useState('')
  const [draftBody, setDraftBody] = useState('')
  const [draftCron, setDraftCron] = useState('0 9 * * 1-5')
  const [draftAudience, setDraftAudience] = useState<'everyone' | 'specific'>('everyone')
  const [draftAssignees, setDraftAssignees] = useState<string[]>([])
  const [staged, setStaged] = useState<TeamOnboardingPublishItem[]>([])

  const gen = useRef(0)

  const load = useCallback(async () => {
    if (!workspacePath) {
      onEnabledChange?.(false)
      return
    }
    const seq = ++gen.current
    try {
      const next = await teamOnboardingApi.state(workspacePath, target.project)
      if (gen.current !== seq) return
      setState(next)
      setError('')
      onEnabledChange?.(Boolean(next.enabled))
    } catch {
      if (gen.current !== seq) return
      setState(null)
      onEnabledChange?.(false)
    }
  }, [workspacePath, target.project, onEnabledChange])

  useEffect(() => {
    void load()
  }, [load, refreshKey])

  if (!state || !state.enabled || state.setup_allowed === false) return null

  const runOp = async (op: TeamOnboardingApplyOp, itemId?: string) => {
    if (!workspacePath) return
    setBusyKey(itemId ? `${op}:${itemId}` : op)
    setError('')
    setNotice('')
    try {
      const res = await teamOnboardingApi.apply(workspacePath, target.project, op, itemId)
      setState(res.state)
      const parts: string[] = []
      if (res.applied_direct > 0) parts.push(`Synced ${res.applied_direct} directly`)
      if (res.batched_prompt) {
        if (sendToOpenChat(projectId, res.batched_prompt)) {
          parts.push('sent remaining setup to chat')
        } else {
          useChatStore.getState().addToast('Open one of your own agent chats in this project to run interactive steps.', 'info')
        }
      }
      if (res.skipped_edited > 0) parts.push(`${res.skipped_edited} local edit protected`)
      if (res.errors?.length) setError(res.errors.join(' · '))
      if (parts.length) setNotice(parts.join(' · '))
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: target.project } }))
    } catch (e) {
      setError(teamFailure(e).message)
    } finally {
      setBusyKey(null)
    }
  }

  const stageCurrent = () => {
    const name = draftName.trim()
    if (!name) return
    const item: TeamOnboardingPublishItem = {
      kind: draftKind,
      name,
      description: draftDesc.trim() || undefined,
      audience: draftAudience,
      assignees: draftAudience === 'specific' ? draftAssignees : undefined,
    }
    if (draftKind === 'command') {
      item.command_name = name.replace(/^\//, '')
      item.command_content = draftBody.trim() || `---\nname: ${item.command_name}\ndescription: ${item.description || item.command_name}\n---\n`
    } else if (draftKind === 'schedule') {
      item.schedule_name = name
      item.schedule_cron = draftCron.trim()
      item.schedule_prompt = draftBody.trim()
    } else if (draftKind === 'mcp' || draftKind === 'step') {
      item.instructions = draftBody.trim() || undefined
    }
    setStaged(prev => [...prev, item])
    setDraftName('')
    setDraftDesc('')
    setDraftBody('')
    setDraftAudience('everyone')
    setDraftAssignees([])
  }

  const publishStaged = async () => {
    if (!staged.length) return
    setBusyKey('publish')
    setError('')
    setNotice('')
    try {
      const res = await teamOnboardingApi.publish(target, staged)
      setStaged([])
      setShowPublish(false)
      setNotice(res.notice || 'Published Team Onboarding bundle.')
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: target.project } }))
      await load()
    } catch (e) {
      setError(teamFailure(e).message)
    } finally {
      setBusyKey(null)
    }
  }

  const items = state.items || []
  const pending = items.filter(
    i => i.state === 'new' || i.state === 'update' || i.state === 'conflict' || i.state === 'removed',
  )
  const actionable = pending.filter(i => (i.state === 'new' || i.state === 'update') && i.mode !== 'connect')
  const autoAvailable = items.filter(i => i.state === 'available' || i.auto_available)
  const active = items.filter(i => i.state === 'done' && !i.auto_available)
  const skipped = items.filter(i => i.state === 'skipped')
  const people = state.people || []

  const renderCard = (it: TeamOnboardingItem) => (
    <div
      key={it.id}
      className={`rounded-xl border p-2.5 text-xs ${
        it.state === 'conflict'
          ? 'border-amber-500/45 bg-background'
          : it.state === 'removed'
            ? 'border-destructive/45 bg-background'
            : 'border-border bg-background'
      }`}
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
          <div className="font-medium text-foreground">
            {it.name} <span className="font-normal text-muted-foreground">· {KIND_LABELS[it.kind] || it.kind}</span>
          </div>
          {it.description && <p className="mt-0.5 text-[11px] text-muted-foreground">{it.description}</p>}
          <div className="mt-1 flex flex-wrap items-center gap-1 text-[10px]">
            {provenanceLabel(it.provenance) && (
              <span className="rounded-full border border-primary/30 bg-primary/10 px-1.5 py-px font-medium text-primary">
                {provenanceLabel(it.provenance)}
              </span>
            )}
            <span className="rounded-full border border-border px-1.5 py-px text-muted-foreground">
              {it.mode === 'vault' ? (
                <span className="inline-flex items-center gap-0.5">
                  <Lock className="h-2.5 w-2.5" aria-hidden="true" /> Vault
                </span>
              ) : it.mode === 'connect' ? (
                'Sign in'
              ) : it.mode === 'chat' ? (
                'In chat'
              ) : (
                'Direct'
              )}
            </span>
            {it.audience_label && (
              <span className="rounded-full border border-border px-1.5 py-px text-muted-foreground">
                {it.audience_label}
              </span>
            )}
            {(it.state === 'done' || it.state === 'available') && (
              <span className="inline-flex items-center gap-0.5 rounded-full border border-emerald-500/45 px-1.5 py-px text-emerald-600 dark:text-emerald-400">
                <Check className="h-2.5 w-2.5" aria-hidden="true" />
                {it.state === 'available' ? 'Available' : 'Up to date'}
              </span>
            )}
            {it.state === 'conflict' && (
              <span className="rounded-full border border-amber-500/50 px-1.5 py-px text-amber-600 dark:text-amber-400">
                Edited locally
              </span>
            )}
            {it.state === 'removed' && (
              <span className="rounded-full border border-destructive/50 px-1.5 py-px text-destructive">
                Removed by Team
              </span>
            )}
          </div>
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-1">
          {(it.state === 'new' || it.state === 'update') && (
            <>
              {it.mode === 'connect' ? (
                <button
                  type="button"
                  disabled={busyKey !== null}
                  onClick={() => openCompanyAppSetup(it.connect_screen || 'integrations')}
                  className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  Connect
                </button>
              ) : (
                <button
                  type="button"
                  disabled={busyKey !== null}
                  onClick={() => void runOp('apply_item', it.id)}
                  className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                >
                  {it.state === 'update' ? 'Update' : 'Apply'}
                </button>
              )}
              <button
                type="button"
                disabled={busyKey !== null}
                onClick={() => void runOp('skip', it.id)}
                className="rounded-md border border-border px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted disabled:opacity-50"
              >
                Skip
              </button>
            </>
          )}
          {it.state === 'conflict' && (
            <>
              <button
                type="button"
                disabled={busyKey !== null}
                onClick={() => void runOp('keep_mine', it.id)}
                className="rounded-md border border-border px-2 py-1 text-[11px] hover:bg-muted disabled:opacity-50"
              >
                Keep mine
              </button>
              <button
                type="button"
                disabled={busyKey !== null}
                onClick={() => void runOp('take_team', it.id)}
                className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                Take Team
              </button>
            </>
          )}
          {it.state === 'removed' && (
            <>
              <button
                type="button"
                disabled={busyKey !== null}
                onClick={() => void runOp('remove_local', it.id)}
                className="rounded-md bg-destructive px-2 py-1 text-[11px] font-medium text-destructive-foreground hover:opacity-90 disabled:opacity-50"
              >
                Remove
              </button>
              <button
                type="button"
                disabled={busyKey !== null}
                onClick={() => void runOp('keep_local', it.id)}
                className="rounded-md border border-border px-2 py-1 text-[11px] hover:bg-muted disabled:opacity-50"
              >
                Keep local copy
              </button>
            </>
          )}
          {it.state === 'skipped' && (
            <button
              type="button"
              disabled={busyKey !== null}
              onClick={() => void runOp('unskip', it.id)}
              className="rounded-md border border-border px-2 py-1 text-[11px] hover:bg-muted disabled:opacity-50"
            >
              Undo skip
            </button>
          )}
        </div>
      </div>
    </div>
  )

  const webOrigin = typeof window !== 'undefined' ? window.location.origin : ''
  const canConnectClaudeWeb = /^https?:\/\//i.test(webOrigin) && !/^https?:\/\/(localhost|127\.0\.0\.1|\[::1\])(?::|\/|$)/i.test(webOrigin)
  const claudeWebConnectHref = canConnectClaudeWeb
    ? claudeConnectorLink('AgentWorks', `${webOrigin}/api/external/v1/mcp`)
    : ''

  return (
    <section aria-label="Unified Team Onboarding" className="mb-3 space-y-2.5 border-b border-border pb-3 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl bg-muted/60 px-3 py-2">
        <div>
          <p className="font-semibold text-foreground">
            {pending.length ? `${pending.length} item${pending.length > 1 ? 's' : ''} to review` : 'Team Onboarding up to date'}
          </p>
          <p className="text-[11px] text-muted-foreground">rev {state.revision}</p>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          {claudeWebConnectHref && (
            <a
              href={claudeWebConnectHref}
              target="_blank"
              rel="noreferrer"
              title="Connect AgentWorks (Team skills, Vault MCPs, Brain, and Team Agents) in claude.ai"
              className="inline-flex items-center gap-1 rounded-lg border border-border bg-card px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
            >
              <ExternalLink className="h-3 w-3" aria-hidden="true" />
              Connect in claude.ai
            </a>
          )}
          {actionable.length > 0 && (
            <button
              type="button"
              disabled={busyKey !== null}
              onClick={() => void runOp('apply_all')}
              className="rounded-lg bg-primary px-2.5 py-1 text-[11px] font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50"
            >
              {busyKey === 'apply_all'
                ? 'Applying…'
                : items.some(i => i.state === 'update')
                  ? `Update all (${actionable.length})`
                  : `Apply all (${actionable.length})`}
            </button>
          )}
          <button
            type="button"
            onClick={() => setShowPublish(v => !v)}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-card px-2 py-1 text-[11px] font-medium hover:bg-muted"
          >
            <Plus className="h-3 w-3" aria-hidden="true" />
            Publish
          </button>
        </div>
      </div>

      {state.personal_mcp_catchup && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-primary/25 bg-primary/5 px-3 py-2 text-xs">
          <div className="min-w-0 flex-1">
            <p className="flex items-center gap-1.5 font-medium text-foreground">
              <Sparkles className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
              Connect Claude, Duet, Codex, or Muse for 1-ask Catch up across your Teams
            </p>
            <p className="mt-0.5 text-[11px] text-muted-foreground">
              Starts in Read &amp; Act (default) · optional Strict Read-only mode anytime in Organization › MCP endpoint.
            </p>
          </div>
          <div className="flex shrink-0 flex-wrap items-center gap-1.5">
            <button
              type="button"
              onClick={openPersonalMcpEndpoint}
              className="rounded-md bg-primary px-2 py-1 text-[11px] font-medium text-primary-foreground hover:opacity-90"
            >
              Open MCP setup
            </button>
            <button
              type="button"
              onClick={() => {
                void copyPersonalMcpStarterPrompt().then(ok => {
                  if (ok) {
                    setStarterCopied(true)
                    window.setTimeout(() => setStarterCopied(false), 2000)
                  }
                })
              }}
              className="rounded-md border border-border bg-background px-2 py-1 text-[11px] font-medium text-foreground hover:bg-muted"
            >
              {starterCopied ? 'Prompt copied' : 'Copy prompt'}
            </button>
          </div>
        </div>
      )}

      {notice && (
        <p role="status" className="rounded-lg bg-muted px-2.5 py-1.5 text-foreground">
          {notice}
        </p>
      )}
      {error && (
        <p role="alert" className="text-destructive">
          {error}
        </p>
      )}

      {showPublish && (
        <div className="space-y-2 rounded-xl border border-border bg-card p-2.5">
          <p className="font-semibold text-foreground">Publish to Team Onboarding (1 revision)</p>
          <div className="grid gap-1.5">
            <div className="flex gap-1.5">
              <select
                aria-label="Item kind"
                value={draftKind}
                onChange={e => setDraftKind(e.target.value as TeamOnboardingItemKind)}
                className="rounded-md border border-input bg-background px-2 py-1 text-xs"
              >
                <option value="command">Slash command</option>
                <option value="schedule">Chat schedule</option>
                <option value="mcp">MCP setup</option>
                <option value="step">Setup step</option>
                <option value="plugin">Plugin</option>
                <option value="skill">Skill</option>
              </select>
              <input
                type="text"
                placeholder={draftKind === 'command' ? '/ship-check' : 'Name'}
                value={draftName}
                onChange={e => setDraftName(e.target.value)}
                className="min-w-0 flex-1 rounded-md border border-input bg-background px-2 py-1 text-xs"
              />
            </div>
            <input
              type="text"
              placeholder="Short description"
              value={draftDesc}
              onChange={e => setDraftDesc(e.target.value)}
              className="w-full rounded-md border border-input bg-background px-2 py-1 text-xs"
            />
            {draftKind === 'schedule' && (
              <input
                type="text"
                placeholder="Cron (e.g. 0 9 * * 1-5)"
                value={draftCron}
                onChange={e => setDraftCron(e.target.value)}
                className="w-full rounded-md border border-input bg-background px-2 py-1 font-mono text-xs"
              />
            )}
            {(draftKind === 'command' || draftKind === 'schedule' || draftKind === 'mcp' || draftKind === 'step') && (
              <textarea
                rows={2}
                placeholder={
                  draftKind === 'command'
                    ? 'Slash command Markdown prompt (no secrets)'
                    : draftKind === 'schedule'
                      ? 'Schedule prompt sent to the teammate chat'
                      : 'Setup instructions for the agent (no secrets)'
                }
                value={draftBody}
                onChange={e => setDraftBody(e.target.value)}
                className="w-full rounded-md border border-input bg-background px-2 py-1 text-xs"
              />
            )}
            <div className="flex flex-wrap items-center gap-2">
              <select
                aria-label="Audience"
                value={draftAudience}
                onChange={e => setDraftAudience(e.target.value as 'everyone' | 'specific')}
                className="rounded-md border border-input bg-background px-2 py-1 text-xs"
              >
                <option value="everyone">Everyone on the Team</option>
                <option value="specific">Specific people</option>
              </select>
              <button
                type="button"
                onClick={stageCurrent}
                disabled={!draftName.trim()}
                className="rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50"
              >
                Add to batch
              </button>
            </div>
            {draftAudience === 'specific' && people.length > 0 && (
              <div className="flex flex-wrap gap-2 pt-1">
                {people.map(p => (
                  <label key={p.id} className="inline-flex items-center gap-1 text-[11px]">
                    <input
                      type="checkbox"
                      checked={draftAssignees.includes(p.id)}
                      onChange={e =>
                        setDraftAssignees(prev =>
                          e.target.checked ? [...prev, p.id] : prev.filter(id => id !== p.id),
                        )
                      }
                    />
                    {p.you ? `${p.name} (you)` : p.name}
                  </label>
                ))}
              </div>
            )}
          </div>
          {staged.length > 0 && (
            <div className="space-y-1 border-t border-border pt-2">
              <p className="text-[11px] font-medium text-muted-foreground">Ready to publish ({staged.length})</p>
              {staged.map((s, idx) => (
                <div key={`${s.kind}:${s.name}:${idx}`} className="flex items-center justify-between gap-2 text-[11px]">
                  <span className="truncate">
                    {s.name} · {KIND_LABELS[s.kind]} ({s.audience === 'specific' ? `${s.assignees?.length || 0} people` : 'Everyone'})
                  </span>
                  <button
                    type="button"
                    className="text-muted-foreground hover:text-destructive"
                    onClick={() => setStaged(prev => prev.filter((_, i) => i !== idx))}
                  >
                    Remove
                  </button>
                </div>
              ))}
              <button
                type="button"
                disabled={busyKey !== null}
                onClick={() => void publishStaged()}
                className="mt-1 rounded-md bg-primary px-2.5 py-1 text-[11px] font-semibold text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                {busyKey === 'publish' ? 'Publishing…' : `Publish bundle (${staged.length})`}
              </button>
            </div>
          )}
        </div>
      )}

      {pending.length > 0 && (
        <div className="space-y-1.5">
          <p className="text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">
            Needs attention ({pending.length})
          </p>
          {pending.map(renderCard)}
        </div>
      )}

      {active.length > 0 && (
        <details>
          <summary className="cursor-pointer text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            Applied ({active.length})
          </summary>
          <div className="mt-1.5 space-y-1.5">{active.map(renderCard)}</div>
        </details>
      )}

      {autoAvailable.length > 0 && (
        <details>
          <summary className="cursor-pointer text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            Available automatically ({autoAvailable.length}) · no install needed
          </summary>
          <div className="mt-1.5 space-y-1.5">{autoAvailable.map(renderCard)}</div>
        </details>
      )}

      {skipped.length > 0 && (
        <details>
          <summary className="cursor-pointer text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">
            Skipped ({skipped.length})
          </summary>
          <div className="mt-1.5 space-y-1.5">{skipped.map(renderCard)}</div>
        </details>
      )}
    </section>
  )
}
