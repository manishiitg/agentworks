// Summary and next steps (owner, 26 Nov, like Claude Desktop's card), for every coding app. The agent ends a reply
// with a ```next block of one JSON line (chat_reply_style.go, chatNextStepsNote; keep the format in step):
// {"summary": "...", "question": "...", "options": ["...", "..."]}.
//
// The backend is the single source of truth for parsing, active state, and dismissal (runtime_state.next_card in
// agent_go/cmd/server/next_card_waiting.go). The frontend only strips raw ```next fences from displayed/streaming text.

export type NextOption = { text: string; goal?: string; plan?: string }
export type NextSteps = { summary: string; question: string; options: NextOption[] }

// Closed ```next ... ``` blocks (never crossing a closing fence so multiple blocks in one
// multi-pass/steered reply stay independent) and an open trailing block while still streaming.
const CLOSED_NEXT_BLOCK = /\n?```next[ \t]*\r?\n((?:(?!```)[\s\S])*?)\r?\n?```[ \t]*/g
const OPEN_NEXT_BLOCK = /\n?```next[ \t]*(\r?\n(?:(?!```)[\s\S])*)?$/

/** The reply's text without its next-steps block(s) (also while a block is still streaming in). */
export function stripNextSteps(text: string): string {
  if (!text || !text.includes('```next')) return text
  const withoutClosed = text.replace(/\s+$/, '').replace(CLOSED_NEXT_BLOCK, '')
  const withoutOpen = withoutClosed.replace(OPEN_NEXT_BLOCK, '')
  return withoutOpen.replace(/\n{3,}/g, '\n\n').replace(/\s+$/, '')
}
