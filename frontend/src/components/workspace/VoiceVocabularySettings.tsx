import { useCallback, useEffect, useMemo, useState } from 'react'
import { X } from 'lucide-react'
import { getApiBaseUrl, getAuthToken } from '../../services/api'
import { Button } from '../ui/Button'
import { openPrepareVoiceWords } from '../../voice/prepareVoiceWords'
import { unkeepVoicePhrase } from '../../voice/voiceVocabulary'
import { useActiveVoiceProject } from '../../voice/VoiceWordPrompt'

// Settings → Voice → Names and terms (#7978, behind the voice_vocabulary feature flag). Two lists:
// Just me (the person's own) and This project (the project of the open chat).
// The server matches them in the voice stream; this card only edits them.

type VocabTerm = { text: string; sounds_like?: string[]; source?: string }
type VocabResponse = {
  enabled: boolean
  personal: { terms: VocabTerm[]; sound_alike_off?: boolean; keep?: string[] }
  project?: { workspace: string; terms: VocabTerm[]; can_edit: boolean }
}
type Scope = 'personal' | 'project'

function headers(): HeadersInit {
  const token = getAuthToken()
  return { 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) }
}

export function VoiceVocabularySettings() {
  const { workspace, projectId } = useActiveVoiceProject()
  const [data, setData] = useState<VocabResponse | null>(null)
  const [scope, setScope] = useState<Scope>('personal')
  const [query, setQuery] = useState('')
  const [draft, setDraft] = useState({ text: '', soundsLike: '' })
  const [adding, setAdding] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  // The word whose "+ sounds-like" box is open (an inline box: Electron has no window.prompt).
  const [slFor, setSlFor] = useState<{ text: string; value: string } | null>(null)

  const load = useCallback(async () => {
    const qs = workspace ? `?workspace=${encodeURIComponent(workspace)}` : ''
    try {
      const res = await fetch(`${getApiBaseUrl()}/api/voice/vocabulary${qs}`, { headers: headers() })
      const body = (await res.json()) as VocabResponse
      setData(body)
    } catch {
      setError("Couldn't load your words. Try again.")
    }
  }, [workspace])

  useEffect(() => { void load() }, [load])

  const save = useCallback(async (target: Scope, patch: { terms?: VocabTerm[]; sound_alike?: boolean }) => {
    setSaving(true)
    setError(null)
    try {
      const res = await fetch(`${getApiBaseUrl()}/api/voice/vocabulary`, {
        method: 'PUT',
        headers: headers(),
        body: JSON.stringify({ scope: target, workspace, source: 'manual', ...patch }),
      })
      const body = await res.json()
      if (!res.ok) {
        setError(body?.error || "Couldn't save. Try again.")
        return false
      }
      await load()
      return true
    } catch {
      setError("Couldn't save. Try again.")
      return false
    } finally {
      setSaving(false)
    }
  }, [workspace, load])

  const terms = useMemo(
    () => (scope === 'personal' ? data?.personal.terms : data?.project?.terms) ?? [],
    [scope, data],
  )
  const canEdit = scope === 'personal' || Boolean(data?.project?.can_edit)
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    if (!q) return terms
    return terms.filter((t) => t.text.toLowerCase().includes(q) || (t.sounds_like ?? []).some((s) => s.toLowerCase().includes(q)))
  }, [terms, query])

  if (!data?.enabled) return null

  const update = (next: VocabTerm[]) => save(scope, { terms: next })
  const removeTerm = (text: string) => update(terms.filter((t) => t.text !== text))
  const removeSoundsLike = (text: string, s: string) =>
    update(terms.map((t) => (t.text === text ? { ...t, sounds_like: (t.sounds_like ?? []).filter((x) => x !== s) } : t)))
  const addSoundsLike = async (text: string, value: string) => {
    const s = value.trim()
    if (s && !(await update(terms.map((t) => (t.text === text ? { ...t, sounds_like: [...(t.sounds_like ?? []), s] } : t))))) return
    setSlFor(null)
  }
  const addWord = async () => {
    const text = draft.text.trim()
    if (!text) return
    const soundsLike = draft.soundsLike.split(',').map((s) => s.trim()).filter(Boolean)
    const existing = terms.find((t) => t.text.toLowerCase() === text.toLowerCase())
    const next = existing
      ? terms.map((t) => (t === existing ? { ...t, sounds_like: [...(t.sounds_like ?? []), ...soundsLike] } : t))
      : [...terms, { text, sounds_like: soundsLike, source: 'manual' }]
    if (await update(next)) {
      setDraft({ text: '', soundsLike: '' })
      setAdding(false)
    }
  }
  const soundAlike = !data.personal.sound_alike_off
  const noProject = scope === 'project' && !data.project

  return (
    <section aria-label="Names and terms" className="space-y-4 rounded-xl border border-border bg-card p-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <h3 className="flex items-center gap-2 text-sm font-semibold text-foreground">
            Names and terms
            <span className="rounded-full bg-primary/15 px-1.5 text-[10px] font-semibold text-primary">Alpha</span>
          </h3>
          <p className="mt-1 text-xs text-muted-foreground">
            Words dictation should always spell your way: people, products and project words. Fixed as you speak, with no AI call and no wait.
          </p>
        </div>
        <Button
          size="sm"
          variant="outline"
          disabled={!projectId}
          title={projectId ? 'An agent in this project finds the names and terms dictation gets wrong. You choose what to save.' : 'Open a chat in a project first.'}
          onClick={() => { if (projectId) void openPrepareVoiceWords(projectId) }}
        >
          Prepare with agent
        </Button>
      </div>

      <div className="flex flex-wrap items-center justify-between gap-3">
        <div role="group" aria-label="Which list" className="inline-flex gap-0.5 rounded-lg border border-border bg-background p-0.5">
          {(['personal', 'project'] as const).map((s) => (
            <button
              key={s}
              type="button"
              aria-pressed={scope === s}
              onClick={() => { setScope(s); setError(null) }}
              className={`rounded-md px-2.5 py-1 text-xs font-medium transition-colors ${scope === s ? 'bg-muted text-foreground' : 'text-muted-foreground hover:text-foreground'}`}
            >
              {s === 'personal' ? 'Just me' : 'This project'}
            </button>
          ))}
        </div>
        {!noProject && (
          <div className="flex items-center gap-2">
            <input
              aria-label="Search words"
              placeholder="Search words"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              className="w-44 rounded-md border border-input bg-background px-2.5 py-1 text-xs text-foreground outline-none focus:border-primary"
            />
            {canEdit && <Button size="sm" variant="outline" onClick={() => setAdding((v) => !v)}>+ Add word</Button>}
          </div>
        )}
      </div>

      {noProject && (
        <p className="rounded-lg border border-dashed border-border px-3 py-4 text-center text-xs text-muted-foreground">
          Open a chat in a project to see and change that project's words.
        </p>
      )}

      {scope === 'project' && data.project && !data.project.can_edit && (
        <div className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-xs text-foreground">
          Only people who work in this project can change its list. You still get these words when you dictate here.
          <button type="button" className="ml-2 font-medium text-primary underline underline-offset-2" onClick={() => setScope('personal')}>
            Add to Just me
          </button>
        </div>
      )}

      {adding && canEdit && !noProject && (
        <div className="flex flex-wrap items-center gap-2 rounded-lg border border-border bg-background p-2">
          <input
            aria-label="Word"
            placeholder="Correct spelling, e.g. Fluxboard"
            value={draft.text}
            onChange={(e) => setDraft((d) => ({ ...d, text: e.target.value }))}
            className="min-w-40 flex-1 rounded-md border border-input bg-background px-2.5 py-1 text-xs outline-none focus:border-primary"
          />
          <input
            aria-label="Sounds like"
            placeholder="How it comes out, e.g. flux board, flux bored"
            value={draft.soundsLike}
            onChange={(e) => setDraft((d) => ({ ...d, soundsLike: e.target.value }))}
            onKeyDown={(e) => { if (e.key === 'Enter') void addWord() }}
            className="min-w-48 flex-[2] rounded-md border border-input bg-background px-2.5 py-1 text-xs outline-none focus:border-primary"
          />
          <Button size="sm" onClick={() => void addWord()} disabled={saving || !draft.text.trim()}>Add</Button>
        </div>
      )}

      {!noProject && (
        terms.length === 0 ? (
          <p className="rounded-lg border border-dashed border-border px-3 py-4 text-center text-xs text-muted-foreground">
            No words yet. Add a name or project word that dictation keeps getting wrong.
          </p>
        ) : (
          <div className="divide-y divide-border overflow-hidden rounded-lg border border-border">
            {shown.map((t) => (
              <div key={t.text} className="grid grid-cols-1 items-center gap-2 px-3 py-2 sm:grid-cols-[minmax(110px,190px)_1fr_auto]">
                <span className="break-words text-xs font-semibold text-foreground">{t.text}</span>
                <span className="flex flex-wrap gap-1">
                  {(t.sounds_like ?? []).map((s) => (
                    <span key={s} className="inline-flex items-center gap-1 rounded-full border border-border px-2 text-[11px] text-muted-foreground">
                      {s}
                      {canEdit && (
                        <button type="button" aria-label={`Remove ${s}`} onClick={() => void removeSoundsLike(t.text, s)} className="hover:text-foreground">
                          <X className="h-3 w-3" />
                        </button>
                      )}
                    </span>
                  ))}
                  {canEdit && slFor?.text === t.text ? (
                    <input
                      autoFocus
                      aria-label={`How "${t.text}" comes out`}
                      placeholder="how it comes out"
                      value={slFor.value}
                      onChange={(e) => setSlFor({ text: t.text, value: e.target.value })}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') void addSoundsLike(t.text, slFor.value)
                        if (e.key === 'Escape') setSlFor(null)
                      }}
                      onBlur={() => void addSoundsLike(t.text, slFor.value)}
                      className="w-36 rounded-full border border-primary bg-background px-2 text-[11px] outline-none"
                    />
                  ) : canEdit && (
                    <button type="button" onClick={() => setSlFor({ text: t.text, value: '' })} className="rounded-full border border-dashed border-border px-2 text-[11px] text-muted-foreground hover:text-foreground">
                      + sounds-like
                    </button>
                  )}
                </span>
                {canEdit && (
                  <button type="button" aria-label={`Remove ${t.text}`} onClick={() => void removeTerm(t.text)} className="justify-self-end rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground">
                    <X className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
            ))}
            {shown.length === 0 && <p className="px-3 py-2 text-xs text-muted-foreground">No word matches "{query}".</p>}
          </div>
        )
      )}

      {!noProject && (
        <p className="text-[11px] text-muted-foreground">
          {terms.length} of 500 words · {scope === 'personal' ? 'Only used when you dictate' : 'Shared with everyone who works in this project'}
        </p>
      )}
      {scope === 'personal' && (data.personal.keep?.length ?? 0) > 0 && (
        <div className="flex flex-wrap items-center gap-1 text-[11px] text-muted-foreground">
          <span className="mr-1">Never changed:</span>
          {data.personal.keep!.map((k) => (
            <span key={k} className="inline-flex items-center gap-1 rounded-full border border-border px-2">
              {k}
              <button type="button" aria-label={`Allow changing ${k} again`} onClick={() => void unkeepVoicePhrase(k).then(load)} className="hover:text-foreground">
                <X className="h-3 w-3" />
              </button>
            </span>
          ))}
        </div>
      )}
      {error && <p role="alert" className="text-xs text-destructive">{error}</p>}

      <div className="border-t border-border" />

      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0">
          <h4 className="text-xs font-semibold text-foreground">Also catch close sound-alikes</h4>
          <p className="mt-1 text-xs text-muted-foreground">
            Fixes spellings that sound like a listed word even if that spelling isn't listed. Ordinary English words are never changed.
          </p>
        </div>
        <button
          type="button"
          role="switch"
          aria-checked={soundAlike}
          aria-label="Also catch close sound-alikes"
          disabled={saving}
          onClick={() => void save('personal', { sound_alike: !soundAlike })}
          className={`relative inline-flex h-5 w-9 shrink-0 items-center rounded-full border border-transparent transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${soundAlike ? 'bg-primary' : 'bg-muted'}`}
        >
          <span aria-hidden="true" className={`pointer-events-none block h-4 w-4 rounded-full bg-background shadow-sm transition-transform ${soundAlike ? 'translate-x-4' : 'translate-x-0.5'}`} />
        </button>
      </div>
    </section>
  )
}
