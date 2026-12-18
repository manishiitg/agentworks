import { useState } from 'react'
import { ArrowLeft, Loader2, Lock, MessageSquareShare, Pin, Play, WifiOff } from 'lucide-react'
import { Avatar } from '../../components/ui/Avatar'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { ownerShortName } from '../../components/chat/chatTabName'
import { useAuthStore } from '../../stores/useAuthStore'
import { useChatStore } from '../../stores/useChatStore'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { openAppProduct } from '../../utils/appNavigation'
import { fillAskFromMyAgentDraft } from '../../utils/agentPurposeDraft'
import { getRawActiveWorkspaceId } from '../../utils/desktopConnection'
import { AgentAskThread, teamAgentMail, TeamAgentMailError, type MailRefusal } from './TeamAgentAsk'
import { ModeChip } from './TeammateChatMode'
import { useTeamTab, type TeamTarget } from './teamApi'
import type { DirectAskAgent, DirectAskFunction, TerminalConversationSelection } from './terminalConversationSelection'
import { canAskSeparatelyFromAgent } from './unifiedShareReceiver'
import {
  ORG_SHARED_PIN_PROJECT,
  resolveSharedPinScope,
  sharedPinScopeKey,
  useSharedAgentPins,
  type PinnedAskAgent,
  type SharedPinScope,
} from './sharedAgentPins'
import { randomUUID } from '../../utils/randomUUID'

const ASK_REVOKED_CODES = new Set([
  'not_shared',
  'not_org_shared',
  'org_bot_refused',
  'agent_unavailable',
  'agent_not_found',
  'chat_private',
  'chat_not_shared',
])

export interface DirectAskChatProps {
  target: TeamTarget
  agent: DirectAskAgent
  scope?: string
  onBack?: () => void
  backLabel?: string
  pinScope?: SharedPinScope
  isPinned?: boolean
  onTogglePin?: () => void
  onAskViaMyAgent?: (question?: string) => void
  onCallFunction?: (fn: DirectAskFunction, input: Record<string, string>) => Promise<unknown>
  /** When mounted inside WorkSurface, the header is already rendered in the top bar. */
  hideHeader?: boolean
}

function formatFunctionResult(result: unknown): string {
  if (typeof result === 'string') return result
  if (result && typeof result === 'object') {
    const rec = result as Record<string, unknown>
    if (typeof rec.output === 'string' && rec.output.trim()) return rec.output
    if (typeof rec.result === 'string' && rec.result.trim()) return rec.result
    if (typeof rec.message === 'string' && rec.message.trim()) return rec.message
    try {
      return '```json\n' + JSON.stringify(result, null, 2) + '\n```'
    } catch {
      return String(result)
    }
  }
  return result == null ? 'Done.' : String(result)
}

