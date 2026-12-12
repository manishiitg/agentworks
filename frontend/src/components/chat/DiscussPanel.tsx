import React, { useEffect, useMemo, useRef, useState } from 'react'
import { AlertTriangle, Check, CheckCircle2, ExternalLink, Loader2, LogIn, MessagesSquare, Play, RotateCcw, Send, Square, X } from 'lucide-react'
import { MarkdownRenderer } from '../ui/MarkdownRenderer'
import { useChatStore } from '../../stores/useChatStore'
import { isAccountListedProvider, useWorkModelSources } from '../../products/work/useWorkModelChoices'
import { llmConfigService } from '../../services/llm-config-api'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../../utils/chatIdentity'
import { TID } from '../../testids'
import {
  DISCUSS_MODES,
  buildDiscussModelChoices,
  closeDiscussPanel,
  discussModeMeta,
  discussSolveRoleFor,
  dismissDiscussion,
  formatDiscussModelName,
  formatDiscussionForChat,
  loadRememberedDiscussGroup,
  openPanelistAsTab,
  pollDiscussion,
  resumeDiscussion,
  retryDiscussion,
  runNextDiscussionRound,
  saveRememberedDiscussGroup,
  selectDiscussion,
  showDiscussSetupFromRun,
  startDiscussion,
  steerDiscussion,
  stopDiscussion,
  syncDiscussions,
  useDiscussStore,
  useDiscussView,
  type ChatDiscussion,
  type DiscussMode,
  type DiscussSelectableModel,
} from '../../utils/chatDiscuss'

const POLL_MS = 1500

const btnClass = 'inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'
const primaryBtnClass = 'inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'
const ghostBtnClass = 'inline-flex items-center gap-1 rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'
const dangerBtnClass = 'inline-flex items-center gap-1 rounded-md border border-destructive/40 bg-background px-2.5 py-1 text-xs font-medium text-destructive hover:bg-destructive/10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'

const DOT_COLORS = ['bg-primary', 'bg-emerald-500', 'bg-sky-500', 'bg-violet-500']

type ListedModel = { model_id: string; model_name?: string; group?: string }

function renderGroupedDiscussOptions(models: { id: string; name: string; group?: string }[]) {
  const groups = new Map<string, { id: string; name: string }[]>()
  for (const model of models) {
    const key = model.group?.trim() || ''
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key)!.push(model)
  }
  const named = [...groups.keys()].filter(Boolean)
  if (named.length < 2) {
    return models.map(m => <option key={m.id} value={m.id}>{m.name}</option>)
  }
  return [...groups.entries()].map(([group, entries]) => group
    ? <optgroup key={group} label={group}>{entries.map(m => <option key={m.id} value={m.id}>{m.name}</option>)}</optgroup>
    : entries.map(m => <option key={m.id} value={m.id}>{m.name}</option>))
}
const listedModelCache = new Map<string, ListedModel[] | Promise<ListedModel[]>>()
onChatIdentityInvalidate(() => { listedModelCache.clear() })

/**
 * Inline multi-LLM discussion panel above the composer (/discuss, #7219).
 * Three agentic modes (Review, Debate, Solve together) across 2-4 connected models,
 * pre-populated from the person's most-used providers and last-used models.
 */
