import { ArrowLeft, Check, ChevronRight, Plug, Sparkles } from 'lucide-react'

/** Personal AI apps that add AgentWorks as a hosted connector: one entry per account (owner, 16 Dec, #8639). */
export type HostedAiApp = 'claude' | 'chatgpt' | 'grok'
export type AiApp = HostedAiApp | 'other'
/** Coding apps on the person's computer; shown together under Other, never as separate picker entries. */
export type CodingAiApp = 'claude-code' | 'codex' | 'cursor' | 'muse'

export type AiAppChoice<ID extends string> = { id: ID; name: string; icon?: string; description: string }

export const AI_APPS: AiAppChoice<AiApp>[] = [
  { id: 'claude', name: 'Claude', icon: '/provider-icons/claude.ico', description: 'Web, phone, Cowork and Duet' },
  { id: 'chatgpt', name: 'ChatGPT', icon: '/provider-icons/codex.png', description: 'ChatGPT and dots' },
  { id: 'grok', name: 'Grok', description: 'Grok and Grok Bot' },
  { id: 'other', name: 'Other app', description: 'Claude Code, Codex, Cursor, Muse and other MCP apps' },
]

export const CODING_APPS: AiAppChoice<CodingAiApp>[] = [
  { id: 'claude-code', name: 'Claude Code', icon: '/provider-icons/claude.ico', description: 'In your terminal' },
  { id: 'codex', name: 'Codex', icon: '/provider-icons/codex.png', description: 'Desktop app or terminal' },
  { id: 'cursor', name: 'Cursor', icon: '/provider-icons/cursor.svg', description: 'In your editor' },
  { id: 'muse', name: 'Muse Code', icon: '/provider-icons/muse.ico', description: 'In your terminal' },
]

export function isHostedAiApp(app: string | null): app is HostedAiApp {
  return app === 'claude' || app === 'chatgpt' || app === 'grok'
}

/** The one app chooser: Claude, ChatGPT, Grok or Other. Callers with their own extra apps append them. */
export function AiAppPicker<Extra extends string = never>({ value, onChange, localOnly = false, additionalApps = [], showHeading = true }: { additionalApps?: readonly AiAppChoice<Extra>[]; showHeading?: boolean; value: AiApp | NoInfer<Extra> | null; onChange: (app: AiApp | NoInfer<Extra> | null) => void; localOnly?: boolean }) {
  const apps: AiAppChoice<AiApp | Extra>[] = [...AI_APPS, ...additionalApps]
  const selected = apps.find(app => app.id === value)
  if (selected) return <section aria-label="Choose your AI app" className="space-y-3">
    <button type="button" onClick={() => onChange(null)} className="inline-flex min-h-8 items-center gap-2 rounded-md text-sm text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><ArrowLeft className="h-4 w-4" aria-hidden="true" />Back to all apps</button>
    <div className="flex min-w-0 items-center gap-3 rounded-lg border border-border p-3">
      {selected.icon ? <img src={selected.icon} alt="" className="h-7 w-7 shrink-0 object-contain" /> : <Plug className="h-6 w-6 shrink-0 text-muted-foreground" aria-hidden="true" />}
      <div className="min-w-0 flex-1"><h2 className="text-sm font-medium">{selected.name}</h2><p className="text-xs text-muted-foreground">{selected.description}</p></div>
    </div>
  </section>
  return <section className="space-y-3" aria-label="Choose your AI app">
    {showHeading && <div><h2 className="text-base font-semibold">Which AI app do you use?</h2><p className="mt-1 text-sm text-muted-foreground">Choose an app to see its setup steps.</p></div>}
    <div className="workspace-choice-grid grid gap-2">
      {apps.map(app => <button key={app.id} type="button" aria-label={app.name} aria-pressed={value === app.id} onClick={() => onChange(app.id)} className={`flex min-w-0 items-center gap-3 rounded-lg border p-3 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${value === app.id ? 'border-primary bg-primary/5' : 'border-border hover:bg-muted/40'}`}>
        <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-lg bg-muted">{app.icon ? <img src={app.icon} alt="" className="h-6 w-6 object-contain" /> : app.id === 'grok' ? <Sparkles className="h-5 w-5" aria-hidden="true" /> : <Plug className="h-5 w-5 text-muted-foreground" aria-hidden="true" />}</span>
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]"><span className="block text-sm font-medium">{app.name}</span><span className="block text-xs text-muted-foreground">{app.description}</span></span>
        {value === app.id ? <Check className="h-4 w-4 shrink-0 text-primary" aria-hidden="true" /> : <ChevronRight className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />}
      </button>)}
    </div>
    {localOnly && <p className="text-xs text-muted-foreground">Claude, ChatGPT and Grok need a hosted AgentWorks connection. This copy runs only on your computer.</p>}
  </section>
}
