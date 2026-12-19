import { useDefaultPlugins } from '../commands/defaultPlugins'
import { randomUUID } from '../utils/randomUUID'
import { reportClientEvent } from '../services/clientEvents'
import { TERMINAL_FILE_DROP_EVENT, type TerminalFileDrop } from '../utils/terminalFileDrop'
import { LoadingIndicator } from './ui/LoadingIndicator'
import { contextAttachmentRemoval } from '../utils/chatContextAttachment'
import { applyNextPromptKey } from '../utils/nextPrompt'
import { useNextPrompt } from './chat/useNextPrompt'
import { NextStepsCard, NextStepsSlot, nextOptionMode, useNextSteps } from './chat/NextStepsCard'
import { NextCardForwardLine } from './chat/WorkerForwardLine'
import type { NextOption } from '../utils/nextSteps'
import { chatSessionRuntime } from '../utils/chatSessionInfo'
import { BtwPanel } from './chat/BtwPanel'
import { DiscussPanel } from './chat/DiscussPanel'
import { LimitsPanel } from './chat/LimitsPanel'
import { SecondOpinionPanel } from './chat/SecondOpinionPanel'
import { openReviewPicker } from '../utils/secondOpinionReview'
import { TerminalCommandPopup } from './chat/TerminalResume'
import { supportsNativeGoal } from '../utils/nativeGoalCapability'
import type { NativeGoalUpdate } from '../../shared/session/transcript/nativeGoal'
import { useChatDisplayStore } from '../stores/useChatDisplayStore'
import { dismissChatForkFeedback, forkChatTab, useChatForkFeedback } from '../utils/forkChatTab'
import { UploadingAttachments } from './chat/UploadingAttachments'
import { resolveSlashCommandInput } from '../commands/commandPrompt'
import type { ComposerCatalogOptions } from '../commands/composerCatalog'
import { presetDraftChange, type AppliedPreset } from './presetDraft'
import { CodeChatConnectionStatus } from '../products/work/CodeChatConnectionStatus'
import { ComposerProjectLinkButton } from '../products/work/WorkLinkedProjectsPanel'
import { ComposerAccountButton, ComposerActionsMenu } from './chat/ComposerActionsMenu'
import { referenceTag, removeReferenceTags, textMentionsReference } from '../utils/referenceTags'
import { CHAT_FOCUS_COMPOSER_EVENT } from '../utils/workspacePaneChat'
import { CHAT_INSERT_QUOTE_EVENT, withInsert, type InsertQuoteDetail } from './chat/ReplyQuote'
import { routeForQueuedMessage, splitQueuedMessages } from '../utils/queuedMessageDelivery'
import { askAIDisplayText } from '../utils/askAIMessage'
import { composerModelLabel, getModelDisplayName, resolvePiModelGroup } from '../utils/llmDisplay'
import React, { Suspense, lazy, useRef, useCallback, useMemo, useState, useEffect, useLayoutEffect, useSyncExternalStore } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useShallow } from 'zustand/react/shallow'

const DBG = '[skill-popup]'
/** The @ picker's folder for this Mac project's files in an online agent's tab; picking one copies it to the server. */
const ONLINE_TAB_MAC_FOLDER = 'This Mac'
/** A stand-in root for the server project's listing in that picker; its paths come back project-relative. */
const ONLINE_TAB_SERVER_ROOT = 'online-project'
import { ArrowUp, Wand2, Globe, Layers, X, History, Server, Download, Square } from 'lucide-react'
import { Button } from './ui/Button'
import { SessionStopButton } from './SessionStopButton'
import { attachmentDisplayName } from '../utils/chatMessageContent'
import { BackgroundWorkPill } from './BackgroundWorkPill'
import { useMobileViewport } from '../hooks/useMobileViewport'
import { useHeldTurnInFlight } from '../hooks/useHeldTurnInFlight'
import { useTabTurnActive } from '../hooks/useTabTurnActive'
import { ChatComposerArea, ChatComposerAttachButton, ChatComposerBand, ChatComposerForm, ChatComposerControls, ChatComposerTextarea, canSkipSingleLineResize, resizeChatComposerTextarea } from './chat/ChatComposer'
import FileContextDisplay from './FileContextDisplay'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from './ui/tooltip'
import FileSelectionDialog from './FileSelectionDialog'
import CommandSelectionDialog from './CommandSelectionDialog'
import { useShowSkillsInSlashMenu } from '../hooks/useShowSkillsInSlashMenu'
import { skillSendBlock, type SkillSendTrigger, typedSkillDraft, isDollarSkillQuery, skillShortcutRow, skillArguments, skillDraft, skillSuggestions, slashToken, needsShortcutCatalog } from '../utils/inlineSkills'
import { PluginShortcut } from './skills/PluginShortcut'
import NativeSkillPicker, { useNativeSkillCatalog } from './skills/NativeSkillPicker'
import { isOwnAppearanceChat } from '../utils/agentPurposeDraft'
import { findCommand, findProductOrUserCommand, findCommandAnyMode, loadAndRegisterUserCommands, type CommandContext, type CommandDefinition } from '../commands'
import { getCommandRevision, subscribeCommands } from '../commands/registry'
import { commandsApi } from '../api/commands'
import { SharedTokenUsageChip } from './providers/SharedTokenUsageNotice'
import { sharedAccountProvider } from '../utils/tokenLimits'
import CrewReferencePicker, { useWarmCrewReferences, type CrewReferencePickerHandle } from './CrewReferencePicker'
import { isChatCompatiblePhase } from '../utils/chatSubmitHelpers'
import { useWorkflowStore } from '../stores/useWorkflowStore'
import { useWorkflowManifestStore } from '../stores/useWorkflowManifestStore'
import { useCanWriteWorkflow } from '../hooks/useCanWriteWorkflow'
import { chromeCdpInstallCommand, chromeCdpLaunchCommand, chromeCdpVerifyCommand, chromeCdpZipUrl } from '../utils/cdpSetup'
import { CHAT_TOOL_COMMAND_EVENT, chatToolCommandFromEvent } from '../utils/chatToolEvents'
import { loadAgentProfileCapabilityEnabled, loadAgentProfileProviderOptions, loadAgentProfileRuntime, type AgentProfileProviderOption, type AgentProfileRuntime } from '../utils/agentProfileCapabilities'
import NewChatControl from './ui/NewChatControl'
import { MicButton, type MicButtonHandle, type MicState, type VoiceDeliveryMode } from '../voice/MicButton'
import { markNextSubmissionVoice } from '../voice/voiceMessages'
import { useCapabilitiesStore } from '../stores/useCapabilitiesStore'
import { hasActiveSessionWork } from '../utils/activitySessions'
import { sendQueuedChatMessage } from '../utils/chatQueueController'
import { captureChatDraft, markLiveChatDraftEdited, updateOwnedChatDraft } from '../utils/chatDraftOwnership'
import { sameTabOutsideDraft } from '../utils/chatTabDraftStability'
import { captureChatIdentity, isChatIdentityCurrent } from '../utils/chatIdentity'
import { hasChatSubmissionContent, type ChatSubmissionOptions } from '../utils/chatSubmissionTarget'
import { isAccessRefusal } from '../platform/chat/submissionFailure'
import { liveTerminalControlKey } from '../utils/liveTerminalKeys'
import type { DurableChatQueueHandle } from './chat/DurableChatQueue'
import { recordChatSubmissionTelemetry } from '../utils/chatDeliveryTelemetry'
import { chatUsesStructuredTransport, shouldRouteChatInputToLiveTransport } from '../utils/liveInputSubmission'
import { effectiveLLMUnderLock, effectiveProviderUnderLock, runtimeStatusLLMChoice } from '../utils/effectiveLLM'
import { type ChatTab, type ChatTabConfig } from '../stores/useChatStore'
import { hasChatFileDrag, readChatFileDrag } from '../utils/chatFileDrag'
import { getComposerTrigger, replaceComposerTrigger, formatFileReference, removeFileReferences, reconcileFileReferences, isPlainPickerKey, type ComposerTrigger } from '../utils/composerReferences'

// Clipboard image helpers live in ./clipboardImages so they can be unit
// tested without importing this component (which pulls the whole app graph).

const getHttpErrorStatus = (err: unknown): number | undefined => {
  return (err as { response?: { status?: number } } | undefined)?.response?.status
}

const sameBottomPosition = (
  prev: { bottom: number; left: number },
  next: { bottom: number; left: number },
) => (prev.bottom === next.bottom && prev.left === next.left ? prev : next)

const sameTopPosition = (
  prev: { top: number; left: number },
  next: { top: number; left: number },
) => (prev.top === next.top && prev.left === next.left ? prev : next)

const isLiveCodingSessionGoneStatus = (status: number | undefined) => {
  return status === 404 || status === 409 || status === 410
}

const isLikelyBackendUnavailableError = (err: unknown) => {
  const status = getHttpErrorStatus(err)
  if (status !== undefined) return false
  const candidate = err as { code?: string; request?: unknown; message?: string } | undefined
  const message = String(candidate?.message ?? '').toLowerCase()
  return Boolean(candidate?.request)
    || candidate?.code === 'ERR_NETWORK'
    || message.includes('network error')
    || message.includes('failed to fetch')
}

const formatLiveInputProviderLabel = (provider?: string | null, modelId?: string | null) => {
  const normalized = (provider || '').trim().toLowerCase()
  switch (normalized) {
    case 'claude-code':
    case 'claude_code':
      return 'Claude Code'
    case 'codex-cli':
    case 'codex_cli':
      return 'Codex CLI'
    case 'cursor-cli':
    case 'cursor_cli':
      return 'Cursor CLI'
    case 'pi-cli':
    case 'pi_cli': {
      const group = resolvePiModelGroup(modelId || undefined)
      return group || 'the coding agent'
    }
    default:
      return provider ? provider.replace(/[-_]/g, ' ') : 'live agent'
  }
}

import InlineSelectionPopup from './InlineSelectionPopup'
import type { InlineSelectionItem } from './InlineSelectionPopup'
const EMPTY_INLINE_ITEMS: InlineSelectionItem[] = []
// Closed-by-default modal dialogs load on first open instead of with every composer mount (#7609).
const CommandEditorDialog = lazy(() => import('./commands/CommandEditorDialog'))
const ThemeGuide = lazy(() => import('./appearance/ThemeGuide'))
const SkillImportDialog = lazy(() => import('./skills/SkillImportDialog'))
const MCPConfigPopup = lazy(() => import('./MCPConfigPopup'))
const MCPDetailsModal = lazy(() => import('./MCPDetailsModal'))
// The Models dialog (all provider accounts and the key setup) loads when first opened, not with every chat (bundle budget, PLAT-717).
const CodingProvidersPanel = lazy(() => import('./providers/CodingProvidersPanel'))
// Load the chat-only controls with the composer rather than the application entry.
const ChatSendModeButton = lazy(() => import('./chat/ChatSendModeButton').then(module => ({ default: module.ChatSendModeButton })))
const DurableChatQueue = lazy(() => import('./chat/DurableChatQueue').then(module => ({ default: module.DurableChatQueue })))
const ComposerModelChips = lazy(() => import('../products/work/ComposerModelChips'))
const BuilderModelChips = lazy(() => import('./workflow/BuilderModelChips'))
import type { PlannerFile, LLMProvider, TerminalSnapshot } from '../services/api-types'
import type { LLMOption } from '../types/llm'
import { useAppStore, useMCPStore, useLLMStore, useChatStore } from '../stores'
import { useWorkspaceStore } from '../stores/useWorkspaceStore'
import { useCommandDialogStore } from '../stores/useCommandDialogStore'
import { usePresetApplication, useGlobalPresetStore } from '../stores/useGlobalPresetStore'
import { useModeStore } from '../stores/useModeStore'
import { agentApi } from '../services/api'
import { isBrowserCDPEnabled } from '../utils/runtimeCapabilities'
import { skillsApi } from '../api/skills'
import type { Skill } from '../types/skills'
import { getClipboardImageFiles } from './clipboardImages'
import { isMainAgentTerminal } from '../utils/terminalIdentity'
import { loadProfileAtFiles } from '../utils/profileAtFiles'
import { remoteProjectConnection } from '../utils/remoteSessions'
import { proxyCrewFileClient, sharedCrewFileClient } from '../products/work/sharedCrewFiles'
import { changeChatContext, chatSendMessageEvent } from '../products/work/ChatContextItems'
import { ChatModeMenu, composerKeyHint, SendWithLimitMenu } from './chat/ChatModeMenu'
import { ChatWatcherNudgeBar } from './chat/ChatWatcherNudgeBar'
import { PlanModeBanner, PlanReadyBar } from './chat/PlanModeControls'
import { fillOwnTabDraft, ownWritableTabs } from '../utils/agentPurposeDraft'
import { TeamOnboardingReminder } from '../products/work/TeamOnboardingReminder'
import { NewCompanySkillBanner } from './chat/NewCompanySkillBanner'
import { UnifiedTeamOnboardingBanner } from './chat/UnifiedTeamOnboardingBanner'
import { CompanySecretBanner } from './chat/CompanySecretBanner'
import { CompanyAppsChatNotice } from './integrations/CompanyAppsChatNotice'
import { LongFileChatNotice } from './chat/LongFileChatNotice'
import { TodoBar } from './chat/TodoBar'
import { TODO_CONTINUE_MESSAGE } from '../utils/todoBar'
import { useChatContextView } from '../products/work/useChatContextView'
import { ContextRing } from './chat/ContextRing'
import { useDeveloperMode } from '../products/work/useDeveloperTools'
import { PhoneComposerOptions } from './chat/PhoneComposerOptions'
import { TID } from '../testids'

import { isPlanToggleKey, PLAN_START_MESSAGE, planNeedsStartButton } from '../utils/planMode'
import { latestPlanReplyEvent, planReplyText } from '../utils/planSummary'
import { findRestorableEarlyCancel, type EarlyCancelTarget } from '../utils/earlyCancelRestore'

// The person's chat/terminal choice for this tab. Not remembered: every
// Crew, Code or workflow opens in the chat view.

// A dismissed picker stays closed while the user keeps typing the same token
// (same trigger kind and start, query extended), e.g. "#1764" after the
// reference picker found nothing for "#17".
function isDismissedComposerTrigger(trigger: { kind: string; start: number; query: string }, dismissed: string | null): boolean {
  if (!dismissed) return false
  try {
    const previous = JSON.parse(dismissed) as { kind?: string; start?: number; query?: string }
    return previous.kind === trigger.kind && previous.start === trigger.start && typeof previous.query === 'string' && trigger.query.startsWith(previous.query)
  } catch {
    return false
  }
}

const AUTO_NOTIFICATION_PREFIX = '[AUTO-NOTIFICATION]'
const FALLBACK_CODING_AGENT_PROVIDERS = new Set(['claude-code', 'codex-cli', 'cursor-cli', 'pi-cli', 'muse-cli', 'agy-cli'])
const FALLBACK_LIVE_INPUT_PROVIDERS = FALLBACK_CODING_AGENT_PROVIDERS

interface ChatInputProps {
  // Handlers (callbacks only)
  onSubmit: (
    query: string,
    options?: ChatSubmissionOptions
  ) => boolean | void | Promise<boolean | void>
  onStopStreaming: () => void | Promise<void>
  onEarlyCancelTakeBack?: (target: EarlyCancelTarget, waitForCancel?: Promise<unknown>) => void
  onNewChat?: () => void
  // Optional tab scope for embedded chat panes, such as WorkflowLayout. When
  // omitted, ChatInput uses the globally active chat tab.
  tabId?: string | null
  // Product surfaces keep the shared transport but hide developer/provider
  // controls and render a simple customer-facing composer.
  surfaceVariant?: 'default' | 'product'
  placeholderOverride?: string
  pendingNativeChoice?: boolean
  /** Set while a plan or question waits: a sent message is the person's changes to the plan or their own answer (#3711). */
  typedAnswer?: { send: (text: string) => Promise<void>; plan: boolean }
  // The chat's goal (the pinned goal bar's state) and how to send its /goal commands, for the Mode menu (#4623).
  chatGoal?: NativeGoalUpdate
  onGoalCommand?: (command: string) => void
  showNewChatAction?: boolean
  hideRuntimeStatus?: boolean
  showProductSteerAction?: boolean
  /** A chat-specific slash list (for example a dashboard's project functions). When set, only these commands are offered; personal and global commands are not. */
  slashCommands?: CommandDefinition[]
  /** Keep ChatInput mounted across read-only teammate switches without rendering DOM or grabbing focus (#8300). */
  hidden?: boolean
}

function isAutoNotificationMessage(msg: string): boolean {
  return msg.startsWith(AUTO_NOTIFICATION_PREFIX)
}

function summarizeAutoNotification(msg: string): {
  headline: string
  detail: string
  status: 'completed' | 'failed' | 'other'
} {
  const lines = msg
    .split('\n')
    .map(line => line.trim())
    .filter(Boolean)

  const headline = (lines[0] || 'Auto-notification')
    .replace(AUTO_NOTIFICATION_PREFIX, '')
    .trim()
  const detail = lines.slice(1).join(' ')
  const status = headline.includes('FAILED')
    ? 'failed'
    : (headline.includes('COMPLETED') || headline.includes('COMPLETE'))
      ? 'completed'
      : 'other'

  return { headline, detail, status }
}

const SteerQueueButton: React.FC<{
  onClick: () => void
  isSteering?: boolean
  className?: string
}> = ({ onClick, isSteering, className = '' }) => (
  <Tooltip>
    <TooltipTrigger asChild>
      <button
        type="button"
        onClick={onClick}
        disabled={isSteering}
        className={`inline-flex items-center gap-1 rounded border border-slate-300 bg-transparent px-1.5 py-0 text-[10px] font-medium leading-4 text-slate-500 transition-colors hover:border-slate-400 hover:text-slate-700 dark:border-slate-600 dark:bg-transparent dark:text-slate-400 dark:hover:border-slate-500 dark:hover:text-slate-200 disabled:opacity-50 ${className}`}
        aria-label="Steer this queued message into the running conversation"
      >
        {isSteering ? (
          <>
            <svg className="h-3 w-3 animate-spin" xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24">
              <circle className="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" strokeWidth="4"></circle>
              <path className="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8V0C5.373 0 0 5.373 0 12h4zm2 5.291A7.962 7.962 0 014 12H0c0 3.042 1.135 5.824 3 7.938l3-2.647z"></path>
            </svg>
            <span>Steering...</span>
          </>
        ) : (
          <span>Steer</span>
        )}
      </button>
    </TooltipTrigger>
    <TooltipContent side="top" className="max-w-64 text-xs">
      <p>Inject this queued message into the currently running agent. It shows up in chat when the model actually picks it up.</p>
    </TooltipContent>
  </Tooltip>
)

// Collapsible queued message item — shows preview for long messages with expand/collapse toggle
const QueuedMessageItem: React.FC<{
  index: number
  msg: string
  preview: string
  isLong: boolean
  onDelete: () => void
  onSteer?: () => void
  isSteering?: boolean
}> = ({ index, msg, preview, isLong, onDelete, onSteer, isSteering }) => {
  const [expanded, setExpanded] = useState(false)
  return (
    <div className="flex items-start gap-2 px-2 py-0.5 bg-blue-50 dark:bg-blue-900/20 border border-blue-200 dark:border-blue-800 rounded text-xs text-blue-700 dark:text-blue-300">
      <div className="w-1.5 h-1.5 bg-blue-500 rounded-full animate-pulse mt-1.5 flex-shrink-0"></div>
      <div className="flex-1 min-w-0">
        {expanded ? (
          <div className="max-h-48 overflow-y-auto break-words whitespace-pre-wrap pr-1">
            <span className="font-medium">#{index + 1}:</span> {msg}
          </div>
        ) : (
          <span className="break-words whitespace-pre-wrap">
            <span className="font-medium">#{index + 1}:</span> {preview}
          </span>
        )}
        {isLong && (
          <button
            type="button"
            onClick={() => setExpanded(!expanded)}
            className="ml-1 text-blue-500 dark:text-blue-400 hover:text-blue-700 dark:hover:text-blue-200 underline"
          >
            {expanded ? 'collapse' : 'expand'}
          </button>
        )}
      </div>
      {onSteer && (
        <SteerQueueButton
          onClick={onSteer}
          isSteering={isSteering}
          className="self-center flex-shrink-0"
        />
      )}
      <button
        type="button"
        onClick={onDelete}
        className="flex items-center justify-center w-5 h-5 self-center rounded hover:bg-blue-200 dark:hover:bg-blue-800 text-blue-600 dark:text-blue-400 hover:text-blue-800 dark:hover:text-blue-200 transition-colors flex-shrink-0"
        title="Delete from queue"
      >
        <svg xmlns="http://www.w3.org/2000/svg" className="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor">
          <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M6 18L18 6M6 6l12 12" />
        </svg>
      </button>
    </div>
  )
}

