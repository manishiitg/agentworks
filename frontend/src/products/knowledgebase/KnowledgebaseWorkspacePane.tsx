import { useState, type ReactNode } from 'react'
import { FileWorkspacePane } from '../../components/FileWorkspacePane'
import { TooltipProvider } from '../../components/ui/tooltip'
import { SettingsCardLayout } from '../../components/ui/SettingsCard'
import { WorkspacePageContent } from '../../components/workspace/WorkspacePageContent'
import { KnowledgebaseAccessPromptBar } from './KnowledgebaseAccessPanel'
import { KnowledgebaseSecrets } from './KnowledgebaseSecrets'
import { useKnowledgebaseFiles } from './useKnowledgebaseFiles'
import { ArrowRight, BookOpen, FileText, Plug, ShieldCheck, Users } from 'lucide-react'

export type KnowledgebaseView = 'library' | 'access' | 'models' | 'secrets' | 'backup' | 'crew'

function KnowledgebaseFiles({ embedded = false, folder, onFolder, onGitAsk, onConnect, onRefresh, onUseCrew, revision, active }: { embedded?: boolean; onUseCrew?: () => void; folder: string; onGitAsk?: (message: string) => void | Promise<unknown>; onConnect?: () => void; onRefresh?: () => void; active: boolean; onFolder: (path: string) => void; revision: number }) {
  const source = useKnowledgebaseFiles(revision, active, onFolder, folder)
  const [showAccessPrompts, setShowAccessPrompts] = useState(false)
  // Git backup runs with plain git in Brain's folder, from the Brain chat (PLAT-633), not a panel here.
  return <TooltipProvider><div className="flex h-full min-h-0 flex-col">
    {showAccessPrompts && <KnowledgebaseAccessPromptBar folder={folder} onClose={() => setShowAccessPrompts(false)} />}
    <div className="min-h-0 flex-1"><FileWorkspacePane title={embedded ? 'Library' : 'Brain'} source={onRefresh ? { ...source, refresh: onRefresh } : source} testId="knowledgebase-files" onAsk={onGitAsk} hideAddToChat hideRootActions
      treeHeader={<p className="text-xs text-muted-foreground">Knowledge your agents can reuse.</p>}
      emptyState={<div className="flex min-h-64 flex-col items-center justify-center gap-3 px-5 py-10 text-center sm:py-14">
        <BookOpen className="h-8 w-8 text-muted-foreground" aria-hidden="true" />
        <h2 className="text-base font-semibold">{onConnect ? 'Knowledge your agents can share' : 'No knowledge available yet'}</h2>
        <p className="max-w-md text-sm leading-6 text-muted-foreground">{onConnect ? 'Save notes and instructions once. Your connected AI tools can add to them and reuse them in later work.' : 'Files and folders shared with you appear here.'}</p>
        {onConnect && <>
          <ol aria-label="How Brain works" className="my-3 flex w-full max-w-lg flex-col items-center justify-center gap-3 text-xs text-muted-foreground sm:flex-row sm:gap-4">
            <li className="flex items-center gap-2"><Plug className="h-4 w-4 shrink-0" aria-hidden="true" /><span>Connect Claude, ChatGPT or Grok</span></li>
            <li className="flex items-center gap-2"><ArrowRight className="mr-2 hidden h-3 w-3 shrink-0 sm:block" aria-hidden="true" /><FileText className="h-4 w-4 shrink-0" aria-hidden="true" /><span>Save useful knowledge</span></li>
            <li className="flex items-center gap-2"><ArrowRight className="mr-2 hidden h-3 w-3 shrink-0 sm:block" aria-hidden="true" /><BookOpen className="h-4 w-4 shrink-0" aria-hidden="true" /><span>Reuse across agents</span></li>
          </ol>
          <div className="flex flex-wrap justify-center gap-2"><button type="button" onClick={onUseCrew ?? onConnect} className="inline-flex min-h-9 items-center gap-2 rounded-md bg-foreground px-3 py-2 text-xs font-medium text-background focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">{onUseCrew ? <Users className="h-3.5 w-3.5" aria-hidden="true" /> : <Plug className="h-3.5 w-3.5" aria-hidden="true" />}{onUseCrew ? 'Use in a project' : 'Connect Claude, ChatGPT or Grok'}</button>{onUseCrew && <button type="button" onClick={onConnect} className="min-h-9 rounded-md border border-border px-3 py-2 text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">Connect an AI app</button>}</div>
          <p className="mt-1 text-xs text-muted-foreground">Folder access is managed through your agent in chat, MCP, or CLI.</p>
        </>}
      </div>}
      headerAction={<button type="button" onClick={() => setShowAccessPrompts(v => !v)} aria-expanded={showAccessPrompts} className="inline-flex items-center gap-1.5 rounded-md border border-border px-2.5 py-1.5 text-xs hover:bg-muted"><ShieldCheck className="h-3.5 w-3.5" aria-hidden="true" />Access prompt</button>} /></div>
  </div></TooltipProvider>
}

export function KnowledgebaseWorkspacePane({ embedded = false, view, folder, onFolder, revision, modelSettings, onGitAsk, onConnect, onRefresh, onUseCrew, backup, crew }: { embedded?: boolean; onUseCrew?: () => void; crew?: ReactNode; onPrepared?: () => void; isAdmin?: boolean; onGitAsk?: (message: string) => void | Promise<unknown>; onConnect?: () => void; onRefresh?: () => void; onOpenAccess?: () => void; backup?: ReactNode; view: KnowledgebaseView; folder: string; onFolder: (path: string) => void; onAsk?: () => void; revision: number; modelSettings?: ReactNode }) {
  return <div className="flex h-full min-h-0 flex-col">
    <div className="min-h-0 flex-1" hidden={view !== 'library' && view !== 'access'}><KnowledgebaseFiles embedded={embedded} folder={folder} active={view === 'library' || view === 'access'} onFolder={onFolder} onGitAsk={onGitAsk} onConnect={onConnect} onRefresh={onRefresh} onUseCrew={onUseCrew} revision={revision} /></div>
    {/* Brain's own secrets, not Vault's platform secrets; backup names one with pat_secret. */}
    {view === 'crew' && <div className="min-h-0 flex-1 overflow-y-auto">{crew}</div>}
    {view === 'backup' && <div className="min-h-0 flex-1 overflow-y-auto">{backup}</div>}
    {view === 'secrets' && <div className="min-h-0 flex-1 overflow-y-auto"><KnowledgebaseSecrets /></div>}
    {view === 'models' && <WorkspacePageContent className="min-h-0 flex-1 space-y-4 overflow-y-auto"><SettingsCardLayout unboxed>{modelSettings}</SettingsCardLayout></WorkspacePageContent>}
  </div>
}
