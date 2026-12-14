import type { ChatTab } from './useChatStore'
import { captureChatIdentity } from '../utils/chatIdentity'

type Tabs = Record<string, ChatTab>
type Pins = Record<string, boolean | undefined>
const empty: Pins = {}

// One projection of the current immutable tab dictionary for all expanded
// projects. Hold no tabs, messages or drafts. Any replacement (including
// hydration or direct setState) invalidates it by default.
let source: WeakRef<Tabs> | undefined
const projects = new Map<string, Pins>()
let identity = -1
let passes = 0, lookups = 0, elapsed = 0

// Count the old per-row finds without executing them. Drain at a sidebar
// lifecycle boundary, never sending telemetry from the selector or per keypress.
export function takeTabPinCost() {
  const detail = lookups > passes
    ? `finds_before=${lookups},passes=${passes},ms=${Math.round(elapsed)}`
    : undefined
  passes = lookups = elapsed = 0
  return detail
}

// Only the config writer knows that every tab's metadata is unchanged.
export function carryWorkTabPins(previous: Tabs, next: Tabs) {
  if (source?.deref() === previous) source = new WeakRef(next)
}

export function workTabPins(tabs: Tabs, project: string, rows: number): Pins {
  if (identity !== captureChatIdentity()) {
    identity = captureChatIdentity()
    source = undefined
    passes = lookups = elapsed = 0
  }
  lookups += rows
  if (source?.deref() !== tabs) {
    const started = performance.now()
    passes++
    projects.clear()
    for (const { metadata } of Object.values(tabs)) {
      // Same admission and first match as matchesWorkConversation. A present
      // key with no pin preference still represents an open tab.
      if (metadata?.isViewOnly || metadata?.agentProfileId !== 'work') continue
      const id = metadata.agentProfileProjectId
      const key = metadata.agentProfileConversationKey
      if (!id || !key) continue
      let pins = projects.get(id)
      if (!pins) {
        pins = Object.create(null) as Pins
        projects.set(id, pins)
      }
      if (!Object.hasOwn(pins, key)) pins[key] = metadata.agentProfileTabPinned
    }
    source = new WeakRef(tabs)
    elapsed += performance.now() - started
  }
  return projects.get(project) ?? empty
}
