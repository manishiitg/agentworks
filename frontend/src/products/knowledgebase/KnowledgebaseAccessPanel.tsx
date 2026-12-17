import { type KnowledgeAccess } from '../../services/knowledgebaseApi'
import { ShieldCheck, CornerUpLeft, UsersRound } from 'lucide-react'
import { WorkspacePageContent } from '../../components/workspace/WorkspacePageContent'

const roleLabel = (role?: string) => ({ reader: 'Can open', editor: 'Can edit', owner: 'Owner' } as Record<string, string>)[role || ''] || role || 'No folder access'

/**
 * Read-only view of Brain folder access (owner, 17 Dec 2026): people and admins inspect who has
 * access to which folders here; changes are made through agents (chat, MCP `brain_access`, or CLI `agentworks brain access`).
 */
export function KnowledgebaseAccessPanel({ access, onFolder }: { access: KnowledgeAccess; onPrepared?: () => void; isAdmin?: boolean; onFolder: (path: string) => void }) {
  const names = new Map((access.identities || []).map(identity => [identity.id, identity.name]))
  const canSeeList = access.effective_role === 'owner'
  const activeServices = (access.identities || []).filter(item => item.type === 'service' && !item.disabled)

  return <WorkspacePageContent as="section" className="max-w-4xl space-y-5" data-testid="knowledgebase-access-readonly">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div className="flex items-center gap-2">
        <ShieldCheck className="h-4 w-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <p className="break-all text-sm font-medium">{access.folder_path || 'Organization · all Brain folders'}</p>
      </div>
      <p className="rounded-full bg-muted px-2.5 py-1 text-xs text-muted-foreground">
        Your access: <strong className="text-foreground">{roleLabel(access.effective_role)}</strong>
      </p>
    </div>

    <div className="flex flex-wrap items-center justify-between gap-3">
      <h2 className="flex items-center gap-2 text-sm font-semibold">
        <UsersRound className="h-4 w-4 text-muted-foreground" aria-hidden="true" />
        Who has access
      </h2>
      <span className="text-xs text-muted-foreground">Read-only view</span>
    </div>

    {!access.grants?.length ? (
      <div className="rounded-lg border border-border p-5">
        <p className="text-sm text-muted-foreground">
          {canSeeList ? 'No shared access is listed for this folder.' : 'Only folder owners and administrators can view the full access list.'}
        </p>
      </div>
    ) : (
      <div className="overflow-x-auto rounded-xl border border-border">
        <table className="w-full text-left text-sm">
          <thead className="bg-muted/40 text-xs text-muted-foreground">
            <tr>
              <th className="p-3 font-medium">Person or service account</th>
              <th className="p-3 font-medium">Access</th>
              <th className="p-3 font-medium">Shared from</th>
            </tr>
          </thead>
          <tbody>
            {access.grants.map(grant => (
              <tr key={`${grant.folder_path}:${grant.identity_id}`} className="border-t border-border">
                <td className="p-3">
                  <span title={grant.identity_id}>{names.get(grant.identity_id) || grant.identity_id}</span>
                </td>
                <td className="p-3">{roleLabel(grant.role)}</td>
                <td className="p-3">
                  <button type="button" onClick={() => onFolder(grant.folder_path)} className="break-all text-primary hover:underline">
                    {grant.folder_path || 'Organization · all Brain folders'}
                  </button>
                  {grant.inherited && (
                    <span className="mt-1 flex items-center gap-1 text-xs text-muted-foreground">
                      <CornerUpLeft className="h-3 w-3" aria-hidden="true" />
                      From a parent folder
                    </span>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    )}

    {activeServices.length > 0 && (
      <div className="space-y-2 rounded-lg border border-border p-4 text-xs">
        <h3 className="font-medium text-foreground">Active service accounts</h3>
        <ul className="space-y-1 text-muted-foreground">
          {activeServices.map(item => (
            <li key={item.id} title={item.id}>{item.name}</li>
          ))}
        </ul>
      </div>
    )}

    <div className="rounded-lg border border-border/70 bg-muted/30 px-4 py-3 text-xs leading-5 text-muted-foreground">
      Folder access is configured by administrators through your agent in chat, MCP (<code className="rounded bg-muted px-1 py-0.5 text-[11px] text-foreground">brain_access</code>), or CLI (<code className="rounded bg-muted px-1 py-0.5 text-[11px] text-foreground">agentworks brain access</code>).
    </div>

    <details className="text-xs leading-5 text-muted-foreground">
      <summary className="w-fit cursor-pointer font-medium">About folder permissions</summary>
      <div className="mt-2 space-y-2">
        <p><strong>Can open:</strong> read files. <strong>Can edit:</strong> save content and back it up through MCP. <strong>Owner:</strong> also manage folder access.</p>
        <p>Access applies to nested folders. Access inherited from a parent is changed at that parent folder.</p>
      </div>
    </details>
  </WorkspacePageContent>
}
