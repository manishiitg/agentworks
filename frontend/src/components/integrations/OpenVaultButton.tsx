import { ArrowUpRight } from 'lucide-react'
import { Button } from '../ui/Button'
import { useAuthStore } from '../../stores/useAuthStore'
import {
  gatewayBaseUrl,
  visibleProductSurfaceIDs,
} from '../../products/productSurfaceConfig'
import { openOrganizationVaultPanel } from '../../products/work/company/companyPageStore'

/** Same management admission for inline Vault and its route link. */
export function useCanManageVault() {
  const allowed = useAuthStore((state) => state.user?.allowed_products)
  const admin = useAuthStore(
    (state) =>
      state.user?.is_admin === true ||
      (state.isMultiUserModeChecked && !state.isMultiUserMode),
  )
  return admin && Boolean(gatewayBaseUrl()) && visibleProductSurfaceIDs(allowed).includes('mcp-gateway')
}

/** Open the matching Organization › Vault section instead of a separate Vault screen (#8752). */
export function OpenVaultButton({
  panel = 'secrets',
}: {
  panel?: 'secrets' | 'servers'
}) {
  if (!useCanManageVault()) return null
  return (
    <Button
      variant="ghost"
      size="sm"
      onClick={() => openOrganizationVaultPanel(panel)}
    >
      Open Vault
      <ArrowUpRight className="h-3.5 w-3.5" />
    </Button>
  )
}
