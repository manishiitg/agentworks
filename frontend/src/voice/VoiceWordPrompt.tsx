import { useEffect, useRef, useState } from 'react'
import { X } from 'lucide-react'
import { useChatStore } from '../stores/useChatStore'
import { openPrepareVoiceWords } from './prepareVoiceWords'
import {
  dismissVoiceWordSuggestion,
  saveVoiceWord,
  suggestVoiceWords,
  type VoiceWordList,
  type VoiceWordSource,
  type VoiceWordSuggestion,
  type VoiceWordSuggestions,
} from './voiceVocabulary'

// Learn from fixes (#7978): when the person corrects a dictated word by hand,
// offer to save it so dictation spells it right next time. Shown above the
// message box (before sending) and inside Edit (a sent dictated message). The
// server decides which edits qualify; nothing is saved without a click.

/** Asks the server which hand fixes in `after` (an edit of `before`) are worth saving. */
export function useVoiceWordSuggestions(input: { before: string; after: string; workspace?: string; source: VoiceWordSource; active: boolean }) {
  const [result, setResult] = useState<VoiceWordSuggestions | null>(null)
  const { before, after, workspace, source, active } = input
  useEffect(() => {
    if (!active || !before.trim() || !after.trim() || before === after) {
      setResult(null)
      return
    }
    let current = true
    const timer = window.setTimeout(() => {
      void suggestVoiceWords({ before, after, workspace, source }).then(next => {
        if (current) setResult(next.suggestions.length ? next : null)
      })
    }, 700)
    return () => { current = false; window.clearTimeout(timer) }
  }, [active, before, after, workspace, source])
  return result
}

export function VoiceWordPrompt({ result, source, projectId, onClose }: {
  result: VoiceWordSuggestions
  source: VoiceWordSource
  /** The project, for "Let an agent find them all". */
  projectId?: string
  onClose: () => void
}) {
  const [saved, setSaved] = useState<Record<string, VoiceWordList>>({})
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const savedAny = useRef(false)
  const key = (s: VoiceWordSuggestion) => `${s.heard}\u0000${s.term}`
  const save = async (s: VoiceWordSuggestion, list: VoiceWordList) => {
    setBusy(true)
    setError(null)
    const out = await saveVoiceWord({ list, workspace: result.project_workspace, heard: s.heard, term: s.term, source })
    setBusy(false)
    if (!out.ok) { setError(out.error || "Couldn't save that. Try again."); return }
    savedAny.current = true
    setSaved(prev => ({ ...prev, [key(s)]: list }))
  }
  const close = () => {
    if (!savedAny.current) dismissVoiceWordSuggestion(source)
    onClose()
  }
  const button = 'rounded-md border border-border px-2 py-0.5 text-foreground hover:bg-muted disabled:opacity-50'
  return (
    <div data-testid="voice-word-prompt" className="mb-2 rounded-xl border border-border bg-card px-3 py-2 text-xs text-foreground shadow-sm">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1 space-y-1.5">
          {result.suggestions.map(s => {
            const where = saved[key(s)]
            return (
              <div key={key(s)} className="flex flex-wrap items-center gap-2">
                <span className="min-w-0">Save “{s.heard}” → <span className="font-semibold">{s.term}</span> for next time?</span>
                {where ? (
                  <span role="status" className="text-muted-foreground">Saved to {where === 'personal' ? 'Just me' : 'This project'}</span>
                ) : (
                  <>
                    <button type="button" disabled={busy} onClick={() => void save(s, 'personal')} className={button}>Just me</button>
                    {result.can_save_project && <button type="button" disabled={busy} onClick={() => void save(s, 'project')} className={button}>This project</button>}
                  </>
                )}
              </div>
            )
          })}
          {error && <p role="alert" className="text-destructive">{error}</p>}
          {projectId && (
            <button type="button" onClick={() => { void openPrepareVoiceWords(projectId); close() }} className="text-muted-foreground underline underline-offset-2 hover:text-foreground">
              Names keep coming out wrong? Let an agent find them all
            </button>
          )}
        </div>
        <button type="button" aria-label="Don't save" onClick={close} className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground">
          <X className="h-3.5 w-3.5" />
        </button>
      </div>
    </div>
  )
}

/** The open chat's project, for the project list and Prepare with agent. */
export function useActiveVoiceProject(): { workspace?: string; projectId?: string } {
  const workspace = useChatStore(state => {
    const meta = state.activeTabId ? state.chatTabs[state.activeTabId]?.metadata : undefined
    return meta?.agentProfileId === 'work' ? meta.agentProfileWorkspace : undefined
  })
  const projectId = useChatStore(state => {
    const meta = state.activeTabId ? state.chatTabs[state.activeTabId]?.metadata : undefined
    return meta?.agentProfileId === 'work' ? meta.agentProfileProjectId : undefined
  })
  return { workspace, projectId }
}
