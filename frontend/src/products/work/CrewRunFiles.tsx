import { useEffect, useState } from 'react'
import { FileText } from 'lucide-react'
import { crewRunFilesApi, type CrewRunFileItem } from '../../api/crewRunFiles'
import { requestOpenProjectFile } from '../../utils/projectFileLinks'

/** A size people can read: 812 B, 3.4 KB, 1.2 MB. */
export function fileSizeLabel(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

/** Clickable list of files created by a run (#7648). Nothing shows when it made none or the list cannot be read. */
export function CrewRunFiles({
  workspacePath,
  runFolder,
  refreshKey,
  card = false,
}: {
  workspacePath: string
  runFolder: string
  refreshKey?: string | number
  /** Render as a standalone bordered card (used in the Live Run left rail). */
  card?: boolean
}) {
  const [files, setFiles] = useState<CrewRunFileItem[]>([])
  useEffect(() => {
    let current = true
    crewRunFilesApi.get(workspacePath, runFolder)
      .then(list => { if (current) setFiles(list) })
      .catch(() => { /* Cannot list the files: show nothing rather than guess. */ })
    return () => { current = false }
  }, [workspacePath, runFolder, refreshKey])
  if (!files.length) return null

  const rows = (
    <div className={card ? 'space-y-0.5 p-1.5' : 'space-y-0.5'}>
      {files.map(file => (
        <button
          key={file.path}
          type="button"
          onClick={() => requestOpenProjectFile({ path: file.path }, true)}
          title={file.path}
          className="flex w-full min-w-0 items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-muted/70"
        >
          <span className="flex min-w-0 items-center gap-1.5 font-medium text-primary">
            <FileText aria-hidden="true" className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">{file.name}</span>
          </span>
          <span className="shrink-0 tabular-nums text-[11px] text-muted-foreground">{fileSizeLabel(file.size)}</span>
        </button>
      ))}
    </div>
  )

  if (card) {
    return (
      <section aria-label="Files created" data-testid="run-files" className="overflow-hidden rounded-xl border border-border bg-card">
        <div className="flex items-center justify-between border-b border-border px-3.5 py-2.5 text-xs font-semibold">
          <span>Files created</span>
          <span className="font-normal tabular-nums text-muted-foreground">{files.length}</span>
        </div>
        {rows}
      </section>
    )
  }

  return (
    <div className="space-y-1 px-4 py-2" data-testid="run-files">
      <p className="text-xs font-semibold">Files this run made</p>
      {rows}
    </div>
  )
}