function useLiveAskAgent(agent: DirectAskAgent, projectId?: string) {
  const trackTeam = Boolean(projectId && agent.source !== 'org')
  const team = useTeamTab(trackTeam ? projectId : undefined)
  const liveAgent = trackTeam
    ? team.view?.agents?.find(row => row.id === agent.id || (agent.address && row.address === agent.address))
    : undefined
  const liveReach = trackTeam
    ? team.view?.reachable?.find(row => row.agent_id === (liveAgent?.id || agent.id) || (agent.address && row.address === agent.address))
    : undefined
  const teamLoaded = Boolean(trackTeam && team.view && !team.error)
  const revokedByTeam = Boolean(
    teamLoaded &&
      !liveAgent?.mine &&
      !canAskSeparatelyFromAgent(liveAgent, liveReach),
  )
  const ownerName = ownerShortName(liveAgent?.owner_name || liveReach?.person || agent.ownerName || '')
  const name = liveAgent?.name || liveReach?.name || agent.name
  const purpose = (liveAgent?.purpose || liveReach?.purpose || agent.purpose || '').trim()
  const examples = (liveAgent?.examples || liveReach?.examples || agent.examples || [])
    .map(item => item.trim())
    .filter(Boolean)
  const questionsOnly = liveAgent?.questions_only ?? agent.questionsOnly ?? false
  const online = liveReach?.online ?? liveAgent?.online ?? agent.online
  const working = liveAgent?.activity === 'running' || liveReach?.activity === 'running' || Boolean(agent.working)
  const address = liveReach?.address || liveAgent?.address || agent.address
  const avatar = {
    avatar_url: liveAgent?.avatar_url || liveReach?.avatar_url || agent.avatarUrl,
    avatar_color: liveAgent?.avatar_color || liveReach?.avatar_color || agent.avatarColor,
    avatar_icon: liveAgent?.avatar_icon || liveReach?.avatar_icon || agent.avatarIcon,
  }
  const runtime = {
    cli: liveReach?.cli || liveAgent?.cli,
    engine: liveReach?.engine || liveAgent?.engine,
    model_id: liveReach?.model_id || liveAgent?.model_id,
    reasoning_effort: liveReach?.reasoning_effort || liveAgent?.reasoning_effort,
  }
  const place = liveAgent?.place || liveReach?.place || agent.place
  const ownerId = liveAgent?.owner_id || liveReach?.person_id || agent.ownerId
  const teamViewerId = team.view?.people?.find(person => person.you)?.user_id || ''
  return {
    name,
    ownerId,
    ownerName,
    purpose,
    examples,
    questionsOnly,
    online,
    working,
    address,
    avatar,
    runtime,
    place,
    revokedByTeam,
    teamViewerId,
    teamError: team.error,
  }
}

function useResolvedDirectAskPin(
  agent: DirectAskAgent,
  live: ReturnType<typeof useLiveAskAgent>,
  target: TeamTarget,
  projectId: string,
  overridePinned?: boolean,
  overrideToggle?: () => void,
  explicitPinScope?: SharedPinScope,
) {
  const authUserId = useAuthStore(state => state.user?.id) || ''
  const connections = useConnectedWorkStore(state => state?.connections)
  const server = target.connection || agent.connection || getRawActiveWorkspaceId() || 'local'
  const connUserId = Array.isArray(connections)
    ? connections.find(conn => conn.id === server)?.user?.id || ''
    : ''
  const isOrg = agent.source === 'org'
  const viewer = isOrg
    ? connUserId || authUserId
    : live.teamViewerId || connUserId || authUserId
  const pinProject = isOrg ? ORG_SHARED_PIN_PROJECT : projectId || target.localProject || target.project || ''
  const scope = explicitPinScope || resolveSharedPinScope({
    viewer,
    server,
    project: pinProject,
    ...(isOrg ? {} : { machine: target.sshConnection, folder: target.folderId }),
  })
  const canUseStorePin = !overrideToggle && Boolean(sharedPinScopeKey(scope)) && Boolean(live.address) && !live.revokedByTeam
  const storePins = useSharedAgentPins(canUseStorePin ? scope : undefined)

  if (overrideToggle) {
    return { isPinned: Boolean(overridePinned), onTogglePin: overrideToggle }
  }
  if (!canUseStorePin) {
    return { isPinned: false, onTogglePin: undefined }
  }
  const pinned = storePins.isPinned(agent.id) || storePins.isPinned(live.address)
  const payload: PinnedAskAgent = {
    id: agent.id,
    address: live.address,
    name: live.name,
    access: 'ask',
    ownerId: live.ownerId,
    ownerName: live.ownerName || undefined,
    avatarUrl: live.avatar.avatar_url,
    avatarColor: live.avatar.avatar_color,
    avatarIcon: live.avatar.avatar_icon,
    purpose: live.purpose || undefined,
    examples: live.examples.length ? live.examples : undefined,
    questionsOnly: live.questionsOnly,
    functions: agent.functions,
    online: live.online,
    place: live.place,
    folderIdentity: isOrg ? undefined : target.folderId,
    projectId: agent.projectId || target.project || undefined,
    projectName: agent.projectName,
    connection: target.connection || agent.connection,
    source: isOrg ? 'org' : 'team',
  }
  return {
    isPinned: pinned,
    onTogglePin: () => {
      storePins.togglePin(payload)
    },
  }
}

