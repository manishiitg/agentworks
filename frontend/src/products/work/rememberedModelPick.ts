import { allowedModelOrFirst } from '../../utils/allowedModels'

const STORAGE_KEY = 'agentworks:last-model-pick:v1'
const MAX_ENTRIES = 64

export interface RememberedModelPick {
  modelId: string
  reasoningEffort?: string
  updatedAt: number
}

export interface RememberedModelScope {
  /** Connected server / SSH connection ID, or Mac relay project ID; defaults to 'local'. */
  scope?: string
  provider?: string
  connectionId?: string
}

function normalizedKey({ scope, provider, connectionId }: RememberedModelScope): string {
  const normalizedProvider = (provider || '').trim().toLowerCase()
  if (!normalizedProvider) return ''
  const normalizedScope = (scope || '').trim() || 'local'
  const normalizedAccount = (connectionId || '').trim() || `global:${normalizedProvider}`
  return `${normalizedScope}|${normalizedProvider}|${normalizedAccount}`
}

function readAll(): Record<string, RememberedModelPick> {
  if (typeof window === 'undefined' || !window.localStorage) return {}
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as unknown
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    return parsed as Record<string, RememberedModelPick>
  } catch {
    return {}
  }
}

function writeAll(entries: Record<string, RememberedModelPick>): void {
  if (typeof window === 'undefined' || !window.localStorage) return
  try {
    const keys = Object.keys(entries)
    if (keys.length > MAX_ENTRIES) {
      const kept = keys
        .sort((a, b) => (entries[b]?.updatedAt || 0) - (entries[a]?.updatedAt || 0))
        .slice(0, MAX_ENTRIES)
      const pruned: Record<string, RememberedModelPick> = {}
      for (const key of kept) pruned[key] = entries[key]
      window.localStorage.setItem(STORAGE_KEY, JSON.stringify(pruned))
      return
    }
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(entries))
  } catch {
    // Storage quota or private browsing; switching still works with defaults.
  }
}

export function readRememberedModelPick(target: RememberedModelScope): RememberedModelPick | undefined {
  const key = normalizedKey(target)
  if (!key) return undefined
  const entry = readAll()[key]
  if (!entry || typeof entry.modelId !== 'string' || !entry.modelId.trim()) return undefined
  return {
    modelId: entry.modelId.trim(),
    reasoningEffort: typeof entry.reasoningEffort === 'string' && entry.reasoningEffort.trim()
      ? entry.reasoningEffort.trim()
      : undefined,
    updatedAt: typeof entry.updatedAt === 'number' ? entry.updatedAt : 0,
  }
}

export function saveRememberedModelPick(
  target: RememberedModelScope,
  pick: { modelId?: string; reasoningEffort?: string },
): void {
  const key = normalizedKey(target)
  const modelId = (pick.modelId || '').trim()
  if (!key || !modelId) return
  const reasoningEffort = (pick.reasoningEffort || '').trim() || undefined
  const entries = readAll()
  entries[key] = {
    modelId,
    ...(reasoningEffort ? { reasoningEffort } : {}),
    updatedAt: Date.now(),
  }
  writeAll(entries)
}

export function clearRememberedModelPicks(): void {
  if (typeof window === 'undefined' || !window.localStorage) return
  try {
    window.localStorage.removeItem(STORAGE_KEY)
  } catch {
    // ignore
  }
}

export interface DefaultModelResolutionInput {
  target: RememberedModelScope
  fallbackModelId: string
  allowedModels?: string[]
  /** Known runnable model IDs for this provider/account when already loaded (empty/undefined means unknown). */
  availableModelIds?: string[]
  supportedEfforts?: string[]
  fallbackEfforts: (string | undefined)[]
}

/**
 * Resolve the model and effort to pre-select for a CLI/account:
 * prefer the person's last remembered pick when it is still allowed and offered
 * on that account, otherwise fall back to the manifest/profile default (#8637).
 */
export function resolveDefaultModelPick({
  target,
  fallbackModelId,
  allowedModels,
  availableModelIds,
  supportedEfforts,
  fallbackEfforts,
}: DefaultModelResolutionInput): { modelId: string; reasoningEffort: string | undefined } {
  const remembered = readRememberedModelPick(target)
  const rememberedAllowed = Boolean(
    remembered?.modelId
    && (!allowedModels?.length || allowedModels.includes(remembered.modelId))
    && (!availableModelIds?.length || availableModelIds.includes(remembered.modelId)),
  )
  const modelId = rememberedAllowed && remembered
    ? remembered.modelId
    : allowedModelOrFirst(fallbackModelId, allowedModels) || ''
  const effortCandidates = [
    rememberedAllowed ? remembered?.reasoningEffort : undefined,
    ...fallbackEfforts,
  ]
  const reasoningEffort = effortCandidates.find(
    effort => Boolean(effort && (!supportedEfforts?.length || supportedEfforts.includes(effort))),
  )
  return { modelId, reasoningEffort }
}
