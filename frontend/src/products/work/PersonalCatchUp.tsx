import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { X } from 'lucide-react'
import { useTeamCrews } from '../../components/workspace/TeamMonitor'
import { useAuthStore } from '../../stores/useAuthStore'
import {
  captureChatIdentity,
  getAccountScopedStorageKey,
  isChatIdentityCurrent,
  onChatIdentityInvalidate,
} from '../../utils/chatIdentity'
import { teamRequest, type TeamSearchReply, type TeamTarget } from './teamApi'
import { highlight, readBrief, stories, windowStart, type BriefTeam, type Check, type Period } from './personalBrief'

const control = 'rounded-md border border-border bg-background px-2.5 py-1.5 text-xs hover:bg-muted'
const link = 'cursor-pointer text-xs text-primary hover:underline'
const stamp = (ms: number) =>
  new Date(ms).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })
const when = (raw: string) => (raw.length === 10 ? raw : stamp(Date.parse(raw)))
type Props = { current?: { name: string; target: TeamTarget }; onClose: () => void; onDeep?: () => void }

export default function PersonalCatchUp({ current, onClose, onDeep }: Props) {
  const { sources, notice, loading } = useTeamCrews()
  const user = useAuthStore((s) => s.user?.id)
  const [cursors] = useState(() => new Map<string, number>())
  const dialog = useRef<HTMLDialogElement>(null)
  const close = useRef(onClose)
  close.current = onClose
  useEffect(() => {
    const node = dialog.current!
    node.showModal()
    const off = onChatIdentityInvalidate(() => close.current())
    return () => {
      off()
      node.close()
    }
  }, [])
  const options = new Map<string, BriefTeam>()
  for (const source of sources)
    for (const crew of source.crews) {
      const live = crew.team_live
      if (!live) continue
      const project = live.project_id || crew.id
      const key = JSON.stringify([live.network_id || source.networkId, project])
      if (!options.has(key))
        options.set(key, {
          key,
          name: live.name || crew.name,
          network: source.network,
          target: { project, connection: live.connection || source.connectionId },
        })
    }
  let initial =
    current &&
    [...options.values()].find(
      (t) => t.target.project === current.target.project && t.target.connection === current.target.connection,
    )
  if (current && !initial) {
    const key = JSON.stringify([current.target.connection, current.target.project])
    initial = { ...current, key, network: '' }
    options.set(key, initial)
  }
  const teams = [...options.values()]
  const [selection, setSelection] = useState<string[]>()
  const [draft, setDraft] = useState<string[]>()
  const [period, setPeriod] = useState<Period>('last')
  const active = selection ?? (initial ? [initial.key] : teams.map((t) => t.key))
  const chosen = teams.filter((t) => active.includes(t.key))
  const all = (!initial && !selection) || (chosen.length === teams.length && teams.length > 1)
  const missing = sources.filter((s) => s.error).map((s) => s.network || 'A connection')
  return createPortal(
    <dialog
      ref={dialog}
      onCancel={onClose}
      aria-label="Personal catch up"
      className="m-auto max-h-[85dvh] w-[min(38rem,94vw)] overflow-y-auto rounded-2xl border border-border bg-card p-0 text-foreground shadow-xl backdrop:bg-black/40"
    >
      <header className="sticky top-0 z-10 border-b border-border bg-card px-5 py-4">
        <div className="flex items-start justify-between">
          <div>
            <p className="text-xs text-muted-foreground">Personal briefing · Only you</p>
            <h2 className="text-xl font-semibold">Catch up</h2>
          </div>
          <button type="button" onClick={onClose} aria-label="Close catch up" className="rounded p-1 hover:bg-muted">
            <X className="h-4 w-4" />
          </button>
        </div>
        {teams.length > 0 && (
          <div className="mt-3 flex flex-wrap gap-2">
            <button
              type="button"
              aria-expanded={!!draft}
              onClick={() => setDraft(draft ? undefined : active)}
              className={control + ' max-w-full truncate'}
            >
              {all
                ? 'All my teams'
                : chosen.length === 1
                  ? chosen[0].name
                  : chosen.length
                    ? chosen.length + ' teams'
                    : 'Choose teams'}{' '}
              ▾
            </button>
            <select
              aria-label="Time range"
              className={control}
              value={period}
              onChange={(e) => setPeriod(e.target.value as Period)}
            >
              <option value="last">Since last catch-up</option>
              <option value="today">Today</option>
              <option value="week">Last 7 days</option>
            </select>
          </div>
        )}
        {draft && (
          <div className="mt-3 space-y-2 text-sm">
            <button
              type="button"
              className={link}
              onClick={() => {
                setSelection(teams.map((t) => t.key))
                setDraft(undefined)
              }}
            >
              All my teams
            </button>
            <div className="max-h-[30dvh] overflow-auto">
              {teams.map((t) => (
                <label key={t.key} className="flex items-center gap-2 py-1">
                  <input
                    type="checkbox"
                    checked={draft.includes(t.key)}
                    onChange={(e) => setDraft(e.target.checked ? [...draft, t.key] : draft.filter((k) => k !== t.key))}
                  />
                  {t.name} <span className="text-xs text-muted-foreground">{t.network}</span>
                </label>
              ))}
            </div>
            <button
              type="button"
              className={control}
              disabled={!teams.some((t) => draft.includes(t.key))}
              onClick={() => {
                setSelection(draft)
                setDraft(undefined)
              }}
            >
              Show briefing
            </button>
            <button type="button" className={link + ' ml-3'} onClick={() => setDraft(undefined)}>
              Cancel
            </button>
          </div>
        )}
      </header>
      <div className="space-y-4 p-5 text-sm">
        {notice && <p>{notice}</p>}
        {missing.length > 0 && <p>{missing.join(', ')} unavailable. Not included.</p>}
        {loading ? (
          <p>Finding your teams…</p>
        ) : user && chosen.length ? (
          <Brief
            key={JSON.stringify([user, period, chosen.map((t) => [t.key, t.target])])}
            teams={chosen}
            period={period}
            user={user}
            cursors={cursors}
          />
        ) : (
          <p>No teams available in this selection.</p>
        )}
        {onDeep && initial && chosen.length === 1 && chosen[0].key === initial.key && (
          <button type="button" className={link} onClick={onDeep}>
            Ask an agent for a detailed Team summary →
          </button>
        )}
      </div>
    </dialog>,
    document.body,
  )
}