function triggerAskViaMyAgent(agent: { projectId?: string; ownerName?: string; name: string; address: string }, question = '') {
  const project = agent.projectId || ''
  const owner = agent.ownerName || ''
  const drafted =
    (project && fillAskFromMyAgentDraft(project, owner, agent.name, agent.address, question)) ||
    fillAskFromMyAgentDraft('', owner, agent.name, agent.address, question)
  if (!drafted) {
    useChatStore.getState().addToast('Open one of your own agents first.', 'info')
    if (project) openAppProduct({ surface: 'work', id: project })
  }
}

/** Compact header bar for WorkSurface when a Direct Ask screen is open (`selection.kind === 'ask'`). */
export function DirectAskHeader({
  selection,
  close,
  isPinned,
  onTogglePin,
}: {
  selection: TerminalConversationSelection
  close: () => void
  isPinned?: boolean
  onTogglePin?: () => void
}) {
  const base: DirectAskAgent = selection.askAgent || {
    id: selection.agent.id,
    name: selection.agent.name,
    address: selection.agent.address || '',
    projectId: selection.projectId,
    connection: selection.target.connection,
  }
  const live = useLiveAskAgent(base, selection.projectId)
  const pin = useResolvedDirectAskPin(base, live, selection.target, selection.projectId, isPinned, onTogglePin)
  const stateLabel = live.working ? 'Working' : live.online === false ? 'Offline' : 'Online'
  return (
    <div data-agent-header data-testid="direct-ask-header" className="flex min-w-0 flex-1 items-center gap-2 text-sm">
      <button
        type="button"
        aria-label="Back to chat"
        title="Back to chat"
        onClick={close}
        className="shrink-0 rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
      >
        <ArrowLeft className="h-4 w-4" />
      </button>
      <span aria-hidden="true" className="relative h-7 w-7 shrink-0">
        <Avatar
          name={live.ownerName || live.name}
          {...live.avatar}
          connection={selection.target.connection}
          className="h-7 w-7 text-xs font-semibold"
        />
        <span
          className={`absolute -bottom-0.5 -right-0.5 h-2 w-2 rounded-full border border-background ${
            live.working ? 'bg-emerald-500' : live.online === false ? 'bg-muted-foreground/50' : 'bg-emerald-500'
          }`}
        />
      </span>
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="shrink-0 font-semibold text-foreground">{live.name}</span>
          <span className="min-w-0 truncate text-xs text-muted-foreground">
            {live.ownerName ? `${live.ownerName} · ` : ''}
            <span className={live.working ? 'text-emerald-600 dark:text-emerald-400' : undefined}>{stateLabel}</span>
          </span>
          <ModeChip mode="ask" unifiedShare />
        </span>
        {live.purpose && (
          <span className="min-w-0 truncate text-[11px] leading-tight text-muted-foreground" title={live.purpose}>
            {live.purpose}
          </span>
        )}
      </span>
      {pin.onTogglePin && (
        <button
          type="button"
          data-testid="direct-ask-pin"
          aria-pressed={pin.isPinned}
          onClick={pin.onTogglePin}
          className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border bg-background px-2 py-1 text-xs font-medium text-foreground hover:bg-muted"
        >
          <Pin aria-hidden="true" className="h-3 w-3" />
          {pin.isPinned ? 'Unpin' : 'Pin'}
        </button>
      )}
    </div>
  )
}

/**
 * §4.3 Unified Share Direct Ask screen (shared by Right -> Team Agents, Left -> Pinned Ask,
 * View-only -> Ask separately, Expiry -> Switch to Ask, and Organization -> Agents).
 * Shows zero owner chat history — only the viewer's own Q&A with this agent.
 */
