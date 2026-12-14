import { useState } from 'react'
import { ChevronRight, CodeXml, MessagesSquare, Puzzle, Search, type LucideIcon } from 'lucide-react'
import type { PluginCatalog, PluginRecord } from '../../api/skills'
import type { Skill } from '../../types/skills'

type Entry = { key: string; title: string; detail: string; icon: LucideIcon; open: () => void }

export function InstalledPlugins({ skills, packages, catalog, openSkill, openPackage, openCommand, pending }: {
  skills: Skill[]
  packages: PluginRecord[]
  catalog?: PluginCatalog
  openSkill: (name: string) => void
  openPackage: (id: string) => void
  openCommand: (name: string) => void
  pending: boolean
}) {
  const [query, setQuery] = useState('')
  const entries: Entry[] = []
  for (const { current, scope, hidden, share_state, archived } of packages) {
    const count = current.skills.length
    const status = archived ? 'Local copy · Off' : share_state === 'withdrawn' ? 'No longer shared · Off' :
      share_state === 'unverified' ? 'Check access' : share_state === 'update' ? 'Review update' : ''
    const source = current.source.startsWith('company-plugin:') ? 'Organization' : current.source === 'zip' ? 'ZIP' : current.source.startsWith('native:') ? 'Local' : 'GitHub'
    entries.push({
      key: (scope ?? 'project') + ':' + current.id, title: current.name, icon: Puzzle,
      detail: [status, count + (count === 1 ? ' skill' : ' skills'), source, current.version, hidden ? 'Hidden here' : scope === 'personal' ? 'For me' : 'This project only'].filter(Boolean).join(' · '),
      open: () => openPackage(current.id),
    })
  }
  for (const skill of skills) {
    const source = skill.brain_source ? 'Organization' : skill.everywhere ? 'All computers' : skill.source || 'Project skill'
    entries.push({
      key: 'skill:' + skill.folder_name, title: '/' + skill.frontmatter.name, icon: CodeXml,
      detail: [source, skill.brain_edited && 'Edited locally', skill.validation_error || skill.frontmatter.description].filter(Boolean).join(' · '),
      open: () => openSkill(skill.folder_name),
    })
  }
  for (const plugin of catalog?.plugins ?? []) {
    if (!plugin.installed) continue
    entries.push({
      key: plugin.id, title: '/' + plugin.command, icon: MessagesSquare,
      detail: 'Built in · ' + plugin.description, open: () => openCommand(plugin.command),
    })
  }
  const searchable = entries.length > 7
  const term = searchable ? query.trim().toLowerCase() : ''
  const visible = term ? entries.filter(item => (item.title + ' ' + item.detail).toLowerCase().includes(term)) : entries
  return <section aria-label="Installed plugins">
    {searchable && <label className="mb-3 flex items-center gap-2 rounded-md border border-border px-2 text-muted-foreground focus-within:border-primary">
      <Search size={14} />
      <input type="search" aria-label="Search installed plugins" placeholder="Search installed plugins" value={query}
        onChange={e => setQuery(e.target.value)} className="min-w-0 flex-1 bg-transparent py-2 text-sm text-foreground outline-none" />
    </label>}
    <h3 className="mb-1 text-xs font-medium text-muted-foreground">Installed · {entries.length}</h3>
    <div className="divide-y divide-border border-y border-border">
      {visible.map(({ key, title, detail, icon: Icon, open }) => (
        <button key={key} type="button" onClick={open} className="flex w-full items-center gap-3 px-1 py-3 text-left hover:bg-muted focus-visible:bg-muted">
          <span className="grid h-8 w-8 shrink-0 place-items-center rounded-lg bg-primary/10 text-primary"><Icon size={16} /></span>
          <span className="min-w-0 flex-1">
            <span className="block break-words text-sm font-medium">{title}</span>
            <span className="block truncate text-xs text-muted-foreground" title={detail}>{detail}</span>
          </span>
          <ChevronRight size={15} className="shrink-0 text-muted-foreground" />
        </button>
      ))}
      {!visible.length && !pending && <p className="py-4 text-sm text-muted-foreground">{term ? 'No matching plugins.' : 'Ask your agent to find a plugin or paste a GitHub link in chat.'}</p>}
    </div>
  </section>
}
