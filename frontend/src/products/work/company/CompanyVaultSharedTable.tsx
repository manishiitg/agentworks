import { useEffect, useState } from 'react'
import { companyAppsApi, type AdminVaultShared } from '../../../api/companyApps'
import { errorText } from './signInApps'

/**
 * "Shared from the company Vault" on Company › Apps (owner, 9 Dec): each company Vault connection and key, the groups
 * that get it and how many people, so an admin can check what people see. Read from the Vault's own sharing; names only.
 */
export function CompanyVaultSharedTable() {
  const [items, setItems] = useState<AdminVaultShared[] | null>(null)
  const [error, setError] = useState('')
  useEffect(() => {
    let alive = true
    companyAppsApi.vaultShared()
      .then(result => { if (alive) setItems(result.available ? result.items : null) })
      .catch(cause => { if (alive) setError(errorText(cause, 'Could not read the organization Vault.')) })
    return () => { alive = false }
  }, [])
  if (error) return <p role="alert" className="mt-6 text-xs text-destructive">{error}</p>
  if (!items) return null
  return <div className="mt-6 rounded-lg border border-border bg-card p-3" aria-label="Shared from the organization Vault">
    <p className="text-sm font-semibold">Shared from the organization Vault</p>
    <p className="mb-2 mt-0.5 text-xs text-muted-foreground">What people see under “From the organization Vault” in their projects. Change who gets what in Vault › Groups.</p>
    {items.length === 0 ? <p className="text-xs text-muted-foreground">Nothing in the organization Vault is shared with a group yet.</p>
      : <table className="w-full text-xs">
        <thead><tr className="border-b border-border text-left text-[11px] text-muted-foreground"><th className="py-1.5 pr-2 font-medium">Item</th><th className="py-1.5 pr-2 font-medium">Kind</th><th className="py-1.5 pr-2 font-medium">Shared with</th><th className="py-1.5 font-medium">People</th></tr></thead>
        <tbody>{items.map(item => <tr key={`${item.kind}:${item.id}`} data-testid={`company-vault-shared-admin-${item.id}`} className="border-b border-border last:border-0">
          <td className={`py-1.5 pr-2 ${item.kind === 'shared_secret' ? 'font-mono' : ''}`}>{item.name}</td>
          <td className="py-1.5 pr-2 text-muted-foreground">{item.kind === 'mcp' ? 'connection' : 'key'}</td>
          <td className="py-1.5 pr-2">{item.everyone ? <span className="rounded-full bg-muted px-2 py-0.5 text-[11px] text-muted-foreground">Everyone · organization key</span> : item.groups.join(', ')}</td>
          <td className="py-1.5 tabular-nums">{item.everyone ? 'all' : item.people}</td>
        </tr>)}</tbody>
      </table>}
  </div>
}