export const DiscussPanel: React.FC<{
  tabId: string
  workspacePath: string
  onAddToChat: (text: string) => Promise<boolean>
}> = ({ tabId, workspacePath, onAddToChat }) => {
  const view = useDiscussView(tabId)
  const meta = useChatStore(state => state.chatTabs[tabId]?.metadata)
  const active = Boolean(view)
  const activeRun = view?.kind === 'discussion' && (view.discussion.status === 'running' || view.discussion.status === 'synthesizing')
    ? view.discussion
    : undefined

  const sources = useWorkModelSources({
    profileId: meta?.agentProfileId || 'work',
    profileVersion: meta?.agentProfileVersion,
    accountProduct: meta?.agentProfileId || 'work',
    workspacePath,
    enabled: active && view?.kind === 'setup',
  })

  const modelsLoaded = sources.accounts !== null

  const [listedModels, setListedModels] = useState<Record<string, ListedModel[]>>({})
  const listedAccounts = useMemo(() => {
    if (!modelsLoaded || !sources.accounts) return ''
    const seen = new Set<string>()
    const pairs: string[] = []
    for (const option of sources.options) {
      const provider = (option.provider || option.id || '').trim()
      if (!provider || seen.has(provider)) continue
      if (!isAccountListedProvider(provider, sources.providerManifest)) continue
      const usableAccounts = sources.accounts.filter(a => a.provider === provider && a.usable !== false && a.configured !== false)
      const own = usableAccounts
        .filter(a => (a.relation ?? (a.scope === 'global' ? 'server' : 'own')) === 'own')
        .sort((a, b) => String(b.updated_at || '').localeCompare(String(a.updated_at || '')))
      const usable = own.find(a => !a.via_connection) || own[0] || usableAccounts[0]
      if (!usable) continue
      seen.add(provider)
      pairs.push(`${provider}|${usable.id || `global:${provider}`}`)
    }
    return pairs.join(',')
  }, [modelsLoaded, sources.accounts, sources.options, sources.providerManifest])

  const accountProduct = meta?.agentProfileId || 'work'

  useEffect(() => {
    setListedModels({})
  }, [workspacePath, accountProduct])

  useEffect(() => {
    if (!active || view?.kind !== 'setup' || !listedAccounts) return
    let cancelled = false
    const identity = captureChatIdentity()
    for (const entry of listedAccounts.split(',')) {
      const [provider, connectionId] = entry.split('|')
      const key = `${identity}|${entry}|${accountProduct}|${workspacePath}`
      const known = listedModelCache.get(key)
      if (known && !(known instanceof Promise)) {
        setListedModels(current => ({ ...current, [provider]: known }))
        continue
      }
      const load = known || llmConfigService.getProviderModels(provider, false, false, { connection_id: connectionId, workspace_path: workspacePath, product: accountProduct })
        .then(result => result.models || [])
      listedModelCache.set(key, load)
      void load.then(models => {
        if (!isChatIdentityCurrent(identity)) return
        if (models.length) listedModelCache.set(key, models)
        else listedModelCache.delete(key)
        if (!cancelled && models.length) setListedModels(current => ({ ...current, [provider]: models }))
      }).catch(() => { if (isChatIdentityCurrent(identity)) listedModelCache.delete(key) })
    }
    return () => { cancelled = true }
  }, [active, view?.kind, listedAccounts, workspacePath, accountProduct])

  // Sync persisted discussions + user's preferred models on mount / tab change / setup open.
  useEffect(() => {
    void syncDiscussions(tabId).catch(() => undefined)
  }, [tabId, view?.kind === 'setup' ? view.nonce : 0]) // eslint-disable-line react-hooks/exhaustive-deps

  // Poll while a discussion is running or synthesizing.
  useEffect(() => {
    if (!activeRun?.id) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const tick = async () => {
      let again = true
      try {
        again = await pollDiscussion(tabId, activeRun.id)
      } catch {
        // Retry next tick.
      }
      if (!stopped && again) timer = setTimeout(() => void tick(), POLL_MS)
    }
    timer = setTimeout(() => void tick(), POLL_MS)
    return () => { stopped = true; if (timer) clearTimeout(timer) }
  }, [tabId, activeRun?.id])

  // Escape closes setup or completed view when focus is outside form controls.
  useEffect(() => {
    if (!view) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      const target = event.target as HTMLElement | null
      if (target?.closest('input, textarea, select, [contenteditable="true"]')) return
      if (view.kind === 'setup' || view.kind === 'refused') closeDiscussPanel(tabId)
      else if (view.discussion.status !== 'running' && view.discussion.status !== 'synthesizing') closeDiscussPanel(tabId)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [tabId, view])

  if (!view) return null

  if (view.kind === 'refused') {
    return (
      <div data-testid={TID.DISCUSS_PANEL} data-state="refused" className="mb-2 rounded-xl border border-border bg-card p-3 text-xs text-card-foreground shadow-sm">
        <div className="flex items-start justify-between gap-2">
          <div className="space-y-1">
            <div className="flex items-center gap-1.5 font-semibold text-foreground">
              <MessagesSquare className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
              Shared chat
            </div>
            <p className="text-muted-foreground">
              Only this chat&apos;s owner can start a multi-model discussion here. Ask them in this chat to run one, or start a discussion in your own chat.
            </p>
          </div>
          <button type="button" aria-label="Close discussion notice" className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground" onClick={() => closeDiscussPanel(tabId)}>
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
        <div className="mt-2 flex flex-wrap items-center gap-1.5">
          <button
            type="button"
            className={primaryBtnClass}
            onClick={() => {
              closeDiscussPanel(tabId)
              void onAddToChat('Could you run a /discuss multi-model review on this?')
            }}
          >
            Ask owner in chat
          </button>
          <button type="button" className={ghostBtnClass} onClick={() => closeDiscussPanel(tabId)}>Dismiss</button>
        </div>
      </div>
    )
  }

  if (view.kind === 'setup') {
    return (
      <DiscussSetupView
        tabId={tabId}
        initialQuestion={view.initialQuestion}
        initialMode={view.initialMode}
        nonce={view.nonce}
        starting={view.starting}
        error={view.error}
        modelsLoaded={modelsLoaded}
        sources={sources}
        listedModels={listedModels}
      />
    )
  }

  return (
    <DiscussRunView
      tabId={tabId}
      discussion={view.discussion}
      canStart={view.canStart}
      onAddToChat={onAddToChat}
    />
  )
}

const DiscussSetupView: React.FC<{
  tabId: string
  initialQuestion: string
  initialMode?: DiscussMode
  nonce: number
  starting: boolean
  error?: string
  modelsLoaded: boolean
  sources: ReturnType<typeof useWorkModelSources>
  listedModels: Record<string, ListedModel[]>
}> = ({ tabId, initialQuestion, initialMode, nonce, starting, error, modelsLoaded, sources, listedModels }) => {
  const [mode, setMode] = useState<DiscussMode>(initialMode || 'debate')
  const [question, setQuestion] = useState<string>(initialQuestion)
  const [showFocus, setShowFocus] = useState<boolean>(() => initialQuestion.trim().length > 0)
  const [sameProviderCompare, setSameProviderCompare] = useState<boolean>(false)
  const [pickedModels, setPickedModels] = useState<Record<string, string>>(() => loadRememberedDiscussGroup().modelsByKey)
  const [remember, setRemember] = useState<boolean>(() => loadRememberedDiscussGroup().remember)
  const [selectedKeys, setSelectedKeys] = useState<string[]>([])
  const recentItems = useDiscussStore(state => state.byTab[tabId]?.items)
  const preferredModels = useDiscussStore(state => state.byTab[tabId]?.preferredModels)
  const userTouchedSelectionRef = useRef<boolean>(false)
  const focusInputRef = useRef<HTMLInputElement>(null)

  const { choices, providerCount } = useMemo(
    () => buildDiscussModelChoices({
      profileOptions: sources.options,
      accounts: sources.accounts,
      providerManifest: sources.providerManifest,
      listedModels,
      preferredModels,
      includeSecondSameProvider: sameProviderCompare,
    }),
    [sources.options, sources.accounts, sources.providerManifest, listedModels, preferredModels, sameProviderCompare],
  )

  useEffect(() => {
    setQuestion(initialQuestion)
    const hasInitial = initialQuestion.trim().length > 0
    setShowFocus(hasInitial)
    if (initialMode) setMode(initialMode)
    if (hasInitial) {
      window.setTimeout(() => focusInputRef.current?.focus(), 0)
    }
  }, [nonce, initialQuestion, initialMode])

  useEffect(() => {
    if (error && /no messages|focus|question/i.test(error)) {
      setShowFocus(true)
      window.setTimeout(() => focusInputRef.current?.focus(), 0)
    }
  }, [error])

  // Select the user's remembered group or top 3 most-used providers until the user manually clicks.
  useEffect(() => {
    if (!modelsLoaded || choices.length === 0 || userTouchedSelectionRef.current) return
    const saved = loadRememberedDiscussGroup()
    if (saved.remember && saved.engines.length > 0) {
      const matched = choices.filter(c => saved.engines.includes(c.engine) || saved.engines.includes(c.key)).map(c => c.key).slice(0, 4)
      if (matched.length >= 2) {
        setSelectedKeys(matched)
        return
      }
    }
    setSelectedKeys(choices.slice(0, Math.min(3, choices.length)).map(c => c.key))
  }, [modelsLoaded, choices])

  const selectedChoices = useMemo(
    () => choices.filter(c => selectedKeys.includes(c.key)),
    [choices, selectedKeys],
  )

  const persistGroupIfNeeded = (nextKeys: string[], nextPicked: Record<string, string>, nextRemember = remember) => {
    const engines = choices.filter(c => nextKeys.includes(c.key)).map(c => c.engine)
    saveRememberedDiscussGroup(nextRemember, engines, nextPicked)
  }

  const toggleChoice = (choice: DiscussSelectableModel) => {
    userTouchedSelectionRef.current = true
    setSelectedKeys(prev => {
      const exists = prev.includes(choice.key)
      let next: string[]
      if (exists) {
        next = prev.filter(k => k !== choice.key)
      } else {
        if (prev.length >= 4) {
          useChatStore.getState().addToast('Up to 4 models per discussion.', 'info')
          return prev
        }
        next = [...prev, choice.key]
      }
      if (remember) persistGroupIfNeeded(next, pickedModels, true)
      return next
    })
  }

  const handleModelChange = (choiceKey: string, modelId: string) => {
    const nextPicked = { ...pickedModels, [choiceKey]: modelId }
    setPickedModels(nextPicked)
    if (remember) persistGroupIfNeeded(selectedKeys, nextPicked, true)
  }

  const handleRememberChange = (checked: boolean) => {
    setRemember(checked)
    persistGroupIfNeeded(selectedKeys, pickedModels, checked)
  }

  const meta = discussModeMeta(mode)
  const canSubmit = !starting && selectedChoices.length >= 2 && selectedChoices.length <= 4

  const handleStart = () => {
    if (!canSubmit) return
    const specs = selectedChoices.map(choice => {
      const chosenModelId = pickedModels[choice.key] || choice.modelId
      const modelName = choice.models.find(m => m.id === chosenModelId)?.name || formatDiscussModelName(chosenModelId)
      const label = modelName && !choice.providerLabel.toLowerCase().includes(modelName.toLowerCase())
        ? `${choice.providerLabel} · ${modelName}`
        : choice.providerLabel
      return {
        engine: choice.engine,
        model_id: chosenModelId || undefined,
        connection_id: choice.connectionId || undefined,
        label,
        provider: choice.provider,
      }
    })
    void startDiscussion(tabId, { mode, question, models: specs })
  }

  const singleProvider = modelsLoaded && providerCount <= 1 && !sameProviderCompare
  const canCompareSameProvider = choices.length === 1 && choices[0].models.length >= 2

  return (
    <div data-testid={TID.DISCUSS_PANEL} data-state="setup" className="mb-2 flex flex-col gap-2.5 rounded-xl border border-primary/35 bg-card p-3 text-card-foreground shadow-sm">
      <div className="flex items-center justify-between gap-2 text-xs">
        <div className="flex items-center gap-1.5 font-semibold text-foreground">
          <MessagesSquare className="h-3.5 w-3.5 text-primary" aria-hidden="true" />
          <span>/discuss</span>
          <span className="font-normal text-muted-foreground">· Read-only panelists · Choose how to work</span>
        </div>
        <button type="button" aria-label="Close discuss panel" title="Close (Esc)" className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground" onClick={() => closeDiscussPanel(tabId)}>
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      {!!recentItems?.length && (
        <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
          <span className="text-muted-foreground">Recent:</span>
          {recentItems.slice(0, 3).map(item => (
            <button
              key={item.id}
              type="button"
              onClick={() => selectDiscussion(tabId, item.id)}
              className="inline-flex max-w-[220px] items-center gap-1 truncate rounded-full border border-border bg-background px-2 py-0.5 text-foreground hover:bg-muted"
              title={item.question}
            >
              <span className="font-medium">{discussModeMeta(item.mode).title}</span>
              <span className="truncate text-muted-foreground">· {item.question}</span>
            </button>
          ))}
        </div>
      )}

      {/* Mode cards */}
      <div className="grid grid-cols-1 gap-1.5 sm:grid-cols-3" role="group" aria-label="Discussion mode">
        {DISCUSS_MODES.map(item => {
          const active = mode === item.id
          return (
            <button
              key={item.id}
              type="button"
              data-testid={TID.DISCUSS_MODE}
              data-mode={item.id}
              aria-pressed={active}
              onClick={() => setMode(item.id)}
              className={`rounded-lg border p-2 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
                active
                  ? 'border-primary bg-primary/10 text-foreground'
                  : 'border-border bg-background text-foreground hover:bg-muted'
              }`}
            >
              <div className={`text-xs font-semibold ${active ? 'text-primary' : 'text-foreground'}`}>{item.title}</div>
              <div className="mt-0.5 text-[11px] text-muted-foreground">{item.subtitle}</div>
            </button>
          )
        })}
      </div>

      {/* Model selection / First-use single-provider notice */}
      {!modelsLoaded ? (
        <div className="flex items-center gap-2 py-1 text-xs text-muted-foreground">
          <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
          Checking connected models…
        </div>
      ) : singleProvider ? (
        <div data-testid="discuss-single-provider" className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs">
          <div className="flex items-center gap-1.5 font-semibold text-amber-700 dark:text-amber-300">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            1 provider connected
          </div>
          <p className="mt-1 text-muted-foreground">
            Multi-provider discussions work best with 2+ coding apps connected (Claude, Codex, Gemini, Cursor, or Pi).
          </p>
          <div className="mt-2 flex flex-wrap items-center gap-1.5">
            <button type="button" className={primaryBtnClass} onClick={() => { closeDiscussPanel(tabId); openWorkspaceSettings('providers') }}>
              <LogIn className="h-3 w-3" aria-hidden="true" />
              Connect another provider
            </button>
            {canCompareSameProvider && (
              <button
                type="button"
                className={btnClass}
                onClick={() => {
                  setSameProviderCompare(true)
                  userTouchedSelectionRef.current = false
                }}
              >
                Compare 2 {choices[0].providerLabel} models instead
              </button>
            )}
          </div>
        </div>
      ) : (
        <div className="space-y-1.5">
          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px]">
            <span className="font-semibold text-foreground">
              Models · {selectedChoices.length} of 4 (pick 2–4)
              {!!preferredModels?.length && !remember && (
                <span className="ml-1 font-normal text-muted-foreground">· defaulted to your recent models</span>
              )}
            </span>
            <label className="inline-flex cursor-pointer items-center gap-1.5 text-muted-foreground">
              <input
                type="checkbox"
                checked={remember}
                onChange={e => handleRememberChange(e.target.checked)}
                className="rounded border-border"
              />
              Remember this group
            </label>
          </div>
          <div className="flex flex-wrap gap-1.5">
            {choices.map((choice, idx) => {
              const selected = selectedKeys.includes(choice.key)
              const currentModel = (pickedModels[choice.key] && choice.models.some(m => m.id === pickedModels[choice.key]))
                ? pickedModels[choice.key]
                : choice.modelId
              const showDropdown = selected && choice.models.length > 1
              const pillText = showDropdown ? choice.providerLabel : choice.label
              const dotClass = DOT_COLORS[idx % DOT_COLORS.length]
              return (
                <div key={choice.key} className="inline-flex max-w-full items-center gap-1">
                  <button
                    type="button"
                    data-testid={TID.DISCUSS_MODEL}
                    data-engine={choice.engine}
                    aria-pressed={selected}
                    onClick={() => toggleChoice(choice)}
                    className={`inline-flex max-w-full items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${
                      selected
                        ? 'border-primary bg-primary/10 font-medium text-foreground'
                        : 'border-border bg-background text-muted-foreground hover:bg-muted hover:text-foreground'
                    }`}
                  >
                    <span className={`h-2 w-2 shrink-0 rounded-full ${dotClass}`} />
                    <span className="max-w-[200px] truncate" title={choice.label}>{pillText}</span>
                    {selected && <Check className="h-3 w-3 shrink-0 text-primary" aria-hidden="true" />}
                  </button>
                  {showDropdown && (
                    <select
                      aria-label={`Model for ${choice.providerLabel}`}
                      value={currentModel}
                      onChange={e => handleModelChange(choice.key, e.target.value)}
                      className="max-w-[11rem] rounded-md border border-border bg-background px-1.5 py-0.5 text-[11px] text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      {renderGroupedDiscussOptions(choice.models)}
                    </select>
                  )}
                </div>
              )
            })}
          </div>
        </div>
      )}

      {/* Mode hint + Solve-together track preview */}
      {!singleProvider && (
        <div className="space-y-1.5">
          <div className="text-[11px] text-muted-foreground">{meta.hint}</div>

          {mode === 'solve_together' && selectedChoices.length >= 2 && (
            <div className="rounded-lg border border-border bg-background px-2.5 py-1.5 text-[11px]">
              {selectedChoices.map((choice, idx) => (
                <div key={choice.key} className="flex items-center justify-between gap-2 py-0.5">
                  <span className="truncate text-muted-foreground">{choice.providerLabel}</span>
                  <span className="font-medium text-foreground">{discussSolveRoleFor(idx, selectedChoices.length)}</span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {/* Optional focus input (panelists pick up from this chat automatically when omitted) */}
      {!singleProvider && (
        <>
          {showFocus && (
            <div className="flex items-center gap-1.5">
              <input
                ref={focusInputRef}
                type="text"
                data-testid={TID.DISCUSS_QUESTION}
                aria-label="Optional discussion focus"
                value={question}
                onChange={e => setQuestion(e.target.value)}
                onKeyDown={e => {
                  if (e.key === 'Enter' && canSubmit) {
                    e.preventDefault()
                    handleStart()
                  }
                }}
                placeholder={meta.placeholder}
                className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              />
              <button
                type="button"
                aria-label="Clear optional focus"
                className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
                onClick={() => { setQuestion(''); setShowFocus(false) }}
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          )}

          {error && (
            <div className="rounded-md border border-destructive/40 bg-destructive/10 px-2.5 py-1.5 text-xs text-destructive">
              {error}
            </div>
          )}

          <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground">
            <div className="flex flex-wrap items-center gap-2">
              <span>
                {selectedChoices.length < 2
                  ? 'Choose at least 2 models to start.'
                  : 'Panelists run read-only · 0 files modified'}
              </span>
              {!showFocus && (
                <button
                  type="button"
                  className="text-primary hover:underline"
                  onClick={() => {
                    setShowFocus(true)
                    window.setTimeout(() => focusInputRef.current?.focus(), 0)
                  }}
                >
                  + Add focus (optional)
                </button>
              )}
            </div>
            <div className="flex items-center gap-1.5">
              <button type="button" className={ghostBtnClass} onClick={() => closeDiscussPanel(tabId)}>Cancel</button>
              <button
                type="button"
                data-testid={TID.DISCUSS_START}
                disabled={!canSubmit}
                onClick={handleStart}
                className={primaryBtnClass}
              >
                {starting && <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />}
                {meta.startLabel} ({selectedChoices.length})
              </button>
            </div>
          </div>
        </>
      )}
    </div>
  )
}

const DiscussRunView: React.FC<{
  tabId: string
  discussion: ChatDiscussion
  canStart: boolean
  onAddToChat: (text: string) => Promise<boolean>
}> = ({ tabId, discussion, canStart, onAddToChat }) => {
  const [activeTab, setActiveTab] = useState<'summary' | 'by-model' | number>('summary')
  const [steerText, setSteerText] = useState('')
  const [sendingPlan, setSendingPlan] = useState(false)

  const isRunning = discussion.status === 'running' || discussion.status === 'synthesizing'
  const isPaused = discussion.status === 'paused'
  const isDone = discussion.status === 'done'
  const isFailed = discussion.status === 'failed'
  const failedPanelists = discussion.panelists.filter(p => p.status === 'failed')
  const modeMeta = discussModeMeta(discussion.mode)

  useEffect(() => {
    if (isDone) setActiveTab('summary')
  }, [isDone, discussion.id])

  const roundsRun = Math.max(1, discussion.current_round)
  const roundNumbers = Array.from({ length: roundsRun }, (_, idx) => idx + 1)

  const handleSteer = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!steerText.trim()) return
    const ok = await steerDiscussion(tabId, discussion.id, steerText)
    if (ok) setSteerText('')
  }

  const handleSendPlan = async () => {
    setSendingPlan(true)
    try {
      const sent = await onAddToChat(formatDiscussionForChat(discussion))
      if (sent) closeDiscussPanel(tabId)
    } finally {
      setSendingPlan(false)
    }
  }

  const statusBadge = isRunning
    ? (discussion.status === 'synthesizing' ? 'Synthesizing…' : `Round ${discussion.current_round} · ${discussion.phase_label}`)
    : isPaused
      ? `Stopped · Round ${discussion.current_round}`
      : isFailed
        ? 'Failed'
        : `Complete · ${roundsRun} ${roundsRun === 1 ? 'round' : 'rounds'}`

  const costText = discussion.total_cost_usd && discussion.total_cost_usd > 0
    ? `$${discussion.total_cost_usd.toFixed(2)}`
    : ''

  return (
    <div
      data-testid={TID.DISCUSS_PANEL}
      data-status={discussion.status}
      className="mb-2 flex flex-col overflow-hidden rounded-xl border border-border bg-card text-card-foreground shadow-sm"
    >
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-muted/40 px-3 py-2 text-xs">
        <div className="flex min-w-0 items-center gap-2">
          {isRunning ? (
            <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-primary" aria-hidden="true" />
          ) : isDone ? (
            <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
          ) : (
            <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
          )}
          <span className="truncate font-semibold text-foreground">{modeMeta.title}</span>
          {discussion.review_guidelines_applied && (
            <span className="rounded-full border border-border bg-background px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">REVIEW.md</span>
          )}
          <span className="truncate text-muted-foreground">· {statusBadge} · {discussion.panelists.length} models</span>
        </div>
        <div className="flex items-center gap-1.5">
          {costText && <span className="text-[11px] text-muted-foreground">{costText}</span>}
          {canStart && isRunning && (
            <button type="button" className={dangerBtnClass} onClick={() => void stopDiscussion(tabId, discussion.id)}>
              <Square className="h-3 w-3" aria-hidden="true" />
              Stop
            </button>
          )}
          {canStart && isPaused && (
            <button type="button" className={primaryBtnClass} onClick={() => void resumeDiscussion(tabId, discussion.id)}>
              <Play className="h-3 w-3" aria-hidden="true" />
              Resume
            </button>
          )}
          {canStart && !isRunning && (
            <button type="button" aria-label="Dismiss discussion" title="Dismiss" className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground" onClick={() => void dismissDiscussion(tabId, discussion.id)}>
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      </div>

      {/* Tabs when complete */}
      {isDone && (
        <div className="flex items-center gap-1 overflow-x-auto border-b border-border bg-card px-2.5 pt-1.5" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'summary'}
            onClick={() => setActiveTab('summary')}
            className={`whitespace-nowrap border-b-2 px-2 py-1 text-xs transition-colors ${activeTab === 'summary' ? 'border-primary font-semibold text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}
          >
            Summary
          </button>
          {roundNumbers.map(r => (
            <button
              key={r}
              type="button"
              role="tab"
              aria-selected={activeTab === r}
              onClick={() => setActiveTab(r)}
              className={`whitespace-nowrap border-b-2 px-2 py-1 text-xs transition-colors ${activeTab === r ? 'border-primary font-semibold text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}
            >
              Round {r}
            </button>
          ))}
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'by-model'}
            onClick={() => setActiveTab('by-model')}
            className={`whitespace-nowrap border-b-2 px-2 py-1 text-xs transition-colors ${activeTab === 'by-model' ? 'border-primary font-semibold text-foreground' : 'border-transparent text-muted-foreground hover:text-foreground'}`}
          >
            By model
          </button>
        </div>
      )}

      {/* Body */}
      <div className="max-h-[420px] space-y-2.5 overflow-y-auto p-3 text-xs">
        {discussion.steering_notes && discussion.steering_notes.length > 0 && (
          <div className="space-y-1">
            {discussion.steering_notes.map(note => (
              <div key={note.id} className="rounded-md border border-border bg-muted/60 px-2.5 py-1.5 text-[11px] text-foreground">
                <span className="font-semibold">You · Round {note.round}</span> — {note.text}
              </div>
            ))}
          </div>
        )}

        {failedPanelists.length > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/45 bg-amber-500/10 px-2.5 py-2 text-xs">
            <span className="text-foreground">
              <b>{failedPanelists.map(p => p.label).join(', ')}</b> failed{failedPanelists[0].error ? `: ${failedPanelists[0].error}` : '.'}
            </span>
            {canStart && !isRunning && (
              <button type="button" className={btnClass} onClick={() => void retryDiscussion(tabId, discussion.id, failedPanelists[0].id)}>
                <RotateCcw className="h-3 w-3" aria-hidden="true" />
                Retry
              </button>
            )}
          </div>
        )}

        {discussion.error && failedPanelists.length === 0 && (
          <div className="rounded-lg border border-destructive/40 bg-destructive/10 px-2.5 py-2 text-xs text-destructive">
            {discussion.error}
          </div>
        )}

        {isDone && activeTab === 'summary' && discussion.synthesis ? (
          <div className="space-y-2.5">
            <div className="rounded-lg border border-primary/35 bg-primary/5 p-2.5">
              <div className="font-semibold text-foreground">{discussion.synthesis.headline}</div>
              <div className="mt-1 text-foreground/95">
                <MarkdownRenderer content={discussion.synthesis.recommendation} />
              </div>
            </div>

            {discussion.synthesis.agreed && discussion.synthesis.agreed.length > 0 && (
              <div className="space-y-1">
                <div className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Agreed</div>
                <ul className="list-disc space-y-0.5 pl-4 text-foreground">
                  {discussion.synthesis.agreed.map((pt, i) => <li key={i}>{pt}</li>)}
                </ul>
              </div>
            )}

            {discussion.synthesis.disagreements && discussion.synthesis.disagreements.length > 0 && (
              <div className="space-y-1.5">
                <div className="text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Splits &amp; trade-offs</div>
                {discussion.synthesis.disagreements.map((split, i) => (
                  <div key={i} className="rounded-lg border border-border bg-background p-2">
                    <div className="font-semibold text-foreground">{split.topic}</div>
                    <div className="mt-1 grid grid-cols-1 gap-1.5 sm:grid-cols-2">
                      <div><span className="font-medium text-muted-foreground">Majority:</span> {split.majority}</div>
                      <div><span className="font-medium text-muted-foreground">Minority{split.who_split ? ` (${split.who_split})` : ''}:</span> {split.minority}</div>
                    </div>
                  </div>
                ))}
              </div>
            )}

            {(discussion.synthesis.minority_view || discussion.synthesis.still_open) && (
              <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 px-2.5 py-2 text-xs text-foreground">
                <b>{discussion.mode === 'debate' ? 'Minority view' : discussion.mode === 'review' ? 'Minority catch' : 'Still open'}</b>
                {' · '}
                {discussion.synthesis.minority_view || discussion.synthesis.still_open}
              </div>
            )}

            <div className="text-[11px] text-muted-foreground">
              {roundsRun} {roundsRun === 1 ? 'round' : 'rounds'}
              {discussion.stop_reason === 'clean_review'
                ? ' · All reviewers agreed clean · stopped early'
                : discussion.stopped_early
                  ? ' · Converged · stopped early'
                  : ''}
              {costText ? ` · ${costText}` : ''}
            </div>

            {canStart && (
              <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-2">
                <div className="flex flex-wrap items-center gap-1.5">
                  <button type="button" disabled={sendingPlan} className={primaryBtnClass} onClick={() => void handleSendPlan()}>
                    {sendingPlan ? <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" /> : <Send className="h-3 w-3" aria-hidden="true" />}
                    {discussion.synthesis.next_action || 'Send plan to chat'}
                  </button>
                  {discussion.current_round < 4 && (
                    <button type="button" className={btnClass} onClick={() => void runNextDiscussionRound(tabId, discussion.id)}>
                      Run 1 more round
                    </button>
                  )}
                </div>
                <button type="button" className={ghostBtnClass} onClick={() => showDiscussSetupFromRun(tabId)}>
                  New discussion
                </button>
              </div>
            )}
          </div>
        ) : isDone && activeTab === 'by-model' ? (
          <div className="space-y-2">
            {discussion.panelists.map((p, idx) => (
              <details key={p.id} open={idx === 0} className="rounded-lg border border-border bg-background p-2">
                <summary className="flex cursor-pointer items-center justify-between gap-2 font-semibold text-foreground">
                  <span className="flex min-w-0 items-center gap-1.5">
                    <span className={`h-2 w-2 shrink-0 rounded-full ${DOT_COLORS[idx % DOT_COLORS.length]}`} />
                    <span className="truncate">{p.label}</span>
                    <span className="font-normal text-muted-foreground">· {p.role || p.alias}</span>
                  </span>
                  {canStart && p.conversation_key && (
                    <button
                      type="button"
                      className={ghostBtnClass}
                      onClick={e => { e.preventDefault(); void openPanelistAsTab(tabId, p) }}
                    >
                      Open as tab <ExternalLink className="h-3 w-3" aria-hidden="true" />
                    </button>
                  )}
                </summary>
                <div className="mt-2 space-y-2 border-t border-border pt-2">
                  {(p.rounds ?? []).map(r => (
                    <div key={r.round} className="space-y-1">
                      <div className="flex items-center gap-2 text-[11px] font-semibold text-muted-foreground">
                        <span>Round {r.round}</span>
                        {r.stance && <span className="rounded-full border border-border bg-muted px-1.5 py-0.5 text-[10px]">{r.stance}</span>}
                        {r.duration_ms ? <span>· {Math.max(1, Math.round(r.duration_ms / 1000))}s</span> : null}
                      </div>
                      {r.error ? (
                        <div className="text-destructive">{r.error}</div>
                      ) : (
                        <MarkdownRenderer content={r.answer} />
                      )}
                    </div>
                  ))}
                </div>
              </details>
            ))}
          </div>
        ) : (
          <div className="space-y-2">
            <div className="text-[11px] text-muted-foreground">
              {isRunning
                ? (discussion.current_round === 1
                  ? 'Each model is inspecting the workspace independently without seeing peers.'
                  : discussion.mode === 'solve_together'
                    ? 'Models are sharing track findings and combining into one solution.'
                    : discussion.mode === 'review'
                      ? 'Reviewers are cross-checking each other’s findings against the code.'
                      : 'Models are critiquing peers’ anonymized proposals (Proposal A/B/C/D).')
                : isPaused
                  ? 'Partial findings saved below. Resume anytime or steer with new constraints.'
                  : `Showing Round ${typeof activeTab === 'number' ? activeTab : discussion.current_round} responses.`}
            </div>
            {discussion.panelists.map((p, idx) => {
              const targetRound = typeof activeTab === 'number' ? activeTab : discussion.current_round
              const entry = p.rounds?.find(r => r.round === targetRound) ?? p.rounds?.[p.rounds.length - 1]
              const panelistRunning = p.status === 'running'
              return (
                <details key={p.id} open={Boolean(entry?.answer) && !isRunning} className="rounded-lg border border-border bg-background p-2">
                  <summary className="flex cursor-pointer flex-wrap items-center justify-between gap-2">
                    <span className="flex min-w-0 items-center gap-1.5 font-semibold text-foreground">
                      <span className={`h-2 w-2 shrink-0 rounded-full ${DOT_COLORS[idx % DOT_COLORS.length]} ${panelistRunning ? 'animate-pulse' : ''}`} />
                      <span className="truncate">{p.label}</span>
                      <span className="font-normal text-muted-foreground">· {p.role || p.alias}</span>
                    </span>
                    <span className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
                      {entry?.stance && <span className="rounded-full border border-border bg-muted px-1.5 py-0.5 text-[10px]">{entry.stance}</span>}
                      <span>
                        {p.status === 'running'
                          ? 'Working…'
                          : p.status === 'pending'
                            ? 'Queued'
                            : p.status === 'failed'
                              ? 'Failed'
                              : p.status === 'stopped'
                                ? 'Stopped'
                                : entry?.duration_ms
                                  ? `Done · ${Math.max(1, Math.round(entry.duration_ms / 1000))}s`
                                  : 'Done'}
                      </span>
                    </span>
                  </summary>
                  <div className="mt-2 space-y-2 border-t border-border pt-2">
                    {p.error ? (
                      <div className="text-destructive">{p.error}</div>
                    ) : entry?.answer ? (
                      <MarkdownRenderer content={entry.answer} />
                    ) : (
                      <div className="text-muted-foreground">Reading workspace files in read-only mode…</div>
                    )}
                    {canStart && p.conversation_key && (
                      <button type="button" className={ghostBtnClass} onClick={() => void openPanelistAsTab(tabId, p)}>
                        Open as tab <ExternalLink className="h-3 w-3" aria-hidden="true" />
                      </button>
                    )}
                  </div>
                </details>
              )
            })}
          </div>
        )}
      </div>

      {/* Mid-discussion steering bar */}
      {canStart && (isRunning || isPaused) && (
        <form onSubmit={e => void handleSteer(e)} className="flex items-center gap-1.5 border-t border-border bg-muted/30 px-3 py-2">
          <input
            type="text"
            data-testid={TID.DISCUSS_STEER_INPUT}
            aria-label="Steer discussion"
            value={steerText}
            onChange={e => setSteerText(e.target.value)}
            placeholder="Add a constraint for all models (applied in the next round)…"
            className="min-w-0 flex-1 rounded-md border border-border bg-background px-2.5 py-1 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
          <button type="submit" disabled={!steerText.trim()} className={primaryBtnClass}>
            Steer
          </button>
        </form>
      )}
    </div>
  )
}
