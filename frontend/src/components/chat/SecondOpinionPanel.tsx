import React, { useEffect, useMemo, useRef, useState } from 'react'
import { AlertTriangle, CheckCircle2, Github, Loader2, LogIn, Sparkles, X } from 'lucide-react'
import { MarkdownRenderer } from '../ui/MarkdownRenderer'
import { useChatStore } from '../../stores/useChatStore'
import { isAccountListedProvider, useWorkModelSources } from '../../products/work/useWorkModelChoices'
import { llmConfigService } from '../../services/llm-config-api'
import { openWorkspaceSettings } from '../../utils/workspaceSettingsNavigation'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from '../../utils/chatIdentity'
import { TID } from '../../testids'
import { PostReviewToGitHub, PostedReviewNote } from './PostReviewToGitHub'
import {
  buildReviewModelOptions,
  closeReviewPicker,
  dismissSecondOpinion,
  formatReviewFindingsForChat,
  keepSecondOpinionAsTab,
  openReviewPicker,
  parseReviewSlashArgs,
  pollSecondOpinion,
  syncSecondOpinions,
  nameRestoredReview,
  selectReviewFindings,
  severityLabel,
  startSecondOpinion,
  toggleReviewFinding,
  useReviewPreferredModels,
  useSecondOpinionView,
  withListedModels,
  withReviewModel,
  type ReviewItem,
  type ReviewModelOption,
  type ReviewPickerRequest,
  type ReviewSeverity,
} from '../../utils/secondOpinionReview'

const POLL_MS = 1500

const buttonClass = 'rounded-md border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'
const primaryButtonClass = 'rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:bg-primary/90 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'
const ghostButtonClass = 'rounded-md px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50'

function severityBadgeClass(severity: ReviewSeverity): string {
  if (severity === 'must_fix') return 'bg-destructive/15 text-destructive'
  if (severity === 'risk') return 'bg-amber-500/15 text-amber-700 dark:text-amber-300'
  return 'bg-muted text-muted-foreground'
}

/**
 * Second-model adversarial review panel above the chat composer (mirrors BtwPanel).
 * Handles model picking (including single-provider refusal), live polling, structured selectable findings,
 * clean ("No blockers found") state, error/limit fallback, and "Open as tab".
 */

type ListedModel = { model_id: string; model_name?: string; group?: string }
// Listed models per provider account, kept for the app session (or the listing in progress).
const listedModelCache = new Map<string, ListedModel[] | Promise<ListedModel[]>>()
onChatIdentityInvalidate(() => { listedModelCache.clear() })

