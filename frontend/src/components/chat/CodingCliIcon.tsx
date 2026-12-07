import { Globe, Laptop, Monitor, Terminal } from 'lucide-react'

const programs: Record<string, { name: string; icon: string }> = {
  claude: { name: 'Claude Code', icon: 'claude.ico' },
  codex: { name: 'Codex', icon: 'codex.png' },
  cursor: { name: 'Cursor', icon: 'cursor.svg' },
  pi: { name: 'Pi', icon: 'pi.svg' },
  muse: { name: 'Muse', icon: 'muse.ico' },
  agy: { name: 'Antigravity', icon: 'antigravity.svg' },
}

const programKey = (provider: string) => provider.trim().toLowerCase().replace(/\s+/g, '-').replace(/-cli$/, '').replace(/^claude-code$/, 'claude').replace(/^antigravity$/, 'agy')

/** The coding program's plain name ("Claude Code"), for tooltips. */
export function codingCliName(provider?: string) {
  return provider ? programs[programKey(provider)]?.name || provider : ''
}

/** The server-resolved coding program, using the same logos in menus and Team rows. */
export function CodingCliIcon({ provider, label, className = 'inline-flex shrink-0 items-center' }: { provider?: string; label?: string; className?: string }) {
  if (!provider) return null
  const program = programs[programKey(provider)]
  const name = label || program?.name || provider
  return <span role="img" title={name} aria-label={name} className={className}>
    {program ? <img src={`/provider-icons/${program.icon}`} alt="" className="h-3.5 w-3.5 object-contain" /> : <Terminal aria-hidden="true" className="h-3.5 w-3.5" />}
  </span>
}

/** One logo per program for a person's Company line; the server names Mac app use "<Program> (Mac app)". */
export function CodingCliIcons({ names }: { names: string[] }) {
  const byProgram = new Map<string, string[]>()
  for (const name of names) {
    const program = name.replace(/\s*\(Mac app\)$/, '')
    byProgram.set(program, [...(byProgram.get(program) || []), name])
  }
  return <span className="inline-flex shrink-0 items-center gap-1">
    {[...byProgram].map(([program, all]) => <CodingCliIcon key={program} provider={program} label={all.join(', ')} />)}
  </span>
}

/** Where a person uses AgentWorks, as the server names it: "Mac app", "Windows app", "Linux app", "Desktop app", "Website". */
export function UsedAppChips({ apps, open }: { apps?: string[]; open?: string }) {
  if (!apps?.length) return null
  return <span className="inline-flex shrink-0 items-center gap-1">
    {apps.map(app => {
      const Icon = app === 'Website' ? Globe : app === 'Mac app' ? Laptop : Monitor
      const name = app === open ? `${app} · open now` : app
      return <span key={app} role="img" title={name} aria-label={name} className="inline-flex items-center"><Icon aria-hidden="true" className={`h-3.5 w-3.5 ${app === open ? 'text-emerald-600 dark:text-emerald-400' : ''}`} /></span>
    })}
  </span>
}