function Brief({
  teams,
  period,
  user,
  cursors,
}: {
  teams: BriefTeam[]
  period: Period
  user: string
  cursors: Map<string, number>
}) {
  // Freeze the requested window for retries. A monitor poll must not mark newer work read.
  const [requests] = useState(() =>
    teams.map((team) => {
      const key = getAccountScopedStorageKey('personal-brief:' + team.key, user)
      let cursor = cursors.get(key)
      if (cursor === undefined) {
        try {
          cursor = Number(localStorage.getItem(key))
        } catch {
          cursor = 0
        }
      }
      return { team, key, cursor, since: windowStart(period, Date.now(), cursor) }
    }),
  )
  const [checks, setChecks] = useState<Record<string, Check>>({})
  const [attempt, setAttempt] = useState(0)
  const [limit, setLimit] = useState(5)
  useEffect(() => {
    const identity = captureChatIdentity()
    const controller = new AbortController()
    const end = Date.now()
    for (const { team, key, since, cursor } of requests) {
      cursors.set(key, cursor)
      const query = new URLSearchParams({ since: new Date(since).toISOString(), until: new Date(end).toISOString() })
      void teamRequest<TeamSearchReply>(team.target, '/search?' + query, 'GET', undefined, false, controller.signal)
        .then((data) => readBrief(team, data, since, end))
        .catch((): Check => ({ team, since, notes: ['Unavailable'], evidence: [] }))
        .then((check) => {
          if (controller.signal.aborted || !isChatIdentityCurrent(identity)) return
          console.info('[TEAM_BRIEF] event=result', {
            project: team.target.project,
            period,
            sources: check.evidence.length,
            partial: !!check.notes.length,
            reason: check.checked ? undefined : 'search_unavailable',
          })
          setChecks((prev) => ({ ...prev, [team.key]: check }))
          if (period === 'last' && check.checked && !check.notes.length) {
            try {
              localStorage.setItem(key, String(Math.min(check.checked, end)))
            } catch {
              /* no persisted cursor */
            }
          }
        })
    }
    return () => controller.abort()
  }, [requests, period, attempt, cursors])
  const results = teams.map((t) => checks[t.key]).filter(Boolean)
  const groups = stories(results)
  const failed = results.filter((r) => !r.checked)
  const pending = teams.length - results.length
  const partial = results.filter((r) => r.checked && r.notes.length)
  const latestCheck = Math.max(...results.map((r) => r.checked || 0))
  return (
    <>
      <div role="status" className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        {pending ? 'Checking teams…' : 'Checked'} {results.length - failed.length} of {teams.length} · Saved updates
        {latestCheck > 0 && <span>· {stamp(latestCheck)}</span>}
        {!pending && (
          <button
            type="button"
            className={link + ' ml-auto'}
            onClick={() => {
              setChecks({})
              setAttempt((n) => n + 1)
            }}
          >
            {failed.length || partial.length ? 'Retry' : 'Refresh'}
          </button>
        )}
      </div>
      {!!failed.length && (
        <p className="rounded-lg bg-muted p-3">{failed.map((c) => c.team.name).join(', ')} unavailable. Not included.</p>
      )}
      {!!partial.length && (
        <p className="text-xs text-muted-foreground">
          Partial results for {partial.map((c) => c.team.name).join(', ')}. See what was checked below.
        </p>
      )}
      {!pending && !groups.length && results.length > failed.length && (
        <p>No dated updates found in the shared sources checked.</p>
      )}
      {groups.slice(0, limit).map((group) => {
        const first = group[0]
        const perTeam = new Map<string, typeof first>()
        for (const item of group) if (!perTeam.has(item.team.key)) perTeam.set(item.team.key, item)
        return (
          <article
            key={JSON.stringify([first.team.key, first.source, first.at, first.text])}
            className="space-y-2 border-t border-border pt-4 [overflow-wrap:anywhere]"
          >
            <h3 className="text-xs font-medium text-primary">
              {[...perTeam.values()].map((item) => item.team.name).join(' + ')}
            </h3>
            {[...perTeam.values()].map((item) => (
              <div key={item.team.key}>
                <p className="line-clamp-3 text-[15px] font-medium">{highlight(item.text).line}</p>
                <p className="mt-1 text-xs text-muted-foreground">
                  {perTeam.size > 1 ? item.team.name + ' · ' : ''}
                  {item.source} · {when(item.at)}
                </p>
              </div>
            ))}
            <details>
              <summary className={link}>{group.length === 1 ? 'View source' : group.length + ' sources'}</summary>
              {group.map((item, i) => (
                <div key={i} className="my-2 rounded-lg bg-muted p-3 text-xs">
                  <b>
                    {item.team.name} · {item.source} · {when(item.at)}
                  </b>
                  <p className="mt-1 whitespace-pre-wrap">{item.text}</p>
                </div>
              ))}
            </details>
          </article>
        )
      })}
      {limit < groups.length && (
        <button type="button" className={link} onClick={() => setLimit((n) => n + 10)}>
          Show more updates
        </button>
      )}
      <details className="border-t border-border pt-3 text-xs text-muted-foreground">
        <summary className="cursor-pointer">What was checked?</summary>
        <p className="mt-2">
          Team digests and shared replies, grouped by linked issue, pull request or source. Private and summary-only chat
          text is excluded. First catch-up starts at local midnight.
        </p>
        {results.map((c) => (
          <p key={c.team.key} className="mt-2">
            <b>{c.team.name}</b> · {stamp(c.since)} → {c.checked ? stamp(c.checked) : 'Not checked'} {c.notes.join(' · ')}
          </p>
        ))}
      </details>
    </>
  )
}
