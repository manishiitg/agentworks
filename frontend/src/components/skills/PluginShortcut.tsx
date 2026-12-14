import { useState } from 'react'
import type { PluginShortcut as Shortcut } from '../../api/skills'

export function PluginShortcut({ prefix = '/', name, project, row, selected, open, onOpen, choose, refresh, saving }: {
  prefix?: '/' | '$'
  name: string
  project?: string
  row: Shortcut
  selected?: string
  open: boolean
  onOpen: () => void
  choose: (id: string, remember: boolean) => void
  refresh: () => void
  saving?: boolean
}) {
  const [remember, setRemember] = useState(false)
  const messageOnly = prefix === '$' && row.saved && row.selected === 'agentworks.' + name
  const picked = row.choices.find(choice => choice.id === selected)
  return <div className="mx-3 my-1 space-y-1 rounded-lg border bg-background p-2 text-xs">
    {open && <>
      <strong>Choose a plugin for {prefix}{name}</strong>
      {row.saved && !row.selected && <p role="status">Your default is no longer available. Choose another plugin or ask the project owner to restore it.</p>}
      <div className="max-h-48 overflow-auto">
        {row.choices.map(choice => <button type="button" disabled={saving} key={choice.id}
          className="block w-full break-words rounded p-2 text-left hover:bg-muted"
          onClick={() => { choose(choice.id, !messageOnly && remember); setRemember(false) }}>
          <strong>{choice.name}{choice.id === row.selected ? ' · Default' : ''}</strong>
          <span className="block text-muted-foreground">{choice.description}</span>
        </button>)}
        {!row.choices.length && <p>No plugin offers {prefix}{name} here. <button type="button" className="underline" onClick={refresh}>Check again</button></p>}
      </div>
      {!messageOnly && !!row.choices.length && <label className="flex items-center gap-2"><input type="checkbox" checked={remember} disabled={saving} onChange={event => setRemember(event.target.checked)} />
        {row.saved ? 'Replace my default' : 'Remember my choice'} for {project || 'this project'} only
      </label>}
    </>}
    <div className="flex flex-wrap items-center gap-2">
      {picked && <button type="button" className="break-words rounded bg-muted px-2 py-1" onClick={onOpen} disabled={saving}>{prefix}{name} · {picked.name} ▾</button>}
      <span role="status">{saving ? 'Saving…' : open ? 'Draft not sent' : selected === row.selected ? 'Default in ' + (project || 'this project') : 'This message only'}</span>
      {!messageOnly && row.saved && <button type="button" className="ml-auto underline" disabled={saving} onClick={() => choose('', true)}>Forget default</button>}
    </div>
  </div>
}
