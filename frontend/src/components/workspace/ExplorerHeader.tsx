import type { ReactNode } from 'react'
import { WorkspaceViewHeader } from '../workflow/WorkspaceViewHeader'
import { useWorkspacePanelHeaderSlots } from './WorkspacePanelHeaderSlots'

/** The EXPLORER title and the folder row that carries the toolbar icons. */
export function ExplorerHeader({ title, titleAction, toolbar, leading }: {
  title: string
  /** Right of the EXPLORER title. */
  titleAction?: ReactNode
  toolbar: ReactNode
  /** Left of the folder name (select-all in selection mode). */
  leading?: ReactNode
}) {
  const slots = useWorkspacePanelHeaderSlots()
  if (slots?.heading && slots.actions) return <WorkspaceViewHeader title="Files" subtitle={title} actions={<>{leading}{titleAction}{toolbar}</>} />
  return (
    <div className="flex h-9 shrink-0 items-center gap-1 px-2.5">
      {leading}
      <span className="min-w-0 flex-1 truncate text-xs font-medium text-muted-foreground" title={title}>{title}</span>
      <div className="flex shrink-0 items-center gap-0.5">{titleAction}{toolbar}</div>
    </div>
  )
}
