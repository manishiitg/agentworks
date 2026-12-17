import { useCallback, useEffect, useState } from 'react'
import { ArrowRight, Server } from 'lucide-react'
import { Button } from '../../../components/ui/Button'
import { CompanyAppIcon } from '../../../components/integrations/CompanyAppIcon'
import { companyAppsApi, type AdminCompanyApps } from '../../../api/companyApps'
import { useCompanyPageStore } from './companyPageStore'
import { errorText } from './signInApps'
import { SignInAppsPanel } from './SignInAppsPanel'

/**
 * Organization › Connections (#6340, #8818): core built-in apps with native sign-in (Google, Slack, GitHub)
 * plus Brain and people's open access requests. All other MCPs (Notion, Dropbox, Linear, Supabase, Sentry,
 * custom servers) are managed in Organization › Vault › MCPs.
 */
export function CompanyAppsPanel() {
  const [data, setData] = useState<AdminCompanyApps | null>(null)
  const [loadError, setLoadError] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState('')
  const showVault = useCompanyPageStore(state => state.showVault)

  const load = useCallback(async () => {
    try {
      setData(await companyAppsApi.adminList())
      setLoadError('')
    } catch (cause) {
      setLoadError(errorText(cause, 'Could not load the organization’s connections.'))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  const closeRequest = async (id: string) => {
    setBusy(id)
    setError('')
    try {
      await companyAppsApi.closeRequest(id)
      await load()
    } catch (cause) {
      setError(errorText(cause, 'Could not close that request.'))
    } finally {
      setBusy('')
    }
  }

  return (
    <section aria-label="Organization connections">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="flex-1 text-base font-semibold">Connections</h2>
      </div>
      <p className="mb-4 mt-1 text-sm text-muted-foreground">
        Core built-in apps with native sign-in (Google, Slack, GitHub). Each person connects their own account.
      </p>
      {loadError && (
        <p role="alert" className="mb-4 text-xs text-destructive">
          {loadError}{' '}
          <button type="button" className="underline" onClick={() => void load()}>
            Try again
          </button>
        </p>
      )}
      {error && (
        <p role="alert" className="mb-4 text-xs text-destructive">
          {error}
        </p>
      )}
      {!data && !loadError && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading…
        </p>
      )}
      {data && !!data.requests?.length && (
        <div className="mb-5 rounded-lg border border-amber-500/40 bg-amber-500/5 p-3" aria-label="Access requests">
          <p className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-amber-700 dark:text-amber-300">
            Asked for access · {data.requests.length}
          </p>
          <p className="mb-2 text-xs text-muted-foreground">
            Give access in Brain or the organization Vault, then mark it done. A request also closes on its own once the
            person has access.
          </p>
          {data.requests.map(request => (
            <div
              key={request.id}
              data-testid={`company-app-request-${request.id}`}
              className="flex flex-wrap items-center gap-2 py-1 text-sm"
            >
              <AppMark name={request.app} />
              <span className="min-w-0 flex-1">
                <b>{request.person}</b> asked for <b>{request.app}</b>
                {request.project ? <span className="text-muted-foreground"> from {request.project}</span> : null}
              </span>
              <Button size="sm" variant="outline" disabled={busy === request.id} onClick={() => void closeRequest(request.id)}>
                {busy === request.id ? 'Saving…' : 'Done'}
              </Button>
            </div>
          ))}
        </div>
      )}
      {data && (
        <>
          <p className="mb-2 text-[11px] font-semibold uppercase tracking-wide text-muted-foreground">Built in</p>
          {/* Google, Slack and GitHub: one row each, with their set-up inside the row (#7339). */}
          <SignInAppsPanel rowsOnly />
          {(data.builtins || [])
            .filter(app => app.kind === 'brain')
            .map(app => (
              <div
                key={app.name}
                data-testid={`company-builtin-${app.name}`}
                className="mb-2 flex flex-wrap items-center gap-3 rounded-lg border border-border bg-card p-3"
              >
                <AppMark name={app.name} />
                <div className="min-w-[160px] flex-1">
                  <p className="text-sm font-medium">{app.name}</p>
                  <p className="mt-0.5 text-xs text-muted-foreground">
                    Organization knowledge. People read the folders their Brain role allows; give access in Brain.
                  </p>
                </div>
                <span className="rounded-full border border-border px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
                  Brain access
                </span>
              </div>
            ))}
        </>
      )}

      <div
        data-testid="company-connections-vault-link"
        className="mt-5 flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-muted/25 p-3.5"
      >
        <div className="flex min-w-0 flex-1 items-start gap-2.5">
          <Server aria-hidden="true" className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
          <div className="min-w-0">
            <p className="text-sm font-medium">All other MCPs live in Vault › MCPs</p>
            <p className="mt-0.5 text-xs text-muted-foreground">
              Manage Notion, Dropbox, Linear, Supabase, Sentry, and custom MCPs—including per-person vs. shared sign-in
              and linked Vault keys—from one place.
            </p>
          </div>
        </div>
        <Button size="sm" variant="outline" onClick={() => showVault('mcps')}>
          Open Vault › MCPs
          <ArrowRight aria-hidden="true" className="ml-1.5 h-3.5 w-3.5" />
        </Button>
      </div>
    </section>
  )
}

/** The app's logo, the same one the rest of the app shows (a tinted initial when it has none; Brain's own mark). */
function AppMark({ name }: { name: string }) {
  return (
    <span aria-hidden="true" className="shrink-0">
      <CompanyAppIcon name={name} size="sm" />
    </span>
  )
}
