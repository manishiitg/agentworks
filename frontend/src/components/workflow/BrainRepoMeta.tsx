import { Database, Folder, Sparkles } from 'lucide-react'
import type { BrainRepoItem } from '../../services/knowledgebaseApi'
import { formatRelativeIso } from '../../utils/relativeTime'

export function formatBrainSyncLabel(item: Pick<BrainRepoItem, 'synced' | 'last_synced_at'>): string {
  if (!item.synced) return 'Pending sync'
  if (!item.last_synced_at) return 'Synced'
  const rel = formatRelativeIso(item.last_synced_at)
  return rel ? `Synced ${rel}` : 'Synced'
}

export function BrainRepoMeta({ item, showLocalPath = true }: { item: BrainRepoItem; showLocalPath?: boolean }) {
  const ftsDocs = item.fts_doc_count ?? 0
  const embedChunks = item.embedding_chunk_count ?? 0
  const embedLabel = embedChunks > 0
    ? `${item.embedding_model || 'active'} (${embedChunks} ${embedChunks === 1 ? 'chunk' : 'chunks'})`
    : item.embedding_configured
      ? `${item.embedding_model || 'configured'} (pending)`
      : 'off'

  return (
    <div className="space-y-1 pt-0.5 text-[11px] text-muted-foreground">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="inline-flex items-center gap-1" title="Full-text search index (SQLite FTS5)">
          <Database className="h-3 w-3 shrink-0" aria-hidden="true" />
          <span>FTS5: {item.synced ? `${ftsDocs} ${ftsDocs === 1 ? 'doc' : 'docs'}` : 'pending'}</span>
        </span>
        <span className="inline-flex items-center gap-1" title="Semantic vector embeddings index">
          <Sparkles className="h-3 w-3 shrink-0" aria-hidden="true" />
          <span>Embeddings: {embedLabel}</span>
        </span>
        {item.head_sha && (
          <span className="font-mono text-[10px]" title={`HEAD ${item.head_sha}`}>
            {item.head_sha.slice(0, 7)}
          </span>
        )}
      </div>
      {showLocalPath && item.local_path && (
        <div className="flex items-center gap-1 min-w-0" title={item.local_path}>
          <Folder className="h-3 w-3 shrink-0" aria-hidden="true" />
          <span className="truncate font-mono text-[10px]">{item.local_path}</span>
        </div>
      )}
    </div>
  )
}
