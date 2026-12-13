import { createContext } from 'react'

// Exact displayed project's server-provided files root, not the globally active tab.
// This only resolves spelling; the authenticated file endpoint decides access.
export const ConversationImageRoot = createContext<string | undefined>(undefined)

// A project transcript can cover a still-active paired Mac tab. null means
// the current server; undefined leaves normal session-based routing intact.
export const ProjectMediaConnection = createContext<string | null | undefined>(undefined)
