import { useAuthStore } from '../../stores/useAuthStore'
import { Button } from '../ui/Button'
import { useVaultSetupDraft } from './useVaultSetupDraft'

/** Existing company OAuth setup stays administrator-only beside its provider. */
export function CompanySignInSetup({ provider, tabId, embedded = false }: { provider: 'Google' | 'GitHub'; tabId?: string; embedded?: boolean }) {
 const admin = useAuthStore(state => state.user?.is_admin === true)
 const multiUser = useAuthStore(state => state.isMultiUserMode)
 const setup = useVaultSetupDraft(tabId)
 if (!admin) return null
 const title = multiUser ? 'Organization sign-in setup' : `${provider} sign-in setup`
 const description = multiUser ? `Set up the organization app people use to connect ${provider}.` : `Set up the ${provider} app used to connect accounts on this device.`
 const openSetup = () => void setup.open(`Help me configure the ${multiUser ? 'company ' : ''}${provider} OAuth sign-in app. Inspect the existing setup, ask for required details and store secrets securely. Never repeat secret values. Preserve existing accounts and grants.`)
 if (embedded) {
  return <div className="rounded-lg border border-border/75 bg-muted/35 p-3">
   <div className="flex flex-wrap items-center justify-between gap-2">
    <div className="min-w-0 flex-1">
     <p className="text-xs font-medium text-foreground">{title}</p>
     <p className="mt-0.5 text-xs text-muted-foreground">{description}</p>
    </div>
    <Button size="sm" variant="outline" onClick={openSetup}>Configure in chat</Button>
   </div>
   {setup.error && <p role="alert" className="mt-2 text-xs text-destructive">{setup.error}</p>}
  </div>
 }
 return <details className="rounded-lg border border-border p-3"><summary className="cursor-pointer font-medium">{title}</summary><p className="mt-2 text-xs text-muted-foreground">{description}</p>{setup.error && <p role="alert" className="text-xs text-destructive">{setup.error}</p>}<Button size="sm" variant="outline" className="mt-3" onClick={openSetup}>Configure in chat</Button></details>
}
