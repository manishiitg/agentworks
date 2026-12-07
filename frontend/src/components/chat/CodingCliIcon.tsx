import { Terminal } from 'lucide-react'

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
