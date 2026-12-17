import { useEffect, useState } from 'react'
import { BookOpen, ChevronRight } from 'lucide-react'
import type { KnowledgeEntry, KnowledgeRead } from '../../services/knowledgebaseApi'
import { readTeamBrain, type TeamTarget } from './teamApi'

type Entries = { items?: KnowledgeEntry[]; entries?: KnowledgeEntry[]; next_cursor?: string }

// Stay in the chat. Resolve both reads through the same connection that supplied
// the Team folder, never the global workspace or the first connected company.
export function TeamBrainReader({ target, folder, page }: { target: TeamTarget; folder?: string; page?: string }) {
  const [path, select] = useState(page)
  const [cursor, more] = useState('')
  const [previous, setPrevious] = useState<string[]>([])
  const [retry, refresh] = useState(0)
  const [result, show] = useState<{ list?: Entries; note?: KnowledgeRead; error?: boolean }>({})
  const { project, connection, sshConnection } = target
  useEffect(() => {
    const controller = new AbortController()
    const at = { project, connection, sshConnection }
    const { signal } = controller
    show({})
    const load = async () => {
      try {
        if (path) {
          const note = await readTeamBrain<KnowledgeRead>(at, 'read', { path }, signal)
          if (!signal.aborted) show({ note })
        } else if (folder) {
          const list = await readTeamBrain<Entries>(at, 'entries', { folder_path: folder, depth: '10', limit: '50', cursor }, signal)
          if (!signal.aborted) show({ list })
        }
      } catch {
        if (!signal.aborted) show({ error: true })
      }
    }
    void load()
    return () => controller.abort()
  }, [project, connection, sshConnection, path, folder, cursor, retry])
  const { list, note, error } = result
  const rows = (list?.items ?? list?.entries ?? []).filter(row => row.entry_id && row.path?.startsWith(folder + '/'))
  const link = 'text-xs font-medium text-primary hover:underline'
  return <div className="space-y-2 rounded-lg border border-border p-2 text-xs">
    {path && !page && <button type="button" className={link} onClick={() => select(undefined)}>‹ Team Brain</button>}
    {error ? <p role="alert">Couldn’t load Team Brain. <button type="button" className={link} onClick={() => refresh(n => n + 1)}>Try again</button></p>
      : note ? <article className="max-h-72 space-y-2 overflow-y-auto [overflow-wrap:anywhere]">
        <h4 className="font-semibold">{note.entry?.title || note.entry?.filename}</h4>
        <div className="whitespace-pre-wrap leading-relaxed">{note.content ?? 'No text preview available.'}</div>
      </article> : list ? <>
        {!rows.length && <p className="text-muted-foreground">No notes on this page.</p>}
        {rows.map(row => <button key={row.entry_id} type="button" className="flex w-full items-center gap-2 rounded px-1 py-1.5 text-left hover:bg-muted"
          onClick={() => select(row.path)}>
          <BookOpen className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{row.title || row.filename}</span>
          <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
        </button>)}
        {!!previous.length && <button type="button" className={link} onClick={() => { more(previous[previous.length - 1]); setPrevious(previous.slice(0, -1)) }}>Previous</button>}
        {list.next_cursor && <button type="button" className={link + ' ml-2'} onClick={() => { setPrevious([...previous, cursor]); more(list.next_cursor!) }}>Next</button>}
      </> : <p role="status">Loading Team Brain…</p>}
  </div>
}