export const SecondOpinionPanel: React.FC<{
  tabId: string
  workspacePath: string
  onAddToChat: (text: string) => Promise<boolean>
}> = ({ tabId, workspacePath, onAddToChat }) => {
  const view = useSecondOpinionView(tabId)
  const meta = useChatStore(state => state.chatTabs[tabId]?.metadata)
  const active = Boolean(view)
  const reviewing = view?.kind === 'item' && view.item.status === 'reviewing' ? view.item : undefined

  const sources = useWorkModelSources({
    profileId: meta?.agentProfileId || 'work',
    profileVersion: meta?.agentProfileVersion,
    accountProduct: meta?.agentProfileId || 'work',
    workspacePath,
    enabled: active,
  })

  // Prefer the active engine choice over agentProfileChatProvider, which can lag behind after a mid-chat model switch.
  const selectedEngineOption = meta?.agentProfileEngine
    ? sources.options.find(opt => opt.id === meta.agentProfileEngine)
    : undefined
  const currentProvider = selectedEngineOption?.provider
    || meta?.agentProfileEngine
    || meta?.agentProfileChatProvider
  const currentModelId = meta?.agentProfileModelID
  const preferredModels = useReviewPreferredModels()

  const { options: builtOptions, hasDifferentProvider } = useMemo(
    () => buildReviewModelOptions(sources.options, sources.accounts, currentProvider, currentModelId, sources.providerManifest, preferredModels),
    [sources.options, sources.accounts, currentProvider, currentModelId, sources.providerManifest, preferredModels],
  )
  const modelsLoaded = sources.accounts !== null
  // Antigravity and Cursor models are listed per account. Listing runs the program (agy takes seconds), so it starts
  // as soon as the accounts are known, shows "Loading models…" on the row meanwhile, and is kept for the next open:
  // a review picked before the list came started on the default model (#5573).
  const [listedModels, setListedModels] = useState<Record<string, ListedModel[]>>({})
  const [loadingListed, setLoadingListed] = useState<string[]>([])
  const listedAccounts = modelsLoaded ? builtOptions
    .filter(option => isAccountListedProvider(option.provider, sources.providerManifest))
    .map(option => `${option.provider}|${option.connectionId || `global:${option.provider}`}`)
    .join(',') : ''
  const accountProduct = meta?.agentProfileId || 'work'
  useEffect(() => {
    setListedModels({})
    setLoadingListed([])
  }, [workspacePath, accountProduct])
  useEffect(() => {
    if (!active || !listedAccounts) return
    let cancelled = false
    const identity = captureChatIdentity()
    for (const entry of listedAccounts.split(',')) {
      const [provider, connectionId] = entry.split('|')
      const key = `${identity}|${entry}|${accountProduct}|${workspacePath}`
      const known = listedModelCache.get(key)
      if (known && !(known instanceof Promise)) {
        setListedModels(current => ({ ...current, [provider]: known }))
        setLoadingListed(current => current.filter(item => item !== provider))
        continue
      }
      setLoadingListed(current => current.includes(provider) ? current : [...current, provider])
      const load = known || llmConfigService.getProviderModels(provider, false, false, { connection_id: connectionId, workspace_path: workspacePath, product: accountProduct })
        .then(result => result.models || [])
      listedModelCache.set(key, load)
      void load.then(models => {
        if (!isChatIdentityCurrent(identity)) return
        if (models.length) listedModelCache.set(key, models)
        else listedModelCache.delete(key)
        if (!cancelled && models.length) setListedModels(current => ({ ...current, [provider]: models }))
      }).catch(() => { if (isChatIdentityCurrent(identity)) listedModelCache.delete(key) })
        .finally(() => { setLoadingListed(current => current.filter(item => item !== provider)) })
    }
    return () => { cancelled = true }
  }, [active, listedAccounts, workspacePath, accountProduct])
  const modelOptions = useMemo(() => withListedModels(builtOptions, listedModels), [builtOptions, listedModels])
  const shownItem = view?.kind === 'item' ? view.item : undefined
  useEffect(() => {
    if (shownItem?.restored) nameRestoredReview(tabId, shownItem, modelOptions)
  }, [tabId, shownItem, modelOptions])

  // The panel keeps reviews in memory only: after a reload or when opening the picker, refresh reviews and recent model usage.
  const pickerNonce = view?.kind === 'picker' ? view.picker.nonce : 0
  useEffect(() => {
    void syncSecondOpinions(tabId).catch(() => undefined)
  }, [tabId, pickerNonce])

  useEffect(() => {
    if (!reviewing?.sessionId) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const tick = async () => {
      let again = true
      try {
        again = await pollSecondOpinion(tabId, reviewing)
      } catch {
        // Retry on next tick.
      }
      if (!stopped && again) timer = setTimeout(() => void tick(), POLL_MS)
    }
    timer = setTimeout(() => void tick(), POLL_MS)
    return () => { stopped = true; if (timer) clearTimeout(timer) }
  }, [tabId, reviewing?.id, reviewing?.sessionId, reviewing?.rawAnswer]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!view) return
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return
      // Esc in the composer or any other field is not meant for this panel,
      // and a review still running is never stopped by a stray Esc.
      const target = event.target as HTMLElement | null
      if (target?.closest('input, textarea, select, [contenteditable="true"]')) return
      if (view.kind === 'picker') closeReviewPicker(tabId)
      else if (view.item.status !== 'starting' && view.item.status !== 'reviewing') dismissSecondOpinion(tabId, view.item.id)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [tabId, view])

  if (!view) return null

  if (view.kind === 'picker') {
    return (
      <SecondOpinionPicker
        tabId={tabId}
        picker={view.picker}
        modelsLoaded={modelsLoaded}
        modelOptions={modelOptions}
        loadingModels={loadingListed}
        hasDifferentProvider={hasDifferentProvider}
      />
    )
  }

  return (
    <SecondOpinionResult
      tabId={tabId}
      workspacePath={workspacePath}
      item={view.item}
      modelOptions={modelOptions}
      onAddToChat={onAddToChat}
    />
  )
}

