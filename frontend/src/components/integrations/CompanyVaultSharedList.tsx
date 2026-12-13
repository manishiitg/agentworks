import { useState } from 'react'
import { ChevronDown, ChevronRight, KeyRound } from 'lucide-react'
import type { CompanyVaultShared } from '../../api/companyApps'
import { CompanyAppIcon } from './CompanyAppIcon'

const FOLD_KEY = 'agentworks.company-vault-shared-folded'

/**
 * "From the company Vault" (owner, 9 Dec): the company Vault connections and keys shared with this person, by name only,
 * and whether this project uses each. Info only: it never adds to the "needs you" dot. Folding is kept on this device.
 */
export function CompanyVaultSharedList({ items, pending, onUse }: { items: CompanyVaultShared[]; pending: Record<string, string>; onUse: (item: CompanyVaultShared) => void }) {
  const [folded, setFolded] = useState(() => { try { return localStorage.getItem(FOLD_KEY) === '1' } catch { return false } })
  const toggle = () => {
    const next = !folded
    setFolded(next)
    try { if (next) localStorage.setItem(FOLD_KEY, '1'); else localStorage.removeItem(FOLD_KEY) } catch { /* private mode: not kept */ }
  }
  const online = items.length > 0 && items.every(item => item.state === 'automatic' || item.state === 'not_here') && items.some(item => item.state === 'not_here')
  const used = items.filter(item => item.state === 'used_here' || item.state === 'automatic').length
  const state = (item: CompanyVaultShared) => {
    if (pending[`vault:${item.kind}:${item.id}`]) return <span className="text-muted-foreground">Adding…</span>
    if (item.state === 'used_here') return <span className="text-success">Used here</span>
    if (item.state === 'automatic') return <span className="text-success">Used automatically</span>
    if (item.state === 'use_here') return <button type="button" className="font-medium text-primary" onClick={() => onUse(item)}>Use here</button>
    return <span className="text-muted-foreground" title="Online projects use their own Project vault">Not used here</span>
  }
  return <div className="mt-1.5 border-t border-border pt-1.5" aria-label="From the organization Vault" data-testid="company-vault-shared">
    <div className="flex items-center justify-between px-2 py-1 text-[11px] font-medium text-muted-foreground">
      <button type="button" aria-expanded={!folded} onClick={toggle} className="inline-flex items-center gap-1 hover:text-foreground">
        {folded ? <ChevronRight aria-hidden="true" className="h-3 w-3"/> : <ChevronDown aria-hidden="true" className="h-3 w-3"/>}From the organization Vault
      </button>
      {items.length > 0 && <span className="tabular-nums">{used}/{items.length} used here</span>}
    </div>
    {items.length === 0 ? <p className="px-2 pb-1 text-xs text-muted-foreground">Nothing from the organization Vault is shared with you yet. Admins share connections and keys with groups in Vault.</p>
      : folded ? <p className="px-2 pb-1 text-xs text-muted-foreground">{items.length} shared with you · {used} used here · <button type="button" className="font-medium text-primary" onClick={toggle}>Show</button></p>
      : <>
        <p className="px-2 pb-0.5 text-[11px] text-muted-foreground">Shared with you by your admin. Values stay in the Vault.</p>
        {items.map(item => <div key={`${item.kind}:${item.id}`} data-testid={`company-vault-shared-${item.id}`} className="flex items-center gap-2 rounded-md px-2 py-1.5 text-sm">
          <span aria-hidden="true" className="shrink-0">{item.kind === 'mcp' ? <CompanyAppIcon name={item.name} size="xs"/>
            : <span className="grid h-5 w-5 place-items-center rounded-lg bg-muted text-muted-foreground"><KeyRound className="h-3 w-3"/></span>}</span>
          <span className="min-w-0 flex-1">
            <span className={`block truncate ${item.kind === 'shared_secret' ? 'font-mono text-xs' : ''}`}>{item.name}</span>
            <span className="block truncate text-[11px] text-muted-foreground">{item.kind === 'mcp' ? 'connection' : 'key'} · {item.from.join(', ')}</span>
          </span>
          <span className="shrink-0 text-xs">{state(item)}</span>
        </div>)}
        {online && <p className="mx-2 mt-1 rounded-md border border-dashed border-primary/50 bg-primary/5 px-2 py-1.5 text-[11px]">Online projects use their own Project vault. Organization keys still apply automatically; for a group item, ask the project’s owner to add it to the Project vault.</p>}
      </>}
  </div>
}