export function DirectAskChat({
  target,
  agent,
  scope,
  onBack,
  backLabel = 'Back',
  pinScope,
  isPinned,
  onTogglePin,
  onAskViaMyAgent,
  onCallFunction,
  hideHeader = false,
}: DirectAskChatProps) {
  const projectId = agent.projectId || target.project || ''
  const live = useLiveAskAgent(agent, projectId)
  const pin = useResolvedDirectAskPin(agent, live, target, projectId, isPinned, onTogglePin, pinScope)
  const showBannerPin = Boolean(pin.onTogglePin) && (!hideHeader || Boolean(onTogglePin))
  const [revokedNotice, setRevokedNotice] = useState('')
  const [activeFn, setActiveFn] = useState<DirectAskFunction | null>(null)
  const [fnInputs, setFnInputs] = useState<Record<string, string>>({})
  const [fnBusy, setFnBusy] = useState('')
  const [fnError, setFnError] = useState('')
  const [fnResults, setFnResults] = useState<{ id: string; name: string; output: string }[]>([])

  const revoked = live.revokedByTeam || Boolean(revokedNotice)
  const threadScope = scope || `direct-ask:${target.connection || 'local'}:${projectId}:${agent.id}:${live.address}`
  const ownerLabel = live.ownerName || ''
  const privacyLine = ownerLabel
    ? `${ownerLabel}'s chat history is private · Your Q&A stays here`
    : 'Chat history is private · Your Q&A stays here'
  const stateLabel = live.working ? 'Working' : live.online === false ? 'Offline' : 'Online'
  const functions = agent.functions || []

  const handleAskViaMyAgent = (question = '') => {
    if (onAskViaMyAgent) {
      onAskViaMyAgent(question)
      return
    }
    triggerAskViaMyAgent(
      { projectId, ownerName: ownerLabel, name: live.name, address: live.address },
      question,
    )
  }

  const handleRefusal = (refusal: MailRefusal) => {
    if (refusal.code && ASK_REVOKED_CODES.has(refusal.code)) {
      setRevokedNotice(refusal.message || 'This agent is no longer available to ask.')
    }
  }

  const runFunction = async (fn: DirectAskFunction, input: Record<string, string>) => {
    if (fnBusy || revoked) return
    setFnBusy(fn.name)
    setFnError('')
    try {
      if (onCallFunction) {
        const res = await onCallFunction(fn, input)
        setFnResults(old => [...old, { id: randomUUID(), name: fn.name, output: formatFunctionResult(res) }])
      } else {
        const argSummary = Object.entries(input)
          .filter(([, val]) => val.trim())
          .map(([k, val]) => `${k}=${val.trim()}`)
          .join(', ')
        const prompt = argSummary ? `Run ${fn.name} (${argSummary})` : `Run ${fn.name}`
        const res = await teamAgentMail(target, {
          action: 'ask',
          target: live.address,
          message: prompt,
          submission_id: randomUUID(),
        })
        setFnResults(old => [
          ...old,
          {
            id: res.message_id || randomUUID(),
            name: fn.name,
            output: res.delivery === 'delivered' ? 'Request delivered to agent.' : 'Request sent to agent.',
          },
        ])
      }
      setActiveFn(null)
      setFnInputs({})
    } catch (cause) {
      if (cause instanceof TeamAgentMailError && cause.refusal.code && ASK_REVOKED_CODES.has(cause.refusal.code)) {
        setRevokedNotice(cause.refusal.message || 'This agent is no longer available to ask.')
      }
      setFnError(cause instanceof Error ? cause.message : `Could not run ${fn.name}.`)
    } finally {
      setFnBusy('')
    }
  }

  const functionChips = functions.length > 0 ? (
    <div role="group" aria-label="Functions you can run" className="mb-1 flex flex-wrap items-center gap-1 px-0.5">
      <span className="text-[11px] text-muted-foreground">Functions:</span>
      {functions.map(fn => (
        <button
          key={fn.name}
          type="button"
          data-testid="direct-ask-function-btn"
          disabled={revoked || Boolean(fnBusy)}
          title={fn.description || `Run ${fn.name}`}
          onClick={() => {
            setFnError('')
            if (fn.input_keys && fn.input_keys.length > 0) {
              setActiveFn(fn)
              setFnInputs(Object.fromEntries(fn.input_keys.map(k => [k, ''])))
            } else {
              void runFunction(fn, {})
            }
          }}
          className="inline-flex max-w-full items-center gap-1 truncate rounded-full border border-border bg-background px-2 py-0.5 text-xs text-foreground hover:bg-muted disabled:opacity-50"
        >
          {fnBusy === fn.name ? <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" /> : <Play aria-hidden="true" className="h-2.5 w-2.5" />}
          <span className="truncate">{fn.name}</span>
        </button>
      ))}
    </div>
  ) : undefined

  return (
    <section
      aria-label={`Ask ${live.name}`}
      data-testid="direct-ask-screen"
      className="flex min-h-0 flex-1 flex-col bg-background"
    >
      {/* Honest 1-line top privacy banner (§4.3) */}
      <div
        role="status"
        data-testid="direct-ask-banner"
        className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/40 px-4 py-1.5 text-xs text-muted-foreground"
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <Lock aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
          <span className="min-w-0 truncate">{privacyLine}</span>
        </span>
        <span className="flex shrink-0 items-center gap-1.5">
          {!hideHeader && onBack && (
            <button
              type="button"
              onClick={onBack}
              className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
            >
              <ArrowLeft aria-hidden="true" className="h-3 w-3" />
              {backLabel}
            </button>
          )}
          {showBannerPin && pin.onTogglePin && (
            <button
              type="button"
              data-testid="direct-ask-pin"
              aria-pressed={pin.isPinned}
              onClick={pin.onTogglePin}
              className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
            >
              <Pin aria-hidden="true" className="h-3 w-3" />
              {pin.isPinned ? 'Unpin' : 'Pin'}
            </button>
          )}
          <button
            type="button"
            data-testid="direct-ask-via-my-agent"
            onClick={() => handleAskViaMyAgent()}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-[11px] font-medium text-foreground hover:bg-muted"
          >
            <MessageSquareShare aria-hidden="true" className="h-3 w-3" />
            Ask via my agent
          </button>
        </span>
      </div>

      {/* Compact 2-line agent summary card */}
      <div
        data-testid="direct-ask-card"
        className="flex shrink-0 items-center gap-2.5 border-b border-border/70 px-4 py-2.5 text-xs"
      >
        <span aria-hidden="true" className="relative h-8 w-8 shrink-0">
          <Avatar
            name={ownerLabel || live.name}
            {...live.avatar}
            connection={target.connection}
            className="h-8 w-8 text-xs font-semibold"
          />
          <span
            className={`absolute -bottom-0.5 -right-0.5 h-2.5 w-2.5 rounded-full border-2 border-background ${
              live.online === false ? 'bg-muted-foreground/50' : 'bg-emerald-500'
            }`}
          />
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-semibold text-foreground">{live.name}</span>
            {ownerLabel && <span className="text-muted-foreground">· {ownerLabel}</span>}
            {agent.source === 'org' && agent.projectName && (
              <span className="text-muted-foreground">· {agent.projectName}</span>
            )}
            <span className={live.working ? 'font-medium text-emerald-600 dark:text-emerald-400' : 'text-muted-foreground'}>
              · {stateLabel}
            </span>
          </div>
          {live.purpose && (
            <p className="mt-0.5 truncate text-muted-foreground" title={live.purpose}>
              {live.purpose}
            </p>
          )}
        </div>
      </div>

      {/* Offline notice when host Mac is offline */}
      {!revoked && live.online === false && (
        <div
          role="status"
          data-testid="direct-ask-offline"
          className="mx-4 mt-2 flex items-center gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs text-foreground"
        >
          <WifiOff aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
          <span>
            {ownerLabel ? `${ownerLabel}'s Mac` : 'This agent'} is offline — send a question and choose{' '}
            <strong className="font-medium">Send when back online</strong>.
          </span>
        </div>
      )}

      {/* Revoked / unavailable state */}
      {revoked ? (
        <div
          role="status"
          data-testid="direct-ask-revoked"
          className="mx-auto my-8 flex max-w-md flex-col items-center gap-2 rounded-xl border border-border bg-muted/30 px-5 py-6 text-center text-xs text-muted-foreground"
        >
          <Lock aria-hidden="true" className="h-5 w-5 text-muted-foreground" />
          <p className="text-sm font-medium text-foreground">
            {revokedNotice || `${live.name} is no longer shared to ask.`}
          </p>
          <p>Ask the owner to turn Ask back on if you still need it.</p>
          {onBack && (
            <button
              type="button"
              onClick={onBack}
              className="mt-1 rounded-md border border-border bg-background px-3 py-1 text-xs font-medium text-foreground hover:bg-muted"
            >
              {backLabel}
            </button>
          )}
        </div>
      ) : (
        <>
          {fnResults.length > 0 && (
            <div className="shrink-0 space-y-2 border-b border-border/60 bg-muted/20 px-4 py-2.5 text-xs">
              {fnResults.map(item => (
                <div key={item.id} data-testid="direct-ask-function-result" className="rounded-lg border border-border bg-background p-2.5">
                  <p className="mb-1 text-[11px] font-medium text-muted-foreground">Function · {item.name}</p>
                  <MarkdownRenderer content={item.output} untrustedContent disablePathLinking copyableCode />
                </div>
              ))}
            </div>
          )}

          {activeFn && (
            <form
              data-testid="direct-ask-function-form"
              className="mx-4 mt-2 space-y-2 rounded-lg border border-border bg-muted/30 p-3 text-xs"
              onSubmit={event => {
                event.preventDefault()
                void runFunction(activeFn, fnInputs)
              }}
            >
              <div className="flex items-center justify-between gap-2">
                <span className="font-medium text-foreground">Run {activeFn.name}</span>
                <button
                  type="button"
                  onClick={() => {
                    setActiveFn(null)
                    setFnInputs({})
                  }}
                  className="text-[11px] text-muted-foreground hover:text-foreground"
                >
                  Cancel
                </button>
              </div>
              {(activeFn.input_keys || []).map(key => (
                <label key={key} className="block space-y-0.5">
                  <span className="text-[11px] text-muted-foreground">{key}</span>
                  <input
                    type="text"
                    value={fnInputs[key] || ''}
                    onChange={event => setFnInputs(old => ({ ...old, [key]: event.target.value }))}
                    className="h-7 w-full rounded-md border border-border bg-background px-2 text-xs text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  />
                </label>
              ))}
              <div className="flex justify-end">
                <button
                  type="submit"
                  disabled={Boolean(fnBusy)}
                  className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 disabled:opacity-50"
                >
                  {fnBusy === activeFn.name ? 'Running…' : `Run ${activeFn.name}`}
                </button>
              </div>
            </form>
          )}

          {fnError && (
            <p role="alert" className="mx-4 mt-2 text-xs text-destructive">
              {fnError}
            </p>
          )}

          <AgentAskThread
            target={target}
            address={live.address}
            label={`Ask ${live.name}`}
            scope={threadScope}
            thread={`direct:${live.address}`}
            enabled={Boolean(live.address) && !revoked}
            sender={live.name}
            agent={live.runtime}
            mode="ask"
            placeholder={live.online === false ? `Ask ${live.name}… (choose Send when back online)` : `Ask ${live.name}…`}
            note={
              live.questionsOnly
                ? `${live.name} answers listed questions only. Your Q&A stays here.`
                : `Ask ${live.name} a question. Your Q&A stays here — ${ownerLabel ? `${ownerLabel}'s` : 'the owner’s'} chat history is private.`
            }
            questions={live.examples}
            questionsOnly={live.questionsOnly}
            lockFreeText={live.questionsOnly}
            initialDraft={agent.initialQuestion || ''}
            functionChips={functionChips}
            onRefusal={handleRefusal}
          />
        </>
      )}
    </section>
  )
}