function selectedFindingsCount(item: ReviewItem): number {
  return item.findings.filter(f => f.checked).length
}

function renderGroupedSelectOptions(models: { id: string; name: string; group?: string }[]) {
  const groups = new Map<string, { id: string; name: string }[]>()
  for (const model of models) {
    const key = model.group?.trim() || ''
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key)!.push(model)
  }
  const named = [...groups.keys()].filter(Boolean)
  if (named.length < 2) {
    return models.map(model => <option key={model.id} value={model.id}>{model.name}</option>)
  }
  return [...groups.entries()].map(([group, entries]) => group
    ? <optgroup key={group} label={group}>{entries.map(model => <option key={model.id} value={model.id}>{model.name}</option>)}</optgroup>
    : entries.map(model => <option key={model.id} value={model.id}>{model.name}</option>))
}

const SecondOpinionPicker: React.FC<{
  tabId: string
  picker: ReviewPickerRequest
  modelsLoaded: boolean
  modelOptions: ReviewModelOption[]
  loadingModels: string[]
  hasDifferentProvider: boolean
}> = ({ tabId, picker, modelsLoaded, modelOptions, loadingModels, hasDifferentProvider }) => {
  const [focus, setFocus] = useState(picker.initialFocus || '')
  // The model picked on each reviewer row (option id → model id); rows start on their provider's default.
  const [pickedModels, setPickedModels] = useState<Record<string, string>>({})
  const rows = useMemo(
    () => modelOptions.map(option => withReviewModel(option, pickedModels[option.id] ?? option.modelId)),
    [modelOptions, pickedModels],
  )
  const inputRef = useRef<HTMLInputElement>(null)
  const autoRanRef = useRef<number | null>(null)

  useEffect(() => {
    setFocus(picker.initialFocus || '')
    inputRef.current?.focus()
  }, [picker.nonce, picker.initialFocus])

  // If the user typed `/review codex check edge cases`, auto-run once models load when a provider keyword matched.
  useEffect(() => {
    if (!modelsLoaded || !picker.initialFocus || autoRanRef.current === picker.nonce) return
    const parsed = parseReviewSlashArgs(picker.initialFocus, modelOptions)
    if (parsed.option && parsed.focus !== picker.initialFocus.trim()) {
      autoRanRef.current = picker.nonce
      void startSecondOpinion(tabId, parsed.option, { target: picker.target, focus: parsed.focus, planText: picker.planText, pr: picker.pr })
    }
  }, [modelsLoaded, modelOptions, picker, tabId])

  const startWith = (option: ReviewModelOption) => {
    void startSecondOpinion(tabId, option, {
      target: picker.target,
      focus: focus.trim(),
      planText: picker.planText,
      pr: picker.pr,
    })
  }

  const sameModelOption = modelOptions.find(opt => !opt.isDifferentProvider)

  return (
    <div data-testid={TID.SECOND_OPINION_PANEL} data-state="open" className="mb-2 flex flex-col gap-2 rounded-xl border border-primary/30 bg-card p-3 text-card-foreground shadow-sm">
      <div className="flex items-center gap-2 text-xs">
        <Sparkles className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />
        <span className="font-semibold text-foreground">
          {picker.target === 'plan' ? 'Second opinion on this plan' : picker.target === 'pr' && picker.pr ? `Second opinion on PR #${picker.pr.number}` : "Second opinion on this chat's work"}
        </span>
        <span className="hidden text-muted-foreground sm:inline">{picker.target === 'pr' && picker.pr ? `· ${picker.pr.repository} · reads its whole diff` : '· fresh eyes · doesn\u2019t interrupt this chat'}</span>
        <button type="button" aria-label="Close review picker" title="Close (Esc)" className="ml-auto rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground" onClick={() => closeReviewPicker(tabId)}>
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      <input
        ref={inputRef}
        type="text"
        name="second-opinion-focus"
        aria-label="Review focus"
        data-testid={TID.SECOND_OPINION_FOCUS}
        value={focus}
        onChange={event => setFocus(event.target.value)}
        onKeyDown={event => {
          if (event.key === 'Enter' && rows[0]) {
            event.preventDefault()
            startWith(rows[0])
          }
        }}
        placeholder="Optional focus (e.g. edge cases, rollback, missing checks…)"
        className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      />

      {!modelsLoaded ? (
        <div className="flex items-center gap-2 py-2 text-xs text-muted-foreground">
          <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />
          Checking connected models…
        </div>
      ) : !hasDifferentProvider ? (
        <div data-testid="second-opinion-single-provider" className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-2.5 text-xs">
          <div className="flex items-center gap-1.5 font-semibold text-amber-700 dark:text-amber-300">
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            Only one AI provider is connected
          </div>
          <p className="mt-1 text-muted-foreground">
            Connect another provider (like Codex or Gemini) for an independent second opinion, or run a clean-slate check with your current model.
          </p>
          <div className="mt-2 flex flex-wrap items-center gap-1.5">
            <button type="button" className={primaryButtonClass} onClick={() => { closeReviewPicker(tabId); openWorkspaceSettings('providers') }}>
              <span className="inline-flex items-center gap-1"><LogIn className="h-3 w-3" aria-hidden="true" />AI accounts / Sign in</span>
            </button>
            {sameModelOption && (
              <button type="button" className={buttonClass} onClick={() => startWith(sameModelOption)}>
                Run clean-slate check
              </button>
            )}
            <button type="button" className={ghostButtonClass} onClick={() => closeReviewPicker(tabId)}>Dismiss</button>
          </div>
        </div>
      ) : (
        <div className="flex flex-col gap-1" role="list" aria-label="Models available for review">
          {rows.map(option => (
            <div
              key={option.id}
              role="listitem"
              className={`flex w-full items-center gap-2 rounded-lg border pr-2 transition-colors ${
                option.recommended
                  ? 'border-primary/35 bg-primary/10 hover:bg-primary/15'
                  : 'border-transparent bg-background hover:bg-muted'
              }`}
            >
              <button
                type="button"
                data-testid={TID.SECOND_OPINION_OPTION}
                data-cli={option.provider || option.engine}
                data-model={option.modelId}
                data-recommended={option.recommended ? 'true' : undefined}
                onClick={() => startWith(option)}
                className="flex min-w-0 flex-1 items-center gap-2.5 rounded-lg px-2.5 py-2 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-xs font-semibold text-foreground">{option.label}</span>
                  <span className="block truncate text-[11px] text-muted-foreground">{option.subtitle}</span>
                </span>
                {option.recommended && (
                  <span className="shrink-0 rounded-full border border-primary/35 bg-background px-2 py-0.5 text-[10px] font-semibold text-primary">
                    Recommended
                  </span>
                )}
              </button>
              {option.models.length <= 1 && loadingModels.includes(option.provider) && (
                <span data-testid="second-opinion-model-loading" className="inline-flex shrink-0 items-center gap-1 text-[11px] text-muted-foreground">
                  <Loader2 className="h-3 w-3 animate-spin" aria-hidden="true" />Loading models…
                </span>
              )}
              {option.models.length > 1 && (
                <div className="flex shrink-0 items-center gap-1">
                  {loadingModels.includes(option.provider) && (
                    <Loader2 className="h-3 w-3 shrink-0 animate-spin text-muted-foreground" aria-label="Refreshing models" />
                  )}
                  <select
                    aria-label={`Model for ${option.providerLabel}`}
                    data-testid="second-opinion-model"
                    value={option.modelId}
                    onChange={event => setPickedModels(current => ({ ...current, [option.id]: event.target.value }))}
                    className="max-w-[11rem] shrink-0 rounded-md border border-border bg-background px-1.5 py-1 text-[11px] text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    {renderGroupedSelectOptions(option.models)}
                  </select>
                </div>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

const SecondOpinionResult: React.FC<{
  tabId: string
  workspacePath: string
  item: ReviewItem
  modelOptions: ReviewModelOption[]
  onAddToChat: (text: string) => Promise<boolean>
}> = ({ tabId, workspacePath, item, modelOptions, onAddToChat }) => {
  const [keeping, setKeeping] = useState(false)
  const [postSheet, setPostSheet] = useState(false)
  const canPost = item.status === 'done' && !!item.pr && !item.posted && (!item.structured || item.findings.length === 0 || selectedFindingsCount(item) > 0)
  const isBusy = item.status === 'starting' || item.status === 'reviewing'
  const isFailed = item.status === 'failed'
  const isClean = item.status === 'done' && item.structured && item.findings.length === 0
  const selectedFindings = item.findings.filter(f => f.checked)
  const fallbackModel = modelOptions.find(opt => opt.engine !== item.engine && opt.isDifferentProvider)
    || modelOptions.find(opt => opt.engine !== item.engine)

  const toneClass = isFailed
    ? 'border-destructive/40 bg-destructive/5'
    : isClean
      ? 'border-emerald-500/40 bg-emerald-500/5'
      : 'border-primary/30 bg-primary/5'

  const mustCount = item.findings.filter(f => f.severity === 'must_fix').length
  const riskCount = item.findings.filter(f => f.severity === 'risk').length
  const tipCount = item.findings.filter(f => f.severity === 'suggestion').length
  const countsText = [
    mustCount ? `${mustCount} must fix` : '',
    riskCount ? `${riskCount} risk${riskCount === 1 ? '' : 's'}` : '',
    tipCount ? `${tipCount} suggestion${tipCount === 1 ? '' : 's'}` : '',
  ].filter(Boolean).join(', ')

  const reopenPicker = () => {
    openReviewPicker(tabId, { target: item.target, planText: item.planText, initialFocus: item.focus, pr: item.pr })
  }

  return (
    <div data-testid={TID.SECOND_OPINION_PANEL} data-state="open" data-status={item.status} className={`mb-2 flex max-h-[48vh] flex-col overflow-hidden rounded-xl border shadow-sm ${toneClass}`}>
      <div className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-1 px-3 pb-1.5 pt-2 text-xs">
        {isClean
          ? <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" aria-hidden="true" />
          : isFailed
            ? <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-destructive" aria-hidden="true" />
            : <Sparkles className="h-3.5 w-3.5 shrink-0 text-primary" aria-hidden="true" />}
        <span className={`font-semibold ${isFailed ? 'text-destructive' : isClean ? 'text-emerald-700 dark:text-emerald-400' : 'text-primary'}`}>
          {isBusy
            ? `Reviewing with ${item.modelLabel}`
            : isFailed
              ? `Couldn't finish review · ${item.modelLabel}`
              : isClean
                ? `No blockers found · ${item.modelLabel}`
                : `Reviewed by ${item.modelLabel}`}
        </span>
        {item.pr && (
          <span className="text-muted-foreground" title={item.pr.repository}>· PR #{item.pr.number}</span>
        )}
        {countsText && !isBusy && !isFailed && (
          <span className="text-muted-foreground">· {countsText}</span>
        )}
        {item.reviewGuidelinesApplied && (
          <span
            data-testid="second-opinion-review-md"
            className="rounded-full border border-border bg-background/70 px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground"
            title="Applied project REVIEW.md guidelines"
          >
            REVIEW.md
          </span>
        )}
        {item.focus && (
          <span className="max-w-[240px] truncate text-muted-foreground" title={item.focus}>· Focus: “{item.focus}”</span>
        )}
        <button type="button" aria-label="Dismiss review" title="Dismiss (Esc)" className="ml-auto rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground" onClick={() => dismissSecondOpinion(tabId, item.id)}>
          <X className="h-3.5 w-3.5" />
        </button>
      </div>

      {isBusy && (
        <div className="px-3 pb-2.5 pt-1 text-xs">
          <div className="flex items-center gap-2 font-medium text-foreground">
            <Loader2 className="h-3.5 w-3.5 shrink-0 animate-spin text-primary" aria-hidden="true" />
            {item.status === 'starting'
              ? 'Starting fresh review copy…'
              : `Checking ${item.target === 'plan' ? 'the proposed plan' : item.pr ? `PR #${item.pr.number}'s diff` : "the chat's changes"} for gaps, risks, and missed edge cases…`}
          </div>
          <p className="mt-1 pl-5 text-[11px] text-muted-foreground">
            Fresh eyes · doesn&apos;t interrupt this chat · no files will be edited
          </p>
        </div>
      )}

      {isFailed && (
        <div className="px-3 pb-2.5 text-xs text-foreground">
          <p>{item.error || 'The review could not complete. Your main chat was not affected.'}</p>
        </div>
      )}

      <PostedReviewNote item={item} />

      {postSheet && item.pr && item.status === 'done' && (
        <PostReviewToGitHub tabId={tabId} item={item} workspacePath={workspacePath} onBack={() => setPostSheet(false)} />
      )}

      {isClean && !postSheet && (
        <div className="px-3 pb-2.5 text-xs text-foreground">
          <p>{item.summary || 'Checked the reply and context. Nothing looks broken or missing.'}</p>
        </div>
      )}

      {item.status === 'done' && !isClean && item.structured && !postSheet && (
        <>
          {item.summary && <p className="shrink-0 px-3 pb-1 text-xs text-foreground">{item.summary}</p>}
          <div className="flex shrink-0 flex-wrap items-center gap-2 px-3 pb-1.5 text-[11px] text-muted-foreground">
            <span>Pick what to address:</span>
            <button type="button" className="font-medium text-primary hover:underline" onClick={() => selectReviewFindings(tabId, item.id, 'all')}>Select all</button>
            <span>·</span>
            <button type="button" className="font-medium text-primary hover:underline" onClick={() => selectReviewFindings(tabId, item.id, 'issues')}>Issues only</button>
            <span>·</span>
            <button type="button" className="font-medium text-primary hover:underline" onClick={() => selectReviewFindings(tabId, item.id, 'none')}>Clear</button>
          </div>
          <div className="min-h-0 flex-1 space-y-1.5 overflow-y-auto overscroll-contain px-2.5 pb-2">
            {item.findings.map(finding => (
              <label key={finding.id} className={`flex cursor-pointer items-start gap-2 rounded-lg border border-border bg-card p-2 text-card-foreground transition-opacity ${finding.checked ? '' : 'opacity-60'}`}>
                <input
                  type="checkbox"
                  checked={finding.checked}
                  onChange={() => toggleReviewFinding(tabId, item.id, finding.id)}
                  className="mt-0.5 shrink-0 accent-primary"
                />
                <span className="min-w-0 flex-1 space-y-1">
                  <span className="flex flex-wrap items-center gap-1.5">
                    <span className={`rounded-full px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wide ${severityBadgeClass(finding.severity)}`}>
                      {severityLabel(finding.severity)}
                    </span>
                    <span className="text-xs font-semibold text-foreground">{finding.title}</span>
                    {finding.where && (
                      <span className="max-w-full truncate rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground" title={finding.where}>
                        {finding.where}
                      </span>
                    )}
                  </span>
                  {finding.detail && finding.detail !== finding.title && (
                    <span className="block text-xs text-muted-foreground">{finding.detail}</span>
                  )}
                  {finding.suggestedFix && (
                    <span className="block rounded bg-muted px-2 py-1 text-[11.5px] text-foreground">
                      <strong className="font-semibold">Suggested fix:</strong> {finding.suggestedFix}
                    </span>
                  )}
                </span>
              </label>
            ))}
          </div>
        </>
      )}

      {item.status === 'done' && !isClean && !item.structured && !postSheet && (
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-3 pb-2 text-[13px]">
          <MarkdownRenderer content={item.rawAnswer} />
        </div>
      )}

      {!postSheet && <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-t border-border bg-card px-3 py-2">
        {isBusy && (
          <button type="button" className={buttonClass} onClick={() => dismissSecondOpinion(tabId, item.id)}>Cancel</button>
        )}

        {isFailed && (
          <>
            {fallbackModel && (
              <button
                type="button"
                className={primaryButtonClass}
                onClick={() => void startSecondOpinion(tabId, fallbackModel, { target: item.target, focus: item.focus, planText: item.planText, pr: item.pr })}
              >
                Try {fallbackModel.label} instead
              </button>
            )}
            <button
              type="button"
              className={buttonClass}
              onClick={() => void startSecondOpinion(tabId, {
                id: item.engine,
                engine: item.engine,
                provider: item.provider,
                modelId: item.modelId,
                connectionId: item.connectionId,
                label: item.modelLabel,
                providerLabel: item.modelLabel,
                models: [],
                subtitle: '',
                isDifferentProvider: true,
                recommended: false,
              }, { target: item.target, focus: item.focus, planText: item.planText, pr: item.pr })}
            >
              Retry
            </button>
            <button type="button" className={ghostButtonClass} onClick={() => dismissSecondOpinion(tabId, item.id)}>Dismiss</button>
          </>
        )}

        {isClean && (
          <>
            <button type="button" className={primaryButtonClass} onClick={() => dismissSecondOpinion(tabId, item.id)}>Done</button>
            {item.conversationKey && (
              <button type="button" disabled={keeping} aria-busy={keeping} className={buttonClass}
                onClick={async () => { setKeeping(true); try { await keepSecondOpinionAsTab(tabId, item.id) } finally { setKeeping(false) } }}>
                {keeping ? 'Opening…' : 'Open as tab'}
              </button>
            )}
            <button type="button" className={ghostButtonClass} onClick={reopenPicker}>Try another model…</button>
          </>
        )}

        {item.status === 'done' && !isClean && (
          <>
            <button
              type="button"
              disabled={item.structured && selectedFindings.length === 0}
              className={primaryButtonClass}
              onClick={async () => {
                // Close only once the chat took the findings; a refused send keeps them here (#5573).
                if (await onAddToChat(formatReviewFindingsForChat(item))) dismissSecondOpinion(tabId, item.id)
              }}
            >
              {item.structured
                ? selectedFindings.length === 0
                  ? 'Select findings to send'
                  : `Send ${selectedFindings.length} finding${selectedFindings.length === 1 ? '' : 's'} to chat`
                : 'Send review to chat'}
            </button>
            {item.conversationKey && (
              <button type="button" disabled={keeping} aria-busy={keeping} className={buttonClass}
                onClick={async () => { setKeeping(true); try { await keepSecondOpinionAsTab(tabId, item.id) } finally { setKeeping(false) } }}>
                {keeping ? 'Opening…' : 'Open as tab'}
              </button>
            )}
            <button type="button" className={ghostButtonClass} onClick={reopenPicker}>Switch model…</button>
            <button type="button" className={ghostButtonClass} onClick={() => dismissSecondOpinion(tabId, item.id)}>Dismiss</button>
          </>
        )}
        {canPost && (
          <button type="button" data-testid="post-review-open" className={buttonClass} onClick={() => setPostSheet(true)}>
            <span className="inline-flex items-center gap-1"><Github className="h-3 w-3" aria-hidden="true" />Post to GitHub…</span>
          </button>
        )}
        <span className="ml-auto hidden text-[11px] text-muted-foreground sm:inline">Esc to dismiss</span>
      </div>}
    </div>
  )
}
