import { useChatStore, type ChatTabConfig } from '../stores/useChatStore'
import { captureChatIdentity, isChatIdentityCurrent, onChatIdentityInvalidate } from './chatIdentity'

// Non-reactive per-tab edit revision bumped synchronously on every keystroke
// (#7574) so debounced store syncs keep full draft-ownership protection without
// cloning chatTabs in Zustand on every character typed.
const liveDraftRevisionByTab = new Map<string, number>()

onChatIdentityInvalidate(() => {
  liveDraftRevisionByTab.clear()
})

export function markLiveChatDraftEdited(tabId: string | null | undefined): number {
  if (!tabId) return 0
  const next = (liveDraftRevisionByTab.get(tabId) ?? 0) + 1
  liveDraftRevisionByTab.set(tabId, next)
  return next
}

export function getLiveChatDraftRevision(tabId: string | null | undefined): number {
  if (!tabId) return 0
  return liveDraftRevisionByTab.get(tabId) ?? 0
}

export function captureChatDraft(tabId: string | null | undefined) {
  const tab = tabId ? useChatStore.getState().getTab(tabId) : undefined
  return tab ? {
    tabId: tab.tabId,
    sessionId: tab.sessionId,
    revision: tab.config?.composerRevision ?? 0,
    liveRevision: getLiveChatDraftRevision(tab.tabId),
    identity: captureChatIdentity(),
  } : undefined
}

// A callback from an unmounted composer may finish after another instance has
// edited this tab. Compare the shared draft, not the old instance's refs.
export function updateOwnedChatDraft(
  captured: ReturnType<typeof captureChatDraft>,
  patch: Partial<ChatTabConfig>,
): boolean {
  if (!captured || !isChatIdentityCurrent(captured.identity)) return false
  const store = useChatStore.getState()
  const tab = store.getTab(captured.tabId)
  if (!tab || tab.sessionId !== captured.sessionId ||
    (tab.config?.composerRevision ?? 0) !== captured.revision ||
    getLiveChatDraftRevision(captured.tabId) !== captured.liveRevision) return false
  store.setTabConfig(captured.tabId, patch)
  return true
}
