import { Plus } from 'lucide-react'
import { useAuthStore } from '../../stores/useAuthStore'
import { useProductSurfaceStore } from '../../stores/useProductSurfaceStore'
import { openQuickNavigation, quickNavigationItems } from '../../utils/quickNavigation'
import { TID } from '../../testids'

/** Open the existing project form through the shared, permission-checked action. */
export function NewProjectMenu({ label = 'New' }: { label?: string } = {}) {
  const user = useAuthStore(state => state.user)
  const multiUser = useAuthStore(state => state.isMultiUserMode)
  const product = useProductSurfaceStore(state => state.productSurface)
  const createItem = quickNavigationItems(user, product, multiUser).find(item => item.action === 'create' && item.surface === 'work')
  if (!createItem) return null
  return <button data-testid={TID.SIDEBAR_NEW_PROJECT} data-theme-row="navigation" type="button" aria-label="New project" title="New" onClick={() => openQuickNavigation(createItem)} className="flex h-[26px] w-full items-center gap-2 rounded-lg px-2.5 text-left text-[12.5px] text-foreground/85 transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
    <Plus aria-hidden="true" className="h-3.5 w-3.5 shrink-0" /><span>{label}</span>
  </button>
}
