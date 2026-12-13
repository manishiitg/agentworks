import { useState } from 'react'
import { refreshPlugins, useDefaultPlugins } from '../../commands/defaultPlugins'

export function DefaultPluginsPanel({ workspacePath, command }: { workspacePath: string; command?: string }) {
  const { catalog, saving, error } = useDefaultPlugins(workspacePath)
  const [confirm, setConfirm] = useState('')
  const button = 'rounded-md border border-border px-2 py-1 text-xs hover:bg-muted disabled:opacity-50'
  return <section className="space-y-3 p-3 text-sm" aria-label="Built-in commands">
    <p className="text-xs text-muted-foreground">Included with AgentWorks. Changes apply to everyone in this project. Existing chats stay intact.</p>
    {error && <div role="alert">{error} <button type="button" className={button} onClick={() => void refreshPlugins(workspacePath)}>Retry</button></div>}
    {!catalog && !error && <p>Loading plugins…</p>}
    {catalog?.plugins.filter(p => !command || p.command === command).map(plugin => {
      const change = () => {
        setConfirm('')
        void refreshPlugins(workspacePath, { id: plugin.id, installed: !plugin.installed })
      }
      return <div className="flex flex-wrap items-center gap-2 border-t border-border pt-3" key={plugin.id}>
        <div className="min-w-40 flex-1">
          <strong>/{plugin.command}</strong> · {plugin.installed ? 'Installed' : 'Removed'}
          <p className="text-xs text-muted-foreground">{plugin.description}</p>
        </div>
        {catalog.can_manage && (confirm === plugin.id && plugin.installed
          ? <div className="flex flex-wrap items-center gap-2 text-xs">
              Remove /{plugin.command} for everyone in this project?
              <button type="button" className={button} onClick={() => setConfirm('')}>Cancel</button>
              <button type="button" className={button} disabled={saving} onClick={change}>Remove command</button>
            </div>
          : <button type="button" className={button} disabled={saving} onClick={plugin.installed ? () => setConfirm(plugin.id) : change}>
              {plugin.installed ? 'Remove…' : 'Restore'}
            </button>)}
      </div>
    })}
    {catalog && !catalog.can_manage && <p>Ask a project owner to change these plugins.</p>}
    <p className="text-xs text-muted-foreground">Help, sessions and permissions are always available.</p>
  </section>
}
