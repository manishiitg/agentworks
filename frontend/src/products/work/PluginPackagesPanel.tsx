import { useEffect, useRef, useState } from 'react'
import { skillsApi, type PackageAction, type PackageRelease, type PluginRecord } from '../../api/skills'

const button = 'rounded-md border border-border px-2.5 py-1 text-xs hover:bg-muted disabled:opacity-50'
const primary = 'rounded-md bg-primary px-3 py-1.5 text-xs text-primary-foreground disabled:opacity-50'
const label = (p: PackageRelease) => p.version + ' · ' + p.digest.slice(0, 8)

export function PluginCleanupWarning() {
  return <p role="alert" className="text-xs text-destructive">Some old plugin files could not be removed. Your own files were not changed. Refresh Plugins to retry.</p>
}

function RollbackSelection({ current, previous }: { current: PackageRelease; previous: PackageRelease }) {
  const removed = current.skills.filter(skill => !previous.skills.some(old => old.name === skill.name))
  return <div className="break-words text-xs">
    {previous.skills.map(skill => {
      const active = current.skills.find(item => item.name === skill.name)
      const change = !active ? 'Restore' : active.hash !== skill.hash || active.alias !== skill.alias ? 'Revert' : 'Keep'
      return <p key={skill.name}>{change} /{skill.alias}</p>
    })}
    {removed.map(skill => <p key={skill.name}>Remove /{skill.alias}</p>)}
  </div>
}

async function archiveData(file: File): Promise<string> {
  if (file.size > 16 * 1024 * 1024 || !file.size) throw new Error('Choose a ZIP up to 16 MiB.')
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => resolve(String(reader.result).split(',')[1])
    reader.onerror = () => reject(new Error('Could not read the ZIP.'))
    reader.readAsDataURL(file)
  })
}

