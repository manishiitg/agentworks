import { useState } from 'react'
import { Folder } from 'lucide-react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { openCrewFilesFolder, type CrewTeamSection } from './MacSharedAgents'
import { teamFailure, teamRequest, type TeamDigestView, type TeamTarget } from './teamApi'

const KNOWLEDGE_PATH = 'team/KNOWLEDGE.md'
const KNOWLEDGE_STARTER = `# Team Knowledge\n\nDurable team-wide facts, conventions, and gotchas.\n`

export function TeamHubSidebar({
  target,
  projectId,
  digest,
  sharedFolder,
  syncLine,
  onSelectTab,
  onReloadDigest,
}: {
  target: TeamTarget
  projectId: string
  digest: TeamDigestView | null
  sharedFolder?: string
  syncLine?: string
  onSelectTab: (tab: CrewTeamSection) => void
  onReloadDigest: () => Promise<void>
}) {
  const [editingKnowledge, setEditingKnowledge] = useState(false)
  const [knowledgeDraft, setKnowledgeDraft] = useState('')
  const [savingKnowledge, setSavingKnowledge] = useState(false)
  const [knowledgeNotice, setKnowledgeNotice] = useState('')

  const recentDecisions = digest?.recent_decisions || []

  const saveKnowledge = async () => {
    setSavingKnowledge(true)
    setKnowledgeNotice('')
    try {
      const base = digest?.knowledge?.hash || ''
      const transfer = typeof crypto !== 'undefined' && crypto.randomUUID ? crypto.randomUUID() : String(Date.now())
      await teamRequest(
        target,
        `/file?path=${encodeURIComponent(KNOWLEDGE_PATH)}&base=${encodeURIComponent(base)}&transfer=${encodeURIComponent(transfer)}`,
        'PUT',
        knowledgeDraft,
        true,
      )
      setEditingKnowledge(false)
      setKnowledgeNotice('Saved team/KNOWLEDGE.md for the whole Team.')
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: target.localProject || target.project } }))
      await onReloadDigest()
    } catch (e) {
      setKnowledgeNotice(teamFailure(e).message || 'Could not save team/KNOWLEDGE.md.')
    } finally {
      setSavingKnowledge(false)
    }
  }

  return (
    <div className="min-w-0 space-y-4">
      <section aria-label="Recent decisions" className="space-y-2.5 rounded-xl border border-border bg-card p-4">
        <div className="flex items-center gap-2">
          <h3 className="flex-1 text-sm font-semibold text-foreground">Recent decisions</h3>
          <button
            type="button"
            onClick={() => onSelectTab('decisions')}
            className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            See all
          </button>
        </div>
        {recentDecisions.length === 0 ? (
          <p className="text-xs text-muted-foreground">No decisions recorded in <code>team/DECISIONS.md</code> yet.</p>
        ) : (
          <div className="divide-y divide-border">
            {recentDecisions.map((d, idx) => (
              <div key={idx} className="py-2 first:pt-0 last:pb-0">
                <p className="text-xs font-medium text-foreground">{d.title}</p>
                {d.detail && <p className="mt-0.5 truncate text-[11px] text-muted-foreground">{d.detail}</p>}
              </div>
            ))}
          </div>
        )}
      </section>

      <section aria-label="Team knowledge" className="space-y-2.5 rounded-xl border border-border bg-card p-4">
        <div className="flex items-center gap-2">
          <h3 className="flex-1 text-sm font-semibold text-foreground">Team knowledge</h3>
          <button
            type="button"
            onClick={() => {
              if (!editingKnowledge) {
                setKnowledgeDraft(digest?.knowledge?.content || KNOWLEDGE_STARTER)
              }
              setEditingKnowledge(v => !v)
            }}
            className="rounded-md border border-border px-2 py-0.5 text-[11px] text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            {editingKnowledge ? 'Cancel' : 'Edit'}
          </button>
        </div>
        <p className="text-[11px] text-muted-foreground">
          Shared facts and gotchas in <code>{KNOWLEDGE_PATH}</code> (read on demand by agents).
        </p>
        {knowledgeNotice && <p role="status" className="text-[11px] text-muted-foreground">{knowledgeNotice}</p>}
        {editingKnowledge ? (
          <div className="space-y-2">
            <textarea
              aria-label="Team knowledge editor"
              rows={7}
              value={knowledgeDraft}
              onChange={e => setKnowledgeDraft(e.target.value)}
              className="w-full rounded-lg border border-border bg-background p-2 font-mono text-[11.5px] text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
            />
            <div className="flex justify-end">
              <button
                type="button"
                disabled={savingKnowledge}
                onClick={() => void saveKnowledge()}
                className="rounded-md bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                {savingKnowledge ? 'Saving…' : 'Save'}
              </button>
            </div>
          </div>
        ) : digest?.knowledge?.content ? (
          <div className="team-hub-prose max-h-60 overflow-y-auto text-xs text-foreground">
            <MarkdownRenderer content={digest.knowledge.content} />
          </div>
        ) : (
          <p className="text-xs text-muted-foreground">No shared knowledge notes yet.</p>
        )}
      </section>

      <section aria-label="Shared Team files" className="space-y-2 rounded-xl border border-border bg-card p-4">
        <div className="flex items-center gap-2">
          <h3 className="flex-1 text-sm font-semibold text-foreground">Shared Team files</h3>
          <button
            type="button"
            onClick={() => openCrewFilesFolder(projectId, sharedFolder || 'team')}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-[11px] text-foreground hover:bg-muted"
          >
            <Folder className="h-3 w-3 text-amber-500" aria-hidden="true" />
            Open in Files
          </button>
        </div>
        <p className="text-[11px] text-muted-foreground">
          <code>{sharedFolder || 'team/'}</code>
          {syncLine ? ` · ${syncLine}` : ''}
        </p>
      </section>
    </div>
  )
}
