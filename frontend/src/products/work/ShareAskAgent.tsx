import { useId, useState } from 'react'
import { SendHorizontal } from 'lucide-react'
import type { ShareTab } from './UnifiedShare'

const EXAMPLE: Record<ShareTab, string> = {
  People: 'Let Maya ask you questions',
  'Slack & apps': 'Reply to mentions in #support on Slack',
  Permissions: 'Maya can ask for deploys, everyone else read only',
}

/** The person's words, plus what the agent needs to save them itself. */
export function shareAskPrompt(text: string) {
  return `${text.trim()}\n\nThis is about who can use you and what they may do. Set it up yourself and save it: people, permissions and questions with sessions action=identity, and Slack or other apps with their own tools. Change only what I asked for, and ask me only if it is unclear. Then tell me in one line what changed.`
}

export const WRITE_PERMISSIONS_PROMPT = 'Write your permissions from your purpose and our work in this chat: what you may do when others ask (when_others_ask), and 2–3 questions people can ask you if you have none (examples). Save them with sessions action=identity. Don’t change who can use you, and leave out private details. Then show me what you saved so I can change it.'

/** Share, in plain words (owner, 19 Dec 10:03: "make it easy to be done via agents"): the agent does the setup in its chat. */
export function ShareAskAgent({ agentName, tab, busy, onSend }: {
  agentName: string
  tab: ShareTab
  busy: boolean
  onSend: (prompt: string) => void
}) {
  const id = useId()
  const [text, setText] = useState('')
  return (
    <form
      className="mt-3 shrink-0 border-t border-border pt-3"
      onSubmit={event => { event.preventDefault(); if (text.trim() && !busy) onSend(shareAskPrompt(text)) }}
    >
      <label htmlFor={id} className="block font-medium">Or just tell {agentName}</label>
      <div className="mt-1 flex items-center gap-1 rounded-lg border border-border bg-background pl-2.5 pr-1 focus-within:border-primary">
        <input
          id={id}
          type="text"
          value={text}
          maxLength={1000}
          autoComplete="off"
          placeholder={EXAMPLE[tab]}
          onChange={event => setText(event.target.value)}
          className="h-9 min-w-0 flex-1 bg-transparent text-xs outline-none placeholder:text-muted-foreground"
        />
        <button type="submit" disabled={busy || !text.trim()} aria-label={`Send to ${agentName}`} className="rounded p-1.5 text-primary hover:bg-muted disabled:text-muted-foreground disabled:opacity-50">
          <SendHorizontal aria-hidden="true" className="size-4" />
        </button>
      </div>
    </form>
  )
}
