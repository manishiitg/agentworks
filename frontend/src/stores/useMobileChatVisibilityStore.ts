import { create } from 'zustand'
import type { MobileCompanionTab } from '../utils/mobileCompanion'

interface MobileChatVisibilityState {
  /** True while MobileCompanion owns the mobile screen layout. */
  mounted: boolean
  /** Current MobileCompanion tab ('needs' = the Inbox, or 'chat') when mounted. */
  tab: MobileCompanionTab | null
  setMobileCompanionTab: (tab: MobileCompanionTab) => void
  clearMobileCompanion: () => void
}

/**
 * Tracks whether the mobile companion's conversation view is actually visible on screen.
 * MobileCompanion keeps the chat subtree mounted while browsing Needs you / Chats so SSE
 * streams and drafts never drop, so notification focus must check this store before
 * reporting a session as focused or clearing local notification banners.
 */
export const useMobileChatVisibilityStore = create<MobileChatVisibilityState>(set => ({
  mounted: false,
  tab: null,
  setMobileCompanionTab: (tab) => set({ mounted: true, tab }),
  clearMobileCompanion: () => set({ mounted: false, tab: null }),
}))
