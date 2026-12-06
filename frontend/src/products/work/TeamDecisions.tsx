import { useCallback, useEffect, useMemo, useState } from 'react'
import { BookOpen, Check, Loader2, Pencil, Plus, X } from 'lucide-react'
import { MarkdownRenderer } from '../../components/ui/MarkdownRenderer'
import { openCrewAccess } from './MacSharedAgents'
import { teamFailure, teamRequest, type TeamDigestView, type TeamTarget } from './teamApi'

type ParsedDecision = {
  title: string
  meta: string
  body: string[]
}

const DECISIONS_PATH = 'team/DECISIONS.md'
const KNOWLEDGE_PATH = 'team/KNOWLEDGE.md'

function parseDecisionsMarkdown(markdown: string): ParsedDecision[] {
  const lines = markdown.split(/\r?\n/)
  const out: ParsedDecision[] = []
  let current: ParsedDecision | null = null

  for (const raw of lines) {
    const line = raw.trim()
    if (!line || /^#\s+/.test(line)) continue

    const heading = line.match(/^#{2,3}\s+(.+)$/)
    if (heading) {
      current = { title: heading[1].trim(), meta: '', body: [] }
      out.push(current)
      continue
    }

    const bullet = line.match(/^[-*]\s+(.+)$/)
    if (bullet) {
      const text = bullet[1].trim()
      if (current) {
        if (!current.meta) {
          current.meta = text
        } else {
          current.body.push(text)
        }
      } else {
        // Handle flat bullet list of decisions: "- **Title** — meta"
        const bold = text.match(/^\*\*(.+?)\*\*\s*(?:[—–·-]\s*(.*))?$/)
        if (bold) {
          out.push({ title: bold[1].trim(), meta: (bold[2] || '').trim(), body: [] })
        } else {
          out.push({ title: text, meta: '', body: [] })
        }
      }
      continue
    }

    if (current) {
      if (!current.meta) current.meta = line
      else current.body.push(line)
    }
  }
  return out
}

function countFacts(markdown?: string): number {
  if (!markdown) return 0
  return markdown.split(/\r?\n/).filter(l => /^\s*[-*]\s+\S/.test(l)).length
}

function formatKB(bytes: number): string {
  if (bytes <= 0) return '0 KB'
  return `${(bytes / 1024).toFixed(bytes < 10240 ? 1 : 0)} KB`
}

/**
 * Team › Decisions view (#5143, #5220):
 * - Displays `team/DECISIONS.md` newest first (who, when, source) with quick Add and Markdown edit.
 * - Shows Team knowledge base (`team/KNOWLEDGE.md`) row below with inline Open/Edit.
 */
export function TeamDecisions({
  target,
  projectId,
}: {
  target: TeamTarget
  projectId: string
}) {
  const [view, setView] = useState<TeamDigestView | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  // Add decision quick form
  const [adding, setAdding] = useState(false)
  const [newTitle, setNewTitle] = useState('')
  const [newWho, setNewWho] = useState('')
  const [newSource, setNewSource] = useState('')
  const [saving, setSaving] = useState(false)

  // Raw markdown editing for DECISIONS.md
  const [editingDecisions, setEditingDecisions] = useState(false)
  const [decisionsDraft, setDecisionsDraft] = useState('')

  // Inline viewer/editor for team/KNOWLEDGE.md
  const [knowledgeOpen, setKnowledgeOpen] = useState(false)
  const [editingKnowledge, setEditingKnowledge] = useState(false)
  const [knowledgeDraft, setKnowledgeDraft] = useState('')

  const load = useCallback(async () => {
    setError('')
    try {
      const data = await teamRequest<TeamDigestView>(target, '/digest')
      setView(data)
    } catch (e) {
      setError(teamFailure(e).message || 'Could not load Team decisions.')
    } finally {
      setLoading(false)
    }
  }, [target.project, target.connection]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    void load()
    const onUpdate = () => void load()
    window.addEventListener('agentworks:team-updated', onUpdate)
    return () => window.removeEventListener('agentworks:team-updated', onUpdate)
  }, [load])

  const parsed = useMemo(
    () => (view?.decisions_content ? parseDecisionsMarkdown(view.decisions_content) : []),
    [view?.decisions_content],
  )

  const saveSharedFile = async (relPath: string, content: string, baseHash?: string) => {
    setSaving(true)
    setError('')
    setNotice('')
    try {
      const transfer = typeof crypto !== 'undefined' && crypto.randomUUID ? crypto.randomUUID() : String(Date.now())
      await teamRequest(
        target,
        `/file?path=${encodeURIComponent(relPath)}&base=${encodeURIComponent(baseHash || '')}&transfer=${encodeURIComponent(transfer)}`,
        'PUT',
        content,
        true,
      )
      window.dispatchEvent(new CustomEvent('agentworks:team-updated', { detail: { project: target.localProject || target.project } }))
      await load()
      return true
    } catch (e) {
      setError(teamFailure(e).message || `Could not save ${relPath}.`)
      return false
    } finally {
      setSaving(false)
    }
  }

  const submitNewDecision = async () => {
    const title = newTitle.trim()
    if (!title) return
    const today = new Date().toLocaleDateString('en-GB', { day: 'numeric', month: 'short', timeZone: 'UTC' })
    const metaParts = [today]
    if (newWho.trim()) metaParts.push(newWho.trim())
    if (newSource.trim()) metaParts.push(newSource.trim())
    const entry = `## ${title}\n- ${metaParts.join(' · ')}\n`

    const existing = (view?.decisions_content || '').trim()
    let nextContent: string
    if (!existing) {
      nextContent = `# Team Decisions\n\n${entry}`
    } else if (/^#\s+[^\n]+/.test(existing)) {
      const firstNewline = existing.indexOf('\n')
      if (firstNewline === -1) {
        nextContent = `${existing}\n\n${entry}`
      } else {
        const header = existing.slice(0, firstNewline).trimEnd()
        const rest = existing.slice(firstNewline + 1).trimStart()
        nextContent = `${header}\n\n${entry}\n${rest}\n`
      }
    } else {
      nextContent = `# Team Decisions\n\n${entry}\n${existing}\n`
    }

    const ok = await saveSharedFile(DECISIONS_PATH, nextContent, view?.decisions_hash)
    if (ok) {
      setNewTitle('')
      setNewWho('')
      setNewSource('')
      setAdding(false)
      setNotice('Decision added to team/DECISIONS.md.')
    }
  }

  const kb = view?.knowledge
  const factsCount = useMemo(() => countFacts(kb?.content), [kb?.content])

  return (
    <section aria-label="Decisions" className="space-y-3">
      <div className="space-y-2.5 rounded-xl border border-border px-4 py-3 text-sm">
        <div className="flex flex-wrap items-center gap-2">
          <div className="min-w-0 flex-1">
            <h3 className="font-semibold text-foreground">Decisions</h3>
            <p className="text-xs text-muted-foreground">
              <code className="text-[11px]">{DECISIONS_PATH}</code> · newest first · updated by the Daily team digest or by hand
            </p>
          </div>
          <button
            type="button"
            onClick={() => {
              setAdding(v => !v)
              setEditingDecisions(false)
              setNotice('')
            }}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted"
          >
            <Plus className="h-3 w-3" /> Add
          </button>
          <button
            type="button"
            onClick={() => {
              setDecisionsDraft(view?.decisions_content || '# Team Decisions\n\n')
              setEditingDecisions(v => !v)
              setAdding(false)
              setNotice('')
            }}
            className="inline-flex items-center gap-1 rounded-lg border border-border bg-background px-2.5 py-1 text-xs text-muted-foreground hover:bg-muted hover:text-foreground"
          >
            <Pencil className="h-3 w-3" /> Edit
          </button>
        </div>

        {error && (
          <p role="alert" className="rounded-lg border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
            {error}
          </p>
        )}
        {notice && (
          <p role="status" className="flex items-center gap-1.5 rounded-lg border border-emerald-500/35 bg-emerald-500/10 px-3 py-1.5 text-xs text-emerald-700 dark:text-emerald-300">
            <Check className="h-3.5 w-3.5 shrink-0" />
            <span>{notice}</span>
          </p>
        )}

        {adding && (
          <div className="space-y-2 rounded-lg border border-border bg-muted/25 p-3 text-xs">
            <input
              type="text"
              aria-label="Decision"
              placeholder="What was decided? (e.g. Work lands on main; dev is retired)"
              value={newTitle}
              onChange={e => setNewTitle(e.target.value)}
              className="w-full rounded-md border border-border bg-background px-2.5 py-1.5 text-xs text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
            />
            <div className="flex flex-wrap gap-2">
              <input
                type="text"
                aria-label="Decided by"
                placeholder="Who (e.g. owner)"
                value={newWho}
                onChange={e => setNewWho(e.target.value)}
                className="min-w-[120px] flex-1 rounded-md border border-border bg-background px-2.5 py-1 text-xs text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
              />
              <input
                type="text"
                aria-label="Source"
                placeholder="Source (e.g. PR #509 or link)"
                value={newSource}
                onChange={e => setNewSource(e.target.value)}
                className="min-w-[140px] flex-1 rounded-md border border-border bg-background px-2.5 py-1 text-xs text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
              />
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                disabled={saving}
                onClick={() => setAdding(false)}
                className="rounded-md border border-border bg-background px-2.5 py-1 text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={saving || !newTitle.trim()}
                onClick={() => void submitNewDecision()}
                className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                {saving && <Loader2 className="h-3 w-3 animate-spin" />}
                Save decision
              </button>
            </div>
          </div>
        )}

        {editingDecisions ? (
          <div className="space-y-2">
            <textarea
              aria-label="Edit team/DECISIONS.md"
              rows={10}
              value={decisionsDraft}
              onChange={e => setDecisionsDraft(e.target.value)}
              className="w-full rounded-lg border border-border bg-background p-2.5 font-mono text-xs text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
            />
            <div className="flex justify-end gap-2 text-xs">
              <button
                type="button"
                disabled={saving}
                onClick={() => setEditingDecisions(false)}
                className="rounded-md border border-border bg-background px-2.5 py-1 text-muted-foreground hover:bg-muted hover:text-foreground"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={saving}
                onClick={async () => {
                  const ok = await saveSharedFile(DECISIONS_PATH, decisionsDraft, view?.decisions_hash)
                  if (ok) {
                    setEditingDecisions(false)
                    setNotice('Saved team/DECISIONS.md.')
                  }
                }}
                className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
              >
                {saving && <Loader2 className="h-3 w-3 animate-spin" />}
                Save
              </button>
            </div>
          </div>
        ) : loading && !view ? (
          <div className="flex items-center gap-2 py-2 text-xs text-muted-foreground">
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>Loading decisions…</span>
          </div>
        ) : parsed.length > 0 ? (
          <div className="space-y-2">
            {parsed.map((item, idx) => (
              <div
                key={idx}
                className="rounded-r-lg border-l-[3px] border-purple-500/70 bg-muted/30 px-3 py-2"
              >
                <div className="text-[13px] font-semibold text-foreground">{item.title}</div>
                {item.meta && (
                  <div className="mt-0.5 text-xs text-muted-foreground">
                    <MarkdownRenderer content={item.meta} />
                  </div>
                )}
                {item.body.length > 0 && (
                  <div className="mt-1 space-y-0.5 text-xs text-foreground/90">
                    {item.body.map((b, bIdx) => (
                      <MarkdownRenderer key={bIdx} content={b} />
                    ))}
                  </div>
                )}
              </div>
            ))}
          </div>
        ) : view?.decisions_content?.trim() ? (
          <div className="rounded-lg border border-border bg-muted/20 p-3 text-xs">
            <MarkdownRenderer content={view.decisions_content} />
          </div>
        ) : (
          <p className="py-1 text-xs text-muted-foreground">
            No decisions recorded yet. Turn on the{' '}
            <button
              type="button"
              onClick={() => openCrewAccess(projectId, '', 'team', 'setups')}
              className="font-medium text-primary hover:underline"
            >
              Daily team digest
            </button>{' '}
            in Team › Kit or add one above.
          </p>
        )}
      </div>

      {/* Team knowledge base (team/KNOWLEDGE.md) */}
      <div className="space-y-2 rounded-xl border border-border px-4 py-3 text-sm">
        <div className="flex items-center gap-2">
          <BookOpen aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground" />
          <div className="min-w-0 flex-1">
            <div className="font-semibold text-foreground">Team knowledge</div>
            <div className="text-xs text-muted-foreground">
              <code className="text-[11px]">{KNOWLEDGE_PATH}</code>
              {kb?.exists
                ? ` · ${factsCount} ${factsCount === 1 ? 'entry' : 'entries'} · ${formatKB(kb.bytes)}`
                : ' · not created yet'}
            </div>
          </div>
          <button
            type="button"
            onClick={() => {
              setKnowledgeOpen(v => !v)
              setEditingKnowledge(false)
            }}
            className="rounded-lg border border-border bg-background px-2.5 py-1 text-xs font-medium text-foreground hover:bg-muted"
          >
            {knowledgeOpen ? 'Close' : 'Open'}
          </button>
        </div>

        {knowledgeOpen && (
          <div className="space-y-2 border-t border-border pt-2.5 text-xs">
            {editingKnowledge ? (
              <>
                <textarea
                  aria-label="Edit team/KNOWLEDGE.md"
                  rows={10}
                  value={knowledgeDraft}
                  onChange={e => setKnowledgeDraft(e.target.value)}
                  className="w-full rounded-lg border border-border bg-background p-2.5 font-mono text-xs text-foreground focus:outline-none focus:ring-2 focus:ring-ring"
                />
                <div className="flex justify-end gap-2">
                  <button
                    type="button"
                    disabled={saving}
                    onClick={() => setEditingKnowledge(false)}
                    className="rounded-md border border-border bg-background px-2.5 py-1 text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    disabled={saving}
                    onClick={async () => {
                      const ok = await saveSharedFile(KNOWLEDGE_PATH, knowledgeDraft, kb?.hash)
                      if (ok) {
                        setEditingKnowledge(false)
                        setNotice('Saved team/KNOWLEDGE.md.')
                      }
                    }}
                    className="inline-flex items-center gap-1 rounded-md bg-primary px-2.5 py-1 font-medium text-primary-foreground hover:opacity-90 disabled:opacity-50"
                  >
                    {saving && <Loader2 className="h-3 w-3 animate-spin" />}
                    Save
                  </button>
                </div>
              </>
            ) : (
              <>
                {kb?.content?.trim() ? (
                  <div className="max-h-72 overflow-y-auto rounded-lg border border-border bg-muted/20 p-2.5">
                    <MarkdownRenderer content={kb.content} />
                  </div>
                ) : (
                  <p className="text-muted-foreground">
                    No team knowledge saved yet. The Daily team digest writes durable facts, how-tos, and gotchas here automatically.
                  </p>
                )}
                <div className="flex items-center justify-end gap-2">
                  <button
                    type="button"
                    onClick={() => {
                      setKnowledgeDraft(kb?.content || '# Team Knowledge\n\n')
                      setEditingKnowledge(true)
                    }}
                    className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-foreground hover:bg-muted"
                  >
                    <Pencil className="h-3 w-3" /> Edit
                  </button>
                  <button
                    type="button"
                    onClick={() => setKnowledgeOpen(false)}
                    aria-label="Close Team knowledge"
                    className="rounded-md p-1 text-muted-foreground hover:bg-muted hover:text-foreground"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              </>
            )}
          </div>
        )}
      </div>
    </section>
  )
}
