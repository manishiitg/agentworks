import { useEffect, useState } from 'react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { useChatStore } from '../../stores/useChatStore'
import { fillLastAgentDraft, sendToOpenChat } from '../../utils/agentPurposeDraft'
import { teamRequest, type TeamTarget } from './teamApi'

const FILE = 'TEAM_INSTRUCTIONS.md'
const NO_CHAT = 'Open one of your own agent chats in this project, then try again. Nothing was sent.'

/**
 * Team › Instructions (owner, 9 Dec: "move team instructions as a seperate menu"; was a row in Get set up). The Team's
 * TEAM_INSTRUCTIONS.md, which every agent in the Team reads live. Anyone in the Team may change it, through their agent.
 */
export function TeamInstructions({ target, projectId, refreshKey }: { target: TeamTarget; projectId: string; refreshKey: number }) {
  const [text, setText] = useState<string | null>()
  const [line, setLine] = useState('')
  useEffect(() => {
    let active = true
    setText(undefined)
    void teamRequest<string>(target, `/file?path=${encodeURIComponent(FILE)}`, 'GET', undefined, true)
      .then(value => { if (active) setText(value || null) })
      .catch(() => { if (active) setText(null) })
    return () => { active = false }
  }, [target.project, target.connection, refreshKey]) // eslint-disable-line react-hooks/exhaustive-deps
  const ask = (prompt: string, done: string) => {
    if (sendToOpenChat(projectId, prompt)) setLine(done)
    else useChatStore.getState().addToast(NO_CHAT, 'info')
  }
  const draft = (prompt: string) => { if (!fillLastAgentDraft(projectId, prompt)) useChatStore.getState().addToast(NO_CHAT, 'info') }
  const button = 'rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted'
  return <section aria-label="Team instructions" className="min-w-0 space-y-3 [overflow-wrap:anywhere]">
    <div className="flex flex-wrap items-center gap-2">
      <div className="min-w-0 flex-auto basis-48">
        <h3 className="text-sm font-semibold">Team instructions</h3>
        <p className="text-xs text-muted-foreground">Every agent in the Team reads these live. Anyone in the Team can change them through their agent.</p>
      </div>
      <button type="button" className={button} onClick={() => draft(`Change our Team instructions (${FILE} in the Team's shared folder): `)}>Change with my agent</button>
      {!text && text !== undefined && <button type="button" className={button} onClick={() => ask(`Help me write our Team instructions: the rules every agent in this Team should follow (how we work, review and ship). Ask me what matters, then save them as ${FILE} in the Team's shared folder.`, 'Asked your agent to write them with you.')}>Write with my agent</button>}
    </div>
    {line && <p role="status" className="text-xs text-muted-foreground">{line}</p>}
    {text === undefined
      ? <p role="status" className="text-xs text-muted-foreground">Loading…</p>
      : text
        ? <div className="team-hub-prose prose-sm min-w-0 max-w-full overflow-x-auto rounded-xl border border-border bg-muted/20 p-2 text-xs text-foreground"><MarkdownRenderer content={text} /></div>
        : <p className="text-xs text-muted-foreground">None yet. Anyone in the Team can add them by asking their agent.</p>}
  </section>
}
