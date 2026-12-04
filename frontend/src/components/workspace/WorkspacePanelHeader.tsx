import { WorkspaceContextButton } from './WorkspaceContextButton'
import { useWorkspacePanelHeaderSlots } from './WorkspacePanelHeaderSlots'

/** Page navigation stays inside the panel it controls, above its scroll area. */
export function WorkspacePanelHeader({ workspacePath, view, title, onBack, contextAllowed = true }: {
  workspacePath?: string | null
  view: string
  title: string
  onBack: () => void
  contextAllowed?: boolean
}) {
  const slots = useWorkspacePanelHeaderSlots()
  // The landing menu is already the navigation; it has no page actions or title bar.
  if (view === 'context') return null
  const pageTitle = title
  return <header data-testid="workspace-panel-header" aria-label="Panel navigation" className="flex min-h-10 shrink-0 items-center gap-1.5 bg-background px-2.5">
    <WorkspaceContextButton workspacePath={workspacePath} view={view} inContext={view === 'context'} contextAllowed={contextAllowed} onClick={onBack} />
    <div ref={slots?.setHeading} className="min-w-0 flex-1 [&>:not(:last-child)]:hidden">
      <h2 className="truncate text-sm font-semibold" title={pageTitle}>{pageTitle}</h2>
    </div>
    <div ref={slots?.setActions} data-testid="workspace-panel-actions" className="ml-auto flex shrink-0 items-center justify-end gap-1.5 empty:hidden" />
  </header>
}
