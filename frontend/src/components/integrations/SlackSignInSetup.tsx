import { useEffect, useState } from 'react'
import { KeyRound } from 'lucide-react'
import api from '../../services/api'
import { useAuthStore } from '../../stores/useAuthStore'
import { Button } from '../ui/Button'
import { useCompanyPageStore } from '../../products/work/company/companyPageStore'

type SignInApp = { key: string; configured: boolean }
type Setup = { apps: SignInApp[] }

/**
 * The company's default Slack sign-in app, as a pointer: it is set up in Company › Sign-in apps (#6306) with the
 * Google app, so this project panel only says whether it is ready and opens that tab. Administrators only.
 */
export function SlackSignInSetup({ ready }: { onSaved?: () => Promise<void>; ready?: boolean; hasAccount?: boolean }) {
  const admin = useAuthStore(state => state.user?.is_admin === true)
  const [configured, setConfigured] = useState<boolean | null>(null)
  const [listed, setListed] = useState(true)
  useEffect(() => {
    if (!admin) return
    let live = true
    api.get<Setup>('/api/admin/mcp-apps').then(({ data }) => {
      if (!live) return
      const slack = data.apps.find(app => app.key === 'slack')
      setListed(!!slack)
      setConfigured(!!slack?.configured)
    }).catch(() => { if (live) setConfigured(null) })
    return () => { live = false }
  }, [admin, ready])
  if (!admin || !listed) return null
  const isReady = configured ?? ready === true
  return <section aria-label="Slack sign-in setup" className="flex flex-wrap items-center gap-3 rounded-lg border border-border p-4">
    <KeyRound aria-hidden="true" className="h-4 w-4 shrink-0 text-muted-foreground"/>
    <div className="min-w-0 flex-1">
      <p className="text-sm font-medium">{isReady ? 'Default Slack sign-in app · Ready' : 'Default Slack sign-in app · Not set up'}</p>
      <p className="mt-0.5 text-xs text-muted-foreground">The company’s Slack and Google sign-in apps are set up in Company › Sign-in apps.</p>
    </div>
    <Button type="button" size="sm" variant={isReady ? 'outline' : 'default'} onClick={() => useCompanyPageStore.getState().show('signin')}>Open Sign-in apps</Button>
  </section>
}