const QueuedAutoNotificationGroup: React.FC<{
  items: Array<{ index: number; msg: string }>
  onDelete: (index: number) => void
  onSteer?: (index: number, msg: string) => void
  steeringIndex: number | null
}> = ({ items, onDelete, onSteer, steeringIndex }) => {
  const [expanded, setExpanded] = useState(false)

  const summaries = useMemo(() => items.map(item => ({
    ...item,
    ...summarizeAutoNotification(item.msg),
  })), [items])

  const completedCount = summaries.filter(item => item.status === 'completed').length
  const failedCount = summaries.filter(item => item.status === 'failed').length
  const otherCount = summaries.length - completedCount - failedCount
  const preview = summaries
    .slice(0, 2)
    .map(item => item.headline)
    .join(' • ')

  return (
    <div className="px-2 py-1.5 bg-slate-50 dark:bg-slate-900/20 border border-slate-200 dark:border-slate-800 rounded text-xs text-slate-700 dark:text-slate-300">
      <div className="flex items-start gap-2">
        <div className="w-1.5 h-1.5 bg-slate-500 rounded-full mt-1.5 flex-shrink-0"></div>
        <div className="flex-1 min-w-0">
          <div className="flex items-center gap-1.5 flex-wrap">
            <span className="font-medium">{items.length} auto-update{items.length === 1 ? '' : 's'} queued</span>
            {completedCount > 0 && (
              <span className="px-1.5 py-0.5 rounded bg-green-100 text-green-700 dark:bg-green-900/40 dark:text-green-300">
                {completedCount} done
              </span>
            )}
            {failedCount > 0 && (
              <span className="px-1.5 py-0.5 rounded bg-red-100 text-red-700 dark:bg-red-900/40 dark:text-red-300">
                {failedCount} failed
              </span>
            )}
            {otherCount > 0 && (
              <span className="px-1.5 py-0.5 rounded bg-slate-200 text-slate-700 dark:bg-slate-800 dark:text-slate-300">
                {otherCount} other
              </span>
            )}
          </div>
          {!expanded && (
            <div className="mt-1 text-[11px] text-slate-600 dark:text-slate-400 break-words">
              {preview}
              {items.length > 2 ? ` +${items.length - 2} more` : ''}
            </div>
          )}
        </div>
        <button
          type="button"
          onClick={() => setExpanded(!expanded)}
          className="text-slate-500 dark:text-slate-400 hover:text-slate-700 dark:hover:text-slate-200 underline flex-shrink-0"
        >
          {expanded ? 'collapse' : 'expand'}
        </button>
      </div>

      {expanded && (
        <div className="mt-2 space-y-1.5">
          {summaries.map(item => {
            const isSteering = steeringIndex === item.index
            return (
              <div key={item.index} className="flex items-start gap-2 rounded border border-slate-200 dark:border-slate-700 bg-white/70 dark:bg-slate-950/30 px-2 py-1">
                <div className={`mt-1.5 w-1.5 h-1.5 rounded-full flex-shrink-0 ${
                  item.status === 'failed'
                    ? 'bg-red-500'
                    : item.status === 'completed'
                      ? 'bg-green-500'
                      : 'bg-slate-400'
                }`}></div>
                <div className="flex-1 min-w-0">
                  <div className="font-medium break-words">#{item.index + 1}: {item.headline}</div>
                  {item.detail && (
                    <div className="mt-0.5 text-[11px] text-slate-600 dark:text-slate-400 break-words">
                      {item.detail.length > 140 ? `${item.detail.slice(0, 140)}...` : item.detail}
                    </div>
                  )}
                </div>
                {onSteer && (
                  <SteerQueueButton
                    onClick={() => onSteer(item.index, item.msg)}
                    isSteering={isSteering}
                    className="self-center flex-shrink-0"
                  />
                )}
                <button
                  type="button"
                  onClick={() => onDelete(item.index)}
                  className="flex items-center justify-center w-5 h-5 self-center rounded hover:bg-slate-200 dark:hover:bg-slate-800 text-slate-600 dark:text-slate-400 hover:text-slate-800 dark:hover:text-slate-200 transition-colors flex-shrink-0"
                  title="Delete from queue"
                >
                  <svg xmlns="http://www.w3.org/2000/svg" className="h-3.5 w-3.5" fill="none" viewBox="0 0 24 24" stroke="currentColor">
                    <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M6 18L18 6M6 6l12 12" />
                  </svg>
                </button>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}

// Completely isolated input component that doesn't re-render when events change
const ChatInputComponent: React.FC<ChatInputProps> = ({
  onSubmit: onSubmitProp,
  onStopStreaming,
  onEarlyCancelTakeBack,
  tabId: scopedTabId,
  surfaceVariant = 'default',
  placeholderOverride,
  pendingNativeChoice = false,
  typedAnswer,
  chatGoal,
  onGoalCommand,
  showNewChatAction = false,
  hideRuntimeStatus = false,
  showProductSteerAction = false,
  slashCommands,
  onNewChat,
  hidden = false,
}) => {
  const isProductSurface = surfaceVariant === 'product'
  // Store subscriptions
  const {
    agentMode,
    setWorkspaceMinimized,
  } = useAppStore(useShallow(state => ({
    agentMode: state.agentMode,
    setWorkspaceMinimized: state.setWorkspaceMinimized,
  })))
  const selectedModeCategory = useModeStore(state => state.selectedModeCategory)
  const storeActiveTabId = useChatStore(state => scopedTabId === undefined ? state.activeTabId : null)
  const activeTabId = scopedTabId === null ? null : (scopedTabId ?? storeActiveTabId)
  const forkFeedback = useChatForkFeedback(activeTabId)
  // Use the scoped tab as the mode source when ChatInput is embedded. The global
  // mode category can lag behind WorkflowLayout, which would otherwise make a
  // workflow builder input behave like product-profile chat.
  // Ignore draft-only updates (inputText / composerRevision) on the active tab
  // selector so flushing drafts to Zustand does not re-render ChatInput a second
  // time or churn tabConfig callbacks (#7574).
  const activeTabSnapshotRef = useRef<ChatTab | undefined>(undefined)
  const activeTab = useChatStore(state => {
    const next = activeTabId ? state.chatTabs[activeTabId] : undefined
    if (sameTabOutsideDraft(activeTabSnapshotRef.current, next)) {
      return activeTabSnapshotRef.current
    }
    activeTabSnapshotRef.current = next
    return next
  })
  // An online agent's tab runs in a server project (#4121). Files attached, pasted or dropped there, and this Mac
  // project's files picked with @, are copied to that server project, where the agent works (owner, 28 Nov, #4504).
  const onlineProject = activeTab?.metadata?.agentProfileOnlineProject
  const onlineAgentTab = Boolean(onlineProject)
  // Main tmux is a first-class alternate view of this chat. Child-terminal
  // inspection is still developer-only, but opening the main pane must not
  // require a diagnostic flag.

  const tabModeCategory = activeTab?.metadata?.mode
  const isWorkflowMode = tabModeCategory === 'workflow' || selectedModeCategory === 'workflow'
  const isMultiAgentMode = !isWorkflowMode && (tabModeCategory === 'multi-agent' || selectedModeCategory === 'multi-agent')
  // Detect workflow phase chat — hide extras like browser, skills, etc.
  const workflowPhaseId = useChatStore(state => {
    const tab = activeTabId ? state.chatTabs[activeTabId] : null
    if (tab?.metadata?.mode !== 'workflow' || !tab?.metadata?.phaseId) return undefined
    return isChatCompatiblePhase(tab.metadata.phaseId) ? tab.metadata.phaseId : undefined
  })
  const isWorkflowPhaseChat = !!workflowPhaseId
  const isInteractiveWorkflowBuilderChat = workflowPhaseId === 'workflow-builder'
  const workflowPhasePreset = useGlobalPresetStore(state => state.getActivePreset('workflow'))
  const activeWorkflowPresetId = useGlobalPresetStore(state => state.activePresetIds.workflow)
  // Read Builder LLM from workflow manifest (source of truth), not the global preset.
  // Subscribe to the manifest store so the provider/model badge updates without reopening the chat.
  const workflowPhaseWorkspacePath = useWorkflowManifestStore(state => {
    if (!isWorkflowPhaseChat) return undefined
    const manifestPath = activeWorkflowPresetId
      ? state.workflows.find(workflow => workflow.manifest.id === activeWorkflowPresetId)?.workspace_path
      : undefined
    return manifestPath || workflowPhasePreset?.selectedFolder?.filepath
  })
  const manifestLLMConfig = useWorkflowManifestStore(state => {
    if (!workflowPhaseWorkspacePath) return null
    const wf = state.getWorkflowByPath(workflowPhaseWorkspacePath)
    return wf?.manifest?.capabilities?.llm_config ?? null
  })
  // Hide extras (servers, skills, agent mode, etc.) in workflow mode but show in multi-agent
  const hideExtras = isWorkflowMode

  // Use selectors to subscribe only to specific values, reducing re-renders
  const setTabConfig = useChatStore(state => state.setTabConfig)
  const addToast = useChatStore(state => state.addToast)
  // Get active tab and its config. Embedded workflow panes pass tabId so this
  // remains scoped to the visible pane instead of the global active chat.
  const agentProfileWorkspace = activeTab?.metadata?.agentProfileWorkspace
  const agentProfileFilesPath = activeTab?.metadata?.agentProfileFilesPath
  const agentProfileId = activeTab?.metadata?.agentProfileId
  const defaults = useDefaultPlugins(agentProfileId === 'work' ? agentProfileWorkspace : undefined)
  const reviewRemoved = defaults.catalog?.plugins.some(p => p.command === 'review' && !p.installed)
  const agentProfileVersion = activeTab?.metadata?.agentProfileVersion
  const agentProfileProjectId = activeTab?.metadata?.agentProfileProjectId
  // Product identity comes from the tab contract, not the visual composer
  // variant. Work deliberately keeps AgentWorks' composer layout while still
  // being a profile-backed product; coupling runtime behavior to
  // surfaceVariant made it ignore the project's saved provider/model.
  const isProductProfile = Boolean(agentProfileId)
  // Mic control. On a product surface it is gated per-profile
  // (agentprofiles.RuntimeCapabilities.Voice) rather than hardcoded to any one
  // product — see agentProfileCapabilities.ts. AgentWorks' own composer has no
  // agent profile, so there the gate is whether this server build carries the
  // engine at all (capabilities.voice.available, false in a CGO_ENABLED=0
  // build): the mic never appears where it would only answer 503.
  const platformVoiceAvailable = useCapabilitiesStore(state => state.capabilities?.voice?.available ?? false)
  const [profileVoiceEnabled, setProfileVoiceEnabled] = useState(false)
  const voiceCapabilityEnabled = platformVoiceAvailable && (!isProductProfile || profileVoiceEnabled)
  // Provider metadata identifies the selected runtime; model changes live in workspace settings.
  const [engineOptions, setEngineOptions] = useState<AgentProfileProviderOption[]>([])
  useEffect(() => {
    if (!isProductProfile || !agentProfileId) {
      setEngineOptions([])
      return
    }
    let cancelled = false
    void loadAgentProfileProviderOptions(agentProfileId, agentProfileVersion).then((options) => {
      if (!cancelled) setEngineOptions(options)
    })
    return () => { cancelled = true }
  }, [isProductProfile, agentProfileId, agentProfileVersion])

  // Product slash commands are registered from that product's product.yaml.
  // The revision makes the composer react when an owning surface loads or
  // clears its manifest commands.
  useSyncExternalStore(subscribeCommands, getCommandRevision)
  // A product with no shipped commands still needs the slash entry point so
  // users can create and use project-scoped custom commands.
  const productCommandsAvailable = true
  const profileSessionRuntime = useChatStore(state => activeTab?.sessionId
    ? state.activeSessionsCache.find(session => session.session_id === activeTab.sessionId)?.runtime
    : undefined)
  const runtimeEngine = engineOptions.find((option) => option.provider === profileSessionRuntime?.provider)?.id
  const metadataEngine = activeTab?.metadata?.agentProfileEngine
  const currentEngine = metadataEngine
    || runtimeEngine
    || engineOptions.find((o) => o.default)?.id
    || engineOptions[0]?.id
    || ''
  const currentOption = engineOptions.find(option => option.id === currentEngine)
  const currentModel = activeTab?.metadata?.agentProfileModelID
    || profileSessionRuntime?.model_id
    || currentOption?.model_id
    || ''

  // "New chat" for product surfaces, offered when the profile declares
  // runtime.capabilities.new_conversation; the product owns what happens.
  const [newConversationEnabled, setNewConversationEnabled] = useState(false)
  useEffect(() => {
    if (!isProductProfile || !agentProfileId) {
      setNewConversationEnabled(false)
      return
    }
    let cancelled = false
    void loadAgentProfileCapabilityEnabled(agentProfileId, 'new_conversation', agentProfileVersion).then((enabled) => {
      if (!cancelled) setNewConversationEnabled(enabled)
    })
    return () => { cancelled = true }
  }, [isProductProfile, agentProfileId, agentProfileVersion])
  const requestNewConversation = useCallback((engine: string) => {
    if (!agentProfileId) return
    window.dispatchEvent(new CustomEvent('agentworks:product-new-conversation', { detail: { profileId: agentProfileId, engine } }))
  }, [agentProfileId])

  useEffect(() => {
    if (!isProductProfile || !agentProfileId) {
      setProfileVoiceEnabled(false)
      return
    }
    let cancelled = false
    void loadAgentProfileCapabilityEnabled(agentProfileId, 'voice', agentProfileVersion).then((enabled) => {
      if (!cancelled) setProfileVoiceEnabled(enabled)
    })
    return () => { cancelled = true }
  }, [isProductProfile, agentProfileId, agentProfileVersion])

  // Load the profile fallback for product-owned chats. A manifest-backed tab
  // selection wins when present; the profile default fills only an unbound
  // project, and the attached runtime remains the fallback for ordinary chat.
  const [agentProfileRuntime, setAgentProfileRuntime] = useState<AgentProfileRuntime | null>(null)
  const llmConfigSource = agentProfileRuntime?.provider && agentProfileRuntime.model_id
    ? 'agent_profile' as const
    : undefined
  useEffect(() => {
    if (!isProductProfile || !agentProfileId) {
      setAgentProfileRuntime(null)
      return
    }
    let cancelled = false
    void loadAgentProfileRuntime(agentProfileId, agentProfileVersion).then((runtime) => {
      if (!cancelled) setAgentProfileRuntime(runtime)
    })
    return () => { cancelled = true }
  }, [agentProfileId, agentProfileVersion, isProductProfile])

  // Memoize tabConfig to prevent unnecessary re-renders
  const tabConfig = useMemo(() => activeTab?.config, [activeTab?.config])

  // CRITICAL: Always use tab's status - never fall back to global to prevent mixing
  // If no active tab, this is an error condition (tabs should always exist)
  const isStreaming = activeTab?.isStreaming ?? false
  // Whether a turn is in flight at all. isStreaming alone is deliberately false
  // while only background agents run (so the composer stays usable), and it
  // follows the server's can_steer, which falls through to a volatile tmux
  // busy-content heuristic. Mounting the cancel control on it made the control
  // flicker several times a second during a run. Gate the control's PRESENCE on
  // this; keep isStreaming for whether the composer accepts input.
  // Also true while the transcript's "Working…" row is shown from the turn's
  // events or the active-session cache after the tab flags dropped (PLAT-699).
  const transcriptTurnActive = useTabTurnActive(activeTabId)
  const isTurnInFlight = isStreaming || (activeTab?.hasRunningBgAgents ?? false) || transcriptTurnActive
  // The composer Stop follows only the CLI's own turn (PLAT-705): background
  // work the chat started has its own "N running" pill with per-item Stop, and
  // a turn waiting on the user's answer shows Send, not Stop.
  const foregroundTurnActive = useTabTurnActive(activeTabId, 'foreground')
  // The flags behind it still dip for a moment during a run; hold Stop
  // briefly so it does not swap with Send (useHeldTurnInFlight).
  const isTurnShownInFlight = useHeldTurnInFlight(foregroundTurnActive, activeTab?.isCompleted ?? false, activeTabId ?? null)
  const canSteer = activeTab?.canSteer ?? false
  const tabSessionId = activeTab?.sessionId ?? null
  const phone = useMobileViewport()
  // Limit for each message (#4897): the chat's own is in the Mode menu; ⌥↵ sends one message with its own limit.
  const chatContextView = useChatContextView(agentProfileId === 'work' ? tabSessionId || '' : '', isTurnInFlight)
  const messageLimit = chatContextView?.message_limit
  // The personal Slack workspace this chat uses instead of the project's (#7326); empty when it follows the project.
  const chatSlackWorkspace = chatContextView?.slack_workspace
  // The personal Google account this chat uses instead of the project's (#7447); empty when it follows the project.
  const chatGoogleAccount = chatContextView?.google_account
  // ⌥↵: the picker for this message's own limit; picking one sets it on the server and sends the message.
  const [limitPickOpen, setLimitPickOpen] = useState(false)
  // Another person's chat with a shared agent is read here; the viewer's own one keeps its chat box.
  const isViewOnly = activeTab?.metadata?.isViewOnly ?? false
  const viewOnlyWriter = activeTab?.metadata?.viewOnlyWriter
  const activeSession = useChatStore(state => {
    if (!tabSessionId) return undefined
    return state.activeSessionsCache.find(session => session.session_id === tabSessionId)
  })
  const activeSessionRuntime = hasActiveSessionWork(activeSession) ? activeSession?.runtime : undefined
  const {
    providerManifest,
    providerManifestLoaded,
    loadProviderManifest,
    primaryConfig,
    llmConfigLocked,
    publishedLLMs,
  } = useLLMStore(useShallow(state => ({
    providerManifest: state.providerManifest,
    providerManifestLoaded: state.providerManifestLoaded,
    loadProviderManifest: state.loadProviderManifest,
    primaryConfig: state.primaryConfig,
    llmConfigLocked: state.llmConfigLocked,
    publishedLLMs: state.savedLLMs,
  })))

  // Note: activeTab may be undefined during initial render before tabs are created
  // This is expected and will resolve once the tab store initializes

  // Always use tab-specific config (ChatInput is only in multi-agent mode)
  // Memoize to prevent unnecessary re-renders when other config values change
  const chatFileContext = useMemo(() => tabConfig?.fileContext || [], [tabConfig?.fileContext])

  // Get input text from tab config via a narrow primitive selector (source of truth for persistence)
  const storedInputText = useChatStore(state => activeTabId ? (state.chatTabs[activeTabId]?.config?.inputText || '') : '')

  // Local state for immediate UI updates (prevents Zustand updates on every keystroke).
  // Keyed by a monotonic tab-visit sequence so switching tabs derives the next tab's stored draft
  // synchronously on the first render without a useLayoutEffect setState nested-update (#8300).
  const lastRenderedTabIdRef = useRef(activeTabId)
  const tabVisitSeqRef = useRef(0)
  if (lastRenderedTabIdRef.current !== activeTabId) {
    lastRenderedTabIdRef.current = activeTabId
    tabVisitSeqRef.current += 1
  }
  const tabVisitSeq = tabVisitSeqRef.current
  const storedInputTextRef = useRef(storedInputText)
  storedInputTextRef.current = storedInputText
  const [localDraft, setLocalDraft] = useState<{ seq: number; text: string }>(() => ({
    seq: tabVisitSeq,
    text: storedInputText,
  }))
  const localInputText = localDraft.seq === tabVisitSeq ? localDraft.text : storedInputText
  const setLocalInputText = useCallback((next: string | ((prev: string) => string)) => {
    const seq = tabVisitSeqRef.current
    setLocalDraft(prev => {
      const base = prev.seq === seq ? prev.text : storedInputTextRef.current
      const resolved = typeof next === 'function' ? next(base) : next
      if (prev.seq === seq && prev.text === resolved) return prev
      return { seq, text: resolved }
    })
  }, [])

  // Voice dictation (MicButton) delivers the whole utterance ONCE, on stop —
  // the composer appends it to whatever was typed. AgentWorks leaves sending
  // to the user. While recording, Enter is routed
  // to the mic (handleKeyDown) so it stops the dictation instead of
  // submitting a half-typed draft. The live banner renders into
  // micBannerHost, above the composer.
  const micRef = useRef<MicButtonHandle>(null)
  const micStateRef = useRef<MicState>('idle')
  // Tracks whether the current composer draft includes dictated speech (#6941).
  const dictatedDraftRef = useRef(false)
  const pendingVoiceDeliveryRef = useRef<VoiceDeliveryMode | undefined>(undefined)
  const [micBannerHost, setMicBannerHost] = useState<HTMLDivElement | null>(null)
  // While dictating, the mic keeps the send corner even if the box already has text.
  const showMicrophone = useChatDisplayStore(state => state.showMicrophone)
  const [micActive, setMicActive] = useState(false)
  const handleMicStateChange = useCallback((s: MicState) => { micStateRef.current = s; setMicActive(s !== 'idle') }, [])

  const inputText = localInputText
  // Upload completion must merge its @file references into whatever the user
  // has typed most recently, not the render snapshot from when the drop began.
  const latestInputTextRef = useRef(inputText)
  latestInputTextRef.current = inputText
  const inputOwnerTabIdRef = useRef(activeTabId)
  const tabSwitchStartedAtRef = useRef<number | null>(null)
  const tabSwitchCountRef = useRef(0)
  if (inputOwnerTabIdRef.current !== activeTabId && tabSwitchStartedAtRef.current === null) {
    tabSwitchStartedAtRef.current = typeof performance !== 'undefined' ? performance.now() : Date.now()
  }
  const composerIdentityRef = useRef(captureChatIdentity())
  const composerIdRef = useRef(randomUUID())
  const onSubmit = useCallback((query: string, options?: ChatSubmissionOptions) => {
    if (!isChatIdentityCurrent(composerIdentityRef.current)) return false
    return onSubmitProp(query, {
      ...options,
      sourceTabId: options?.sourceTabId ?? activeTabId ?? undefined,
      sourceComposerId: composerIdRef.current,
      identity: composerIdentityRef.current,
    })
  }, [activeTabId, onSubmitProp])
  const composerMountedRef = useRef(true)
  useEffect(() => {
    composerMountedRef.current = true
    return () => { composerMountedRef.current = false }
  }, [])

  // Debounce ref for syncing to store (300 ms idle, flushed immediately on blur/tab-switch/submit/unmount)
  const syncToStoreTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const pendingDebouncedDraftRef = useRef<{ tabId: string; text: string } | null>(null)
  const previousCommittedDraftRef = useRef(storedInputText)
  const flushPendingDraftToStore = useCallback(() => {
    if (!syncToStoreTimeoutRef.current) return
    clearTimeout(syncToStoreTimeoutRef.current)
    syncToStoreTimeoutRef.current = null
    const pending = pendingDebouncedDraftRef.current
    pendingDebouncedDraftRef.current = null
    const ownerTabId = pending?.tabId ?? inputOwnerTabIdRef.current
    if (ownerTabId) {
      useChatStore.getState().setTabConfig(ownerTabId, { inputText: pending ? pending.text : latestInputTextRef.current })
    }
  }, [])
  const writeComposerText = useCallback((text: string, patch: Partial<ChatTabConfig> = {}) => {
    if (syncToStoreTimeoutRef.current) clearTimeout(syncToStoreTimeoutRef.current)
    syncToStoreTimeoutRef.current = null
    pendingDebouncedDraftRef.current = null
    const previousText = latestInputTextRef.current
    latestInputTextRef.current = text
    setLocalInputText(text)
    markLiveChatDraftEdited(activeTabId)
    const nextFiles = patch.fileContext ?? reconcileFileReferences(previousText, text, chatFileContext)
    const removedRestoredConversation = tabConfig?.restoredConversationPath && chatFileContext.some(file => file.path === tabConfig.restoredConversationPath) && !nextFiles.some(file => file.path === tabConfig.restoredConversationPath)
    if (activeTabId) setTabConfig(activeTabId, {
      ...patch, inputText: text, fileContext: nextFiles,
      ...(removedRestoredConversation ? {
        restoredConversationPath: undefined, restoredConversationSummary: undefined, restoredConversationTitle: undefined,
        restoredConversationWorkshopModeLabel: undefined, restoredConversationRuntimeLabel: undefined, restoredConversationNativeResume: undefined,
      } : {}),
    })
  }, [activeTabId, setTabConfig, chatFileContext, tabConfig?.restoredConversationPath])

  const voiceSubmitTimeoutRef = useRef<number | null>(null)
  const cdpCheckSeqRef = useRef(0)

  useEffect(() => {
    return () => {
      if (voiceSubmitTimeoutRef.current !== null) {
        window.clearTimeout(voiceSubmitTimeoutRef.current)
        voiceSubmitTimeoutRef.current = null
      }
    }
  }, [activeTabId])

  // Auto-focus the composer when selecting an agent tab on desktop, without stealing focus from dialogs or other inputs.
  useEffect(() => {
    if (!activeTabId || hidden) return
    if (typeof window !== 'undefined' && window.matchMedia?.('(pointer: coarse)').matches) return
    const frame = window.requestAnimationFrame(() => {
      const textarea = textareaRef.current
      if (!textarea || textarea.disabled || textarea.readOnly) return
      const active = document.activeElement
      if (document.querySelector('[role="dialog"][aria-modal="true"]')) return
      if (active && active !== document.body && active !== textarea) {
        const tag = active.tagName
        if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || (active as HTMLElement).isContentEditable) return
        if (active.closest?.('[role="dialog"]')) return
      }
      textarea.focus()
      const end = textarea.value.length
      textarea.setSelectionRange(end, end)
    })
    return () => window.cancelAnimationFrame(frame)
  }, [activeTabId, hidden])

  const handleVoiceText = useCallback((text: string, autoSubmit = false, deliveryMode?: VoiceDeliveryMode) => {
    const base = latestInputTextRef.current
    const joined = base && !base.endsWith(' ') && !base.endsWith('\n') ? `${base} ${text}` : `${base}${text}`
    writeComposerText(joined)
    if (text.trim()) {
      dictatedDraftRef.current = true
    }
    // Auto-send when requested by desktop Hold ⌥ / Hold Space release (Settings → Voice),
    // explicit Queue/Steer actions (⌘↵ or phone buttons), or on phones when Send automatically
    // on phone is enabled; otherwise keep the transcript in the box to review and edit.
    const autoSendPhone = useChatDisplayStore.getState().voiceAutoSendPhone
    const shouldAutoSend = Boolean(text.trim()) && (
      autoSubmit || (autoSendPhone && window.matchMedia('(max-width: 767px), (pointer: coarse)').matches)
    )
    if (shouldAutoSend) {
      markNextSubmissionVoice()
      pendingVoiceDeliveryRef.current = deliveryMode === 'queue' && isTurnInFlight ? 'queue' : undefined
      const submitTabId = activeTabId
      if (voiceSubmitTimeoutRef.current !== null) window.clearTimeout(voiceSubmitTimeoutRef.current)
      voiceSubmitTimeoutRef.current = window.setTimeout(() => {
        voiceSubmitTimeoutRef.current = null
        if (inputOwnerTabIdRef.current !== submitTabId || latestInputTextRef.current !== joined) {
          pendingVoiceDeliveryRef.current = undefined
          return
        }
        textareaRef.current?.form?.requestSubmit()
      }, 60)
      return
    }
    pendingVoiceDeliveryRef.current = undefined
    // So Enter immediately sends — without this the composer stays unfocused
    // after dictation and Enter does nothing.
    textareaRef.current?.focus()
  }, [activeTabId, writeComposerText, isTurnInFlight])

  // Sync local state FROM store when store changes externally (preset sync, etc.)
  useLayoutEffect(() => {
    // ChatInput stays mounted across tab switches. Never let a draft, pending
    // debounce, composer submission ID, or transient UI flag leak from the
    // previous tab into the next tab.
    if (inputOwnerTabIdRef.current !== activeTabId) {
      const previousTabId = inputOwnerTabIdRef.current
      const pending = pendingDebouncedDraftRef.current
      if (syncToStoreTimeoutRef.current) {
        clearTimeout(syncToStoreTimeoutRef.current)
        syncToStoreTimeoutRef.current = null
        pendingDebouncedDraftRef.current = null
        const flushTabId = pending?.tabId ?? previousTabId
        if (flushTabId) {
          useChatStore.getState().setTabConfig(flushTabId, { inputText: pending ? pending.text : latestInputTextRef.current })
        }
      }
      inputOwnerTabIdRef.current = activeTabId
      composerIdRef.current = randomUUID()
      composerIdentityRef.current = captureChatIdentity()
      dictatedDraftRef.current = false
      pendingVoiceDeliveryRef.current = undefined
      const previousDraft = pending?.text ?? previousCommittedDraftRef.current
      const draftChanged = previousDraft !== storedInputText
      previousCommittedDraftRef.current = storedInputText
      latestInputTextRef.current = storedInputText
      tabSwitchCountRef.current += 1
      const now = typeof performance !== 'undefined' ? performance.now() : Date.now()
      const commitMs = tabSwitchStartedAtRef.current !== null ? Math.max(0, now - tabSwitchStartedAtRef.current) : 0
      tabSwitchStartedAtRef.current = null
      console.info(
        `[CHAT_INPUT_PERF] event=tab_switch remounted=false switches_on_instance=${tabSwitchCountRef.current} commit_ms=${commitMs.toFixed(2)} draft_changed=${draftChanged}`
      )
      return
    }
    previousCommittedDraftRef.current = localInputText
    // Only sync if store value differs and we're not in the middle of typing
    if (storedInputText !== localInputText && !syncToStoreTimeoutRef.current) {
      latestInputTextRef.current = storedInputText
      previousCommittedDraftRef.current = storedInputText
      setLocalInputText(storedInputText)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [activeTabId, storedInputText]) // Intentionally exclude localInputText to avoid loops

  useEffect(() => {
    if (!localInputText.trim()) {
      dictatedDraftRef.current = false
    }
  }, [localInputText])

  // Cleanup timeout refs on unmount
  useEffect(() => {
    return () => {
      if (syncToStoreTimeoutRef.current) {
        clearTimeout(syncToStoreTimeoutRef.current)
        const pending = pendingDebouncedDraftRef.current
        pendingDebouncedDraftRef.current = null
        const ownerTabId = pending?.tabId ?? inputOwnerTabIdRef.current
        if (ownerTabId) {
          useChatStore.getState().setTabConfig(ownerTabId, { inputText: pending ? pending.text : latestInputTextRef.current })
        }
      }
    }
  }, [])

  // Use ?? instead of || to preserve false values (user's selection)
  // Only default to false if the value is undefined/null (not explicitly set)
  const multiAgentEffectiveLLMConfig = useMemo(() => {
    if (!isMultiAgentMode) return null

    // A product's saved project selection is its source of truth. It must win
    // while an older retained session is being relaunched with a new model.
    const selectedProfileProvider = currentOption?.provider?.trim()
    const selectedProfileModel = currentModel.trim()
    if (isProductProfile && activeTab?.metadata?.agentProfileEngine && selectedProfileProvider && selectedProfileModel) {
      return {
        provider: selectedProfileProvider as LLMProvider,
        model_id: selectedProfileModel,
      }
    }

    const runtimeProvider = activeSessionRuntime?.provider?.trim()
    const runtimeModel = activeSessionRuntime?.model_id?.trim()
    if (runtimeProvider && runtimeModel) {
      return { provider: runtimeProvider as LLMProvider, model_id: runtimeModel }
    }

    if (agentProfileRuntime?.provider && agentProfileRuntime.model_id) {
      return {
        provider: agentProfileRuntime.provider as LLMProvider,
        model_id: agentProfileRuntime.model_id,
      }
    }

    if (primaryConfig?.provider && primaryConfig.model_id) {
      return { provider: primaryConfig.provider, model_id: primaryConfig.model_id }
    }
    return null
  }, [
    activeSessionRuntime?.model_id,
    activeSessionRuntime?.provider,
    activeTab?.metadata?.agentProfileEngine,
    agentProfileRuntime?.model_id,
    agentProfileRuntime?.provider,
    currentOption?.provider,
    currentModel,
    isMultiAgentMode,
    isProductProfile,
    primaryConfig,
  ])

  const effectiveProviderForSteer = useMemo(() => {
    // Apply the same lock rule as the server and status chip. Product-profile
    // bindings win under the lock; treating them as a saved preference can
    // misclassify Claude as structured Cursor and queue live follow-ups.
    const saved = (() => {
      if (isWorkflowPhaseChat) {
        return manifestLLMConfig?.builder_llm?.provider
          || manifestLLMConfig?.provider
          || workflowPhasePreset?.llmConfig?.builder_llm?.provider
          || workflowPhasePreset?.llmConfig?.provider
          || tabConfig?.llmConfig?.provider
          || null
      }
      if (multiAgentEffectiveLLMConfig?.provider) return multiAgentEffectiveLLMConfig.provider
      return tabConfig?.llmConfig?.provider ?? null
    })()
    return effectiveProviderUnderLock(saved, llmConfigLocked, publishedLLMs, llmConfigSource)
  }, [
    isWorkflowPhaseChat,
    llmConfigSource,
    llmConfigLocked,
    manifestLLMConfig?.builder_llm?.provider,
    manifestLLMConfig?.provider,
    multiAgentEffectiveLLMConfig?.provider,
    publishedLLMs,
    tabConfig?.llmConfig?.provider,
    workflowPhasePreset?.llmConfig?.builder_llm?.provider,
    workflowPhasePreset?.llmConfig?.provider])
  const nativeGoalPrograms = useCapabilitiesStore(state => state.capabilities?.native_goals)
  const nativeGoalSupported = supportsNativeGoal(nativeGoalPrograms, effectiveProviderForSteer)
  // The Plan switch (#3699): only where the server says the program has its own plan mode.
  const nativePlanPrograms = useCapabilitiesStore(state => state.capabilities?.native_plans)
  const nativePlanSupported = supportsNativeGoal(nativePlanPrograms, effectiveProviderForSteer) && !isViewOnly
  const planOn = nativePlanSupported && tabConfig?.planMode === true
  const togglePlanMode = useCallback(() => {
    if (!activeTabId) return
    const on = useChatStore.getState().getTabConfig(activeTabId)?.planMode === true
    setTabConfig(activeTabId, { planMode: !on, planAwaitingStart: false, ...(!on ? { goalMode: false } : {}) })
  }, [activeTabId, setTabConfig])
  // The Goal mode (#4604): where the server says the program has its own goal command, the next message is the goal.
  const goalOn = nativeGoalSupported && !isViewOnly && tabConfig?.goalMode === true
  const toggleGoalMode = useCallback(() => {
    if (!activeTabId) return
    const on = useChatStore.getState().getTabConfig(activeTabId)?.goalMode === true
    setTabConfig(activeTabId, { goalMode: !on })
  }, [activeTabId, setTabConfig])

  // Interactive coding-agent chats use the shared retained tmux path. Prefer
  // the backend-reported transport once a session exists so restored
  // background/structured executions still render correctly.
  const activeReportedTransport = (activeSession?.runtime?.transport || '').trim().toLowerCase()
  const reportedTransport = ['structured', 'tmux'].includes(activeReportedTransport)
    ? activeReportedTransport
    : ''
  const currentChatUsesStructuredTransport = chatUsesStructuredTransport({
    isInteractiveWorkflowBuilder: isInteractiveWorkflowBuilderChat,
    reportedTransport,
    // The shared server policy selects retained tmux for every interactive
    // coding-agent chat. Actual session metadata still wins when this tab is
    // displaying a restored structured/background execution.
    providerUsesStructuredTransport: false,
  })

  useEffect(() => {
    if (!providerManifestLoaded) {
      void loadProviderManifest()
    }
  }, [loadProviderManifest, providerManifestLoaded])

  const selectedProviderManifestEntry = useMemo(
    () => providerManifest.find(provider => provider.id === effectiveProviderForSteer),
    [effectiveProviderForSteer, providerManifest]
  )
  // All coding-agent runtimes, driven by the backend provider contract.
  const isCLIProvider = useMemo(
    () => selectedProviderManifestEntry?.integration_kind === 'coding_agent'
      || FALLBACK_CODING_AGENT_PROVIDERS.has(effectiveProviderForSteer || ''),
    [effectiveProviderForSteer, selectedProviderManifestEntry?.integration_kind]
  )
  // Only providers whose backend contract supports live input should bypass
  // the normal queued-message path. This lets new coding CLIs work without
  // adding another frontend provider list.
  const supportsLiveCodingAgentInput = useMemo(
    () => !currentChatUsesStructuredTransport && (
      selectedProviderManifestEntry?.coding_agent?.supports_live_input === true
      || FALLBACK_LIVE_INPUT_PROVIDERS.has(effectiveProviderForSteer || '')
    ),
    [currentChatUsesStructuredTransport, effectiveProviderForSteer, selectedProviderManifestEntry]
  )
  const canShowSteer = useMemo(() => canSteer && !isCLIProvider, [canSteer, isCLIProvider])
  const cdpEnabled = useMemo(() => isBrowserCDPEnabled(), [])
  const browserMode = useMemo(() => tabConfig?.browserMode, [tabConfig?.browserMode])
  const cdpPort = useMemo(() => tabConfig?.cdpPort ?? 9222, [tabConfig?.cdpPort])
  const workspaceActiveFolder = useWorkspaceStore(state => state.activeFolder)
  const [cdpConnected, setCdpConnected] = useState<boolean | null>(null)
  const [cdpError, setCdpError] = useState<string | null>(null)
  const [cdpChecking, setCdpChecking] = useState(false)
  const [showCdpPopup, setShowCdpPopup] = useState(false)
  const uploadStateKey = activeTabId ?? '__none__'
  const [uploadingByTab, setUploadingByTab] = useState<Record<string, { tabId: string | null; files: File[]; canSend: boolean }>>({})
  const uploadingFiles = uploadingByTab[uploadStateKey] ?? null
  const isUploadingFiles = Boolean(uploadingFiles)
  const pendingUploadBatchesRef = useRef<Map<string, {
    tabId: string | null; sessionId: string; pending: { hash: string; name: string }[];
    submitted: boolean; completedFiles: { name: string; path: string; type: 'file'; admittedAttachment?: { hash: string; name: string } }[]
  }>>(new Map())
  const setTabUploadState = useCallback((key: string, next: { tabId: string | null; files: File[]; canSend: boolean } | null) => {
    setUploadingByTab(prev => {
      if (next === null) {
        if (!(key in prev)) return prev
        const rest = { ...prev }
        delete rest[key]
        return rest
      }
      return { ...prev, [key]: next }
    })
  }, [])
  const [isDraggingFiles, setIsDraggingFiles] = useState(false)
  const isCdpDisconnected = browserMode === 'cdp' && (!cdpEnabled || cdpConnected === false)

  // File context operations (always update tab config)
  const removeFileFromContext = useCallback((path: string) => {
    if (activeTabId && activeTab) {
      const removed = contextAttachmentRemoval(chatFileContext, path)
      const newFileContext = chatFileContext.filter(f => !removed.has(f.path))
      writeComposerText([...removed].reduce((text, item) => removeFileReferences(text, item), inputText), { fileContext: newFileContext })
    }
  }, [activeTabId, activeTab, chatFileContext, inputText, writeComposerText])

  const clearFileContext = useCallback(() => {
    if (activeTabId) {
      writeComposerText(chatFileContext.reduce((text, file) => removeFileReferences(text, file.path), inputText), {
        fileContext: [],
        restoredConversationPath: undefined,
        restoredConversationSummary: undefined,
        restoredConversationTitle: undefined,
        restoredConversationWorkshopModeLabel: undefined,
        restoredConversationRuntimeLabel: undefined,
        restoredConversationNativeResume: undefined,
      })
    }
  }, [activeTabId, chatFileContext, inputText, writeComposerText])

  const {
    toolList: mcpToolList,
    setChatSelectedServers
  } = useMCPStore(useShallow(state => ({
    toolList: state.toolList,
    setChatSelectedServers: state.setChatSelectedServers,
  })))

  const availableServers = useMemo(
    () => [...new Set(mcpToolList.filter(t => t.status === 'ok').map(t => t.server).filter((s): s is string => typeof s === 'string'))],
    [mcpToolList]
  )

  const setBrowserMode = useCallback((mode: 'none' | 'extension' | 'headless' | 'cdp') => {
    if (!activeTabId) return

    if (mode === 'cdp' && !cdpEnabled) return

    if (mode === 'extension' || mode === 'headless' || mode === 'cdp') {
      setTabConfig(activeTabId, {
        browserMode: mode,
        enableBrowserAccess: true,
        useCdp: mode === 'cdp',
      })
      if (!showCdpPopup) setWorkspaceMinimized(false)
    } else {
      setTabConfig(activeTabId, {
        browserMode: 'none',
        enableBrowserAccess: false,
        useCdp: false,
      })
    }
  }, [activeTabId, cdpEnabled, setTabConfig, setWorkspaceMinimized, showCdpPopup])

  const setCdpPort = useCallback((port: number) => {
    if (activeTabId) {
      setTabConfig(activeTabId, { cdpPort: port })
    }
  }, [activeTabId, setTabConfig])

  const checkCdpConnection = useCallback(async (port: number) => {
    const seq = ++cdpCheckSeqRef.current
    if (!cdpEnabled) {
      setCdpConnected(false)
      setCdpError('CDP is disabled on this server deployment.')
      return
    }
    setCdpChecking(true)
    setCdpConnected(null)
    setCdpError(null)
    try {
      const result = await agentApi.checkCdpPort(port)
      if (cdpCheckSeqRef.current !== seq) return
      setCdpConnected(result.connected)
      setCdpError(result.connected ? null : result.error || null)
    } catch {
      if (cdpCheckSeqRef.current !== seq) return
      setCdpConnected(false)
      setCdpError('Unable to check the CDP port.')
    } finally {
      if (cdpCheckSeqRef.current === seq) setCdpChecking(false)
    }
  }, [cdpEnabled])

  // Check only the explicitly selected direct Chrome connection.
  useEffect(() => {
    if (!cdpEnabled || browserMode !== 'cdp') {
      setCdpConnected(null)
      setCdpError(null)
      return
    }
    const timer = setTimeout(() => {
      checkCdpConnection(cdpPort)
    }, 500)
    return () => clearTimeout(timer)
  }, [browserMode, cdpEnabled, cdpPort, checkCdpConnection])

  useEffect(() => {
    if (hidden) return
    const handleChatToolCommand = (event: Event) => {
      const command = chatToolCommandFromEvent(event)
      if (command !== 'browser' || hideExtras || isProductSurface) return

      if (!activeTabId) {
        addToast('No active chat tab yet.', 'info')
        return
      }

      setShowCdpPopup(true)
      setWorkspaceMinimized(true)
    }

    window.addEventListener(CHAT_TOOL_COMMAND_EVENT, handleChatToolCommand)
    return () => window.removeEventListener(CHAT_TOOL_COMMAND_EVENT, handleChatToolCommand)
  }, [activeTabId, addToast, browserMode, hidden, hideExtras, isProductSurface, setBrowserMode, setWorkspaceMinimized])

  // Get preset info for multi-agent mode
  const { getActivePreset, activePresetIds } = usePresetApplication()

  const activeWorkflowWorkspacePath = useMemo(() => {
    if (selectedModeCategory !== 'workflow') return undefined
    const workflowPreset = getActivePreset('workflow') as { selectedFolder?: PlannerFile } | null
    if (workflowPreset?.selectedFolder?.filepath) return workflowPreset.selectedFolder.filepath
    if (!activePresetIds.workflow) return undefined
    return useWorkflowManifestStore.getState().getWorkflowById(activePresetIds.workflow)?.workspace_path
  }, [activePresetIds.workflow, getActivePreset, selectedModeCategory])

  const commandModeCategory = isWorkflowMode ? 'workflow' : selectedModeCategory
  const commandWorkflowPath = useWorkflowManifestStore(state => {
    const presetId = activeTab?.metadata?.presetQueryId || activeWorkflowPresetId
    return isWorkflowMode && presetId ? state.getWorkflowById(presetId)?.workspace_path : undefined
  }) || activeWorkflowWorkspacePath || workflowPhaseWorkspacePath || workspaceActiveFolder
  const canWriteCommandWorkflow = useCanWriteWorkflow(commandWorkflowPath?.replace(/\/+$/, ''))
  const useProductCommandCatalog = isProductProfile
  const customCommandWorkspacePath = agentProfileWorkspace || (isWorkflowMode ? commandWorkflowPath : undefined) || undefined

  // Get queued messages from tab config
  const queuedMessages = useMemo(() => tabConfig?.queuedMessages || [], [tabConfig?.queuedMessages])

  // State for steer message loading
  const [steeringIndex, setSteeringIndex] = useState<number | null>(null)

  const removeQueuedMessageAtIndex = useCallback((index: number) => {
    if (!activeTabId) return
    const current = useChatStore.getState().getTabConfig(activeTabId)
    if (!isChatIdentityCurrent(composerIdentityRef.current) || current?.isQueueProcessing || current?.queuedMessages?.[index] !== queuedMessages[index]) return
    const updated = (current?.queuedMessages || []).filter((_: string, i: number) => i !== index)
    // Retain unresolved/accepted receipts while any queue entries remain. A
    // local deletion must not mint a fresh ID for an already delivered entry.
    setTabConfig(activeTabId, { queuedMessages: updated, queuedSubmission: updated.length ? current?.queuedSubmission : undefined, queueError: undefined })
  }, [activeTabId, queuedMessages, setTabConfig])

  const handleSteerQueuedMessage = useCallback(async (index: number, msg: string) => {
    if (!(canShowSteer || showProductSteerAction) || !tabSessionId || !activeTabId || !isChatIdentityCurrent(composerIdentityRef.current) || useChatStore.getState().getTab(activeTabId)?.sessionId !== tabSessionId) return
    const identity = composerIdentityRef.current
    const owns = () => isChatIdentityCurrent(identity) && inputOwnerTabIdRef.current === activeTabId && useChatStore.getState().getTab(activeTabId)?.sessionId === tabSessionId
    setSteeringIndex(index)
    try {
      await sendQueuedChatMessage(activeTabId, index, msg,
        async (message, options) => (await onSubmit(message, options)) !== false)
    } finally {
      if (owns()) setSteeringIndex(null)
    }
  }, [activeTabId, canShowSteer, onSubmit, showProductSteerAction, tabSessionId])

  const queuedSteerHandler = (showProductSteerAction || canShowSteer) && tabSessionId
    ? handleSteerQueuedMessage
    : undefined

  const queuedDisplayItems = useMemo(() => {
    const items: Array<
      | { type: 'message'; index: number; msg: string }
      | { type: 'auto-group'; items: Array<{ index: number; msg: string }> }
    > = []
    let pendingAutoGroup: Array<{ index: number; msg: string }> = []

    queuedMessages.forEach((msg: string, index: number) => {
      if (isAutoNotificationMessage(msg)) {
        pendingAutoGroup.push({ index, msg })
        return
      }

      if (pendingAutoGroup.length > 0) {
        items.push({ type: 'auto-group', items: pendingAutoGroup })
        pendingAutoGroup = []
      }

      items.push({ type: 'message', index, msg })
    })

    if (pendingAutoGroup.length > 0) {
      items.push({ type: 'auto-group', items: pendingAutoGroup })
    }

    return items
  }, [queuedMessages])

  // Use tab-specific servers - memoize to prevent re-renders
  const manualSelectedServers = useMemo(() => tabConfig?.selectedServers || [], [tabConfig?.selectedServers])
  // Server operations (always update tab config AND sync to chat-specific MCP store)
  // This ensures new chat tabs inherit the user's manual server selection
  const onManualServerToggle = useCallback((server: string) => {
    if (activeTabId) {
      // Remove "NO_SERVERS" if it exists (when selecting a real server)
      const serversWithoutNoServers = manualSelectedServers.filter(s => s !== "NO_SERVERS")

      const isToggling = serversWithoutNoServers.includes(server)
      let newServers: string[]
      if (isToggling) {
        // Toggling off — just remove it
        newServers = serversWithoutNoServers.filter(s => s !== server)
      } else {
        newServers = [...serversWithoutNoServers, server]
      }

      setTabConfig(activeTabId, { selectedServers: newServers })
      // Sync to chat-specific MCP store so new chat tabs inherit this selection
      setChatSelectedServers(newServers)
    }
  }, [activeTabId, manualSelectedServers, setTabConfig, setChatSelectedServers])

  const onSelectAllServers = useCallback(() => {
    if (activeTabId) {
      const allServers = availableServers
      setTabConfig(activeTabId, { selectedServers: allServers })
      // Sync to chat-specific MCP store so new chat tabs inherit this selection
      setChatSelectedServers(allServers)
    }
  }, [activeTabId, availableServers, setTabConfig, setChatSelectedServers])

  const onClearAllServers = useCallback(() => {
    if (activeTabId) {
      setTabConfig(activeTabId, { selectedServers: ["NO_SERVERS"] })
      // Sync to chat-specific MCP store so new chat tabs inherit this selection
      setChatSelectedServers(["NO_SERVERS"])
    }
  }, [activeTabId, setTabConfig, setChatSelectedServers])

  // Use tab-specific skills - memoize to prevent re-renders
  const selectedSkills = useMemo(() => tabConfig?.selectedSkills || [], [tabConfig?.selectedSkills])
  const pendingCommand = tabConfig?.pendingCommand
  const inlineSkillName = tabConfig?.requestedSkillId ? tabConfig.inlineSkillName : undefined
  const requestedSkillId = inlineSkillName && skillArguments(inputText, inlineSkillName) === undefined
    ? undefined : tabConfig?.requestedSkillId

  // Skill operations (update tab config)
  const onSkillToggle = useCallback((skillFolderName: string) => {
    if (activeTabId) {
      const newSkills = selectedSkills.includes(skillFolderName)
        ? selectedSkills.filter(s => s !== skillFolderName)
        : [...selectedSkills, skillFolderName]
      setTabConfig(activeTabId, { selectedSkills: newSkills })
    }
  }, [activeTabId, selectedSkills, setTabConfig])

  const onSelectAllSkills = useCallback((allSkillNames: string[]) => {
    if (activeTabId) {
      setTabConfig(activeTabId, { selectedSkills: allSkillNames })
    }
  }, [activeTabId, setTabConfig])

  const onClearAllSkills = useCallback(() => {
    if (activeTabId) {
      setTabConfig(activeTabId, { selectedSkills: [] })
    }
  }, [activeTabId, setTabConfig])

  const {
    availableLLMs,
    getCurrentLLMOption,
  } = useLLMStore(useShallow(state => ({
    availableLLMs: state.availableLLMs,
    getCurrentLLMOption: state.getCurrentLLMOption,
  })))

  const scrollToFile = useWorkspaceStore(state => state.scrollToFile)
  const { showSkillImport, showMCPDetails, showMCPConfig, showModels, openDialog, closeDialog } = useCommandDialogStore(useShallow(state => ({
    showSkillImport: state.showSkillImport,
    showMCPDetails: state.showMCPDetails,
    showMCPConfig: state.showMCPConfig,
    showModels: state.showModels,
    openDialog: state.openDialog,
    closeDialog: state.closeDialog,
  })))

  // Computed values - get LLM option from tab config
  const primaryLLM = useMemo(() => {
    if (isWorkflowPhaseChat) {
      // Show the Builder model from workflow manifest (source of truth for backend).
      const builderLLM = manifestLLMConfig?.builder_llm ?? (() => {
        if (manifestLLMConfig?.mode !== 'provider_profile' || !manifestLLMConfig.provider) return null
        return providerManifest.find(provider => provider.id === manifestLLMConfig.provider)?.default_tier_models?.main ?? null
      })()
      if (builderLLM?.provider && builderLLM?.model_id) {
        const found = availableLLMs.find(llm =>
          llm.provider === builderLLM.provider && llm.model === builderLLM.model_id
        )
        if (found) return found
        return {
          provider: builderLLM.provider,
          model: builderLLM.model_id,
          label: `${builderLLM.provider} - ${builderLLM.model_id}`,
          description: 'Builder LLM'
        }
      }
      // Fallback to preset
      const preset = workflowPhasePreset
      const presetBuilderLLM = preset?.llmConfig?.builder_llm ?? (() => {
        const profileProvider = preset?.llmConfig?.mode === 'provider_profile' ? preset.llmConfig.provider : undefined
        return providerManifest.find(provider => provider.id === profileProvider)?.default_tier_models?.main ?? null
      })()
      if (presetBuilderLLM?.provider && presetBuilderLLM?.model_id) {
        const found = availableLLMs.find(llm =>
          llm.provider === presetBuilderLLM.provider && llm.model === presetBuilderLLM.model_id
        )
        if (found) return found
        return {
          provider: presetBuilderLLM.provider,
          model: presetBuilderLLM.model_id,
          label: `${presetBuilderLLM.provider} - ${presetBuilderLLM.model_id}`,
          description: 'Builder LLM'
        }
      }
    }

    const resolveOption = (provider: string, model: string, description: string): LLMOption => {
      const found = availableLLMs.find(llm =>
        llm.provider === provider && llm.model === model
      )
      if (found) return found
      return {
        provider: provider as LLMProvider,
        model,
        label: `${provider} - ${model}`,
        description
      }
    }

    if (isMultiAgentMode && multiAgentEffectiveLLMConfig?.provider && multiAgentEffectiveLLMConfig.model_id) {
      return resolveOption(
        multiAgentEffectiveLLMConfig.provider,
        multiAgentEffectiveLLMConfig.model_id,
        activeSessionRuntime?.provider ? 'Running multi-agent model' : 'Multi-agent main model'
      )
    }

    if (tabConfig?.llmConfig) {
      const config = tabConfig.llmConfig
      const foundLLM = availableLLMs.find(llm =>
        llm.provider === config.provider && llm.model === config.model_id
      )
      if (foundLLM) return foundLLM

      if (config.provider && config.model_id) {
        return {
          provider: config.provider,
          model: config.model_id,
          label: `${config.provider} - ${config.model_id}`,
          description: 'Selected model'
        }
      }
    }
    return getCurrentLLMOption()
  }, [
    tabConfig?.llmConfig,
    availableLLMs,
    getCurrentLLMOption,
    isWorkflowPhaseChat,
    isMultiAgentMode,
    multiAgentEffectiveLLMConfig?.model_id,
    multiAgentEffectiveLLMConfig?.provider,
    activeSessionRuntime?.provider,
    manifestLLMConfig,
    workflowPhasePreset,
    providerManifest,
    workflowPhaseWorkspacePath,
  ])

  // The main agent runs in a tmux pane only for coding-agent CLI providers
  // (claude-code, codex-cli, cursor-cli, pi-cli, ...). This drives whether
  // the "keyboard → terminal" toggle is offered. Derived from primaryLLM
  // (which always resolves) rather than effectiveProviderForSteer (which is
  // null until a model is explicitly chosen on the tab).
  const mainAgentIsTmuxCLI = useMemo(() => {
    const provider = primaryLLM?.provider || effectiveProviderForSteer || ''
    if (!provider) return false
    const entry = providerManifest.find(p => p.id === provider)
    return entry?.integration_kind === 'coding_agent' || FALLBACK_CODING_AGENT_PROVIDERS.has(provider)
  }, [primaryLLM?.provider, effectiveProviderForSteer, providerManifest])

  // The terminal snapshot carries the coding CLI's status details (never plan
  // limits: the chat's usage chip is the one place for those). Surface them next
  // to the model in the composer; the snapshot is also fetched whenever the live
  // terminal is offered, including product surfaces, where this chip stays hidden.
  const showChatInputStatusChip = !hideRuntimeStatus && !isProductSurface
  const { data: chatInputTerminalStatus } = useQuery({
    queryKey: ['chat-input-statusline', tabSessionId],
    queryFn: () => agentApi.listTerminals(tabSessionId!, 'none'),
    enabled: showChatInputStatusChip && mainAgentIsTmuxCLI && !!tabSessionId,
    staleTime: 1_000,
    retry: false,
  })
  const chatInputMainTerminal: TerminalSnapshot | undefined = useMemo(
    () => chatInputTerminalStatus?.terminals?.find(isMainAgentTerminal),
    [chatInputTerminalStatus?.terminals],
  )
  const chatInputStatusExtras = useMemo(() => {
    const rawExtras = chatInputMainTerminal?.status?.status_meta?.status_extras
    return Array.isArray(rawExtras)
      ? rawExtras.filter((value): value is string => typeof value === 'string' && value.trim() !== '')
      : []
  }, [chatInputMainTerminal])
  const chatInputStatusLine = showChatInputStatusChip ? chatInputStatusExtras.join(' · ') : ''

  const mainAgentRuntimeLLM = useMemo(() => {
    // Match resolveLockedLLM, including the product-profile binding exception.
    // A manifest-backed Builder selection wins over a retained session's
    // cached runtime. This is shared by Work projects and AgentWorks workflow
    // Builder chats; ordinary chats continue to report their attached runtime.
    const configuredSelectionIsAuthoritative = (
      isProductProfile && Boolean(activeTab?.metadata?.agentProfileEngine && activeTab.metadata.agentProfileModelID)
    ) || (
      isWorkflowPhaseChat
      && Boolean(primaryLLM?.provider && primaryLLM.model)
      && Boolean(manifestLLMConfig || workflowPhasePreset?.llmConfig)
    )
    const statusChoice = runtimeStatusLLMChoice(
      { provider: primaryLLM?.provider, model_id: primaryLLM?.model },
      {
        provider: activeSession?.runtime?.provider,
        model_id: activeSession?.runtime?.model_id,
      },
      configuredSelectionIsAuthoritative,
    )
    return effectiveLLMUnderLock(
      statusChoice,
      llmConfigLocked,
      publishedLLMs,
      llmConfigSource,
    )
  }, [
    activeSession?.runtime?.model_id,
    activeSession?.runtime?.provider,
    activeTab?.metadata?.agentProfileEngine,
    activeTab?.metadata?.agentProfileModelID,
    isProductProfile,
    isWorkflowPhaseChat,
    manifestLLMConfig,
    primaryLLM?.model,
    primaryLLM?.provider,
    workflowPhasePreset?.llmConfig,
    llmConfigLocked,
    publishedLLMs,
    llmConfigSource,
  ])

  const isGoalBuilderChat = isWorkflowPhaseChat
  const goalModelLabel = mainAgentRuntimeLLM
    ? composerModelLabel(getModelDisplayName({ provider: mainAgentRuntimeLLM.provider, modelId: mainAgentRuntimeLLM.model_id, savedLLMs: publishedLLMs, availableLLMs }), mainAgentRuntimeLLM.provider)
    : null
  const crewModelLabel = activeTab?.metadata?.agentProfileChatModelLabel
    ? composerModelLabel(activeTab.metadata.agentProfileChatModelLabel, mainAgentRuntimeLLM?.provider || activeTab.metadata.agentProfileChatProvider)
    : null
  // Preset folder selection
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const durableQueueRef = useRef<DurableChatQueueHandle>(null)
  const restoreQueuedDraft = useCallback((content: string, attachments: string[] = [], restoredSkillId?: string) => {
    if (!activeTabId || !isChatIdentityCurrent(composerIdentityRef.current)) return
    const store = useChatStore.getState()
    const tab = store.getTab(activeTabId)
    if (tab?.sessionId !== tabSessionId) return
    // Preserve typing or a tab change that happened while cancellation waited
    // for the server. Only the original chat receives the withdrawn message.
    const visible = store.activeTabId === activeTabId && composerMountedRef.current
    const draft = visible ? latestInputTextRef.current : tab.config.inputText || ''
    const text = draft.trim() ? `${content}\n\n${draft}` : content
    if (syncToStoreTimeoutRef.current) {
      clearTimeout(syncToStoreTimeoutRef.current)
      syncToStoreTimeoutRef.current = null
      pendingDebouncedDraftRef.current = null
    }
    const fileContext = [...(tab.config.fileContext || [])]
    for (const path of attachments) {
      if (!fileContext.some(file => file.path === path)) fileContext.push({ path, name: attachmentDisplayName(path), type: 'file' })
    }
    store.setTabConfig(activeTabId, { inputText: text, fileContext, requestedSkillId: restoredSkillId, inlineSkillName: undefined })
    if (visible) {
      latestInputTextRef.current = text
      setLocalInputText(text)
      requestAnimationFrame(() => {
        if (useChatStore.getState().activeTabId !== activeTabId) return
        textareaRef.current?.focus()
        textareaRef.current?.setSelectionRange(text.length, text.length)
      })
    }
  }, [activeTabId, tabSessionId])

  const terminalComposerId = React.useId()
  // A pane that pre-fills the composer (e.g. Ask in chat on a decision) asks
  // it to take focus with the caret at the end, ready for the user's words.
  useEffect(() => {
    const focusComposer = () => {
      const textarea = textareaRef.current
      // Several tabs' composers can be mounted; only the visible one takes it.
      if (!textarea || textarea.offsetParent === null) return
      textarea.focus()
      const end = textarea.value.length
      textarea.setSelectionRange(end, end)
    }
    window.addEventListener(CHAT_FOCUS_COMPOSER_EVENT, focusComposer)
    return () => window.removeEventListener(CHAT_FOCUS_COMPOSER_EVENT, focusComposer)
  }, [])

  const writeComposerTextRef = useRef(writeComposerText)
  writeComposerTextRef.current = writeComposerText

  // Quote part of a reply (ReplyQuote): added below what is typed right now.
  useEffect(() => {
    if (hidden) return
    const insertQuote = (event: Event) => {
      const detail = (event as CustomEvent<InsertQuoteDetail>).detail
      if (!detail || detail.handled || detail.tabId !== activeTabId) return
      detail.handled = true
      const text = withInsert(latestInputTextRef.current, detail)
      writeComposerTextRef.current(text)
      window.requestAnimationFrame(() => {
        const textarea = textareaRef.current
        if (!textarea) return
        textarea.focus()
        textarea.setSelectionRange(text.length, text.length)
      })
    }
    window.addEventListener(CHAT_INSERT_QUOTE_EVENT, insertQuote)
    return () => window.removeEventListener(CHAT_INSERT_QUOTE_EVENT, insertQuote)
  }, [activeTabId, hidden])

  const fileUploadInputRef = useRef<HTMLInputElement>(null)
  const imageUploadInputRef = useRef<HTMLInputElement>(null)

  const uploadFilesToChatRef = useRef<(files: File[]) => Promise<void>>(async () => {})

  // File selection dialog state
  const [showFileDialog, setShowFileDialog] = useState(false)
  const [fileDialogPosition, setFileDialogPosition] = useState({ top: 0, left: 0 })
  const [fileSearchQuery, setFileSearchQuery] = useState('')
  // Extra files for @ dialog (Chats/ — loaded on demand so workflow-scoped trees still show them)
  const [extraAtFiles, setExtraAtFiles] = useState<PlannerFile[]>([])
  // Product-profile chats (Crew, …) list their own project for @, with
  // project-relative paths: the agent's cwd is the project root.
  const [profileAtFiles, setProfileAtFiles] = useState<PlannerFile[] | null>(null)
  const profileAtRoot = isProductProfile ? (agentProfileWorkspace || '').trim() : ''
  const profileAtFilesRoot = isProductProfile ? (agentProfileFilesPath || agentProfileWorkspace || '').trim() : ''

  // Command selection dialog state
  const showSkillsInSlashMenu = useShowSkillsInSlashMenu()
  const [skillsOnly, setSkillsOnly] = useState(false)
  const [showCommandDialog, setShowCommandDialog] = useState(false)
  const [commandDialogPosition, setCommandDialogPosition] = useState({ bottom: 0, left: 0 })
  const [commandSearchQuery, setCommandSearchQuery] = useState('')
  const composerTriggerRef = useRef<ComposerTrigger | null>(null)
  const commandPaletteRef = useRef<{ text: string; start: number; end: number } | null>(null)
  const dismissedTriggerRef = useRef<string | null>(null)
  const composingRef = useRef(false)
  const [activeComposerOption, setActiveComposerOption] = useState<string | undefined>()
  const commandListId = `commands-${activeTabId}`
  const fileListId = `files-${activeTabId}`

  // Command editor dialog state
  const [showCommandEditor, setShowCommandEditor] = useState(false)
  const [editingUserCommand, setEditingUserCommand] = useState<{ folder_name: string; frontmatter: { name: string; description: string; icon?: string; modes?: string[] }; content: string } | null>(null)

  // Inline reference picker (# trigger). The composer keeps focus.
  const [showCrewReferences, setShowCrewReferences] = useState(false)
  const [crewReferencesPosition, setCrewReferencesPosition] = useState({ bottom: 0, left: 0 })
  const [crewReferenceSearch, setCrewReferenceSearch] = useState('')
  const crewReferencePickerRef = useRef<CrewReferencePickerHandle>(null)
  // Keep the global `#` project + agent directory cache warm continuously in the background
  // even while the `#` picker popup is closed, so pressing `#` is always instant.
  useWarmCrewReferences(onlineProject?.id || agentProfileProjectId)
  const [activeReferenceOption, setActiveReferenceOption] = useState<string>()
  const referenceListId = `references-${activeTabId}`

  // ! skill inline popup state
  const [showSkillPopup, setShowSkillPopup] = useState(false)
  const [showNativeSkillPicker, setShowNativeSkillPicker] = useState(false)
  useEffect(() => { setShowNativeSkillPicker(false) }, [activeTabId])
  const skillPrefix = inputText.trimStart().startsWith('$') ? '$' : '/'
  const typedShortcut = !pendingCommand && agentProfileId === 'work' && !slashCommands && tabSessionId && customCommandWorkspacePath
    ? slashToken(inputText) : undefined
  const nativeSkillCatalog = useNativeSkillCatalog(customCommandWorkspacePath, tabSessionId || undefined, effectiveProviderForSteer || undefined,
    activeTab?.metadata?.agentProfileId === 'work' && !slashCommands && (!!typedShortcut || showNativeSkillPicker || Boolean(requestedSkillId) || (showCommandDialog && (skillsOnly || showSkillsInSlashMenu))))
  const requestedSkill = nativeSkillCatalog.catalog.skills.find(skill => skill.id === requestedSkillId)
  const insertSkill = useCallback((skill: { id: string; name: string }, text: string, prefix: '/' | '$' = '/') => {
    const draft = skillDraft(skill, text, inlineSkillName, prefix)
    recordChatSubmissionTelemetry('send_decision', tabSessionId || 'pending:' + activeTabId, randomUUID(), {
      tabId: activeTabId || undefined, deliveryStatus: 'skill_selected', transport: 'draft',
      deliverySource: skillDiagnostic(skill.name, prefix === '$' ? 'dollar' : 'slash', skillArguments(draft.inputText, skill.name) ?? ''),
    })
    writeComposerText(draft.inputText, { ...draft, pendingCommand: undefined })
    requestAnimationFrame(() => {
      if (inputOwnerTabIdRef.current !== activeTabId || latestInputTextRef.current !== draft.inputText) return
      textareaRef.current?.focus()
      textareaRef.current?.setSelectionRange(draft.inputText.length, draft.inputText.length)
    })
  }, [activeTabId, inlineSkillName, writeComposerText, tabSessionId])

  const shortcut = requestedSkill ? requestedSkill.shortcut : typedShortcut
  const shortcutRows = nativeSkillCatalog.catalog.shortcuts
  const shortcutRow = shortcut && shortcutRows && Object.hasOwn(shortcutRows, shortcut)
    ? skillShortcutRow(shortcutRows[shortcut], shortcut, skillPrefix) : undefined
  const shortcutKey = JSON.stringify([activeTabId, nativeSkillCatalog.scope, shortcut, skillPrefix])
  const [openShortcut, setOpenShortcut] = useState('')
  const [builtinChoice, setBuiltinChoice] = useState('')
  const [savingShortcut, setSavingShortcut] = useState(false)
  useEffect(() => { setOpenShortcut(''); setBuiltinChoice('') }, [shortcutKey])
  const builtinID = 'agentworks.' + shortcut
  const selectedShortcut = requestedSkillId || (builtinChoice === shortcutKey ? builtinID : shortcutRow?.selected)
  const chosen = shortcutRow?.choices.find(choice => choice.id === selectedShortcut)
  const choosingShortcut = Boolean(shortcutRow && (!chosen || openShortcut === shortcutKey))
  const needsCatalog = !!typedShortcut && !requestedSkillId && (skillPrefix === '$' || needsShortcutCatalog(typedShortcut, findCommandAnyMode(typedShortcut)?.source))
  // Standalone skills don't have a plugin shortcut row. Match an exact typed
  // name only, never displacing an existing slash command.
  const exactSkill = typedShortcut && !shortcutRow && !requestedSkillId &&
    (skillPrefix === '$' || !findCommandAnyMode(typedShortcut))
    ? nativeSkillCatalog.catalog.skills.find(skill => !skill.shortcut && skill.name === typedShortcut) : undefined
  const shortcutError = needsCatalog && (nativeSkillCatalog.error || nativeSkillCatalog.catalog.shortcut_error)
  const checkingShortcut = needsCatalog && !nativeSkillCatalog.ready
  const shortcutBlocked = Boolean(exactSkill || checkingShortcut || shortcutError || choosingShortcut || savingShortcut ||
    (chosen && chosen.id !== builtinID && !requestedSkillId) || (requestedSkillId && !requestedSkill && inlineSkillName))

  // Bind the exact opaque selector to the draft, never re-resolve a selection by name on send.
  const chooseShortcut = (id: string, remember: boolean) => {
    if (!shortcut || !activeTabId || inputOwnerTabIdRef.current !== activeTabId) return
    if (id) {
      const args = skillArguments(latestInputTextRef.current, inlineSkillName || shortcut)
      if (args === undefined) return
      if (id === builtinID) {
        setBuiltinChoice(shortcutKey)
        writeComposerText('/' + shortcut + ' ' + args, { requestedSkillId: undefined, inlineSkillName: undefined })
      } else {
        const skill = nativeSkillCatalog.catalog.skills.find(item => item.id === id)
        if (!skill) return
        setBuiltinChoice('')
        const draft = skillDraft({ id, name: shortcut }, args, undefined, skillPrefix)
        writeComposerText(draft.inputText, draft)
      }
      setOpenShortcut('')
      textareaRef.current?.focus()
    } else {
      setOpenShortcut(shortcutKey)
    }
    if (remember) {
      setSavingShortcut(true)
      void nativeSkillCatalog.saveShortcut(shortcut, id)
        .catch(() => addToast('Could not save the shortcut. Refresh your commands and try again.', 'error'))
        .finally(() => setSavingShortcut(false))
    }
  }
  useEffect(() => {
    const selection = chosen ?? exactSkill
    if (requestedSkillId || !typedShortcut || !selection || selection.id === builtinID || choosingShortcut || shortcutError) return
    if (inputOwnerTabIdRef.current !== activeTabId || latestInputTextRef.current !== inputText) return
    writeComposerText(inputText, typedSkillDraft(inputText, typedShortcut, selection.id))
  }, [activeTabId, builtinID, chosen, exactSkill, shortcutError, choosingShortcut, inputText, writeComposerText, requestedSkillId, typedShortcut])

  // Queued edits and pre-inline drafts carry the ID and arguments separately.
  useEffect(() => {
    if (requestedSkill && !inlineSkillName && inputOwnerTabIdRef.current === activeTabId) {
      insertSkill(requestedSkill, latestInputTextRef.current)
    }
  }, [activeTabId, inlineSkillName, insertSkill, requestedSkill])

  const nativeSkillCommands = useMemo<CommandDefinition[]>(() => {
    if (activeTab?.metadata?.agentProfileId !== 'work' || slashCommands) return []
    const suggestions = skillSuggestions(showCommandDialog ? nativeSkillCatalog.catalog.skills : [], commandSearchQuery, skillsOnly ? '$' : '/', showSkillsInSlashMenu)
    if (!suggestions) return []
    const matches: CommandDefinition[] = suggestions.map(skill => ({
      command: '__native_skill:' + skill.id, label: (skillsOnly ? '$' : '/') + (skill.shortcut || skill.name), description: skill.description,
      skillGroup: skill.group, icon: <Wand2 size={16} />, source: 'builtin', execute: () => {},
    }))
    if (skillsOnly) return matches
    return [...matches, { command: '__skills__', label: 'Skills…', description: 'Browse and refresh skills', icon: <Wand2 size={16} />, source: 'builtin', execute: () => {} }]
  }, [activeTab?.metadata?.agentProfileId, slashCommands, skillsOnly, showSkillsInSlashMenu, showCommandDialog, commandSearchQuery, nativeSkillCatalog.catalog.skills])
  const [skillPopupPosition, setSkillPopupPosition] = useState({ bottom: 0, left: 0 })
  const [skillPopupSearchQuery, setSkillPopupSearchQuery] = useState('')
  const [exclamationPosition, setExclamationPosition] = useState(-1)

  // $ server inline popup state
  const [showServerPopup, setShowServerPopup] = useState(false)
  const [serverPopupPosition, setServerPopupPosition] = useState({ bottom: 0, left: 0 })
  const [serverPopupSearchQuery, setServerPopupSearchQuery] = useState('')
  const [dollarPosition, setDollarPosition] = useState(-1)

  // Lazy-loaded data for inline popups
  const [allSkills, setAllSkills] = useState<Skill[]>([])
  const [skillsLoading, setSkillsLoading] = useState(false)

  // Auto-resize textarea based on content
  const lastResizedRef = useRef<{ text: string; product: boolean } | null>(null)
  const textareaWidthRef = useRef(0)
  const typingResizePerfRef = useRef({ skipped: 0, measured: 0 })
  const flushTypingResizePerfLog = useCallback(() => {
    const { skipped, measured } = typingResizePerfRef.current
    if (skipped + measured < 10) return
    typingResizePerfRef.current = { skipped: 0, measured: 0 }
    console.info(`[CHAT_INPUT_PERF] event=typing_resize_summary skipped=${skipped} measured=${measured}`)
  }, [])
  useEffect(() => {
    return () => {
      flushTypingResizePerfLog()
    }
  }, [activeTabId, flushTypingResizePerfLog])
  const adjustTextareaHeight = useCallback((options?: { allowShrink?: boolean }) => {
    if (textareaRef.current) resizeChatComposerTextarea(textareaRef.current, isProductSurface, options)
  }, [isProductSurface])

  // Preset draft sync belongs only to interactive product composers.
  // Read-only workflow/bot observers must never publish composer updates.
  // Only a real change of the selected preset touches the draft; store refreshes never wipe typing (PLAT-746-296).
  const appliedPresetRef = useRef<AppliedPreset | null>(null)
  useEffect(() => {
    if (!isMultiAgentMode || isViewOnly || !activeTabId) return
    const currentInput = useChatStore.getState().chatTabs[activeTabId]?.config?.inputText || ''
    const activePresetId = activePresetIds['multi-agent'] || ''
    const preset = activePresetId ? getActivePreset('multi-agent') : undefined
    const change = presetDraftChange(appliedPresetRef.current, activeTabId, activePresetId, activePresetId ? (preset ? preset.query || '' : undefined) : '', currentInput)
    appliedPresetRef.current = change.applied
    if (change.inputText !== undefined) setTabConfig(activeTabId, { inputText: change.inputText })
  }, [activePresetIds, getActivePreset, activeTabId, setTabConfig, isMultiAgentMode, isViewOnly])

  // Handle auto-run from tab config
  useEffect(() => {
    // Check if autoRun is enabled and we have input text and a session
    if (tabConfig?.autoRun && inputText?.trim() && tabSessionId && !isStreaming) {
      // 1. First disable autoRun to prevent loops
      // 2. Clear input text as we're submitting it
      if (activeTabId) {
        setTabConfig(activeTabId, { autoRun: false, inputText: '' })
      }

      // 3. Submit the query
      onSubmit(inputText)
    }
  }, [tabConfig?.autoRun, inputText, tabSessionId, isStreaming, activeTabId, setTabConfig, onSubmit])

  // Set initial height and auto-resize textarea before paint when inputText changes programmatically.
  // Keystrokes already resize synchronously in handleTextChange; skipping duplicates avoids a
  // second post-paint reflow on every character (#7023).
  useLayoutEffect(() => {
    if (lastResizedRef.current?.text === inputText && lastResizedRef.current.product === isProductSurface) return
    lastResizedRef.current = { text: inputText, product: isProductSurface }
    const textareaEl = textareaRef.current
    if (textareaEl) {
      if (!inputText || inputText.trim() === '' || canSkipSingleLineResize(textareaEl, inputText, isProductSurface, textareaWidthRef.current)) {
        textareaEl.style.height = isProductSurface ? '32px' : '36px'
      } else {
        adjustTextareaHeight()
      }
    }
  }, [inputText, adjustTextareaHeight, isProductSurface])

  // The height above follows the text, but a box measured while hidden (another tab open) or at another width keeps a
  // wrong height: back on the tab, a long draft showed cut to one line. Fit again whenever its width changes, which
  // includes becoming visible; height changes are ignored so fitting never feeds itself.
  useEffect(() => {
    const textarea = textareaRef.current
    if (!textarea || typeof ResizeObserver === 'undefined') return
    let width = textarea.clientWidth
    textareaWidthRef.current = width
    const observer = new ResizeObserver((entries) => {
      const entryWidth = entries[0]?.contentRect?.width
      const nextWidth = typeof entryWidth === 'number' && entryWidth > 0 ? Math.round(entryWidth) : textarea.clientWidth
      if (nextWidth === width) return
      width = nextWidth
      textareaWidthRef.current = nextWidth
      if (width > 0 && textarea.value.trim()) adjustTextareaHeight()
    })
    observer.observe(textarea)
    return () => observer.disconnect()
  }, [adjustTextareaHeight, isViewOnly, hidden])

  // Fetch Chats/ on demand when @ dialog opens (these may not be in the
  // workspace tree when it's scoped to a workflow folder).
  // The API returns the CONTENTS of a folder, so we wrap them in synthetic folder entries.
  useEffect(() => {
    if (!showFileDialog || !profileAtRoot) {
      if (!profileAtRoot) setProfileAtFiles(null)
      return
    }
    let cancelled = false
    // A shared Crew (another owner's project) is refused by the raw workspace
    // listing; the mediated shared-project endpoint serves it instead.
    const fallback = agentProfileId === 'work' && agentProfileProjectId && profileAtRoot.startsWith('_users/')
      ? sharedCrewFileClient(agentProfileProjectId, profileAtRoot)
      : null
    const macFiles = loadProfileAtFiles(profileAtFilesRoot || profileAtRoot, proxyCrewFileClient, fallback, profileAtRoot)
    // An online agent's tab lists its server project's files first (where the agent works), then this Mac project's
    // under "This Mac", which are copied to the server when picked (#4504).
    const files = onlineProject?.id
      ? Promise.all([
        loadProfileAtFiles(ONLINE_TAB_SERVER_ROOT, sharedCrewFileClient(onlineProject.id, ONLINE_TAB_SERVER_ROOT)).catch(() => [] as PlannerFile[]),
        macFiles.catch(() => [] as PlannerFile[]),
      ]).then(([server, mac]) => {
        const under = (entries: PlannerFile[]): PlannerFile[] => entries.map(entry => ({ ...entry, filepath: `${ONLINE_TAB_MAC_FOLDER}/${entry.filepath}`, ...(entry.children ? { children: under(entry.children) } : {}) }))
        // An online project's agent on this Mac or a machine: this project's own files are online, not on this Mac.
        return mac.length && !remoteProjectConnection(agentProfileProjectId) ? [...server, { filepath: ONLINE_TAB_MAC_FOLDER, type: 'folder' as const, children: under(mac) }] : server
      })
      : macFiles
    files
      .then(files => { if (!cancelled) setProfileAtFiles(files) })
      .catch(() => { if (!cancelled) setProfileAtFiles([]) })
    return () => { cancelled = true }
  }, [showFileDialog, profileAtRoot, profileAtFilesRoot, agentProfileId, agentProfileProjectId, onlineProject?.id])

  useEffect(() => {
    if (!showFileDialog || profileAtRoot) return
    let cancelled = false
    const fetchExtraFolders = async () => {
      try {
        const chats = await agentApi.getPlannerFiles('Chats', -1, 2).catch(() => null)
        if (cancelled) return
        const extra: PlannerFile[] = []
        if (chats?.success && chats.data?.length) {
          extra.push({ filepath: 'Chats', content: '', last_modified: '', type: 'folder', children: chats.data })
        }
        setExtraAtFiles(extra)
      } catch {
        // Silently ignore
      }
    }
    fetchExtraFolders()
    return () => { cancelled = true }
  }, [showFileDialog, profileAtRoot])

  // Lazy-load skills when ! popup opens (always re-fetch to pick up new skills)
  useEffect(() => {
    if (!showSkillPopup) return
    let cancelled = false
    setSkillsLoading(true)
    skillsApi.listSkills(customCommandWorkspacePath || 'Chats')
      .then(res => {
        if (cancelled) return
        const raw = res.skills || []
        const seen = new Set<string>()
        const unique = raw.filter((s: { file_path?: string; folder_name: string }) => {
          if (seen.has(s.folder_name)) return false
          seen.add(s.folder_name)
          return true
        })
        setAllSkills(unique)
      })
      .catch((err: unknown) => { if (!cancelled) console.error(DBG + ' skills load error:', err) })
      .finally(() => { if (!cancelled) setSkillsLoading(false) })
    return () => { cancelled = true }
  }, [showSkillPopup, customCommandWorkspacePath])

  const queryToSubmit = inputText
  const skillHelpId = React.useId()
  const skillHint = requestedSkillId && inlineSkillName && !isViewOnly && !pendingNativeChoice && !typedAnswer &&
    skillArguments(inputText, inlineSkillName)?.trim() === ''
    ? `Type what you want ${inlineSkillName} to do, then press Enter.`
    : undefined
  const [skillReminder, setSkillReminder] = useState(false)
  useEffect(() => { setSkillReminder(false) }, [activeTabId, requestedSkillId, skillHint])

  const currentUploadBatch = pendingUploadBatchesRef.current.get(uploadStateKey) ?? null
  const pendingComposerAttachments = uploadingFiles?.tabId === activeTabId && uploadingFiles.canSend && !currentUploadBatch?.submitted
    ? currentUploadBatch?.pending ?? [] : []
  const hasComposerContent = hasChatSubmissionContent(queryToSubmit, chatFileContext, pendingComposerAttachments, requestedSkillId)

  const canBootstrapMultiAgentTab = isMultiAgentMode
  // Workflow builder tabs are intentionally created before their backend session.
  // ChatArea assigns the session id on first submit, so the input must not block
  // empty builder tabs just because reports/session rehydration are still loading.
  const canBootstrapWorkflowPhaseTab = isWorkflowMode && isWorkflowPhaseChat && !!activeTab && !isViewOnly
  const hasSubmitTarget = Boolean(tabSessionId || canBootstrapMultiAgentTab || canBootstrapWorkflowPhaseTab)
  const canSubmitImmediately = useMemo(() => {
    return Boolean(hasComposerContent && !isStreaming && hasSubmitTarget)
  }, [hasComposerContent, isStreaming, hasSubmitTarget])

  // tmux-transport coding CLIs keep a persistent session, so input should go to
  // the backend immediately rather than the local queue. Workflow chat tabs also
  // go straight to the backend when they already have a session: the backend owns
  // whether to inject into an attached CLI, resume native history, or start a new
  // turn. The local queue is only useful for non-workflow API chat providers.
  const routeLiveInputToCLI = useMemo(
    () => shouldRouteChatInputToLiveTransport({
      hasSession: Boolean(tabSessionId),
      isCodingAgentProvider: mainAgentIsTmuxCLI,
      isWorkflowMode,
      usesStructuredTransport: currentChatUsesStructuredTransport,
    }),
    [currentChatUsesStructuredTransport, isWorkflowMode, mainAgentIsTmuxCLI, tabSessionId]
  )

  // Deliver queued HUMAN messages into a turn that is already running, using
  // the same two routes typed text uses. Messages reach the queue from outside
  // this input box — "ask in chat" on a pending decision is the case that
  // surfaced this — and used to sit there until the turn ended. On a coding CLI
  // there was not even a steer button to force them through, since canShowSteer
  // is false for those providers.
  //
  // Auto-notifications are left queued on purpose; they wait for idle.
  useEffect(() => {
    if (!activeTabId || tabConfig?.isQueueProcessing || tabConfig?.queueError) return
    if (!isChatIdentityCurrent(composerIdentityRef.current) ||
        useChatStore.getState().getTab(activeTabId)?.sessionId !== tabSessionId) return
    const { human } = splitQueuedMessages(queuedMessages, AUTO_NOTIFICATION_PREFIX)
    if (human.length === 0) return

    const route = routeForQueuedMessage({
      isStreaming,
      hasSession: Boolean(tabSessionId),
      canUseLiveQuery: routeLiveInputToCLI,
      canSteer,
    })
    if (route === 'wait') return
    const index = queuedMessages.findIndex(message => message === human[0])
    // Report buttons and decision questions share the idle worker's receipt
    // and lock. Every message uses /api/query; the backend alone decides
    // whether to steer the active provider, queue the next turn, or start one.
    void sendQueuedChatMessage(activeTabId, index, human[0],
      async (message, options) => (await onSubmit(message, options)) !== false)
  }, [
    activeTabId,
    canSteer,
    handleSteerQueuedMessage,
    isStreaming,
    onSubmit,
    queuedMessages,
    routeLiveInputToCLI,
    tabConfig?.isQueueProcessing,
    tabConfig?.queueError,
    tabSessionId,
  ])

  // Guard: prevent form submit from firing when Stop button click causes a button swap
  // (React re-renders Stop→Send mid-click, causing the browser to dispatch submit on the new button)

  const clearInputState = useCallback((clearFiles = false) => {
    dismissedTriggerRef.current = null
    latestInputTextRef.current = ''
    setLocalInputText('')
    markLiveChatDraftEdited(activeTabId)
    if (syncToStoreTimeoutRef.current) {
      clearTimeout(syncToStoreTimeoutRef.current)
      syncToStoreTimeoutRef.current = null
      pendingDebouncedDraftRef.current = null
    }
    if (activeTabId) {
      setTabConfig(activeTabId, { inputText: '', pendingCommand: undefined, requestedSkillId: undefined, inlineSkillName: undefined, ...(clearFiles ? { fileContext: [] } : {}) })
    }
  }, [activeTabId, setTabConfig])

  // Route a control/navigation key to the coding-agent tmux pane. Terminal
  // process liveness is authoritative on the backend: an interactive CLI can
  // remain usable after its current agent turn has stopped streaming.
  const escSentinelRef = useRef(false)
  const sendLiveCodingAgentControlKey = useCallback(async (key: string, options?: { showToast?: boolean }): Promise<boolean> => {
    if (!supportsLiveCodingAgentInput || !tabSessionId) return false
    if (key === 'Escape') {
      if (escSentinelRef.current) return true // debounce rapid double-presses
      escSentinelRef.current = true
      setTimeout(() => { escSentinelRef.current = false }, 250)
    }
    try {
      await agentApi.sendControlKey(tabSessionId, key)
      if (options?.showToast ?? key === 'Escape') {
        addToast(`Sent ${key} to ${formatLiveInputProviderLabel(effectiveProviderForSteer, primaryLLM?.model)} — Stop button ends the session`, 'info')
      }
      return true
    } catch (err) {
      const status = getHttpErrorStatus(err)
      if (isLiveCodingSessionGoneStatus(status)) {
        if (activeTabId) {
          const chatStore = useChatStore.getState()
          chatStore.setTabCanSteer(activeTabId, false)
        }
      }
      return false
    }
  }, [activeTabId, addToast, effectiveProviderForSteer, primaryLLM?.model, supportsLiveCodingAgentInput, tabSessionId])

  const ensureMultiAgentTabReady = useCallback(async (): Promise<boolean> => {
    if (!isMultiAgentMode) return false

    const chatStore = useChatStore.getState()
    const currentActiveTab = chatStore.activeTabId ? chatStore.chatTabs[chatStore.activeTabId] : null
    if (
      currentActiveTab?.metadata?.mode === 'multi-agent' &&
      !!currentActiveTab.metadata?.agentProfileId
    ) {
      return true
    }
    return false
  }, [isMultiAgentMode])

  // Text uses the textarea's normal plain-text paste, including Markdown.
  // Only clipboard images need interception for the existing upload flow.
  const handlePaste = useCallback((e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const pastedImageFiles = getClipboardImageFiles(e.clipboardData)
    if (pastedImageFiles.length > 0) {
      e.preventDefault()
      void uploadFilesToChatRef.current(pastedImageFiles)
    }
  }, [])

  const anyPickerActiveRef = useRef(false)
  anyPickerActiveRef.current = Boolean(
    showFileDialog ||
    showCommandDialog ||
    skillsOnly ||
    showCrewReferences ||
    showSkillPopup ||
    showServerPopup ||
    activeComposerOption !== undefined ||
    composerTriggerRef.current !== null ||
    commandPaletteRef.current !== null,
  )

  const closeComposerPickers = useCallback(() => {
    const trigger = composerTriggerRef.current
    commandPaletteRef.current = null
    dismissedTriggerRef.current = trigger ? JSON.stringify(trigger) : null
    composerTriggerRef.current = null
    setShowFileDialog(false)
    setShowCommandDialog(false)
    setSkillsOnly(false)
    setShowCrewReferences(false)
    setShowSkillPopup(false)
    setShowServerPopup(false)
    setActiveComposerOption(undefined)
  }, [])

  useLayoutEffect(() => {
    dismissedTriggerRef.current = null
    setIsDraggingFiles(prev => (prev ? false : prev))
    setSteeringIndex(prev => (prev !== null ? null : prev))
    setLimitPickOpen(prev => (prev ? false : prev))
    setShowCdpPopup(prev => (prev ? false : prev))
    setShowNativeSkillPicker(prev => (prev ? false : prev))
    setShowCommandEditor(prev => (prev ? false : prev))
    if (!anyPickerActiveRef.current) return
    closeComposerPickers()
  }, [activeTabId, closeComposerPickers])

  const updateComposerPicker = useCallback((textarea: HTMLTextAreaElement) => {
    // A key can send or replace the draft before React commits the textarea.
    // Ignore selection events on that old value so they cannot reopen its picker.
    if (textarea.value !== latestInputTextRef.current) return
    const palette = commandPaletteRef.current
    if (palette && palette.text === textarea.value && palette.start === textarea.selectionStart && palette.end === textarea.selectionEnd) return
    commandPaletteRef.current = null
    let trigger = composingRef.current ? null : getComposerTrigger(textarea.value, textarea.selectionStart, textarea.selectionEnd)
    // Paths and dollar amounts in the command's arguments are text, not another command.
    if (pendingCommand && (trigger?.kind === '/' || trigger?.kind === '$')) trigger = null
    const workDollar = trigger?.kind === '$' && agentProfileId === 'work'
    if (workDollar && trigger && !isDollarSkillQuery(textarea.value.slice(trigger.start + 1, trigger.end))) trigger = null
    // A typed exact match may still be the prefix of a longer suggestion.
    if ((trigger?.kind === '/' || workDollar) && trigger && trigger.end < textarea.value.length &&
        trigger.start === textarea.value.length - textarea.value.trimStart().length &&
        inlineSkillName && skillArguments(textarea.value, inlineSkillName) !== undefined) trigger = null
    if (isWorkflowPhaseChat && (trigger?.kind === '!' || trigger?.kind === '$')) trigger = null
    // Profile products configure MCP servers and skills in their right-side
    // Setup panels. Their slash menu is likewise manifest-owned: a product
    // with no product.yaml commands must not fall through to legacy globals.
    if (slashCommands && (trigger?.kind === '!' || trigger?.kind === '$')) trigger = null
    if (isProductProfile && (trigger?.kind === '!' || (trigger?.kind === '$' && !workDollar) || (trigger?.kind === '/' && !productCommandsAvailable))) trigger = null
    if (trigger && isDismissedComposerTrigger(trigger, dismissedTriggerRef.current)) trigger = null
    else dismissedTriggerRef.current = null
    if (!trigger) {
      if (!anyPickerActiveRef.current) return
      composerTriggerRef.current = null
      setSkillsOnly(false)
      setShowCommandDialog(false)
      setShowFileDialog(false)
      setShowCrewReferences(false)
      setShowSkillPopup(false)
      setShowServerPopup(false)
      setActiveComposerOption(undefined)
      return
    }
    composerTriggerRef.current = trigger
    const dollarPicker = workDollar && trigger.kind === '$'
    setSkillsOnly(dollarPicker)
    setShowCommandDialog(trigger.kind === '/' || dollarPicker)
    setShowFileDialog(trigger.kind === '@')
    setShowCrewReferences(trigger.kind === '#')
    setShowSkillPopup(trigger.kind === '!')
    setShowServerPopup(trigger.kind === '$' && !dollarPicker)
    const rect = textarea.getBoundingClientRect()
    const left = Math.max(8, Math.min(rect.left, window.innerWidth - Math.min(420, window.innerWidth - 16) - 8))
    const position = { bottom: Math.max(8, Math.min(window.innerHeight - rect.top + 8, window.innerHeight - 80)), left }
    switch (dollarPicker ? '/' : trigger.kind) {
      case '/':
        setCommandSearchQuery(trigger.query)
        setCommandDialogPosition(prev => sameBottomPosition(prev, position))
        break
      case '@':
        setFileSearchQuery(trigger.query)
        setFileDialogPosition(prev => sameTopPosition(prev, { top: Math.max(8, Math.min(rect.top - 330, window.innerHeight - 328)), left }))
        break
      case '#':
        setCrewReferenceSearch(trigger.query)
        setCrewReferencesPosition(prev => sameBottomPosition(prev, position))
        break
      case '!':
        setExclamationPosition(trigger.start)
        setSkillPopupSearchQuery(trigger.query)
        setSkillPopupPosition(prev => sameBottomPosition(prev, position))
        break
      case '$':
        setDollarPosition(trigger.start)
        setServerPopupSearchQuery(trigger.query)
        setServerPopupPosition(prev => sameBottomPosition(prev, position))
        break
    }
  }, [agentProfileId, isProductProfile, isWorkflowPhaseChat, productCommandsAvailable, slashCommands, inlineSkillName, pendingCommand])

  // Memoized handlers to prevent re-creation
  const handleTextChange = useCallback((e: React.ChangeEvent<HTMLTextAreaElement>) => {
    const newValue = e.target.value
    const previousValue = latestInputTextRef.current

    // Update local state immediately for fast UI response
    latestInputTextRef.current = newValue
    setLocalInputText(newValue)
    markLiveChatDraftEdited(activeTabId)

    if (syncToStoreTimeoutRef.current) {
      clearTimeout(syncToStoreTimeoutRef.current)
      syncToStoreTimeoutRef.current = null
      pendingDebouncedDraftRef.current = null
    }

    const nextFiles = reconcileFileReferences(previousValue, newValue, chatFileContext)
    const filesChanged = nextFiles.length !== chatFileContext.length
    const workflowContext = tabConfig?.workflowContext || []
    const nextWorkflows = workflowContext.filter(workflow => !textMentionsReference(previousValue, workflow) || textMentionsReference(newValue, workflow))
    if (inlineSkillName && skillArguments(newValue, inlineSkillName) === undefined) {
      writeComposerText(newValue, { fileContext: nextFiles, workflowContext: nextWorkflows, requestedSkillId: undefined, inlineSkillName: undefined })
    } else if ((filesChanged || nextWorkflows.length !== workflowContext.length) && activeTabId) {
      writeComposerText(newValue, { fileContext: nextFiles, workflowContext: nextWorkflows })
    } else if (activeTabId) {
      // Live draft revision was bumped synchronously above via markLiveChatDraftEdited,
      // so stale submit acknowledgements cannot overwrite typing during this 300ms
      // debounce window (#7574). Avoid cloning chatTabs in Zustand on every keystroke.
      const scheduledTabId = activeTabId
      pendingDebouncedDraftRef.current = { tabId: scheduledTabId, text: newValue }
      syncToStoreTimeoutRef.current = setTimeout(() => {
        syncToStoreTimeoutRef.current = null
        const pending = pendingDebouncedDraftRef.current
        pendingDebouncedDraftRef.current = null
        if (inputOwnerTabIdRef.current !== scheduledTabId) return
        useChatStore.getState().setTabConfig(scheduledTabId, { inputText: pending ? pending.text : latestInputTextRef.current })
      }, 300)
    }

    // Auto-resize textarea without forcing a shrink probe when typing forward,
    // and skip the synchronous scrollHeight layout probe completely when short
    // single-line ASCII text fits safely within the cached textarea width.
    lastResizedRef.current = { text: newValue, product: isProductSurface }
    const textareaEl = textareaRef.current
    if (textareaEl && canSkipSingleLineResize(textareaEl, newValue, isProductSurface, textareaWidthRef.current)) {
      typingResizePerfRef.current.skipped += 1
    } else {
      typingResizePerfRef.current.measured += 1
      adjustTextareaHeight({ allowShrink: newValue.length < previousValue.length })
    }

    updateComposerPicker(e.target)
  }, [inlineSkillName, chatFileContext, activeTabId, adjustTextareaHeight, isProductSurface, tabConfig?.workflowContext, updateComposerPicker, writeComposerText])

  const getEffectiveWorkflowModes = useCallback(() => {
    const workflowState = useWorkflowStore.getState()
    const presetId = useGlobalPresetStore.getState().activePresetIds.workflow
    const effectiveWorkshopMode = activeTab?.metadata?.workshopMode
      || (presetId && workflowState.workshopModeByPreset[presetId])
      || workflowState.workshopMode

    return {
      workflowMode: workflowState.workflowMode,
      workshopMode: effectiveWorkshopMode,
    }
  }, [activeTab?.metadata?.workshopMode])

  const applyWorkflowCommandRequirements = useCallback((cmd: CommandDefinition) => {
    if (selectedModeCategory !== 'workflow') return
    if (!cmd.requiredWorkflowMode && !cmd.requiredWorkshopMode) return

    const workflowStore = useWorkflowStore.getState()
    const { workflowMode: currentWorkflowMode, workshopMode: currentWorkshopMode } = getEffectiveWorkflowModes()

    const requiredWorkshopModes = cmd.requiredWorkshopMode
      ? (Array.isArray(cmd.requiredWorkshopMode) ? cmd.requiredWorkshopMode : [cmd.requiredWorkshopMode])
      : []
    // If current workshop mode is already one of the allowed modes, no switch needed
    const workshopModeMatches = requiredWorkshopModes.length === 0 || requiredWorkshopModes.includes(currentWorkshopMode)
    // When we need to switch, pick the first allowed mode
    const targetWorkshopMode = workshopModeMatches ? undefined : requiredWorkshopModes[0]
    // All workshop modes live under workflowMode='plan'.
    const targetWorkflowMode = cmd.requiredWorkflowMode
      ?? (targetWorkshopMode || (requiredWorkshopModes.length > 0 && !workshopModeMatches) ? 'plan' : undefined)

    let switched = false

    if (targetWorkshopMode && currentWorkshopMode !== targetWorkshopMode) {
      workflowStore.setWorkshopMode(targetWorkshopMode)
      switched = true
    } else if (targetWorkflowMode && currentWorkflowMode !== targetWorkflowMode) {
      workflowStore.setWorkflowMode(targetWorkflowMode)
      switched = true
    }

    if (switched) {
      const modeLabel = targetWorkshopMode
        ? targetWorkshopMode.charAt(0).toUpperCase() + targetWorkshopMode.slice(1)
        : targetWorkflowMode
          ? targetWorkflowMode.charAt(0).toUpperCase() + targetWorkflowMode.slice(1)
          : 'workflow'
      addToast(`Switched to ${modeLabel} mode for /${cmd.command}`, 'info')
    }
  }, [addToast, getEffectiveWorkflowModes, selectedModeCategory])

  const [themeGuide, setThemeGuide] = useState<{ tab: string; idea: string } | null>(null)
  useEffect(() => { setThemeGuide(null) }, [activeTabId])

  const buildCommandContext = useCallback((beforeSlash: string): CommandContext | null => {
    if (!activeTabId) return null
    const effectiveModes = getEffectiveWorkflowModes()

    const setInputText = (text: string) => {
      latestInputTextRef.current = text
      setLocalInputText(text)
      setTabConfig(activeTabId, { inputText: text })
      setTimeout(() => {
        if (textareaRef.current) {
          textareaRef.current.focus()
          textareaRef.current.setSelectionRange(text.length, text.length)
        }
      }, 0)
    }

    // Retained coding CLIs accept live follow-ups through their provider-native
    // transport. Only non-interactive/structured turns use the local queue.
    const queueAwareOnSubmit = (query: string) => {
      const trimmed = query?.trim()
      if (!trimmed) return
      // SINGLE-ENTRY routing: the backend resolves tmux liveness, provider input
      // semantics, and any turn-boundary fallback. Do not duplicate that policy
      // in the command UI.
      onSubmit(trimmed)
    }

    return {
      beforeSlash,
      activeTabId,
      tabSessionId,
      tabConfig,
      isStreaming,
      onSubmit: queueAwareOnSubmit,
      openTheme: idea => {
        console.info('[APPEARANCE] event=guide_open', { tab: activeTabId, hasIdea: !!idea })
        setThemeGuide({ tab: activeTabId, idea })
      },
      setInputText,
      openDialog,
      setTabConfig,
      addToast,
      getAppStore: () => useAppStore.getState(),
      getWorkspaceStore: () => useWorkspaceStore.getState(),
      getWorkflowStore: () => useWorkflowStore.getState(),
      modeCategory: selectedModeCategory ?? undefined,
      workflowMode: effectiveModes.workflowMode,
      workshopMode: effectiveModes.workshopMode,
      workflowPhaseId,
      workflowWorkspacePath: commandWorkflowPath ?? undefined,
    }
  }, [activeTabId, tabSessionId, tabConfig, isStreaming, routeLiveInputToCLI, onSubmit, openDialog, setTabConfig, addToast, getEffectiveWorkflowModes, selectedModeCategory, workflowPhaseId, commandWorkflowPath])

  const getCommandValidationError = useCallback((cmd: CommandDefinition, beforeSlash: string) => {
    if (!cmd.validate) return null

    const ctx = buildCommandContext(beforeSlash)
    if (!ctx) return 'Unable to run this command right now'

    return cmd.validate(ctx)
  }, [buildCommandContext])

  const lookupCommand = useCallback((name: string) => slashCommands
    ? slashCommands.find(c => c.command === name)
    : (useProductCommandCatalog ? findProductOrUserCommand : findCommand)(
      name, commandModeCategory, getEffectiveWorkflowModes().workshopMode, canWriteCommandWorkflow),
  [slashCommands, useProductCommandCatalog, commandModeCategory, getEffectiveWorkflowModes, canWriteCommandWorkflow])

  const stageCommand = useCallback((name: string, text: string) => {
    closeComposerPickers()
    writeComposerText(text, { pendingCommand: name, requestedSkillId: undefined, inlineSkillName: undefined, autoRun: false })
    recordChatSubmissionTelemetry('send_decision', tabSessionId || 'pending:' + activeTabId, randomUUID(), {
      tabId: activeTabId || undefined, transport: 'draft', deliveryStatus: 'command_selected',
      deliverySource: `command=${name} empty=${!text.trim()}`,
    })
    requestAnimationFrame(() => {
      if (inputOwnerTabIdRef.current !== activeTabId || latestInputTextRef.current !== text) return
      textareaRef.current?.focus()
      textareaRef.current?.setSelectionRange(text.length, text.length)
    })
  }, [activeTabId, tabSessionId, closeComposerPickers, writeComposerText])

  const executeSlashCommandFromQuery = useCallback((trimmedQuery: string) => {
    if (shortcutBlocked) { closeComposerPickers(); return true }
    if (requestedSkillId || (!pendingCommand && !trimmedQuery.startsWith('/'))) return false

    const withoutSlash = pendingCommand || trimmedQuery.slice(1).trim()
    if (!withoutSlash) return false
    const token = withoutSlash.split(/\s+/)[0]
    if (!pendingCommand && ['goal', 'autopilot-goal'].includes(token) && !nativeGoalSupported) return false
    // "/plan <task>" is a message. "/plan" alone runs the command (Plan on).
    if (!pendingCommand && token === 'plan' && (!nativePlanSupported || /\s\S/.test(withoutSlash))) return false

    // Resolve the exact chip again in the current chat. Its arguments must never
    // become a different command or fall through as a plain message.
    const resolved = pendingCommand
      ? { name: pendingCommand, command: lookupCommand(pendingCommand), args: trimmedQuery }
      : resolveSlashCommandInput(withoutSlash, lookupCommand)
    const commandName = resolved?.name ?? token
    const commandArgs = resolved?.args ?? ''
    const cmd = resolved?.command
    if (pendingCommand && (!cmd?.requiresContext || (pendingCommand === 'autopilot-goal' && !nativeGoalSupported))) {
      addToast('This command is unavailable. Remove it to send the text on its own.', 'info')
      return true
    }
    if (chosen && (cmd?.source !== 'builtin' || cmd.command !== shortcut)) {
      addToast('This plugin is no longer available. Choose another plugin.', 'info')
      return true
    }
    if (!cmd && !useProductCommandCatalog && !slashCommands) {
      const modeScopedCommand = findCommandAnyMode(commandName)
      if (modeScopedCommand && commandModeCategory) {
        if (commandModeCategory === 'workflow' && modeScopedCommand.modes?.includes('workflow')) {
          addToast(canWriteCommandWorkflow
            ? `/${commandName} is unavailable in this chat mode. Open a Builder chat to use it.`
            : `/${commandName} requires workflow write access.`, 'info')
          return true
        }
        const availableInWorkflow = modeScopedCommand.modes?.includes('workflow') ?? false
        const targetLabel = availableInWorkflow ? 'automation' : 'multi-agent'
        addToast(`/${commandName} is only available in ${targetLabel} chat`, 'info')
        return true
      }
      return false
    }
    if (!cmd) return false

    if (cmd.requiresContext && !commandArgs) {
      if (!pendingCommand) stageCommand(cmd.command, '')
      else textareaRef.current?.focus()
      return true
    }

    const validationError = getCommandValidationError(cmd, commandArgs)
    if (validationError) {
      addToast(validationError, 'info')
      return true
    }

    applyWorkflowCommandRequirements(cmd)

    const ctx = buildCommandContext(commandArgs)
    if (!ctx) return Boolean(pendingCommand)

    if (cmd.requiresContext) {
      recordChatSubmissionTelemetry('send_decision', tabSessionId || 'pending:' + activeTabId, randomUUID(), {
        tabId: activeTabId || undefined, transport: 'server', deliveryStatus: 'command_submit',
        deliverySource: `command=${cmd.command} chip=${Boolean(pendingCommand)}`,
      })
    }
    clearInputState()
    cmd.execute(ctx)
    return true
  }, [activeTabId, tabSessionId, pendingCommand, lookupCommand, stageCommand, addToast, applyWorkflowCommandRequirements, buildCommandContext, clearInputState, getCommandValidationError, commandModeCategory, canWriteCommandWorkflow, useProductCommandCatalog, slashCommands, nativeGoalSupported, nativePlanSupported, requestedSkillId, shortcutBlocked, chosen, shortcut, closeComposerPickers])

  const getSubmitBlockReason = useCallback((): string | null => {
    if (!hasComposerContent) return null
    if (isViewOnly) return 'This conversation is view only.'
    if (isCdpDisconnected) return 'CDP browser mode is selected, but the browser is not connected yet.'
    if (isStreaming && !tabSessionId) return 'This chat is still initializing. Please wait a moment.'
    if (!isStreaming && !hasSubmitTarget) return 'This chat is still initializing. Please wait a moment.'
    return null
  }, [hasComposerContent, isViewOnly, isCdpDisconnected, isStreaming, tabSessionId, hasSubmitTarget])

  const lastSubmittedPromptRef = useRef<{ tabId: string; text: string; at: number } | null>(null)

  // routeSubmit is the single send-routing decision shared by Enter (handleKeyDown)
  // and the Send button (handleSubmit).
  //
  // INTERACTIVE CODING CLI — every message uses the normal single-entry backend
  // route, including while a turn is running. Claude, Codex, and interactive
  // Cursor sessions each own their native live-vs-next-turn behavior.
  //
  // STRUCTURED / NON-INTERACTIVE — keep the ordinary steer-or-queue behavior.
  const routeSubmit = useCallback(async (query: string, deliveryOverride?: ChatSubmissionOptions['deliveryMode'], pick?: 'goal' | 'plan', trigger: SkillSendTrigger = 'panel'): Promise<boolean> => {
    // Resolves whether the message was taken, so a panel sending into the chat keeps its text when it was not.
    if (!isChatIdentityCurrent(composerIdentityRef.current)) return false
    // The server receives only the arguments and the original opaque ID.
    // A panel submission must not inherit a selection from another draft.
    const args = inlineSkillName ? skillArguments(query, inlineSkillName) : undefined
    const selectedId = trigger === 'panel' || (inlineSkillName && args === undefined) ? undefined : requestedSkillId
    const skillName = requestedSkill?.name ?? inlineSkillName
    if (selectedId) {
      const reason = skillSendBlock(trigger, query, latestInputTextRef.current, args ?? query)
      if (reason) {
        if (reason === 'needs_text') {
          setSkillReminder(true)
          textareaRef.current?.focus()
        }
        recordChatSubmissionTelemetry('send_decision', tabSessionId || 'pending:' + activeTabId, randomUUID(), {
          tabId: activeTabId || undefined, transport: 'blocked', deliveryStatus: 'skill_blocked',
          deliverySource: skillDiagnostic(skillName, trigger, args ?? query) + ' reason=' + reason,
        })
        return false
      }
    }
    if (selectedId && inlineSkillName) query = args ?? ''
    if (!hasChatSubmissionContent(query, chatFileContext, pendingComposerAttachments, selectedId)) return false
    if (pendingNativeChoice) {
      addToast('Choose an option above before sending another message.', 'info')
      return false
    }
    if (typedAnswer) {
      const changes = query.trim()
      if (!changes) return false
      try {
        await typedAnswer.send(changes)
        clearInputState()
        return true
      } catch (cause) {
        addToast(cause instanceof Error ? cause.message : 'Could not send your answer. Try again.', 'error')
        return false
      }
    }
    const uploadBatch = pendingUploadBatchesRef.current.get(uploadStateKey) ?? null
    if (isUploadingFiles && !uploadBatch?.submitted && !uploadBatch?.pending.length) {
      addToast('Preparing the attachment. Send again in a moment.', 'info')
      return false
    }
    if (composerTriggerRef.current?.kind === '#') closeComposerPickers()
    // "/plan <task>" plans that task, the same as picking Plan in the Mode menu (#5584).
    const planCommand = !selectedId && nativePlanSupported && !pick ? query.trim().match(/^\/plan\s+(\S[\s\S]*)$/) : null
    if (planCommand) { query = planCommand[1].trim(); pick = 'plan' }
    // A next-steps answer can start a plan or a goal for this one message (pick), as if picked in the Mode menu.
    const sendPlan = planOn || pick === 'plan'
    const sendGoal = !sendPlan && (goalOn || pick === 'goal')
    if (pick === 'plan' && !planOn && activeTabId) setTabConfig(activeTabId, { planMode: true, planAwaitingStart: false, goalMode: false })
    // Goal mode: this message is the goal, sent as the coding app's own /goal (a typed slash command goes as typed).
    if (sendGoal && query.trim() && !query.trim().startsWith('/')) query = `/goal ${query.trim()}`

    // Once a chat has a session, every send goes to the server: its durable
    // conversation-turn dispatcher (PLAT-178) decides whether to deliver into
    // the running CLI, queue for the next turn, or start one. Holding a message
    // in this browser because the tab *believes* a turn is streaming stranded
    // sends whenever that belief went stale (e.g. the event stream dropped
    // during a server restart). The local queue is only for a chat that has no
    // session yet.
    const sendToServer = routeLiveInputToCLI || Boolean(tabSessionId)
    // The backend decides; the browser holds nothing. Log which way this send went (before any await), so a message
    // that never reaches the server can be traced from the delivery timeline (decision -> staged -> submitted -> acknowledged).
    const submissionId = randomUUID()
    recordChatSubmissionTelemetry('send_decision', tabSessionId || `pending:${activeTabId ?? 'tab'}`, submissionId, {
      tabId: activeTabId || undefined,
      ...(selectedId ? { deliveryStatus: 'skill_submit', deliverySource: skillDiagnostic(skillName, trigger, query) } : {}),
      transport: sendToServer ? (hasSubmitTarget ? 'server' : 'blocked:no-target') : (canSubmitImmediately ? 'server:new' : 'blocked:init'),
    })

    if (sendToServer) {
      if (hasSubmitTarget) {
        const submittedTabId = activeTabId || undefined
        const submittedDraft = {
          inputText, requestedSkillId, inlineSkillName,
          fileContext: [...(useChatStore.getState().getTabConfig(submittedTabId || '')?.fileContext || [])],
        }
        if (submittedTabId && submittedDraft.inputText.trim() && deliveryOverride !== 'queue') {
          lastSubmittedPromptRef.current = { tabId: submittedTabId, text: submittedDraft.inputText, at: Date.now() }
        }
        // Live-input acknowledgement can lag while the retained CLI wakes up.
        // The conversation adds an optimistic user row immediately, so release
        // the composer now instead of leaving the submitted text looking stuck.
        const pendingAttachments = isUploadingFiles && uploadBatch && !uploadBatch.submitted ? [...uploadBatch.pending] : undefined
        if (pendingAttachments?.length && uploadBatch) { uploadBatch.submitted = true; setTabUploadState(uploadStateKey, null) }
        const dictated = dictatedDraftRef.current
        dictatedDraftRef.current = false
        clearInputState(true)
        const clearedDraft = captureChatDraft(submittedTabId)
        let accepted: boolean | void
        let restoreRefusedDraft = true
        try {
          accepted = await onSubmit(query, {
            sourceTabId: submittedTabId,
            requestedSkillId: selectedId,
            requestedSkillLabel: inlineSkillName ?? requestedSkill?.name,
            pendingAttachments,
            fileContext: submittedDraft.fileContext,
            fileContextConsumed: true,
            deliveryMode: deliveryOverride ?? 'steer',
            submissionId,
            ...(sendPlan ? { planMode: true } : {}),
            ...(dictated ? { dictated: true } : {}),
            onRejected: failure => { restoreRefusedDraft = !isAccessRefusal(failure) },
          })
        } catch (error) {
          console.error('[ChatInput] Live message submission failed', error)
          accepted = false
        }
        if (accepted === false) {
          if (uploadBatch && pendingAttachments?.length) {
            uploadBatch.submitted = false
            submittedDraft.fileContext.push(...uploadBatch.completedFiles.filter(file => !submittedDraft.fileContext.some(saved => saved.path === file.path)))
          }
          // Do not overwrite text the user began typing while delivery was in
          // flight, and do not restore a draft into a tab they navigated away
          // from. Otherwise put the original text/attachments back for retry.
          if (restoreRefusedDraft && updateOwnedChatDraft(clearedDraft, submittedDraft) && composerMountedRef.current && inputOwnerTabIdRef.current === submittedTabId) {
            lastSubmittedPromptRef.current = null
            dictatedDraftRef.current = dictated
            latestInputTextRef.current = submittedDraft.inputText
            setLocalInputText(submittedDraft.inputText)
          }
          return false
        }
        // A Codex/Cursor plan reply then offers "Start the work" (Claude asks with its own card).
        if (sendPlan && submittedTabId) setTabConfig(submittedTabId, { planAwaitingStart: true })
        if (sendGoal && submittedTabId) setTabConfig(submittedTabId, { goalMode: false })
        return true
      }
      const reason = getSubmitBlockReason()
      if (reason) addToast(reason, 'info')
      return false
    }

    if (canSubmitImmediately) {
      const submittedTabId = activeTabId || undefined
      const submittedDraft = { inputText, requestedSkillId, inlineSkillName, fileContext: [...(useChatStore.getState().getTabConfig(submittedTabId || '')?.fileContext || [])] }
      if (submittedTabId && submittedDraft.inputText.trim()) {
        lastSubmittedPromptRef.current = { tabId: submittedTabId, text: submittedDraft.inputText, at: Date.now() }
      }
      const dictated = dictatedDraftRef.current
      dictatedDraftRef.current = false
      clearInputState(true)
      const clearedDraft = captureChatDraft(submittedTabId)
      let accepted: boolean | void
      let restoreRefusedDraft = true
      try {
        accepted = await onSubmit(query, { sourceTabId: submittedTabId, requestedSkillId: selectedId, requestedSkillLabel: inlineSkillName ?? requestedSkill?.name, fileContext: submittedDraft.fileContext, fileContextConsumed: true, deliveryMode: deliveryOverride ?? 'steer', submissionId,
          ...(sendPlan ? { planMode: true } : {}),
          ...(dictated ? { dictated: true } : {}),
          onRejected: failure => { restoreRefusedDraft = !isAccessRefusal(failure) },
        })
      } catch (error) {
        console.error('[ChatInput] Message submission failed', error)
        accepted = false
      }
      if (accepted === false && restoreRefusedDraft && updateOwnedChatDraft(clearedDraft, submittedDraft) && composerMountedRef.current && inputOwnerTabIdRef.current === submittedTabId) {
        lastSubmittedPromptRef.current = null
        dictatedDraftRef.current = dictated
        latestInputTextRef.current = submittedDraft.inputText
        setLocalInputText(submittedDraft.inputText)
        addToast('Message was not accepted. Your draft was kept.', 'warning')
      } else if (accepted !== false && submittedTabId && (sendPlan || sendGoal)) setTabConfig(submittedTabId, { ...(sendPlan ? { planAwaitingStart: true } : {}), ...(sendGoal ? { goalMode: false } : {}) })
      return accepted !== false
    }
    const reason = getSubmitBlockReason()
    if (reason) addToast(reason, 'info')
    return false
  }, [routeLiveInputToCLI, tabSessionId, hasSubmitTarget, activeTabId, uploadStateKey, inputText, onSubmit, clearInputState, closeComposerPickers, setTabConfig, setTabUploadState, getSubmitBlockReason, addToast, canSubmitImmediately, isUploadingFiles, pendingNativeChoice, typedAnswer, chatFileContext, pendingComposerAttachments, requestedSkillId, inlineSkillName, requestedSkill?.name, planOn, goalOn, nativePlanSupported])

  useEffect(() => {
    if (lastSubmittedPromptRef.current && lastSubmittedPromptRef.current.tabId !== activeTabId) {
      lastSubmittedPromptRef.current = null
    }
  }, [activeTabId])

  // Restore the just-sent prompt into an empty composer if the user cancels (Esc / Stop)
  // before the agent emits visible reply text or starts a tool call (#5094), and ask the
  // chat to take back the cancelled bubble + Stopped row once the cancel settles (#5145).
  const restoreEarlyCancelDraft = useCallback((waitForCancel?: Promise<unknown>) => {
    if (latestInputTextRef.current.trim() || pendingCommand || requestedSkillId || chatFileContext.length > 0) return
    const events = tabSessionId ? useChatStore.getState().tabEvents[tabSessionId] : undefined
    const recent = lastSubmittedPromptRef.current?.tabId === activeTabId ? lastSubmittedPromptRef.current : null
    const restored = findRestorableEarlyCancel(events, recent)
    lastSubmittedPromptRef.current = null
    if (!restored) return
    writeComposerText(restored.text, { autoRun: false })
    onEarlyCancelTakeBack?.(restored, waitForCancel)
    setTimeout(() => {
      const el = textareaRef.current
      if (!el) return
      el.focus()
      el.setSelectionRange(restored.text.length, restored.text.length)
    }, 0)
  }, [activeTabId, tabSessionId, pendingCommand, requestedSkillId, chatFileContext.length, writeComposerText, onEarlyCancelTakeBack])

  const handleStopTurn = useCallback(() => {
    const stopPromise = onStopStreaming()
    restoreEarlyCancelDraft(stopPromise ?? undefined)
  }, [onStopStreaming, restoreEarlyCancelDraft])

  // "Start the work" after a Codex/Cursor plan: Plan goes off and the go-ahead is an ordinary message.
  const startPlannedWork = useCallback(() => {
    if (!activeTabId) return
    setTabConfig(activeTabId, { planMode: false, planAwaitingStart: false })
    void onSubmit(PLAN_START_MESSAGE, { sourceTabId: activeTabId, deliveryMode: 'steer', submissionId: randomUUID() })
  }, [activeTabId, setTabConfig, onSubmit])

  // "Make changes" from PlanReadyBar / PlanPane: send revision instructions while keeping Plan mode active.
  const sendPlanChanges = useCallback((changes: string) => {
    const trimmed = changes.trim()
    if (!activeTabId || !trimmed) return
    setTabConfig(activeTabId, { planMode: true, planAwaitingStart: true })
    void onSubmit(trimmed, { sourceTabId: activeTabId, planMode: true, deliveryMode: 'steer', submissionId: randomUUID() })
  }, [activeTabId, setTabConfig, onSubmit])

  // A plan reply is waiting to be started: PlanReadyBar lets the user read, revise, exit, or start.
  const planReady = planOn && tabConfig?.planAwaitingStart === true && !isTurnInFlight && !pendingNativeChoice && planNeedsStartButton(effectiveProviderForSteer)
  const composerIdle = !isTurnInFlight && !inputText.length && !pendingCommand && !requestedSkillId && !showNativeSkillPicker && !isViewOnly && !pendingNativeChoice && !micActive && !isUploadingFiles && !chatFileContext.length && !pendingComposerAttachments.length && !showCommandDialog && !showFileDialog && !showCrewReferences && !showSkillPopup && !showServerPopup
  const sessionRuntimeState = useChatStore(state => chatSessionRuntime(state, tabSessionId))
  // The summary and next-steps card replaces the grey suggestion while it shows, as in Claude Desktop.
  // Like Claude Desktop: the card stays while the person types and goes when they send; typing only drops its Cmd+Enter shortcut.
  // Keep the card visible during pure agent-to-agent / compaction silent turns (silent_completion=true) so another agent
  // messaging this chat in real time does not hide the person's unanswered Next steps card (#7512).
  // Hide while a plan approval surface or blocking choice card is active so two Approve bars never compete.
  const silentTurnRunning = isTurnInFlight && sessionRuntimeState?.silent_completion === true
  const nextSteps = useNextSteps(tabSessionId, (!isTurnInFlight || silentTurnRunning) && !isViewOnly && !planReady && !pendingNativeChoice && !typedAnswer?.plan)
  // A card answer may be a goal or a plan (owner, 28 Nov); where this chat's app has neither, its plain text is sent.
  const developerMode = useDeveloperMode()
  const nextModes = useMemo(() => ({ goal: developerMode && nativeGoalSupported && !isViewOnly, plan: nativePlanSupported }), [developerMode, nativeGoalSupported, isViewOnly, nativePlanSupported])
  const pickNextOption = useCallback((option: NextOption) => {
    nextSteps.dismiss()
    const mode = nextOptionMode(option, nextModes)
    void routeSubmit(mode === 'goal' ? option.goal! : mode === 'plan' ? option.plan! : option.text, undefined, mode)
  }, [nextSteps, nextModes, routeSubmit])
  const nextPrompt = useNextPrompt(tabSessionId, composerIdle && !nextSteps.steps)

  const handleKeyDown = useCallback((e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229 || composingRef.current) { e.stopPropagation(); return }
    // The selection key can keep repeating after the picker unmounts.
    if (e.key === 'Enter' && e.repeat && (showCommandDialog || pendingCommand || requestedSkillId)) {
      e.preventDefault()
      e.stopPropagation()
      return
    }
    if (showCrewReferences && crewReferencePickerRef.current?.handleKeyDown(e.nativeEvent)) {
      e.preventDefault()
      e.stopPropagation()
      return
    }
    if (showCommandDialog || showFileDialog) {
      if (isPlainPickerKey(e.nativeEvent) && ['ArrowUp', 'ArrowDown', 'Enter', 'Escape', 'Tab'].includes(e.key)) return
      if (showFileDialog && e.altKey && ['ArrowLeft', 'ArrowRight'].includes(e.key)) return
      if (e.key === 'Enter') { e.stopPropagation(); closeComposerPickers() }
    } else if (showSkillPopup || showServerPopup) {
      if (!isPlainPickerKey(e.nativeEvent)) e.stopPropagation()
      if (isPlainPickerKey(e.nativeEvent) && ['ArrowUp', 'ArrowDown', 'Enter', 'Escape'].includes(e.key)) return
    }

    // Shift+Tab toggles Plan (#3699), before the key can reach a live terminal or move focus.
    if (nativePlanSupported && isPlanToggleKey(e.nativeEvent)) {
      e.preventDefault()
      e.stopPropagation()
      togglePlanMode()
      return
    }

    // ⌥↵ sends with a limit for this message only (owner, 30 Nov: beside ↵ send and ⌘↵ queue): it opens the picker.
    if (messageLimit && tabSessionId && e.key === 'Enter' && e.altKey && !e.metaKey && !e.ctrlKey && !e.shiftKey) {
      e.preventDefault()
      e.stopPropagation()
      if (!queryToSubmit.trim()) {
        const limitShortcut = typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent) ? '⌥↵' : 'Alt+↵'
        addToast(`Type your message, then press ${limitShortcut} to send it with a limit.`, 'info')
        return
      }
      setLimitPickOpen(true)
      return
    }

    // Cmd+Enter (Ctrl+Enter) in an empty box sends the card's first answer (only when idle so it doesn't compete with queue).
    if (!pendingCommand && nextSteps.steps && !isTurnInFlight && !latestInputTextRef.current && e.key === 'Enter' && (e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey) {
      e.preventDefault()
      e.stopPropagation()
      pickNextOption(nextSteps.steps.options[0])
      return
    }

    // A prediction only fills a draft. Explicitly clear autoRun, which other
    // composer actions use for intentional one-click sends.
    if (!pendingCommand && !latestInputTextRef.current && isChatIdentityCurrent(composerIdentityRef.current) && applyNextPromptKey(e.nativeEvent, nextPrompt.text, writeComposerText, nextPrompt.dismiss)) {
      e.preventDefault()
      e.stopPropagation()
      return
    }

    // Recall the latest waiting message before forwarding Up to the CLI.
    // The queue removes it on the server before restoring the editable draft.
    if (e.key === 'ArrowUp' && isPlainPickerKey(e.nativeEvent) && !queryToSubmit.trim() && !pendingCommand && !requestedSkillId && durableQueueRef.current?.recallLatest()) {
      e.preventDefault()
      return
    }

    // Plain Escape while a foreground turn is running stops the turn through the
    // same path as the Stop button (across every CLI transport and API provider),
    // pausing native goals, cancelling the backend turn, and restoring an early-
    // cancelled draft into the composer before any reply or tool starts.
    if (e.key === 'Escape' && isPlainPickerKey(e.nativeEvent)) {
      if (micStateRef.current === 'recording') return
      if (foregroundTurnActive || isStreaming) {
        e.preventDefault()
        handleStopTurn()
        return
      }
    }

    // With an empty input, route prompt/menu keys (ArrowUp/ArrowDown/Enter) into
    // a legacy tmux pane. Escape is handled above only when a turn is running so
    // idle ACP/SDK/RPC chats do not receive stray Escape control requests.
    const liveCliKey = liveTerminalControlKey(e, queryToSubmit, Boolean(pendingCommand || requestedSkillId) || chatFileContext.length > 0 || Boolean(uploadingFiles?.tabId === activeTabId && uploadingFiles.files.length))
    if (liveCliKey && liveCliKey !== 'Escape' && supportsLiveCodingAgentInput && tabSessionId) {
      e.preventDefault()
      void sendLiveCodingAgentControlKey(liveCliKey, { showToast: false })
      return
    }

    // While work is in flight, Cmd/Ctrl+Enter queues this message as the next one; plain Enter steers (owner, 10 Nov).
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && isTurnInFlight) {
      e.preventDefault()
      if (micStateRef.current === 'recording') { micRef.current?.stopDictation('queue'); return }
      if (!executeSlashCommandFromQuery(queryToSubmit.trim())) void routeSubmit(queryToSubmit, 'queue', undefined, 'queue')
      return
    }

    // Plain Enter sends (steers while work is in flight); Shift+Enter, and Ctrl/Cmd+Enter while idle, insert a newline.
    if (e.key === 'Enter' && !e.shiftKey && !e.ctrlKey && !e.metaKey && !e.altKey) {
      e.preventDefault()

      // Mid-dictation, Enter stops the dictation; the text lands in the
      // composer and the user sends it with a second Enter.
      if (micStateRef.current === 'recording') {
        micRef.current?.stopDictation()
        return
      }

      // Check for slash commands
      const trimmedQuery = queryToSubmit?.trim() || ''
      if (executeSlashCommandFromQuery(trimmedQuery)) {
        return
      }

      void routeSubmit(queryToSubmit, undefined, undefined, 'enter')
    }
    // Handle CTRL+Enter (Windows/Linux) or CMD+Enter (Mac) to add new line
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
      e.preventDefault()
      const textarea = e.target as HTMLTextAreaElement
      const start = textarea.selectionStart
      const end = textarea.selectionEnd
      const newValue = inputText.substring(0, start) + '\n' + inputText.substring(end)
      // Update local state immediately for fast UI
      writeComposerText(newValue)

      // Set cursor position after the newline
      setTimeout(() => {
        textarea.selectionStart = textarea.selectionEnd = start + 1
      }, 0)
    }
  }, [pendingCommand, nextPrompt, nextSteps, showFileDialog, showCommandDialog, showCrewReferences, showSkillPopup, showServerPopup, foregroundTurnActive, isStreaming, isTurnInFlight, handleStopTurn, queryToSubmit, executeSlashCommandFromQuery, tabSessionId, routeSubmit, supportsLiveCodingAgentInput, sendLiveCodingAgentControlKey, inputText, writeComposerText, closeComposerPickers, chatFileContext, uploadingFiles, activeTabId, requestedSkillId, nativePlanSupported, togglePlanMode, pickNextOption, messageLimit])

  const routeSubmitRef = useRef(routeSubmit)
  routeSubmitRef.current = routeSubmit

  // A message the app sends for the person in this chat (the terminal's starter message), through the same send path.
  useEffect(() => {
    if (hidden) return
    const send = (event: Event) => {
      const detail = (event as CustomEvent<{ sessionId?: string; text?: string; handled?: boolean }>).detail
      if (!detail?.handled && detail?.sessionId && detail.sessionId === tabSessionId && detail.text) { detail.handled = true; void routeSubmitRef.current(detail.text) }
    }
    window.addEventListener(chatSendMessageEvent, send)
    return () => window.removeEventListener(chatSendMessageEvent, send)
  }, [tabSessionId, hidden])

  const handleSubmit = useCallback((e: React.FormEvent) => {
    e.preventDefault()
    flushTypingResizePerfLog()

    const deliveryOverride = pendingVoiceDeliveryRef.current
    pendingVoiceDeliveryRef.current = undefined

    // Check for slash commands
    const trimmedQuery = queryToSubmit?.trim() || ''
    if (executeSlashCommandFromQuery(trimmedQuery)) {
      return
    }

    void routeSubmit(queryToSubmit, deliveryOverride, undefined, dictatedDraftRef.current ? 'voice' : 'form')
  }, [queryToSubmit, executeSlashCommandFromQuery, routeSubmit, flushTypingResizePerfLog])

  const handleSendButtonClick = useCallback(() => {
    flushTypingResizePerfLog()
    const trimmedQuery = queryToSubmit?.trim() || ''
    if (executeSlashCommandFromQuery(trimmedQuery)) {
      return
    }

    void routeSubmit(queryToSubmit, undefined, undefined, 'send')
  }, [queryToSubmit, executeSlashCommandFromQuery, routeSubmit, flushTypingResizePerfLog])

  // The toolbar opens the palette without inserting a slash or changing the draft.
  const openCommandMenu = useCallback(() => {
    if (showCommandDialog) {
      closeComposerPickers()
      return
    }
    closeComposerPickers()
    dismissedTriggerRef.current = null
    commandPaletteRef.current = { text: latestInputTextRef.current, start: textareaRef.current?.selectionStart ?? 0, end: textareaRef.current?.selectionEnd ?? 0 }
    setCommandSearchQuery('')
    setSkillsOnly(false)
    setShowCommandDialog(true)
    setShowFileDialog(false)
    setShowCrewReferences(false)
    const rect = textareaRef.current?.getBoundingClientRect()
    if (rect) {
      setCommandDialogPosition(prev => sameBottomPosition(prev, { bottom: window.innerHeight - rect.top + 8, left: rect.left + window.scrollX }))
    }
    textareaRef.current?.focus()
  }, [showCommandDialog, closeComposerPickers])

  // A product command with a context slot is a draft, not a submit.
  const handleCommandSelect = useCallback((command: string) => {
    if (!activeTabId) return

    // Close dialog first
    setShowCommandDialog(false)
    setCommandSearchQuery('')

    // Typed slash commands keep context on both sides of the selected command.
    const trigger = composerTriggerRef.current
    const beforeSlash = trigger?.kind === '/' || trigger?.kind === '$'
      ? [inputText.slice(0, trigger.start), inputText.slice(trigger.end)].filter(Boolean).join(' ').trim()
      : inputText.trim()
    closeComposerPickers()

    if (command === '__skills__' || command.startsWith('__native_skill:')) {
      if (command === '__skills__') {
        writeComposerText(beforeSlash)
        setShowNativeSkillPicker(true)
      } else {
        const skill = nativeSkillCatalog.catalog.skills.find(item => '__native_skill:' + item.id === command)
        if (skill) insertSkill({ id: skill.id, name: skill.shortcut || skill.name }, beforeSlash, trigger?.kind === '$' ? '$' : '/')
      }
      return
    }

    const cmd = lookupCommand(command)
    if (cmd?.requiresContext) {
      stageCommand(cmd.command, beforeSlash)
      return
    }
    // Enter on an exact shortcut must not run the first command before
    // the picker has checked for a collision (including built-in plugins).
    if (command === typedShortcut && (checkingShortcut || shortcutError || shortcutRow)) {
      writeComposerText('/' + command + ' ' + beforeSlash, { requestedSkillId: undefined, inlineSkillName: undefined })
      return
    }
    if (!cmd && !slashCommands && findCommandAnyMode(command)) {
      addToast('This command is unavailable for your current mode or workflow access.', 'info')

      return
    }
    const validationError = cmd ? getCommandValidationError(cmd, beforeSlash) : null
    if (cmd && validationError) {
      addToast(validationError, 'info')

      // Keep the complete draft available for correction after validation fails.
      setTimeout(() => textareaRef.current?.focus(), 0)
      return
    }

    if (cmd) {
      applyWorkflowCommandRequirements(cmd)
    }

    const ctx = buildCommandContext(beforeSlash)
    if (cmd && ctx) {
      clearInputState()
      cmd.execute(ctx)
    } else if (!cmd && false) {
      addToast('This command is no longer available.', 'info')
    } else if (!cmd && textareaRef.current) {
      const insertion = trigger?.kind === '/' ? trigger : { start: inputText.length, end: inputText.length }
      const replacement = replaceComposerTrigger(inputText, insertion, `${trigger ? '' : inputText && !/\s$/.test(inputText) ? ' ' : ''}/${command} `)
      writeComposerText(replacement.text)
      setTimeout(() => textareaRef.current?.setSelectionRange(replacement.caret, replacement.caret), 0)
    }

    if (cmd?.command !== 'theme' && (cmd?.command !== 'btw' || beforeSlash.trim())) {
      setTimeout(() => textareaRef.current?.focus(), 0)
    }
  }, [lookupCommand, stageCommand, inputText, activeTabId, addToast, clearInputState, writeComposerText, applyWorkflowCommandRequirements, buildCommandContext, getCommandValidationError, closeComposerPickers, slashCommands, nativeSkillCatalog.catalog.skills, insertSkill, typedShortcut, checkingShortcut, shortcutError, shortcutRow])

  // Command management callbacks
  const handleEditCommand = useCallback((cmd: CommandDefinition) => {
    closeComposerPickers()
    // Fetch full command data from API to populate editor
    commandsApi.getCommand(cmd.command, customCommandWorkspacePath).then(uc => {
      setEditingUserCommand({
        folder_name: uc.folder_name,
        frontmatter: uc.frontmatter,
        content: uc.content
      })
      setShowCommandEditor(true)
    }).catch(() => {
      addToast('Failed to load command for editing', 'error')
    })
  }, [addToast, customCommandWorkspacePath, closeComposerPickers])

  const handleDeleteCommand = useCallback(async (cmd: CommandDefinition) => {
    try {
      await commandsApi.deleteCommand(cmd.command, customCommandWorkspacePath)
      await loadAndRegisterUserCommands(customCommandWorkspacePath)
      addToast(`Command /${cmd.command} deleted`, 'success')
    } catch {
      addToast('Failed to delete command', 'error')
    }
  }, [addToast, customCommandWorkspacePath])

  // The agent creates commands (manage_custom_commands, in every product's
  // chat): the menu asks it in this chat instead of opening a form.
  const handleCreateCommand = useCallback(() => {
    closeComposerPickers()
    clearInputState()
    void onSubmit('Help me create a new custom slash command here. Ask me what it should do and when I would use it, then create it with manage_custom_commands and tell me how to run it.')

  }, [clearInputState, onSubmit, closeComposerPickers,  tabSessionId])

  const handleCommandEditorClose = useCallback(() => {
    setShowCommandEditor(false)
    setEditingUserCommand(null)
  }, [])

  // This Mac project's file, for an online agent's tab: read here and attached, so the copy lands in its server project.
  const copyMacFileToOnlineChat = useCallback(async (path: string) => {
    const name = path.split('/').pop() || path
    try {
      const response = await proxyCrewFileClient.readFile(path)
      if (!response?.success || typeof response.data?.content !== 'string') throw new Error('unreadable')
      await uploadFilesToChatRef.current?.([new File([response.data.content], name)])
    } catch {
      reportClientEvent('file_open_failed', { project: onlineProject?.id, detail: 'online_tab_mac_copy_failed' })
      addToast(`${name} could not be read on this Mac. Attach it with the paperclip instead.`, 'error')
    }
  }, [addToast, onlineProject?.id])

  const handleFileSelect = useCallback((file: PlannerFile) => {
    const trigger = composerTriggerRef.current
    if (!textareaRef.current || trigger?.kind !== '@' || !activeTabId) return
    if (onlineProject && file.filepath.startsWith(`${ONLINE_TAB_MAC_FOLDER}/`)) {
      // This Mac project's file in an online agent's tab: drop the @text and attach a copy instead.
      const replacement = replaceComposerTrigger(inputText, trigger, '')
      writeComposerText(replacement.text)
      closeComposerPickers()
      void copyMacFileToOnlineChat(`${profileAtFilesRoot || profileAtRoot}/${file.filepath.slice(ONLINE_TAB_MAC_FOLDER.length + 1)}`)
      setTimeout(() => {
        textareaRef.current?.focus()
        textareaRef.current?.setSelectionRange(replacement.caret, replacement.caret)
      }, 0)
      return
    }
    const replacement = replaceComposerTrigger(inputText, trigger, formatFileReference(file.filepath) + ' ')
    const item = { name: file.filepath.split('/').pop() || file.filepath, path: file.filepath, type: file.type || 'file' as const }
    const remainingFiles = reconcileFileReferences(inputText, replacement.text, chatFileContext)
    const files = remainingFiles.some(existing => existing.path === item.path) ? remainingFiles : [...remainingFiles, item]
    writeComposerText(replacement.text, { fileContext: files })
    closeComposerPickers()
    scrollToFile(file.filepath)
    setTimeout(() => {
      textareaRef.current?.focus()
      textareaRef.current?.setSelectionRange(replacement.caret, replacement.caret)
    }, 0)
  }, [inputText, chatFileContext, activeTabId, writeComposerText, closeComposerPickers, scrollToFile, onlineProject, profileAtRoot, profileAtFilesRoot, copyMacFileToOnlineChat])

  const handleCommandDialogClose = useCallback((reason?: 'outside' | 'resize') => {
    closeComposerPickers()

  }, [closeComposerPickers,  tabSessionId])
  const handleFileDialogClose = closeComposerPickers

  const handleCrewReferenceSelect = useCallback(({
    presetId,
    label,
    workspacePath,
    target,
    projectId,
    projectName,
    agentId,
  }: {
    presetId: string
    label: string
    workspacePath: string
    target?: string
    projectId?: string
    projectName?: string
    agentId?: string
  }) => {
    const trigger = composerTriggerRef.current
    const textarea = textareaRef.current
    if (!textarea || trigger?.kind !== '#' || !activeTabId) return
    const nextIsSpace = textarea.value[trigger.end] === ' '
    const replacement = replaceComposerTrigger(textarea.value, trigger, referenceTag({ presetId, label }) + (nextIsSpace ? '' : ' '))
    const currentWorkflowContext = useChatStore.getState().getTabConfig(activeTabId)?.workflowContext || []
    const workflowContext = currentWorkflowContext.filter(item =>
      !textMentionsReference(inputText, item) || textMentionsReference(replacement.text, item))
    if (!workflowContext.some(item => item.presetId === presetId)) {
      workflowContext.push({
        presetId,
        label,
        workspacePath,
        ...(target ? { target } : {}),
        ...(projectId ? { projectId } : {}),
        ...(projectName ? { projectName } : {}),
        ...(agentId ? { agentId } : {}),
      })
    }
    writeComposerText(replacement.text, { workflowContext })
    closeComposerPickers()
    // Selection replaced the token; a new draft at the same position can use it again.
    dismissedTriggerRef.current = null
    setTimeout(() => {
      if (textareaRef.current !== textarea || textarea.value !== replacement.text) return
      const caret = replacement.caret + (nextIsSpace ? 1 : 0)
      textarea.setSelectionRange(caret, caret)
    }, 0)
  }, [inputText, activeTabId, writeComposerText, closeComposerPickers])

  const uploadTargetFolder = useMemo(() => {
    if (agentProfileWorkspace) {
      return `${agentProfileWorkspace.replace(/\/$/, '')}/uploads`
    }
    if (selectedModeCategory === 'workflow') {
      // activeWorkflowWorkspacePath resolves the workflow this chat tab is
      // actually scoped to. workspaceActiveFolder is the file browser's own
      // navigation state -- a separate piece of state that can be empty or
      // pointed elsewhere while the chat itself is scoped to a workflow, which
      // silently dropped pasted screenshots into the shared Workflow/ root
      // instead of the workflow's own folder (confirmed live: a pasted image
      // from the customer-login chat landed at Workflow/pasted-image-*.png).
      return activeWorkflowWorkspacePath || workspaceActiveFolder || 'Workflow'
    }
    return 'Chats'
  }, [activeTab?.sessionId, activeWorkflowWorkspacePath, agentProfileWorkspace, selectedModeCategory, workspaceActiveFolder])

  const uploadFilesToChat = useCallback(async (files: File[]) => {
    const uploadTabId = activeTabId
    const uploadKey = uploadTabId ?? '__none__'
    if (files.length === 0 || isUploadingFiles) {
      console.info('[CHAT_UPLOAD] no files selected or upload already in progress', { fileCount: files.length, isUploadingFiles })
      return
    }
    // An online agent's files go to its server project (this Mac's sign-in carries the request there).
    const uploadProject = onlineProject?.id || agentProfileProjectId

    const uploadIdentity = captureChatIdentity()
    const uploadSessionId = uploadTabId ? useChatStore.getState().getTab(uploadTabId)?.sessionId : undefined
    const stillOwnsUpload = () => isChatIdentityCurrent(uploadIdentity) && Boolean(uploadTabId) &&
      useChatStore.getState().getTab(uploadTabId!)?.sessionId === uploadSessionId
    setTabUploadState(uploadKey, { tabId: uploadTabId, files, canSend: false })
    textareaRef.current?.focus()
    console.info('[CHAT_UPLOAD] starting upload', { count: files.length, target: uploadTargetFolder })
    const conversationKey = activeTab?.metadata?.agentProfileConversationKey
    const isMacRelayedSession = Boolean(uploadSessionId?.startsWith('paired-mac-'))
    const batch = agentProfileId === 'work' && uploadProject && uploadSessionId && conversationKey && !isMacRelayedSession
      ? { tabId: uploadTabId, sessionId: uploadSessionId, pending: [] as { hash: string; name: string }[], submitted: false, completedFiles: [] as { name: string; path: string; type: 'file'; admittedAttachment?: { hash: string; name: string } }[] }
      : null
    if (batch) {
      pendingUploadBatchesRef.current.set(uploadKey, batch)
    } else {
      pendingUploadBatchesRef.current.delete(uploadKey)
    }
    let prepared: Awaited<ReturnType<typeof agentApi.prepareCrewChatFile>>[] | undefined
    if (batch) {
      try {
        prepared = await Promise.all(files.map(file => agentApi.prepareCrewChatFile(file, uploadProject!, { sessionId: batch.sessionId, conversationKey: conversationKey! })))
        batch.pending = prepared.map(file => file.attachment)
        if (stillOwnsUpload()) setTabUploadState(uploadKey, { tabId: uploadTabId, files, canSend: true })
      } catch (error) {
        setTabUploadState(uploadKey, null)
        if (pendingUploadBatchesRef.current.get(uploadKey) === batch) pendingUploadBatchesRef.current.delete(uploadKey)
        addToast(error instanceof Error ? error.message : 'The attachment could not be prepared. Attach it again.', 'error')
        return
      }
    } else if (isMacRelayedSession && agentProfileId === 'work' && uploadProject && uploadSessionId && conversationKey) {
      try {
        prepared = await Promise.all(files.map(file => agentApi.prepareCrewChatFile(file, uploadProject, { sessionId: uploadSessionId, conversationKey })))
      } catch (error) {
        setTabUploadState(uploadKey, null)
        addToast(error instanceof Error ? error.message : 'The attachment could not be prepared. Attach it again.', 'error')
        return
      }
    }
    const uploadedPaths: string[] = []
    const failures: string[] = []

    for (const [index, file] of files.entries()) {
      if (!stillOwnsUpload()) break
      try {
        console.info('[CHAT_UPLOAD] uploading file', { name: file.name, size: file.size, type: file.type })
        const response = prepared ? await prepared[index].upload() : agentProfileId === 'work' && uploadProject
          ? await agentApi.uploadCrewChatFile(file, uploadProject)
          : await agentApi.uploadPlannerFile(file, uploadTargetFolder, `Upload ${file.name} from chat input`)
        const uploadedPath =
          response?.data?.file_path ||
          response?.data?.filepath ||
          response?.file_path ||
          response?.filepath
        if (uploadedPath && typeof uploadedPath === 'string') {
          uploadedPaths.push(uploadedPath)
          if (batch) batch.completedFiles.push({ name: file.name, path: uploadedPath, type: 'file', admittedAttachment: prepared?.[index].attachment })
          console.info('[CHAT_UPLOAD] upload success', { name: file.name, path: uploadedPath })
        } else {
          failures.push(`${file.name}: Upload succeeded but filepath missing in response`)
          console.error('[CHAT_UPLOAD] missing filepath in upload response', response)
        }
      } catch (error) {
        const message = error instanceof Error ? error.message : 'Upload failed'
        failures.push(`${file.name}: ${message}`)
        console.error('[CHAT_UPLOAD] upload failed', { name: file.name, error })
      }
    }

    if (uploadedPaths.length > 0 && stillOwnsUpload()) {

      if (!stillOwnsUpload()) {
        setTabUploadState(uploadKey, null)
        if (batch && !batch.submitted && pendingUploadBatchesRef.current.get(uploadKey) === batch) pendingUploadBatchesRef.current.delete(uploadKey)
        return
      }
      if (uploadTabId && !batch?.submitted) {
        const latestFileContext = useChatStore.getState().getTabConfig(uploadTabId)?.fileContext || chatFileContext
        const seenPaths = new Set(latestFileContext.map((item: { path: string }) => item.path))
        const uploadedContextItems = uploadedPaths
          .filter((path) => {
            if (seenPaths.has(path)) return false
            seenPaths.add(path)
            return true
          })
          .map((path) => ({
            name: attachmentDisplayName(path),
            path,
            type: 'file' as const,
            admittedAttachment: batch?.completedFiles.find(file => file.path === path)?.admittedAttachment,
          }))

        if (uploadedContextItems.length > 0) {
          setTabConfig(uploadTabId, {
            fileContext: [...latestFileContext, ...uploadedContextItems],
          })
        }
      }

      // fileContext is the attachment. Do not also insert a raw @path into the
      // draft: that duplicates the file in the request and makes an upload by
      // itself look like a standalone user message.
      // Attaching a file never rewrites the draft. Another composer instance
      // may have edited it while this upload was in flight.

      const ws = useWorkspaceStore.getState()
      ws.fetchFiles(
        ws.activeFolder ?? undefined,
        ws.activeFolder ? undefined : { maxDepth: 2 }
      ).catch(() => {})

      if (inputOwnerTabIdRef.current === uploadTabId) {
        setTimeout(() => {
          if (inputOwnerTabIdRef.current === uploadTabId) textareaRef.current?.focus()
        }, 0)
      }
    }

    if (failures.length > 0) {
      addToast(`Upload failed for ${failures.length} file(s): ${failures.slice(0, 2).join('; ')}`, 'error')
    }
    if (uploadedPaths.length === 0 && failures.length === 0) {
      addToast('No files were uploaded. Please try again.', 'error')
    }
    console.info('[CHAT_UPLOAD] upload completed', { uploadedCount: uploadedPaths.length, failureCount: failures.length })

    setTabUploadState(uploadKey, null)
    if (batch && !batch.submitted && pendingUploadBatchesRef.current.get(uploadKey) === batch) pendingUploadBatchesRef.current.delete(uploadKey)
  }, [activeTab?.sessionId, agentProfileId, agentProfileProjectId, agentProfileWorkspace, activeTabId, activeTab?.metadata?.agentProfileConversationKey, isUploadingFiles, setTabUploadState, uploadTargetFolder, chatFileContext, setTabConfig, addToast, onlineProject?.id])

  useEffect(() => {
    uploadFilesToChatRef.current = uploadFilesToChat
  }, [uploadFilesToChat])

  const handleUploadFilesSelected = useCallback(async (event: React.ChangeEvent<HTMLInputElement>) => {
    console.info('[CHAT_UPLOAD] file input change fired')
    const files = event.target.files ? Array.from(event.target.files) : []
    event.target.value = ''
    await uploadFilesToChat(files)
  }, [uploadFilesToChat])

  // Project command-terminal drops attach files to this chat, never paste into a TUI.
  useEffect(() => {
    if (!tabSessionId) return
    const drop = (event: Event) => {
      const detail = (event as CustomEvent<TerminalFileDrop>).detail
      if (detail?.sessionId === tabSessionId) void uploadFilesToChat(detail.files)
    }
    window.addEventListener(TERMINAL_FILE_DROP_EVENT, drop)
    return () => window.removeEventListener(TERMINAL_FILE_DROP_EVENT, drop)
  }, [tabSessionId, uploadFilesToChat])

  // Clear the drag overlay if a file drag is cancelled or dropped outside the composer (#7225).
  useEffect(() => {
    if (!isDraggingFiles) return
    const clear = () => setIsDraggingFiles(false)
    window.addEventListener('dragend', clear)
    window.addEventListener('drop', clear)
    window.addEventListener('blur', clear)
    return () => {
      window.removeEventListener('dragend', clear)
      window.removeEventListener('drop', clear)
      window.removeEventListener('blur', clear)
    }
  }, [isDraggingFiles])

  // Attach drag/drop to the full ChatComposerCard with a zero-layout-shift overlay
  // so hovering over the 1-line textarea never pushes it out from under the cursor (#7225).
  const handleComposerDragEnter = useCallback((event: React.DragEvent<HTMLDivElement>) => {
    if (!event.dataTransfer?.types?.includes('Files') && !hasChatFileDrag(event)) return
    event.preventDefault()
    event.stopPropagation()
    setIsDraggingFiles(prev => (prev ? prev : true))
  }, [])

  const handleComposerDragOver = useCallback((event: React.DragEvent<HTMLDivElement>) => {
    if (!event.dataTransfer?.types?.includes('Files') && !hasChatFileDrag(event)) return
    event.preventDefault()
    event.stopPropagation()
    event.dataTransfer.dropEffect = 'copy'
    setIsDraggingFiles(prev => (prev ? prev : true))
  }, [])

  const handleComposerDragLeave = useCallback((event: React.DragEvent<HTMLDivElement>) => {
    if (!event.dataTransfer?.types?.includes('Files') && !hasChatFileDrag(event)) return
    event.preventDefault()
    event.stopPropagation()
    const nextTarget = event.relatedTarget as Node | null
    if (nextTarget && event.currentTarget.contains(nextTarget)) return
    setIsDraggingFiles(false)
  }, [])


  const handleComposerDrop = useCallback(async (event: React.DragEvent<HTMLDivElement>) => {
    // A project file from Files or Changes joins the message as an @file reference, as the @ picker does.
    const projectFile = hasChatFileDrag(event) ? readChatFileDrag(event) : null
    if (projectFile && onlineAgentTab) {
      // A file from this Mac project's Files panel: the online agent gets a copy in its server project.
      event.preventDefault()
      event.stopPropagation()
      setIsDraggingFiles(false)
      await copyMacFileToOnlineChat(projectFile.path)
      return
    }
    if (projectFile) {
      event.preventDefault()
      event.stopPropagation()
      setIsDraggingFiles(false)
      if (!activeTabId) return
      const caret = textareaRef.current?.selectionStart ?? inputText.length
      const before = inputText.slice(0, caret), after = inputText.slice(caret)
      const reference = `${before && !/\s$/.test(before) ? ' ' : ''}${formatFileReference(projectFile.path)} `
      const text = before + reference + after
      const files = chatFileContext.some(existing => existing.path === projectFile.path) ? chatFileContext : [...chatFileContext, projectFile]
      writeComposerText(text, { fileContext: files })
      setTimeout(() => {
        const end = before.length + reference.length
        textareaRef.current?.focus()
        textareaRef.current?.setSelectionRange(end, end)
      }, 0)
      return
    }
    if (!event.dataTransfer?.files?.length) return
    event.preventDefault()
    event.stopPropagation()
    setIsDraggingFiles(false)
    const files = Array.from(event.dataTransfer.files)
    console.info('[CHAT_UPLOAD] files dropped', { count: files.length })
    await uploadFilesToChat(files)
  }, [uploadFilesToChat, activeTabId, inputText, chatFileContext, writeComposerText, onlineAgentTab, copyMacFileToOnlineChat])

  // Inline skill popup: toggle skill (stays open for multi-select)
  const handleSkillPopupToggle = useCallback((skillFolderName: string) => {
    onSkillToggle(skillFolderName)
  }, [onSkillToggle])

  // Close skill popup: remove trigger text and close
  const handleSkillPopupClose = useCallback(() => {
    if (exclamationPosition >= 0) {
      const before = inputText.substring(0, exclamationPosition)
      const after = inputText.substring(exclamationPosition + 1 + skillPopupSearchQuery.length)
      const newText = (before + after).replace(/  +/g, ' ')
      latestInputTextRef.current = newText
      setLocalInputText(newText)
      if (syncToStoreTimeoutRef.current) {
        clearTimeout(syncToStoreTimeoutRef.current)
        syncToStoreTimeoutRef.current = null
      }
      if (activeTabId) {
        setTabConfig(activeTabId, { inputText: newText })
      }
    }
    setShowSkillPopup(false)
    setExclamationPosition(-1)
    setSkillPopupSearchQuery('')
    setTimeout(() => textareaRef.current?.focus(), 0)
  }, [exclamationPosition, inputText, skillPopupSearchQuery, activeTabId, setTabConfig])

  // Inline server popup: toggle server (stays open for multi-select)
  const handleServerPopupToggle = useCallback((serverName: string) => {
    onManualServerToggle(serverName)
  }, [onManualServerToggle])

  // Close server popup: remove trigger text and close
  const handleServerPopupClose = useCallback(() => {
    if (dollarPosition >= 0) {
      const before = inputText.substring(0, dollarPosition)
      const after = inputText.substring(dollarPosition + 1 + serverPopupSearchQuery.length)
      const newText = (before + after).replace(/  +/g, ' ')
      latestInputTextRef.current = newText
      setLocalInputText(newText)
      if (syncToStoreTimeoutRef.current) {
        clearTimeout(syncToStoreTimeoutRef.current)
        syncToStoreTimeoutRef.current = null
      }
      if (activeTabId) {
        setTabConfig(activeTabId, { inputText: newText })
      }
    }
    setShowServerPopup(false)
    setDollarPosition(-1)
    setServerPopupSearchQuery('')
    setTimeout(() => textareaRef.current?.focus(), 0)
  }, [dollarPosition, inputText, serverPopupSearchQuery, activeTabId, setTabConfig])

  // Memoized items arrays for inline popups — skip work completely while closed (#7609).
  const skillPopupItems: InlineSelectionItem[] = useMemo(() => {
    if (!showSkillPopup) return EMPTY_INLINE_ITEMS
    const seen = new Set<string>()
    return allSkills
      .filter(s => {
        if (seen.has(s.folder_name)) return false
        seen.add(s.folder_name)
        return true
      })
      .map(s => ({
        id: s.folder_name,
        name: s.frontmatter.name,
        description: s.frontmatter.description,
        isSelected: selectedSkills.includes(s.folder_name)
      }))
  }, [showSkillPopup, allSkills, selectedSkills])

  const serverPopupItems: InlineSelectionItem[] = useMemo(() => {
    if (!showServerPopup) return EMPTY_INLINE_ITEMS
    return [...new Set(availableServers)].map(name => ({
      id: name,
      name,
      isSelected: manualSelectedServers.includes(name)
    }))
  }, [showServerPopup, availableServers, manualSelectedServers])

  // When user presses → on a folder in the file dialog, set search context to that folder (input after @ becomes folder path)
  const handleNavigateIntoFolder = useCallback((folderPath: string) => {
    const trigger = composerTriggerRef.current
    if (trigger?.kind !== '@' || !activeTabId) return
    const reference = formatFileReference(folderPath)
    const replacement = replaceComposerTrigger(inputText, trigger, reference)
    writeComposerText(replacement.text)
    composerTriggerRef.current = { ...trigger, end: replacement.caret, query: folderPath }
    setFileSearchQuery(folderPath)
    setTimeout(() => {
      textareaRef.current?.focus()
      // Keep a quoted path open for further filtering.
      const caret = reference.startsWith('@"') ? replacement.caret - 1 : replacement.caret
      textareaRef.current?.setSelectionRange(caret, caret)
    }, 0)
  }, [activeTabId, inputText, writeComposerText])

  // Removed editing preset query functionality - not needed for multi-agent mode

  // Scheduled runs keep their stop and background actions beside the composer.
  // Bot runs still use the separate footer in ChatArea.
  const hasRunFooter = !!activeTab?.metadata?.isBotRun && !activeTab?.metadata?.isScheduledRun
  const showStopButton = !!tabSessionId && isTurnShownInFlight && !hasRunFooter
  const stopButton = activeTabId ? <SessionStopButton tabId={activeTabId} /> : null
  const backgroundWorkPill = activeTabId && tabSessionId && !hasRunFooter
    ? <BackgroundWorkPill tabId={activeTabId} />
    : null
  // Compact composer controls stay inside the input card.

  // Check if query is valid (view-only tabs cannot submit)
  const hasValidQuery = hasComposerContent
  const inputDisabled = pendingNativeChoice || isViewOnly || (!tabSessionId && !canBootstrapMultiAgentTab && !canBootstrapWorkflowPhaseTab)
  // Product follow-ups are queued while a structured turn is working, including
  // the short interval before the backend has attached the live session.
  const submitButtonDisabled = shortcutBlocked || pendingNativeChoice || !hasValidQuery || !hasSubmitTarget || isViewOnly || isCdpDisconnected || (isUploadingFiles && !uploadingFiles?.canSend && !currentUploadBatch?.submitted)
  const sendButtonLabel = isStreaming || transcriptTurnActive ? 'Steer' : 'Send'

  const latestPlanEvent = useChatStore(state => (tabConfig?.planAwaitingStart && tabSessionId) ? latestPlanReplyEvent(state.tabEvents[tabSessionId]) : undefined)
  const hasTabEvents = useChatStore(state => Boolean(tabSessionId && (state.tabEvents[tabSessionId]?.length ?? 0) > 0))
  const latestPlanText = useMemo(() => planReplyText(latestPlanEvent), [latestPlanEvent])

  // Memoized placeholder
  const placeholder = useMemo(() => {
    if (pendingNativeChoice) return 'Choose an option above to continue…'
    if (typedAnswer) return typedAnswer.plan ? 'Type changes to the plan, or approve it above…' : 'Type your answer, or choose above…'
    if (isViewOnly && viewOnlyWriter) return `This is ${viewOnlyWriter}'s chat. Only they can write here.`
    if (isViewOnly) return "View only — cannot continue this conversation"
    if (planReady) return 'Describe changes to the plan, or click Approve & start…'
    if (planOn) return 'Describe what to plan… (nothing changes until you approve)'
    if (goalOn) return 'Describe the goal: when is the work done?'
    if (placeholderOverride !== undefined) return placeholderOverride
    if (isProductSurface || activeTab?.metadata?.agentProfileId === 'work') return ''
    if (isWorkflowPhaseChat) {
      return 'Chat with the automation builder…'
    }
    return 'Ask anything…'
  }, [isProductSurface, activeTab?.metadata?.agentProfileId, isViewOnly, viewOnlyWriter, isWorkflowPhaseChat, placeholderOverride, pendingNativeChoice, typedAnswer, planOn, planReady, goalOn])

  // Stable composer-chrome callbacks & memoized props declared before early returns
  // so typing keystrokes never re-render non-typing chrome (model chip, mode menu, mic, etc.).
  const openAttachmentPicker = useCallback(() => {
    closeComposerPickers()
    const inputEl = fileUploadInputRef.current
    if (!inputEl) {
      addToast('Upload input not ready. Please retry.', 'error')
      return
    }
    inputEl.click()
  }, [closeComposerPickers, addToast])

  const openImagePicker = useCallback(() => {
    closeComposerPickers()
    const inputEl = imageUploadInputRef.current
    if (!inputEl) {
      addToast('Photo picker not ready. Please retry.', 'error')
      return
    }
    inputEl.click()
  }, [closeComposerPickers, addToast])

  const canHoldSpaceForVoice = useCallback(
    () => document.activeElement === textareaRef.current && !latestInputTextRef.current.trim(),
    [],
  )

  const handleCommandSelectRef = useRef(handleCommandSelect)
  handleCommandSelectRef.current = handleCommandSelect
  const stableHandleCommandSelect = useCallback((command: string) => {
    handleCommandSelectRef.current(command)
  }, [])

  const commandCatalog = useMemo<ComposerCatalogOptions>(() => ({
    modeCategory: commandModeCategory,
    workshopMode: commandModeCategory === 'workflow' ? getEffectiveWorkflowModes().workshopMode : undefined,
    canWriteWorkflow: canWriteCommandWorkflow,
    agentProfileId: activeTab?.metadata?.agentProfileId,
    nativeGoalSupported,
    nativePlanSupported,
    commands: slashCommands,
  }), [commandModeCategory, getEffectiveWorkflowModes, canWriteCommandWorkflow, activeTab?.metadata?.agentProfileId, nativeGoalSupported, nativePlanSupported, slashCommands])

  const nativeSkillsEntry = useMemo(
    () => nativeSkillCommands.find(command => command.command === '__skills__'),
    [nativeSkillCommands],
  )

  const commandPreview = useMemo(() => (productCommandsAvailable ? {
    catalog: commandCatalog,
    skillsEntry: nativeSkillsEntry,
    onSelectCommand: stableHandleCommandSelect,
    onOpenCommands: openCommandMenu,
  } : undefined), [productCommandsAvailable, commandCatalog, nativeSkillsEntry, stableHandleCommandSelect, openCommandMenu])

  const composerModelActions = useMemo(() => (phone ? undefined : {
    uploading: isUploadingFiles,
    onAttach: openAttachmentPicker,
    commands: commandPreview,
    // New chat in the Context section starts over; no second Clear chat here.
    sendOptions: { busy: isStreaming || transcriptTurnActive },
  }), [phone, isUploadingFiles, openAttachmentPicker, commandPreview, isStreaming, transcriptTurnActive])

  const crewModelTitle = activeTab?.metadata?.agentProfileChatModelLabel
  const crewModelFallback = useMemo(
    () => (crewModelLabel ? <span className="max-w-40 truncate px-1 text-[11px] text-muted-foreground" title={crewModelTitle}>{crewModelLabel}</span> : null),
    [crewModelLabel, crewModelTitle],
  )

  const chatModePlan = useMemo(
    () => (nativePlanSupported ? { on: planOn } : undefined),
    [nativePlanSupported, planOn],
  )

  const chatGoalActive = chatGoal?.goal?.status === 'active'
  const chatGoalObjective = chatGoalActive ? (chatGoal?.goal?.objective ?? '') : ''
  const chatGoalStopOnly = chatGoal?.provider === 'agy-cli'
  const chatModeGoal = useMemo(
    () => (nativeGoalSupported && !isViewOnly ? {
      on: goalOn,
      running: chatGoalActive ? { objective: chatGoalObjective, stopOnly: chatGoalStopOnly } : undefined,
    } : undefined),
    [nativeGoalSupported, isViewOnly, goalOn, chatGoalActive, chatGoalObjective, chatGoalStopOnly],
  )

  const canReviewWith = Boolean(
    !reviewRemoved &&
    agentProfileId === 'work' &&
    activeTabId &&
    tabSessionId &&
    !isViewOnly &&
    activeTab?.metadata?.agentProfileTabCanWrite !== false &&
    activeTab?.metadata?.agentProfileConversationKey &&
    !activeTab.metadata.isScheduledRun &&
    !activeTab.metadata.isBotRun,
  )
  const handleReviewWith = useMemo(
    () => (canReviewWith && activeTabId ? () => openReviewPicker(activeTabId, { target: 'reply' }) : undefined),
    [canReviewWith, activeTabId],
  )

  // Product chats use the roomier project layout; workflow mode keeps the
  // existing toolbar alignment.
  const inputPadX = isProductSurface ? 'px-3' : isMultiAgentMode ? 'px-3' : 'px-4'

  // Keep ChatInput mounted (preserving hook/ref state) when observing another
  // person's read-only tab, without rendering DOM or grabbing shortcuts (#8300).
  if (hidden) return null

  // For view-only (restored) tabs, show a minimal indicator instead of the full input form
  if (isViewOnly) {
    const isScheduledRun = activeTab?.metadata?.isScheduledRun
    const isBotRun = activeTab?.metadata?.isBotRun
    const jobName = activeTab?.metadata?.scheduledJobName
    const botPlatform = activeTab?.metadata?.botPlatform

    return (
      <div data-tour="chat-input-area" data-testid="tour-chat-input-area" className={`${inputPadX} ${isProductSurface ? 'py-1' : 'py-2'}`}>
        <div className="relative flex items-center justify-center gap-2 py-1 text-xs text-muted-foreground">
          <History className="w-3.5 h-3.5" />
          <span>
            {isScheduledRun
              ? `Scheduled run — view only${jobName ? ` (${jobName})` : ''}`
              : isBotRun
                ? `${botPlatform || 'Bot'} run — view only`
              : activeTab?.metadata?.isExecutionRun ? 'Run history — use Builder to chat' : 'View only — restored conversation'}
          </span>
          <div className="ml-auto flex shrink-0 items-center gap-1">
            {backgroundWorkPill}
            {showStopButton && stopButton}

          </div>
        </div>
      </div>
    )
  }

  const compactComposerActions = agentProfileId === 'work' || isWorkflowPhaseChat
  const unifiedComposerMenu = agentProfileId === 'work' && Boolean(agentProfileProjectId && activeTabId && crewModelLabel && activeTab?.metadata?.isViewOnly !== true && activeTab?.metadata?.agentProfileCanOpenModels && activeTab?.metadata?.agentProfileChatModelLabel && !activeTab?.metadata?.agentProfileConversationKey?.startsWith(`${agentProfileProjectId}:chat:agent-`))

  // Shared controls are defined once and placed in the appropriate composer
  // group. The mic always stays with the right-hand send actions.
  const micMounted = voiceCapabilityEnabled && (showMicrophone || micActive)
  // The compact mic owns the send slot when empty or recording. During a turn
  // it also stays available beside Steer so a draft can be extended by voice.
  const micInSendSlot = compactComposerActions && micMounted && (!hasValidQuery || micActive)
  const micEl = micMounted && (
    <MicButton
      ref={micRef}
      profileId={isProductProfile ? (agentProfileId ?? '') : ''}
      onText={handleVoiceText}
      onStateChange={handleMicStateChange}
      chatBusy={isTurnInFlight}
      bannerHost={micBannerHost}
      shortcutEnabled
      hideButton={compactComposerActions && !micInSendSlot && !isTurnInFlight}
      canHoldSpace={canHoldSpaceForVoice}
    />
  )
  const attachmentEl = (
    <ChatComposerAttachButton busy={isUploadingFiles} onClick={openAttachmentPicker}
      tip={isUploadingFiles ? 'Uploading files...' : isProductProfile ? 'Attach files to this chat' : `Upload file(s) to ${uploadTargetFolder}`} />
  )

  return (
    <TooltipProvider>
      <ChatComposerBand product={isProductSurface}>
      <TerminalCommandPopup tabId={activeTabId} />
      {forkFeedback && <div role="status" aria-live="polite" className="flex items-center gap-2 px-3 py-1.5 text-xs text-muted-foreground">
        {forkFeedback.pending ? <><LoadingIndicator aria-hidden="true" className="h-3.5 w-3.5 shrink-0" /><span>Forking this chat… The new tab will open when ready.</span></> : <>
          <span className="min-w-0 flex-1 break-words">{forkFeedback.error}</span>
          <button type="button" className="shrink-0 rounded px-1 font-medium text-foreground hover:underline focus-visible:ring-2 focus-visible:ring-ring" onClick={() => { if (activeTabId) void forkChatTab(activeTabId) }}>Retry</button>
          <button type="button" aria-label="Dismiss fork error" className="shrink-0 rounded p-1 hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring" onClick={() => { if (activeTabId) dismissChatForkFeedback(activeTabId) }}><X aria-hidden="true" className="h-3.5 w-3.5" /></button>
        </>}
      </div>}
      {/* A chat continued outside the app keeps its draft here until it returns. */}
      <div id={terminalComposerId} data-testid="message-composer">
      {/* Read-only workflow/Crew references — same style as FileContextDisplay */}
      {(tabConfig?.workflowContext?.length ?? 0) > 0 && (
        <div className={inputPadX}>
          <div className="border rounded px-1.5 py-0.5 mb-1 bg-muted/60 border-border">
            <div className="flex items-center gap-1.5 flex-wrap">
              <span className="text-xs font-medium text-muted-foreground">
                <Layers className="w-3 h-3 inline-block mr-0.5 -mt-0.5" />
                References:
              </span>
              {tabConfig!.workflowContext.map((w, index) => (
                <div key={w.presetId} className="flex items-center gap-0.5">
                  {w.presetId.startsWith('agent:') && (
                    <span className="text-[10px] text-muted-foreground">Agent</span>
                  )}
                  <span className="text-xs text-foreground font-mono">
                    {w.label}
                  </span>
                  {w.presetId.startsWith('agent:') && w.projectName && (
                    <span className="text-[10px] text-muted-foreground">({w.projectName})</span>
                  )}
                  {agentProfileId === 'work' && agentProfileProjectId && !isViewOnly && w.presetId.startsWith('crew:') && w.workspacePath && (
                    <ComposerProjectLinkButton
                      projectId={agentProfileProjectId}
                      targetWorkspacePath={w.workspacePath}
                      targetLabel={w.label}
                      onLinked={label => addToast(`Linked ${label} — agents here can reach its agents without #`, 'info')}
                    />
                  )}
                  {agentProfileId === 'work' && agentProfileProjectId && !isViewOnly && w.presetId.startsWith('agent:') && w.projectId && w.workspacePath && (w.agentId || w.target) && (
                    <ComposerProjectLinkButton
                      projectId={agentProfileProjectId}
                      targetWorkspacePath={w.workspacePath}
                      targetLabel={w.label}
                      targetAgentId={w.agentId || w.target}
                      onLinked={label => addToast(`Linked ${label} — agents here can reach it without #`, 'info')}
                    />
                  )}
                  <button
                    type="button"
                    onClick={() => {
                      if (activeTabId) {
                        const remaining = tabConfig!.workflowContext.filter(wc => wc.presetId !== w.presetId)
                        setTabConfig(activeTabId, { workflowContext: remaining })
                        if (textMentionsReference(inputText, w)) {
                          const newText = removeReferenceTags(inputText, w)
                          latestInputTextRef.current = newText
                          setLocalInputText(newText)
                          setTabConfig(activeTabId, { inputText: newText })
                        }
                      }
                    }}
                    className="p-0.5 hover:bg-destructive/10 rounded text-destructive"
                    title="Remove reference context"
                  >
                    <X className="w-2 h-2" />
                  </button>
                  {index < tabConfig!.workflowContext.length - 1 && (
                    <span className="text-xs text-muted-foreground">&bull;</span>
                  )}
                </div>
              ))}
              <button
                type="button"
                onClick={() => {
                  if (activeTabId) {
                    const references = tabConfig!.workflowContext
                    setTabConfig(activeTabId, { workflowContext: [] })
                    let newText = inputText
                    references.forEach(reference => { newText = removeReferenceTags(newText, reference) })
                    latestInputTextRef.current = newText
                    setLocalInputText(newText)
                    setTabConfig(activeTabId, { inputText: newText })
                  }
                }}
                className="text-xs text-muted-foreground hover:text-foreground hover:underline ml-0.5"
              >
                Clear
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Input Form */}
      {/* The transcript above ends with its own margin; keep the band's top
          padding small so the last message and the composer read as one column. */}
      <ChatComposerArea product={isProductSurface} className={inputPadX}>
        <ChatComposerForm
          product={isProductSurface}
          composerState={isDraggingFiles ? 'dragging' : micActive ? 'recording' : isTurnInFlight ? 'working' : inputText.length > 0 ? 'typing' : 'idle'}
          onSubmit={handleSubmit}
          cardProps={{
            onDragEnter: handleComposerDragEnter,
            onDragOver: handleComposerDragOver,
            onDragLeave: handleComposerDragLeave,
            onDrop: handleComposerDrop,
          }}
          aboveCard={<>
          {planReady && (
            <PlanReadyBar
              plan={latestPlanText || undefined}
              onStart={startPlannedWork}
              onSendChanges={sendPlanChanges}
              onMakeChanges={() => textareaRef.current?.focus()}
              onExit={togglePlanMode}
              onReview={!reviewRemoved && agentProfileId === 'work' && activeTabId && tabSessionId && !isViewOnly && activeTab?.metadata?.agentProfileTabCanWrite !== false && activeTab?.metadata?.agentProfileConversationKey && !activeTab.metadata.isScheduledRun && !activeTab.metadata.isBotRun
                ? () => openReviewPicker(activeTabId, { target: 'reply' })
                : undefined}
            />
          )}
          {planOn && !planReady && !pendingNativeChoice && !typedAnswer?.plan && (
            <PlanModeBanner onExit={togglePlanMode} />
          )}
          {agentProfileId === 'work' && agentProfileWorkspace && !isViewOnly && activeTab?.metadata?.agentProfileTabCanWrite !== false && !activeTab?.metadata?.isScheduledRun && !activeTab?.metadata?.isBotRun && (
            <LongFileChatNotice workspacePath={agentProfileWorkspace} chatId={activeTabId || undefined} busy={isTurnInFlight} onSendPrompt={msg => routeSubmit(msg, 'queue')}>
              <UnifiedTeamOnboardingBanner
                key={`unified:${captureChatIdentity()}:${agentProfileWorkspace}`}
                project={agentProfileProjectId}
                workspacePath={agentProfileWorkspace}
                onSendPrompt={msg => routeSubmit(msg, 'queue')}
                onChanged={msg => addToast(msg, 'info')}
              >
                <TeamOnboardingReminder project={agentProfileProjectId}>
                  <CompanyAppsChatNotice workspacePath={agentProfileWorkspace}>
                    <CompanySecretBanner workspacePath={agentProfileWorkspace} project={agentProfileProjectId} onChanged={msg => addToast(msg, 'info')}>
                      <NewCompanySkillBanner
                        key={[captureChatIdentity(), agentProfileWorkspace].join(':')}
                        project={agentProfileProjectId}
                        draftRequest={(id, digest, update) => {
                          if (!activeTabId || !agentProfileProjectId || activeTabId !== useChatStore.getState().activeTabId ||
                              !ownWritableTabs(agentProfileProjectId).some(t => t.tabId === activeTabId)) return false
                          return fillOwnTabDraft(activeTabId, `Help me ${update ? 'update' : 'install'} this plugin in this project: ${JSON.stringify({ id, digest })}. Check my access, the version and local edits. Explain the changes and ask for confirmation before making them. Then verify the result.`)
                        }}
                        workspacePath={agentProfileWorkspace}
                        onChanged={msg => addToast(msg, 'info')}
                      />
                    </CompanySecretBanner>
                  </CompanyAppsChatNotice>
                </TeamOnboardingReminder>
              </UnifiedTeamOnboardingBanner>
            </LongFileChatNotice>
          )}
          {agentProfileId === 'work' && agentProfileProjectId && tabSessionId && activeTabId && !isViewOnly && activeTab?.metadata?.agentProfileTabCanWrite !== false && !activeTab?.metadata?.isScheduledRun && !activeTab?.metadata?.isBotRun && (
            <ChatWatcherNudgeBar
              projectId={agentProfileProjectId}
              workspacePath={agentProfileWorkspace || ''}
              sessionId={tabSessionId}
              draft={inputText}
              isEmptyChat={!hasTabEvents}
              streaming={isTurnInFlight}
              onSendPrompt={msg => routeSubmit(msg, 'queue')}
              onToast={msg => addToast(msg, 'info')}
            />
          )}
          {activeTabId && <BtwPanel tabId={activeTabId} onAddToChat={text => routeSubmit(text, 'queue')} />}
          {activeTabId && <LimitsPanel tabId={activeTabId} busy={isTurnInFlight} />}
          {activeTabId && <SecondOpinionPanel tabId={activeTabId} workspacePath={agentProfileWorkspace || ''} onAddToChat={text => routeSubmit(text, 'queue')} />}
          {activeTabId && <DiscussPanel tabId={activeTabId} workspacePath={agentProfileWorkspace || ''} onAddToChat={text => routeSubmit(text, 'queue')} />}
          {tabSessionId && activeTabId && <TodoBar key={tabSessionId} sessionId={tabSessionId} busy={isTurnInFlight}
            onContinue={isViewOnly ? undefined : () => { void onSubmit(TODO_CONTINUE_MESSAGE, { sourceTabId: activeTabId, deliveryMode: 'steer', submissionId: randomUUID() }) }} />}
          {nextSteps.steps && activeTabId && <NextStepsSlot tabId={activeTabId} sessionId={tabSessionId}><NextStepsCard steps={nextSteps.steps} shortcut={composerIdle} footer={tabSessionId && <NextCardForwardLine forwardAt={sessionRuntimeState?.waiting_for_user ? undefined : sessionRuntimeState?.forward_at} parent={sessionRuntimeState?.forward_parent} awaitingFrom={sessionRuntimeState?.awaiting_from} onAction={action => agentApi.forwardWorkerQuestion(tabSessionId, 'next-card', action)} />} onDismiss={nextSteps.dismiss} modes={nextModes} onPick={pickNextOption} onTurnOff={tabSessionId ? () => { void changeChatContext(tabSessionId, { next_steps: false }) } : undefined} onTurnOn={tabSessionId ? () => { void changeChatContext(tabSessionId, { next_steps: true }) } : undefined} /></NextStepsSlot>}
          <div ref={setMicBannerHost} className="empty:hidden" />
          {!showCommandDialog && !isViewOnly && (shortcutError
            ? <button type="button" className="mx-3 text-xs" onClick={nativeSkillCatalog.refresh}>Could not check your commands. Try again</button>
            : checkingShortcut ? <span role="status" className="mx-3 text-xs">Checking available commands…</span>
              : shortcut && shortcutRow && <PluginShortcut prefix={skillPrefix} key={shortcutKey} name={shortcut} project={activeTab?.metadata?.agentProfileProjectTitle || onlineProject?.name} row={shortcutRow} selected={chosen?.id}
                open={choosingShortcut} onOpen={() => setOpenShortcut(choosingShortcut ? '' : shortcutKey)}
                choose={chooseShortcut} refresh={nativeSkillCatalog.refresh} saving={savingShortcut} />)}
          {/* The inline token occupies the textarea, hiding its native placeholder. */}
          {skillHint && (
            <div role="status" id={skillHelpId} className="mx-3 my-1 break-words text-xs text-muted-foreground">
              {skillHint} {skillReminder ? `Or click ${sendButtonLabel} to run it alone.` : requestedSkill?.argument_hint}
            </div>
          )}
          {requestedSkillId && !requestedSkill && !nativeSkillCatalog.loading && (
            <button type="button" className="mx-3 text-xs text-muted-foreground" onClick={() => activeTabId && setTabConfig(activeTabId, { requestedSkillId: undefined, inlineSkillName: undefined })}>Skill unavailable · Remove selection</button>
          )}
          {tabSessionId && activeTabId && !isViewOnly && <Suspense fallback={null}><DurableChatQueue ref={durableQueueRef} key={tabSessionId} sessionId={tabSessionId} tabId={activeTabId} busy={isTurnInFlight} canEdit={!queryToSubmit.trim() && !pendingCommand && !requestedSkillId && !isUploadingFiles} onEdit={restoreQueuedDraft} /></Suspense>}
        </>}>
            {uploadingFiles && uploadingFiles.tabId === activeTabId && <UploadingAttachments files={uploadingFiles.files} />}
            <FileContextDisplay
              attachmentMode
              files={chatFileContext}
              onRemoveFile={removeFileFromContext}
              onClearAll={clearFileContext}
              agentMode={agentMode}
              isRequiredFolderSelected={true}
            />
            {/* Queued messages: a message sent while the agent is still working is
                held here until the current turn ends, then sent as the next one.
                The product surface used to collapse this to a bare "N messages
                queued" count with no visible content -- reported directly: a
                message typed mid-turn "doesn't show up anywhere". Reusing the
                same list the developer surface uses means what was actually
                typed stays visible while it waits. */}
            {queuedMessages.length > 0 && (
              <div className="space-y-1">
                {tabConfig?.queueError && (
                  <div role="alert" className="flex items-center gap-2 text-xs text-amber-600">
                    <span>{tabConfig.queueError}</span>
                    <button type="button" onClick={() => {
                      if (activeTabId) setTabConfig(activeTabId, { queueError: undefined })
                    }}>Retry queue</button>
                  </div>
                )}
                {queuedDisplayItems.map((item, index) => {
                  if (item.type === 'auto-group') {
                    return (
                      <QueuedAutoNotificationGroup
                        key={`auto-group-${item.items[0]?.index ?? index}`}
                        items={item.items}
                        onDelete={removeQueuedMessageAtIndex}
                        onSteer={queuedSteerHandler}
                        steeringIndex={steeringIndex}
                      />
                    )
                  }

                  const display = askAIDisplayText(item.msg)
                  const isLong = display.length > 150
                  const preview = isLong ? display.substring(0, 150) + '...' : display
                  return (
                    <QueuedMessageItem
                      key={item.index}
                      index={item.index}
                      msg={item.msg}
                      preview={preview}
                      isLong={isLong}
                      onDelete={() => removeQueuedMessageAtIndex(item.index)}
                      onSteer={queuedSteerHandler ? () => queuedSteerHandler(item.index, item.msg) : undefined}
                      isSteering={steeringIndex === item.index}
                    />
                  )
                })}
              </div>
            )}
            {/* Show text input — compact and auto-growing (no reserved dead
                space). adjustTextareaHeight's early-return guard prevents the
                per-keystroke height='auto' reflow that would otherwise resize the
                terminal on single-line typing; only a real wrap grows it. */}
            <div>
            {pendingCommand && !isViewOnly && (
              <button type="button" aria-label={`Remove /${pendingCommand}`}
                className="mx-3 mt-2 inline-flex items-center gap-1 rounded-md bg-muted px-2 py-1 text-xs font-medium hover:bg-accent"
                onClick={() => {
                  writeComposerText(latestInputTextRef.current, { pendingCommand: undefined })
                  textareaRef.current?.focus()
                }}>
                /{pendingCommand}<X className="size-3" aria-hidden="true" />
              </button>
            )}
            <ChatComposerTextarea
              product={isProductSurface}
              data-tour="chat-input-box"
              ref={textareaRef}
              value={inputText}
              onChange={handleTextChange}
              onFocus={() => { void ensureMultiAgentTabReady() }}
              onBlur={() => {
                flushPendingDraftToStore()
                flushTypingResizePerfLog()
                if (composerTriggerRef.current?.kind === '#') closeComposerPickers()
              }}
              onKeyDown={handleKeyDown}
              onSelect={event => updateComposerPicker(event.currentTarget)}
              onCompositionStart={() => { composingRef.current = true; closeComposerPickers() }}
              onCompositionEnd={event => { composingRef.current = false; updateComposerPicker(event.currentTarget) }}
              role="combobox"
              aria-label="Message"
              aria-autocomplete="list"
              aria-expanded={showCommandDialog || showFileDialog || showCrewReferences}
              aria-controls={showCommandDialog ? commandListId : showFileDialog ? fileListId : showCrewReferences ? referenceListId : undefined}
              aria-activedescendant={showCrewReferences ? activeReferenceOption : showCommandDialog || showFileDialog ? activeComposerOption : undefined}
              onPaste={event => { closeComposerPickers(); handlePaste(event) }}
              rows={isProductSurface ? 1 : undefined}
              aria-describedby={skillHint ? skillHelpId : undefined}
              placeholder={pendingCommand ? `Type what you want /${pendingCommand} to do, then press Enter.` : skillHint || nextPrompt.text || (!isViewOnly && !pendingNativeChoice && !typedAnswer ? composerKeyHint(placeholder, isTurnInFlight, messageLimit) : placeholder)}
              title={nextPrompt.text ? 'Suggested next message. Tab to use; Escape to dismiss.' : undefined}
              disabled={inputDisabled}
              data-testid="chat-input-textarea"
              data-chat-composer
            />
            </div>
            {isDraggingFiles && (
              <div
                aria-hidden="true"
                data-testid="chat-input-drop-overlay"
                className="pointer-events-none absolute inset-0 z-20 !mt-0 flex items-center justify-center rounded-[inherit] border-2 border-dashed border-primary bg-background/90 px-3 text-center text-xs font-medium text-primary"
              >
                {onlineProject && onlineProject.kind !== 'mac' ? `Drop files to send them · copied to ${onlineProject.name} on the server` : 'Drop files to add them to this message'}
              </div>
            )}
<ChatComposerControls>
              <div className={'flex min-w-0 max-md:flex-1 max-md:flex-nowrap max-md:gap-0.5 max-md:overflow-hidden md:max-w-full md:flex-wrap md:gap-1 items-center'}>
                {compactComposerActions && (phone || !unifiedComposerMenu) && <ComposerActionsMenu
                  resetKey={activeTabId}
                  uploading={isUploadingFiles}
                  onAttach={openAttachmentPicker}
                  onImage={!isViewOnly && activeTab?.metadata?.agentProfileTabCanWrite !== false ? openImagePicker : undefined}
                  phoneOptions={agentProfileId === 'work' && activeTabId && tabSessionId ? (rowClass, run) => <PhoneComposerOptions tabId={activeTabId} sessionId={tabSessionId}
                    mode={planOn ? 'plan' : goalOn ? 'goal' : undefined} hasModes={nativePlanSupported || (nativeGoalSupported && !isViewOnly)} rowClass={rowClass} run={run} /> : undefined}
                  onHandOff={!onlineProject && !isViewOnly && activeTab?.metadata?.agentProfileId === 'work' && activeTab.metadata.agentProfileProjectId && activeTab.metadata.agentProfileTabCanWrite !== false && activeTab.metadata.agentProfileChatLocation !== 'mac'
                    ? () => window.dispatchEvent(new CustomEvent('agentworks:hand-off-open', { detail: { project: activeTab.metadata!.agentProfileProjectId, chatKey: activeTab.sessionId || activeTab.metadata!.agentProfileConversationKey || activeTab.metadata!.agentProfileProjectId } }))
                    : undefined}
                  commands={commandPreview}
                  sendOptions={{
                    busy: isStreaming || transcriptTurnActive,
                    onNewChat: showNewChatAction ? onNewChat : undefined,
                  }}
                />}

                {chatInputStatusLine && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <div
                        data-testid="chat-input-statusline"
                        className="flex h-7 max-w-[220px] items-center rounded-md border border-lime-400/20 bg-lime-400/5 px-1.5 font-mono text-[10px] text-lime-200/90 max-md:hidden"
                        role="status"
                        aria-label={`Provider status: ${chatInputStatusLine}`}
                      >
                        <span className="truncate">{chatInputStatusLine}</span>
                      </div>
                    </TooltipTrigger>
                      <TooltipContent side="top">
                        <p>Runtime status · {chatInputStatusLine}</p>
                      </TooltipContent>
                  </Tooltip>
                )}
                {/* Server and LLM Selection — hidden in workflow phase chat (servers come from preset) */}
                {(
                  <div data-tour="chat-input-tools" data-testid="tour-chat-input-tools" className="flex min-w-0 max-w-full flex-wrap items-center gap-1 empty:hidden">
                      {isProductSurface && newConversationEnabled && (
                        <NewChatControl
                          engines={engineOptions.map(option => ({ id: option.id, label: option.label || option.id }))}
                          onStart={requestNewConversation}
                        />
                      )}
                    {/* Browser access lives in the chat header for multi-agent mode. */}
                    {!hideExtras && !isMultiAgentMode && <button
                      type="button"
                      data-tour="chat-browser-tools"
                      data-testid="tour-chat-browser-tools"
                      onClick={() => {
                        setShowCdpPopup(true)
                        setWorkspaceMinimized(true)
                      }}
                      disabled={isStreaming}
                      className={`group flex items-center gap-1 p-1.5 rounded-md border transition-all duration-200 ${
                        browserMode === 'cdp'
                          ? cdpConnected === false
                            ? 'bg-red-900/40 border-red-600 text-red-400'
                            : cdpChecking || cdpConnected === null
                              ? 'bg-yellow-900/40 border-yellow-600 text-yellow-400'
                              : 'bg-green-900/40 border-green-600 text-green-400'
                          : browserMode === 'extension'
                              ? 'bg-cyan-900/40 border-cyan-600 text-cyan-300'
                              : browserMode === 'headless'
                                ? 'bg-blue-900/40 border-blue-600 text-blue-400'
                                : 'bg-gray-800 border-gray-600 text-gray-500'
                      } ${isStreaming ? 'opacity-50 cursor-not-allowed' : 'cursor-pointer hover:pr-2'}`}
                    >
                      <Globe className="w-4 h-4 flex-shrink-0" />
                      {browserMode && browserMode !== 'none' ? (
                        <span className={`text-[10px] font-semibold px-1 rounded ${
                          browserMode === 'cdp'
                            ? cdpConnected === false
                              ? 'bg-red-800 text-red-200'
                              : cdpChecking || cdpConnected === null
                                ? 'bg-yellow-800 text-yellow-200'
                                : 'bg-green-800 text-green-200'
                            : browserMode === 'extension'
                                ? 'bg-cyan-800 text-cyan-100'
                                : 'bg-blue-800 text-blue-200'
                        }`}>
                          {browserMode === 'cdp' ? 'CDP' : browserMode === 'extension' ? 'Chrome / Edge' : 'In-app'}
                        </span>
                      ) : (
                        <span className="text-xs font-medium max-w-0 overflow-hidden whitespace-nowrap group-hover:max-w-[60px] transition-all duration-200">
                          Browser
                        </span>
                      )}
                    </button>}
                  </div>
                )}

                {/* Browser Access Configuration Popup */}
                {showCdpPopup && (
                  <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 backdrop-blur-sm" onClick={() => { setShowCdpPopup(false); setWorkspaceMinimized(false) }}>
                    <div className="w-full max-w-3xl overflow-hidden rounded-xl border border-border bg-background text-foreground shadow-2xl" onClick={(e) => e.stopPropagation()}>
                      {/* Header */}
                      <div className="flex items-start justify-between gap-4 border-b border-border px-5 py-4">
                        <div className="flex items-start gap-3">
                          <div className="flex h-9 w-9 items-center justify-center rounded-lg border border-primary/20 bg-primary/10 text-primary">
                            <Globe className="h-4 w-4" />
                          </div>
                          <div>
                            <h3 className="text-base font-semibold">Browser Access</h3>
                            <p className="mt-0.5 text-xs text-muted-foreground">Choose how this chat can drive websites.</p>
                          </div>
                        </div>
                        <button onClick={() => { setShowCdpPopup(false); setWorkspaceMinimized(false) }} className="rounded-md p-1.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground">
                          <X className="w-5 h-5" />
                        </button>
                      </div>

                      {/* Content */}
                      <div className="space-y-4 px-5 py-4">

                        {/* Mode options */}
                        <div className="grid gap-3 md:grid-cols-3">
                          {/* Account browser */}
                          <label className={`flex min-h-[132px] cursor-pointer flex-col gap-3 rounded-lg border p-3 transition-colors ${
                            browserMode === 'extension'
                              ? 'border-cyan-500 bg-cyan-500/10 ring-1 ring-cyan-500/20'
                              : 'border-border bg-card/40 hover:bg-muted/50'
                          }`}>
                            <input
                              type="radio"
                              name="browserMode"
                              checked={browserMode === 'extension'}
                              onChange={() => setBrowserMode('extension')}
                              className="sr-only"
                            />
                            <div className="flex items-center gap-2">
                              <span className={`h-3 w-3 rounded-full border ${browserMode === 'extension' ? 'border-cyan-400 bg-cyan-400 ring-4 ring-cyan-400/20' : 'border-muted-foreground/50'}`} />
                              <div className="text-sm font-medium">Chrome / Edge</div>
                            </div>
                            <div className="text-xs leading-5 text-muted-foreground">
                              Uses the browser you select in this project's Browser panel.
                            </div>

                          </label>

                          {/* Headless */}
                          <label className={`flex min-h-[132px] cursor-pointer flex-col gap-3 rounded-lg border p-3 transition-colors ${
                            browserMode === 'headless'
                              ? 'border-primary bg-primary/10 ring-1 ring-primary/20'
                              : 'border-border bg-card/40 hover:bg-muted/50'
                          }`}>
                            <input
                              type="radio"
                              name="browserMode"
                              checked={browserMode === 'headless'}
                              onChange={() => setBrowserMode('headless')}
                              className="sr-only"
                            />
                            <div className="flex items-center gap-2">
                              <span className={`h-3 w-3 rounded-full border ${browserMode === 'headless' ? 'border-primary bg-primary ring-4 ring-primary/20' : 'border-muted-foreground/50'}`} />
                              <div className="text-sm font-medium">Headless</div>
                            </div>
                            <div className="text-xs leading-5 text-muted-foreground">
                              Background Chromium via{' '}
                              <a
                                href="https://github.com/vercel/agent-browser"
                                target="_blank"
                                rel="noopener noreferrer"
                                className="text-primary hover:underline"
                                onClick={(e) => e.stopPropagation()}
                              >
                                agent-browser
                              </a>
                              . No visible window.
                            </div>
                          </label>

                          {/* CDP */}
                          <label className={`flex min-h-[132px] flex-col gap-3 rounded-lg border p-3 transition-colors ${
                            !cdpEnabled ? 'cursor-not-allowed opacity-60 ' : 'cursor-pointer '
                          }${
                            browserMode === 'cdp'
                              ? 'border-emerald-500 bg-emerald-500/10 ring-1 ring-emerald-500/20'
                              : 'border-border bg-card/40 hover:bg-muted/50'
                          }`}>
                            <input
                              type="radio"
                              name="browserMode"
                              checked={browserMode === 'cdp'}
                              disabled={!cdpEnabled}
                              onChange={() => setBrowserMode('cdp')}
                              className="sr-only"
                            />
                            <div className="flex items-center gap-2">
                              <span className={`h-3 w-3 rounded-full border ${browserMode === 'cdp' ? 'border-emerald-400 bg-emerald-400 ring-4 ring-emerald-400/20' : 'border-muted-foreground/50'}`} />
                              <div className="text-sm font-medium">Local Chrome</div>
                              {!cdpEnabled && <span className="rounded bg-muted px-1.5 py-0.5 text-[10px] uppercase tracking-wide text-muted-foreground">Disabled on server</span>}
                            </div>
                            <div className="text-xs leading-5 text-muted-foreground">
                              {cdpEnabled
                                ? 'Connects to your real Chrome browser through CDP. Useful when login state matters.'
                                : 'Unavailable in this deployment. Browser work runs in managed headless Chromium.'}
                            </div>
                            {browserMode === 'cdp' && (
                              <div className={`mt-auto inline-flex w-fit items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${
                                cdpChecking || cdpConnected === null
                                  ? 'bg-amber-500/10 text-amber-300'
                                  : cdpConnected
                                    ? 'bg-emerald-500/10 text-emerald-300'
                                    : 'bg-red-500/10 text-red-300'
                              }`}>
                                <span className={`h-1.5 w-1.5 rounded-full ${cdpConnected ? 'bg-emerald-400' : cdpChecking || cdpConnected === null ? 'bg-amber-400' : 'bg-red-400'}`} />
                                {cdpChecking || cdpConnected === null ? 'Needs check' : cdpConnected ? 'Connected' : 'Not reachable'}
                              </div>
                            )}
                          </label>

                        </div>

                        {/* Context panel */}
                        <div className="rounded-lg border border-border bg-muted/25 p-4">
                          {browserMode === 'cdp' && cdpEnabled && (
                            <div className="space-y-4">
                              <div className="flex flex-wrap items-center justify-between gap-3">
                                <div>
                                  <p className="text-sm font-medium">Local Chrome connection</p>
                                  <p className="mt-0.5 text-xs text-muted-foreground">CDP keeps normal actions in the background; creating or switching tabs may bring visible Chrome forward.</p>
                                </div>
                                <div className="flex items-center gap-2">
                                  <label className="text-xs text-muted-foreground">Port</label>
                                  <input
                                    type="number"
                                    value={cdpPort}
                                    onChange={(e) => setCdpPort(parseInt(e.target.value) || 9222)}
                                    className="h-8 w-20 rounded-md border border-border bg-background px-2 text-sm text-foreground outline-none focus:border-primary"
                                    min={1}
                                    max={65535}
                                  />
                                  <button
                                    type="button"
                                    onClick={() => checkCdpConnection(cdpPort)}
                                    disabled={cdpChecking}
                                    className="h-8 rounded-md border border-border bg-background px-3 text-xs font-medium text-foreground transition-colors hover:bg-muted disabled:opacity-50"
                                  >
                                    {cdpChecking ? 'Checking...' : 'Check'}
                                  </button>
                                </div>
                              </div>

                              <div className="flex items-start gap-2 rounded-md border border-border bg-background/70 px-3 py-2">
                                {cdpChecking ? (
                                  <>
                                    <div className="mt-1 h-2 w-2 shrink-0 rounded-full bg-amber-400 animate-pulse" />
                                    <span className="text-xs text-amber-300">Checking port {cdpPort}...</span>
                                  </>
                                ) : cdpConnected === true ? (
                                  <>
                                    <div className="mt-1 h-2 w-2 shrink-0 rounded-full bg-emerald-400" />
                                    <span className="text-xs text-emerald-300">Connected on port {cdpPort}.</span>
                                  </>
                                ) : cdpConnected === false ? (
                                  <>
                                    <div className="mt-1 h-2 w-2 shrink-0 rounded-full bg-red-400" />
                                    <span className="text-xs text-red-300">
                                      Not reachable on port {cdpPort}.{cdpError ? ` ${cdpError}` : ''}
                                    </span>
                                  </>
                                ) : (
                                  <span className="text-xs text-muted-foreground">Check the connection before saving CDP mode.</span>
                                )}
                              </div>

                              <div className="grid gap-3 md:grid-cols-2">
                                {navigator.platform?.includes('Mac') && (
                                  <div className="rounded-md border border-border bg-background/70 p-3">
                                    <p className="text-xs font-medium">macOS launcher</p>
                                    <p className="mt-1 text-xs text-muted-foreground">Install a dedicated Chrome CDP app profile.</p>
                                    <code className="mt-2 block rounded-md border border-border bg-black/30 px-2 py-1.5 text-[10px] text-emerald-300 break-all">
                                      {chromeCdpInstallCommand(cdpPort)}
                                    </code>
                                    <p className="mt-2 rounded-md border border-amber-500/25 bg-amber-500/10 px-2 py-1.5 text-[11px] leading-snug text-amber-200">
                                      The installer clears quarantine, signs locally, opens the app, and checks port {cdpPort}. If macOS still blocks first launch, allow Chrome CDP in Privacy &amp; Security and open it again.
                                    </p>
                                    <a
                                      href={chromeCdpZipUrl}
                                      download="Chrome-CDP-macOS.zip"
                                      target="_blank"
                                      rel="noopener noreferrer"
                                      onClick={(e) => e.stopPropagation()}
                                      className="mt-2 inline-flex items-center gap-1.5 rounded-md bg-emerald-600 px-2.5 py-1.5 text-xs font-medium text-white transition-colors hover:bg-emerald-500"
                                    >
                                      <Download className="h-3.5 w-3.5" />
                                      Download app
                                    </a>
                                  </div>
                                )}
                                <div className="rounded-md border border-border bg-background/70 p-3">
                                  <p className="text-xs font-medium">Terminal launch</p>
                                  <code className="mt-2 block rounded-md border border-border bg-black/30 px-2 py-1.5 text-[10px] text-emerald-300 break-all">
                                    {chromeCdpLaunchCommand(cdpPort, navigator.platform)}
                                  </code>
                                  <p className="mt-2 text-xs font-medium">Verify</p>
                                  <code className="mt-1 block rounded-md border border-border bg-black/30 px-2 py-1.5 text-[10px] text-sky-300 break-all">
                                    {chromeCdpVerifyCommand(cdpPort)}
                                  </code>
                                </div>
                              </div>
                            </div>
                          )}

                          {browserMode === 'headless' && (
                            <div className="space-y-2">
                              <p className="text-sm font-medium">Headless browser</p>
                              <p className="text-xs leading-5 text-muted-foreground">
                                Powered by{' '}
                                <a
                                  href="https://github.com/vercel/agent-browser"
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  className="text-primary hover:underline"
                                >
                                  agent-browser
                                </a>
                                {' '}by Vercel, running inside a Docker container. The agent navigates Chromium in the background with no visible browser window.
                              </p>
                            </div>
                          )}

                          {browserMode === 'none' && (
                            <p className="text-xs text-muted-foreground">Select a mode to see configuration options.</p>
                          )}
                        </div>
                      </div>

                      {/* Footer */}
                      <div className="flex items-center justify-between gap-3 border-t border-border bg-muted/20 px-5 py-3">
                        <button
                          type="button"
                          onClick={() => {
                            setBrowserMode('none')
                            setShowCdpPopup(false)
                            setWorkspaceMinimized(false)
                          }}
                          className="rounded-md px-3 py-2 text-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                        >
                          Disable Browser
                        </button>
                        <button
                          type="button"
                          onClick={() => { setShowCdpPopup(false); setWorkspaceMinimized(false) }}
                          disabled={browserMode === 'cdp' && cdpConnected !== true}
                          className="rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground transition-colors hover:bg-primary/90 disabled:cursor-not-allowed disabled:opacity-50"
                        >
                          {browserMode === 'cdp' && cdpConnected !== true ? (cdpChecking ? 'Checking...' : 'Connect Chrome First') : 'Done'}
                        </button>
                      </div>
                    </div>
                  </div>
                )}

                {!compactComposerActions && attachmentEl}
                {!compactComposerActions && <ComposerAccountButton />}
                {isWorkflowPhaseChat && goalModelLabel && (() => {
                  if (!(canWriteCommandWorkflow && isInteractiveWorkflowBuilderChat)) return <span className="max-w-40 truncate px-1 text-[11px] text-muted-foreground" aria-label={`Model: ${goalModelLabel}`} title={goalModelLabel}>{goalModelLabel}</span>
                  const label = <button type="button" className="max-w-40 truncate rounded px-1 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" aria-label={`Model: ${goalModelLabel}`} title={`${goalModelLabel} — open Models`}
                    onClick={() => useWorkflowStore.getState().openWorkspaceView('identity', 'llm')}>
                    {goalModelLabel}
                  </button>
                  // Goal and Flow Builders pick the model and reasoning here, like Crew; everyone else sees the label.
                  return workflowPhaseWorkspacePath
                    ? <Suspense fallback={label}><BuilderModelChips workspacePath={workflowPhaseWorkspacePath} sessionId={activeTab?.sessionId || undefined} label={goalModelLabel} fallback={label} /></Suspense>
                    : label
                })()}

                {(agentProfileId === 'work') && agentProfileProjectId && activeTabId && crewModelLabel && activeTab?.metadata?.isViewOnly !== true && activeTab?.metadata?.agentProfileChatModelLabel && !activeTab.metadata.agentProfileConversationKey?.startsWith(`${agentProfileProjectId}:chat:agent-`) && (
                  // Owners pick the model and reasoning here; everyone else sees the label.
                  activeTab.metadata.agentProfileCanOpenModels
                    ? <Suspense fallback={crewModelFallback}><ComposerModelChips tabId={activeTabId} workspacePath={agentProfileWorkspace || ''} label={crewModelLabel} fallback={crewModelFallback}
                      busy={isTurnInFlight}
                      actions={composerModelActions} /></Suspense>
                    : crewModelFallback
                )}
                {/* The connected laptop is named after the model, so the line reads: model, then where commands run. */}
                {/* Like Claude Code's status line: model · effort, then the mode (Auto / Plan; Shift+Tab switches) and how full the context is (#3711). */}
                {/* The mode menu (#3885): Auto / Auto-review / Plan, and what the chat can reach with Change. */}
                {developerMode && messageLimit && tabSessionId && <SendWithLimitMenu open={limitPickOpen} onOpenChange={setLimitPickOpen} stepsOnly={messageLimit.steps_only}
                  onClosed={() => textareaRef.current?.focus()}
                  onPick={limit => { void (async () => {
                    const query = latestInputTextRef.current
                    if (!query.trim() || !await changeChatContext(tabSessionId, { next_message_limit: limit })) return
                    // While work runs it goes as its own queued message, so the limit is that message's alone.
                    if (!executeSlashCommandFromQuery(query.trim())) await routeSubmit(query, isTurnInFlight ? 'queue' : undefined, undefined, 'limit')
                  })() }} />}
                {developerMode && (nativePlanSupported || (nativeGoalSupported && !isViewOnly) || (agentProfileId === 'work' && tabSessionId)) && <ChatModeMenu sessionId={agentProfileId === 'work' ? tabSessionId || undefined : undefined} projectId={agentProfileId === 'work' ? agentProfileProjectId || undefined : undefined}
                  plan={chatModePlan} planReady={planReady} onPlanToggle={togglePlanMode} onStart={startPlannedWork}
                  goal={chatModeGoal}
                  onGoalToggle={toggleGoalMode} onGoalCommand={onGoalCommand}
                  onReviewWith={handleReviewWith} />}
                {developerMode && agentProfileId === 'work' && tabSessionId && <ContextRing sessionId={tabSessionId} busy={isTurnInFlight} />}
                {agentProfileId === 'work' && chatSlackWorkspace && <span data-testid="chat-slack-chip" data-theme-composer-chip="" className="inline-flex max-w-40 items-center rounded px-1 py-0.5 text-[11px] text-muted-foreground" title={`This chat uses your ${chatSlackWorkspace} Slack instead of the project's. Change it in the project's Slack settings.`}><span className="truncate">Slack: {chatSlackWorkspace}</span></span>}
                {agentProfileId === 'work' && chatGoogleAccount && <span data-testid="chat-google-chip" data-theme-composer-chip="" className="inline-flex max-w-48 items-center rounded px-1 py-0.5 text-[11px] text-muted-foreground" title={`This chat uses your ${chatGoogleAccount} Google account instead of the project's. Change it in the project's Google apps settings.`}><span className="truncate">Google: {chatGoogleAccount}</span></span>}
                {agentProfileId === 'work' && !phone && <CodeChatConnectionStatus sessionId={activeTab?.sessionId || ''} />}
                {/* A Code/Crew tab names its account: global:<provider> (or empty: the selected provider's server account) is a shared account with its own limit; anything else is the person's own. */}
                <SharedTokenUsageChip accountProvider={sharedAccountProvider(activeTab?.metadata?.agentProfileConnectionID
                  || (activeTab?.metadata?.agentProfileChatProvider === currentOption?.provider ? activeTab?.metadata?.agentProfileChatConnectionID : undefined), currentOption?.provider)} sessionId={activeTab?.metadata?.agentProfileCanOpenModels ? tabSessionId || undefined : undefined} />
              </div>
              <div className="ml-auto flex shrink-0 max-md:flex-nowrap md:min-w-0 md:max-w-full md:flex-wrap items-center justify-end gap-1">
                <div className="flex items-center gap-1">
                    <div data-tour="chat-send-controls" data-testid="tour-chat-send-controls" className="flex items-center gap-1">
                      {/* A visible Stop while the turn runs; the menus kept it out of sight (owner pressed Escape looking for it). */}
                      {showStopButton && foregroundTurnActive && <Button type="button" variant="ghost" size="icon" onClick={handleStopTurn}
                        aria-label="Stop the current turn" title="Stop the current turn (Esc)" data-testid={TID.COMPOSER_STOP}
                        className="h-7 w-7 rounded-full p-0 bg-diff-del/15 text-diff-del hover:bg-diff-del/25 hover:text-diff-del max-md:h-10 max-md:w-10 max-md:bg-destructive max-md:text-destructive-foreground max-md:hover:bg-destructive/90 max-md:active:scale-95">
                        <Square className="h-3.5 w-3.5 max-md:h-4 max-md:w-4" fill="currentColor" aria-hidden="true" />
                      </Button>}
                      {/* Keep MicButton mounted at a stable tree position so typing in the compact
                          composer never unmounts an in-flight model download banner or status poll. */}
                      {micMounted && (
                        <span
                          data-send-slot={micInSendSlot ? '' : undefined}
                          className="contents"
                        >
                          {micEl}
                        </span>
                      )}
                      {/* Chat and task actions share the popup. While the agent works Enter steers and Cmd/Ctrl+Enter queues next. */}
                      {/* Compact chat box: the mic and the send arrow share one corner slot, like ChatGPT. Empty box: the
                          mic; once there is something to send: the arrow (Steer while a turn runs). Without a mic
                          the arrow keeps its place while idle. While working with no mic, remove that empty
                          slot so Stop is the rightmost control. Typing brings back Send for steering. */}
                      {!micInSendSlot && <span data-send-slot className={compactComposerActions && !hasValidQuery ? (showStopButton && foregroundTurnActive && !micMounted ? 'hidden' : 'invisible') : 'contents'} aria-hidden={compactComposerActions && !hasValidQuery ? true : undefined}><Suspense fallback={<Button type="button" variant="ghost" size="xs" onClick={handleSendButtonClick} disabled={submitButtonDisabled} data-disabled={submitButtonDisabled ? 'true' : undefined} aria-label={sendButtonLabel} title={sendButtonLabel} data-testid={TID.COMPOSER_SEND} className="w-6 border border-border px-0 text-primary hover:bg-muted [&_svg]:size-3.5">
                        <ArrowUp className="h-3.5 w-3.5" aria-hidden="true" />
                      </Button>}>
                      <ChatSendModeButton
                        showOptions={!compactComposerActions}
                        busy={isStreaming || transcriptTurnActive}
                        disabled={submitButtonDisabled}
                        onSend={handleSendButtonClick}
                        onOpenCommands={!compactComposerActions && productCommandsAvailable ? openCommandMenu : undefined}
                        onNewChat={showNewChatAction ? onNewChat : undefined}
                      />
                      </Suspense></span>}
                    </div>
                </div>
              </div>
            </ChatComposerControls>
        </ChatComposerForm>
        <input
          ref={fileUploadInputRef}
          type="file"
          multiple
          onChange={handleUploadFilesSelected}
          className="hidden"
          disabled={isUploadingFiles}
        />
        <input
          ref={imageUploadInputRef}
          type="file"
          accept="image/*"
          multiple
          onChange={handleUploadFilesSelected}
          className="hidden"
          disabled={isUploadingFiles}
        />
      </ChatComposerArea>

      </div>

      {showNativeSkillPicker && <NativeSkillPicker {...nativeSkillCatalog} refresh={nativeSkillCatalog.refresh} close={() => setShowNativeSkillPicker(false)} choose={skill => {
        if (activeTabId) insertSkill(skill, latestInputTextRef.current)
        setShowNativeSkillPicker(false)
        setTimeout(() => textareaRef.current?.focus(), 0)
      }} />}
      {/* Command Selection Dialog */}
      {showCommandDialog && <CommandSelectionDialog
        isOpen={showCommandDialog}
        onClose={handleCommandDialogClose}
        onSelectCommand={handleCommandSelect}
        inputRef={textareaRef}
        onSearchQueryChange={setCommandSearchQuery}
        listId={commandListId}
        onActiveOptionChange={setActiveComposerOption}
        searchQuery={commandSearchQuery}
        position={commandDialogPosition}
        {...commandCatalog}
        workspacePath={customCommandWorkspacePath}
        skillsOnly={skillsOnly}
        preserveTypedShortcut={Boolean(typedShortcut && typedShortcut === commandSearchQuery &&
          (shortcutRow || exactSkill || inlineSkillName || checkingShortcut || shortcutError) &&
          !commandPaletteRef.current && composerTriggerRef.current?.start === inputText.length - inputText.trimStart().length)}
        skillStatus={nativeSkillCatalog.loading ? 'Loading skills…' : nativeSkillCatalog.error}
        skillCommands={nativeSkillCommands}
        {...(skillsOnly || slashCommands || (isWorkflowMode && !canWriteCommandWorkflow) ? {} : {
          onCreateCommand: handleCreateCommand,
          onEditCommand: handleEditCommand,
          onDeleteCommand: handleDeleteCommand,
        })}
      />}

      {/* Command Editor Dialog */}
      {showCommandEditor && (
        <Suspense fallback={null}>
          <CommandEditorDialog
            isOpen={showCommandEditor}
            onClose={handleCommandEditorClose}
            editingCommand={editingUserCommand}
            workspacePath={customCommandWorkspacePath}
          />
        </Suspense>
      )}

      {/* File Selection Dialog */}
      {showFileDialog && <FileSelectionDialog
        isOpen={showFileDialog}
        onClose={handleFileDialogClose}
        onSelectFile={handleFileSelect}
        inputRef={textareaRef}
        listId={fileListId}
        onActiveOptionChange={setActiveComposerOption}
        onNavigateIntoFolder={handleNavigateIntoFolder}
        searchQuery={fileSearchQuery}
        position={fileDialogPosition}
        extraFiles={extraAtFiles}
        files={profileAtRoot ? (profileAtFiles ?? []) : undefined}
      />}

      {/* Crew and agent references (#) */}
      {showCrewReferences && <CrewReferencePicker
        ref={crewReferencePickerRef}
        isOpen={showCrewReferences}
        onClose={closeComposerPickers}
        onSelectCrew={handleCrewReferenceSelect}
        listId={referenceListId}
        onActiveOptionChange={setActiveReferenceOption}
        searchQuery={crewReferenceSearch}
        position={crewReferencesPosition}
        excludeWorkspacePath={profileAtRoot}
        projectId={onlineProject?.id || agentProfileProjectId}
        currentConversationKey={activeTab?.metadata?.agentProfileConversationKey}
      />}

      {/* Inline Skill Selection Popup */}
      {showSkillPopup && <InlineSelectionPopup
        isOpen={showSkillPopup}
        onClose={handleSkillPopupClose}
        onToggleItem={handleSkillPopupToggle}
        items={skillPopupItems}
        searchQuery={skillPopupSearchQuery}
        position={skillPopupPosition}
        title="Skills"
        icon={<Wand2 className="w-4 h-4 text-muted-foreground" />}
        emptyMessage="No skills available"
        isLoading={skillsLoading}
      />}

      {/* Inline Server Selection Popup */}
      {showServerPopup && <InlineSelectionPopup
        isOpen={showServerPopup}
        onClose={handleServerPopupClose}
        onToggleItem={handleServerPopupToggle}
        items={serverPopupItems}
        searchQuery={serverPopupSearchQuery}
        position={serverPopupPosition}
        title="MCP Servers"
        icon={<Server className="w-4 h-4 text-muted-foreground" />}
        emptyMessage="No MCP servers available"
      />}

      {/* Slash command dialogs */}
      {themeGuide && activeTabId === themeGuide.tab && (
        <Suspense fallback={null}>
          <ThemeGuide initialIdea={themeGuide.idea} onCancel={idea => {
            setThemeGuide(null)
            writeComposerText(idea)
            textareaRef.current?.focus()
          }} onPreview={async prompt => {
            if (!isOwnAppearanceChat(themeGuide.tab)) {
              console.info('[APPEARANCE] event=guide_refused reason=chat_changed', { tab: themeGuide.tab })
              return 'Open your own project chat to create a theme.'
            }
            console.info('[APPEARANCE] event=guide_preview_requested', { tab: themeGuide.tab })
            if (await onSubmit(prompt) === false) return 'Could not send the request. Try again.'
            setThemeGuide(current => current === themeGuide ? null : current)
          }} />
        </Suspense>
      )}
      {showSkillImport && (
        <Suspense fallback={null}>
          <SkillImportDialog
            workspacePath={customCommandWorkspacePath || 'Chats'}
            onClose={() => closeDialog('skillImport')}
            onSuccess={() => closeDialog('skillImport')}
          />
        </Suspense>
      )}

      {showMCPDetails && (
        <Suspense fallback={null}>
          <MCPDetailsModal
            onClose={() => closeDialog('mcpDetails')}
            onOpenConfigEditor={() => openDialog('mcpConfig')}
            selectedServers={manualSelectedServers}
            onSelectedServersChange={servers => {
              if (!activeTabId) return
              const next = servers.length ? servers : ['NO_SERVERS']
              setTabConfig(activeTabId, { selectedServers: next })
              setChatSelectedServers(next)
            }}
          />
        </Suspense>
      )}
      {showMCPConfig && (
        <Suspense fallback={null}>
          <MCPConfigPopup
            onClose={() => closeDialog('mcpConfig')}
          />
        </Suspense>
      )}
      {agentProfileId !== 'caplayer' && showModels && (
        <Suspense fallback={null}>
          <CodingProvidersPanel isOpen onClose={() => closeDialog('models')} />
        </Suspense>
      )}
      </ChatComposerBand>
    </TooltipProvider>
  )
}

ChatInputComponent.displayName = 'ChatInput'

export const ChatInput = React.memo(ChatInputComponent)


// Only catalog identifiers and fixed categories, never draft content or paths.
function skillDiagnostic(name: string | undefined, trigger: SkillSendTrigger | 'slash' | 'dollar', args: string) {
  const skill = name && /^[a-zA-Z0-9_:.+-]{1,96}$/.test(name) ? name : 'unknown'
  return `skill=${skill} trigger=${trigger} empty=${!args.trim()}`
}
