import { useEffect, useRef, useState } from 'react'
import api from '../../services/api'

type Plugin = {
  id: string; name: string; version?: string; skills: string[] | null; source: string
  scope: 'personal' | 'project'; status: 'ready' | 'installed' | 'unsupported' | 'unavailable' | 'conflict'
  scripts: number; setup: boolean
}
type Report = { plugins: Plugin[]; checked: Record<string, boolean>; account_error: boolean; imported: number }
const url = '/api/skills/discover'
const reason = {
  installed: 'Already available',
  unsupported: 'Unsupported files. Review the original folder before importing separately.',
  unavailable: 'Source unavailable. Check your account or folder.',
  conflict: 'Different version or matching skill. Your current version stays in place.',
  ready: '',
}

export function PluginOnboarding({ workspace, close }: { workspace: string; close: () => void }) {
  const [report, setReport] = useState<Report>()
  const [selected, setSelected] = useState<string[]>([])
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [retry, setRetry] = useState(0)
  const dialog = useRef<HTMLDialogElement>(null)
  const dismiss = useRef(close)
  useEffect(() => { dismiss.current = close }, [close])
  useEffect(() => {
    const modal = dialog.current
    modal?.showModal()
    return () => modal?.close()
  }, [])
  useEffect(() => {
    const controller = new AbortController()
    void api.get<Report>(url, { params: { workspace_path: workspace, provider: 'plugins' }, signal: controller.signal })
      .then(({ data }) => {
        if (controller.signal.aborted) return
        if (!data.plugins) throw new Error()
        if (!data.plugins.length && !data.account_error) { dismiss.current(); return }
        setReport(data)
      }).catch(cause => {
        if (!controller.signal.aborted) setError(cause?.response?.status === 403
          ? 'Open a folder you own in the desktop app to check plugins.'
          : 'Could not check plugins. Try again or ask in chat later.')
      })
    return () => controller.abort()
  }, [workspace, retry])

  const submit = async () => {
    if (!selected.length || saving) return
    setSaving(true)
    try {
      const { data } = await api.post<Report>(url, { ids: selected }, { params: { workspace_path: workspace, provider: 'plugins' } })
      if (data.imported !== selected.length) throw new Error()
      setReport(data)
      setSelected([])
    } catch {
      setError('Some plugins may not have been imported. Refresh to check what changed. Existing versions were kept.')
    } finally { setSaving(false) }
  }
  const rows = report?.plugins ?? []
  const ready = rows.filter(p => p.status === 'ready')
  const skipped = rows.filter(p => p.status !== 'ready')
  const checked = Object.keys(report?.checked ?? {}).map(p => ({ 'claude-code': 'Claude Code', 'codex-cli': 'Codex', 'cursor-cli': 'Cursor' })[p] ?? p)
  const description = (p: Plugin) => <span className="min-w-0 break-words">
    <strong>{p.name}</strong> {p.version && <span className="text-xs text-muted-foreground">· {p.version}</span>}
    <span className="block text-xs text-muted-foreground">{p.source} · {p.scope === 'personal' ? 'For me on this computer' : 'This project only'}</span>
    <span className="block text-xs">{p.skills?.join(', ')} {p.setup && '· Setup in chat'} {p.scripts > 0 && '· Includes scripts (not run)'}</span>
    {reason[p.status]}
  </span>
  return <dialog ref={dialog} aria-label="Bring your plugins" onCancel={e => { e.preventDefault(); if (!saving) close() }}
    className="m-auto max-h-[85dvh] w-[min(94vw,34rem)] overflow-auto rounded-xl border border-border bg-background p-5 text-sm text-foreground shadow-xl backdrop:bg-overlay/40">
    <h2 className="mb-2 text-lg font-semibold">{report?.imported ? 'Plugins imported' : 'Bring your plugins?'}</h2>
    {error ? <div role="alert">{error} <button className="underline" onClick={() => { setError(''); setSelected([]); setReport(undefined); setRetry(n => n + 1) }}>Refresh</button></div>
      : !report ? <p role="status">Checking this folder and your coding apps…</p>
      : report.imported ? <p role="status">Imported {report.imported}. Open / in chat to choose a skill.</p>
      : <>
        <p className="mb-3 text-muted-foreground">Checked this folder{checked.length ? ' and ' + checked.join(', ') : ''}. Shared accounts are skipped. Only skill files are imported. Nothing runs.</p>
        {report.account_error && <p role="alert">Could not check personal accounts. Check your connections and ask again in chat.</p>}
        {ready.map(p => <label key={p.id} className="flex cursor-pointer items-start gap-3 border-t border-border py-3">
          <input type="checkbox" className="mt-1" disabled={saving} checked={selected.includes(p.id)} onChange={e => setSelected(e.target.checked ? [...selected, p.id] : selected.filter(id => id !== p.id))} />
          {description(p)}
        </label>)}
        {!!skipped.length && <details><summary className="cursor-pointer py-2">Already available or skipped · {skipped.length}</summary>
          {skipped.map((p, i) => <div className="py-2" key={i}>{description(p)}</div>)}
        </details>}
      </>}
    <footer className="mt-4 flex flex-wrap justify-end gap-3">
      <button disabled={saving} onClick={close}>{report?.imported ? 'Continue' : 'Continue without importing'}</button>
      {!!selected.length && !error && <button className="rounded-md bg-primary px-3 py-2 text-primary-foreground" disabled={saving} onClick={() => void submit()}>{saving ? 'Importing…' : 'Import selected'}</button>}
    </footer>
  </dialog>
}
