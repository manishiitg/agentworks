import { Folder } from 'lucide-react'
import { openCrewFilesFolder } from './MacSharedAgents'

export function TeamHubSidebar({
  projectId,
  sharedFolder,
  syncLine,
}: {
  projectId: string
  sharedFolder?: string
  syncLine?: string
}) {
  return (
    <div className="min-w-0 space-y-4">
      <section aria-label="Shared Team files" className="space-y-2 rounded-xl border border-border bg-card p-4">
        <div className="flex items-center gap-2">
          <h3 className="flex-1 text-sm font-semibold text-foreground">Shared Team files</h3>
          <button
            type="button"
            onClick={() => openCrewFilesFolder(projectId, sharedFolder || 'team')}
            className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2.5 py-1 text-[11px] text-foreground hover:bg-muted"
          >
            <Folder className="h-3 w-3 text-amber-500" aria-hidden="true" />
            Open in Files
          </button>
        </div>
        <p className="text-[11px] text-muted-foreground">
          <code>{sharedFolder || 'team/'}</code>
          {syncLine ? ` · ${syncLine}` : ''}
        </p>
      </section>
    </div>
  )
}
