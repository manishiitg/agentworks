import { CirclePlay, LayoutGrid, type LucideIcon } from 'lucide-react'
import type { ReportDocument } from '../workflow/reportDocuments'
import { reportDocumentLabel } from '../workflow/reportDocumentLabels'
import { DashboardCreateDraftButton, type DashboardChatTarget } from '../workflow/DashboardEmptyState'
import { WorkspaceContextRow } from './WorkspaceContextCard'
import { WorkspaceCompactGroup } from './WorkspaceCompactGroup'

/** Dashboards and motion dashboards share one compact entry; Artifacts have their own page. */
export function WorkspaceDashboardMenu({ documents, onSelect, createTarget }: {
  documents: readonly ReportDocument[]
  onSelect: (path?: string) => void
  createTarget?: DashboardChatTarget
}) {
  const groups: { title: string; label: string; rows: readonly ReportDocument[]; icon: LucideIcon }[] = [
    { title: 'Apps', label: 'Project apps', rows: documents.filter(document => !document.motion), icon: LayoutGrid },
    { title: 'Apps with playback', label: 'Apps with playback', rows: documents.filter(document => document.motion), icon: CirclePlay },
  ]
  return <WorkspaceCompactGroup title="Apps" icon={LayoutGrid} detail={documents.length}>
    {groups.filter(group => group.rows.length).map(group => <div key={group.label} role="group" aria-label={group.label} className="space-y-0.5">
      <h3 className="px-1 pb-1 pt-2 text-[10px] font-medium text-muted-foreground">{group.title}</h3>
      {group.rows.map(document => <WorkspaceContextRow key={document.path} icon={group.icon} hint={document.title} onClick={() => onSelect(document.path)}>{reportDocumentLabel(document, documents)}</WorkspaceContextRow>)}
    </div>)}
    {!documents.length && <WorkspaceContextRow icon={LayoutGrid} onClick={() => onSelect()}>Open apps</WorkspaceContextRow>}
    {createTarget && <div role="group" aria-label="Create an app or Artifact" className="flex items-center gap-1 px-1 pt-2">
      <DashboardCreateDraftButton target={createTarget} compact/>
      <DashboardCreateDraftButton target={createTarget} kind="motion" compact/>
      <DashboardCreateDraftButton target={createTarget} kind="artifact" compact/>
    </div>}
  </WorkspaceCompactGroup>
}