export function PluginPackagesPanel({ workspacePath, onChanged, packageId }: { workspacePath: string; packageId?: string; onChanged: () => void }) {
  const [records, setRecords] = useState<PluginRecord[]>([])
  const [source, setSource] = useState('')
  const [cleanupIncomplete, setCleanupIncomplete] = useState(false)
  const [personalAvailable, setPersonalAvailable] = useState(false)
  const [target, setTarget] = useState<'default' | 'project' | 'personal'>('default')
  const needsChoice = !personalAvailable && target !== 'project'
  const scope = target === 'default' ? undefined : target
  const [preview, setPreview] = useState<PackageRelease>()
  const [choices, setChoices] = useState<string[]>([])
  const [selected, setSelected] = useState<string[]>([])
  const [confirm, setConfirm] = useState<PackageAction>()
  const [busy, setBusy] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const ticket = useRef(0)
  const inspected = useRef<PackageAction>({ action: 'inspect' })
  const previous = records.find(p => p.scope === inspected.current.scope && p.current.id === preview?.id)?.current
  const dropped = previous?.skills.filter(s => !selected.includes(s.name)) ?? []

  async function run(request: PackageAction, file?: File) {
    const seq = ++ticket.current
    setBusy(true)
    setError('')
    setMessage('')
    setConfirm(undefined)
    try {
      if (file) request = { ...request, action: 'inspect', archive: await archiveData(file) }
      const result = await skillsApi.packages(workspacePath, { ...request, include_inventory: true })
      if (seq !== ticket.current) return
      setCleanupIncomplete(!!result.cleanup_incomplete)
      setPersonalAvailable(!!result.personal_available)
      if (!result.personal_available || request.action === 'install') setTarget('default')
      const all: PluginRecord[] = [
        ...result.installed.map(r => ({ ...r, scope: 'project' as const })),
        ...(result.personal ?? []).map(r => ({ ...r, scope: 'personal' as const })),
      ]
      setRecords(all.map(record => {
        const inventory = result.inventory?.[(record.scope === 'personal' ? 'personal:' : '') + record.current.id]
        return inventory?.digest === record.current.digest ? { ...record, inventory } : record
      }))
      const next = result.preview
      if (next?.skills && !request.scope) {
        if (!result.resolved_scope) throw new Error('Could not verify installation scope. Choose a scope explicitly.')
        request = { ...request, scope: result.resolved_scope }
      }
      inspected.current = next ? request : { action: 'inspect' }
      setChoices(next?.choices ?? [])
      setPreview(next?.choices?.length ? undefined : next)
      if (next?.skills) {
        const prior = all.find(r => r.current.id === next.id && r.scope === request.scope)?.current
          ?? (request.id ? result.installed.find(r => r.current.id === request.id)?.current : undefined)
        setSelected(next.skills.filter(s => !prior || prior.skills.some(old => old.name === s.name)).map(s => s.name))
      }
      if (request.action !== 'inspect' && request.action !== 'list') {
        onChanged()
        setSource('')
        setMessage(request.action === 'hide' ? 'Hidden in this project. Other projects are unchanged.' :
          request.action === 'show' ? 'Visible in this project. Project versions still take priority.' :
          request.action === 'keep' ? 'Local copy saved. It stays off with no permissions or shared updates.' :
          request.action === 'remove' ? 'Plugin removed. Project files kept.' : 'Release active. Open / in chat to choose a skill.')
      }
    } catch (cause) {
      if (seq !== ticket.current) return
      const body = (cause as { response?: { data?: unknown } })?.response?.data
      setError(typeof body === 'string' && body.length < 600 ? body : cause instanceof Error ? cause.message : 'Could not load plugins.')
    } finally {
      if (seq === ticket.current) setBusy(false)
    }
  }

  useEffect(() => {
    void run({ action: 'list' })
    return () => { ticket.current++ }
    // The parent remounts this panel for each project.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [workspacePath])

  return <section className="space-y-3 p-3 text-sm" aria-label="Project plugins">
    <div className="flex items-center justify-between gap-2"><strong>{packageId ? 'Manage plugin' : 'Install from GitHub or ZIP'}</strong>
      <button type="button" className={button} disabled={busy} onClick={() => void run({ action: 'list' })}>Refresh</button>
    </div>
    {busy && <p role="status">Checking package…</p>}
    {error && <p role="alert" className="break-words text-destructive">{error}</p>}
    {cleanupIncomplete && <PluginCleanupWarning />}
    {message && <p role="status">{message}</p>}
    <fieldset disabled={busy} className="min-w-0 space-y-3">
      {preview ? <>
        <strong className="break-all">{preview.name} · {label(preview)}</strong>
        <p className="break-all text-xs text-muted-foreground">{preview.source.startsWith('company-plugin:') ? 'Organization' : preview.source === 'zip' ? 'Local ZIP · Publisher unverified' : preview.source.startsWith('native:') ? 'Local coding app or folder' : 'GitHub · ' + preview.source} · {inspected.current.scope === 'personal' ? 'For me · Across my projects on this host' : 'This project only'}</p>
        {inspected.current.scope === 'personal' && records.some(r => r.scope === 'project' && r.current.id === preview.id) && <p>The project version stays active here.</p>}
        {!!preview.unavailable?.length && <p role="status">Optional features staying off · {preview.unavailable.join(', ')}</p>}
        {!!preview.adapters?.length && <details className="text-xs">
          <summary className="cursor-pointer">CLI compatibility · {preview.adapters[0].host}</summary>
          <p className="my-2 text-muted-foreground">Only selected skills are installed. AgentWorks can read them when native invocation is unavailable. Account access is checked in chat.</p>
          {preview.adapters.map(a => <p key={a.provider} className="break-words py-0.5">
            <strong>{a.provider}</strong> · {a.version || 'Version unverified'} · {a.native_if_prepared ? 'Native when prepared' : a.reason === 'update_required' ? 'Update required for native use' : 'AgentWorks reader'}
          </p>)}
        </details>}
        {previous && <div role="status" className="rounded-md border border-border p-2">
          <p>Current release · {label(previous)}</p>
          <p>Review changes · {preview.skills.filter(s => !previous.skills.some(old => old.name === s.name)).length} new · {preview.skills.filter(s => previous.skills.some(old => old.name === s.name && old.hash !== s.hash)).length} changed · {dropped.length} to remove</p>
          <p>We keep the previous version. You can restore a shared version only while the publisher still shares that version with you. No permissions carry over.</p>
          {(preview.component_digest !== previous.component_digest || preview.pull_read !== previous.pull_read) && <p>Requested capabilities changed. {preview.pull_read ? 'Pull request reads require separate approval.' : 'No new access is granted.'}</p>}
        </div>}
        <p className="rounded-md bg-muted p-2 text-xs">Review the source before installing. Scripts are stored as files. Nothing runs during installation.</p>
        <div className="flex gap-2">
          <button type="button" className={button} onClick={() => setSelected(preview.skills.map(s => s.name))}>Select all</button>
          <button type="button" className={button} onClick={() => setSelected([])}>Clear selection</button>
        </div>
        <div className="max-h-80 divide-y divide-border overflow-auto">
          {preview.skills.map(s => {
            const old = previous?.skills.find(p => p.name === s.name)
            return <label key={s.name} className="flex items-start gap-2 py-2">
              <input type="checkbox" checked={selected.includes(s.name)} onChange={e => setSelected(e.target.checked ? [...selected, s.name] : selected.filter(n => n !== s.name))} />
              <span className="min-w-0 break-words"><strong>/{s.alias}</strong> · {s.files} files {previous && (old ? old.hash === s.hash ? '· Unchanged' : '· Changed' : '· New')}
                {s.alias !== s.name && <span className="block">Renamed to keep /{s.name} available.</span>}
                <span className="block text-xs text-muted-foreground">{s.description}</span>
                {!!s.scripts?.length && <span className="block break-all text-xs">Scripts · {s.scripts.join(', ')}</span>}
              </span>
            </label>
          })}
        </div>
        {!!dropped.length && <p className="break-words text-xs">Will remove · {dropped.map(s => s.alias).join(', ')}</p>}
        <div className="flex flex-wrap gap-2">
          <button type="button" className={button} onClick={() => void run({ action: 'list' })}>Cancel</button>
          <button type="button" className={primary} disabled={!selected.length} onClick={() => void run({ ...inspected.current, action: 'install', id: preview.id, digest: preview.digest, base: previous?.digest, selected })}>
            {previous ? 'Update' : 'Install'} {selected.length} {selected.length === 1 ? 'skill' : 'skills'}
          </button>
        </div>
      </> : choices.length ? <>
        <p>Choose a package or manifest</p>
        {choices.map(c => <button type="button" className={button} key={c} onClick={() => void run({ ...inspected.current, choice: c })}>{c}</button>)}
        <button type="button" className={button} onClick={() => void run({ action: 'list' })}>Cancel</button>
      </> : <>
        {!packageId && <form className="space-y-2" onSubmit={e => { e.preventDefault(); if (!needsChoice) void run({ action: 'inspect', scope, source: source.trim() }) }}>
          {!personalAvailable && !busy && <p>Personal installation is unavailable here. Choose this project only to continue.</p>}
          <label className="block text-xs">Install for{' '}
            <select className="rounded border border-border bg-background p-1" value={needsChoice ? '' : target} onChange={e => setTarget(e.target.value as typeof target)}>
              {personalAvailable ? <>
                <option value="default">For me · My projects on this host (keep existing pins)</option>
                <option value="personal">Personal copy even if pinned here</option>
              </> : <option value="" disabled>Choose scope</option>}
              <option value="project">This project only</option>
            </select>
          </label>
          <label className="block text-xs">Public GitHub URL or plugin@owner/repo
            <input className="mt-1 w-full rounded-md border border-border bg-background p-2" value={source} onChange={e => setSource(e.target.value)} placeholder="owner/repository" />
          </label>
          <div className="flex flex-wrap items-center gap-2">
            <button className={primary} disabled={needsChoice || !source.trim()}>Inspect plugin</button>
            <label className="text-xs">or ZIP <input type="file" disabled={needsChoice} className="max-w-48" accept=".zip" onChange={e => {
              const file = e.target.files?.[0]
              if (file) void run({ action: 'inspect', scope }, file)
              e.target.value = ''
            }} /></label>
          </div>
        </form>}
        {!busy && !records.length && !packageId && !error && <p className="text-xs text-muted-foreground">No community plugins installed. Inspect a package to choose its skills.</p>}
        {packageId && !busy && !error && !records.some(r => r.current.id === packageId) && !message && <p>This plugin is no longer installed.</p>}
        {records.filter(r => !packageId || r.current.id === packageId).map(({ current, previous: last, inventory, scope, hidden, share_state, can_keep, can_rollback, update_available, archived }) => <div className="space-y-2 border-t border-border pt-3" key={scope + ':' + current.id}>
          <strong className="break-all">{current.name}</strong>
          <p className="break-all text-xs text-muted-foreground">{scope === 'personal' ? 'For me · ' : 'This project only · '}{label(current)} · {current.source.startsWith('native:') ? 'Local coding app or folder' : current.source}</p>
          {archived || share_state === 'withdrawn' || share_state === 'unverified' ?
            <WithdrawalControls key={current.digest + String(can_keep)} current={current} previous={last} scope={scope} archived={archived} can_keep={can_keep} share_state={share_state} run={run} /> : <>
          {share_state === 'update' && <p role="status">A different release is available. This version is off. Check for updates to review changes before installing.</p>}
          {update_available && <p>A newer shared version is available. Check for updates to review the changes.</p>}
          <details><summary className="cursor-pointer">{current.skills.length} skills</summary>
            {current.skills.map(s => {
              const status = inventory?.guides[s.alias]
              const reason = status === 'hidden' ? 'Hidden in this project.' : status === 'project_override' ? 'The project version takes precedence.' :
                status === 'local_override' ? 'A local skill takes this name.' :
                status === 'content_unavailable' ? 'Guide missing or changed. Inspect the source again.' : undefined
              return <p key={s.name} className="break-words text-xs">/{s.alias} · {reason ?? s.description}</p>
            })}</details>
          {current.skills.filter(s => share_state !== 'update' && s.setup && (!inventory || inventory.guides[s.alias] === 'available')).map(s => <p key={s.name} className="rounded-md bg-muted p-2 text-xs">Optional setup · Run /{s.alias} in chat to configure this project.</p>)}
          {confirm?.id === current.id && confirm.scope === scope ? <div className="space-y-2">
            <p>{confirm.action === 'remove' ? (scope === 'personal' ? 'Remove your personal copy and rollback across your projects on this host? Project pins stay.' : 'Remove this project pin and its rollback copy? Your own files stay in place.') : 'Restore ' + (last && label(last)) + ' and its skill selection? Permissions must be approved again.'}</p>
            {confirm.action === 'rollback' && last && <RollbackSelection current={current} previous={last} />}
            {confirm.action === 'remove' && scope === 'project' && records.filter(p => p.scope === 'personal' && !p.hidden && p.current.id === current.id).map(p => <p key={p.current.id}>Your personal release · {label(p.current)} will apply here instead.</p>)}
            <button type="button" className={button} onClick={() => setConfirm(undefined)}>Cancel</button>
            <button type="button" className={primary} onClick={() => void run(confirm)}>Confirm</button>
          </div> : <div className="flex flex-wrap gap-2">
            {current.source === 'zip' ? <label className={button}>Upload a newer ZIP<input type="file" className="sr-only" accept=".zip" onChange={e => {
              const file = e.target.files?.[0]
              if (file) void run({ action: 'inspect', scope, id: current.id }, file)
              e.target.value = ''
            }} /></label> :
              <button type="button" className={button} onClick={() => void run({ action: 'inspect', scope, id: current.id, source: current.source, choice: current.choice })}>Check for updates</button>}
            {personalAvailable && scope === 'project' && current.source !== 'zip' && !current.source.startsWith('native:') && !records.some(p => p.scope === 'personal' && p.current.id === current.id) &&
              <button type="button" className={button} onClick={() => void run({ action: 'inspect', scope: 'personal', id: current.id, source: current.source, choice: current.choice })}>Also install for me</button>}
            {scope === 'personal' && <button type="button" className={button} onClick={() => void run({ action: hidden ? 'show' : 'hide', scope, id: current.id, base: current.digest })}>
              {hidden ? 'Show in this project' : 'Hide in this project'}
            </button>}
            {last && (can_rollback || !current.source.startsWith('company-plugin:')) && <button type="button" className={button} onClick={() => setConfirm({ action: 'rollback', scope, id: current.id, base: current.digest, digest: last.digest })}>Roll back</button>}
            <button type="button" className={button} onClick={() => setConfirm({ action: 'remove', scope, id: current.id, base: current.digest })}>Remove…</button>
          </div>}
          </>}
        </div>)}
      </>}
    </fieldset>
  </section>
}

function WithdrawalControls({ current, previous, scope, archived, share_state, can_keep, run }: PluginRecord & {
  run: (action: PackageAction) => Promise<void>
}) {
  const [review, setReview] = useState<'keep' | 'remove'>()
  const files = [...current.skills, ...(previous?.skills ?? [])]
  const count = files.reduce((total, skill) => total + skill.files, 0)
  if (share_state === 'unverified') return <div role="status">
    <p>Couldn’t check company policy. No files were removed. Reconnect to the original account to check access.</p>
    <button className={button} type="button" onClick={() => void run({ action: 'list' })}>Try again</button>
  </div>
  return <div className="space-y-2" aria-live="polite">
    <strong>{archived ? 'Local copy · Off' : 'No longer shared'}</strong>
    <p>{archived ? 'This copy is disconnected. It has no permissions or shared updates.' :
      'Your team stopped sharing this plugin. It’s off. Shared access, updates and permissions have ended. The files are still here.'}</p>
    <details>
      <summary className="cursor-pointer">{count} plugin files{previous && ' including rollback'}</summary>
      <ul className="max-h-44 overflow-auto">{files.map((s, i) => <li key={i} className="break-all">{i >= current.skills.length && 'Rollback · '}/{s.alias} · {s.files} files</li>)}</ul>
    </details>
    <div className="rounded-md bg-muted p-2 text-xs">
      {!archived && !can_keep && <p>Company policy doesn’t allow a local copy here. Ask your administrator about the policy.</p>}
      <p>Your own files, separate commands and other plugins won’t change.</p>
    </div>
    {review ? <>
      <p>{review === 'keep' ? 'Keep a local copy? These files stay on this device only. The plugin stays off. No permissions or shared updates carry over.' :
        'Remove from this device? Remove the plugin files and any rollback, skills, commands and automatic actions.'}</p>
      {scope === 'personal' && <p>This affects your personal copy across projects on this host. Project pins stay.</p>}
      <div className="flex flex-wrap gap-2">
        <button className={button} type="button" onClick={() => setReview(undefined)}>Cancel</button>
        <button className={primary} type="button" onClick={() => {
          setReview(undefined)
          void run({ action: review, id: current.id, scope, base: current.digest, source: review === 'keep' ? current.source : undefined })
        }}>{review === 'keep' ? 'Keep local copy' : 'Remove from this device'}</button>
      </div>
    </> : <div className="flex flex-wrap gap-2">
      <button className={button} type="button" onClick={() => setReview('remove')}>Remove</button>
      {!archived && can_keep && <button className={primary} type="button" onClick={() => setReview('keep')}>Keep local copy</button>}
    </div>}
  </div>
}
