import { useCallback, useEffect, useRef, useState } from 'react'
import { companyAppsApi, safeSignInURL, type CompanyVaultShared, type PersonCompanyApp, type PersonCompanyApps } from '../../api/companyApps'
import { errorText } from '../../products/work/company/signInApps'
import { githubConnectionChanged } from '../../utils/githubConnectionEvents'

/** Fired after a company app changes (connected, hidden, folded) so the project panel and Connections agree. */
export const COMPANY_APPS_CHANGED_EVENT = 'agentworks:company-apps-changed'

export type CompanyAppsChange = { name?: string; hidden?: boolean; collapsed?: boolean; panel_hidden?: boolean }
export type CompanyAppsStep = 'working' | 'signing_in'

/** How long the screen keeps checking an open sign-in before it offers Connect again. */
export const SIGN_IN_WAIT_MS = 180_000

/**
 * The company's apps as the signed-in person sees them in one project (#6340). The server decides each app's state,
 * which need the person and how many (to_connect). Read when the screen opens, after any change here, and when the
 * window comes back while a sign-in is open; never on a poll.
 */
export function useCompanyApps(workspacePath: string, enabled = true, onOpenSetup?: (screen: string) => boolean | void) {
  const [data, setData] = useState<PersonCompanyApps | null>(null)
  const [pending, setPending] = useState<Record<string, CompanyAppsStep>>({})
  const [signInUrls, setSignInUrls] = useState<Record<string, string>>({})
  const [error, setError] = useState('')
  const [note, setNote] = useState('')
  const alive = useRef(true)
  const openSetup = useRef(onOpenSetup)
  openSetup.current = onOpenSetup
  const self = useRef({})
  // Tell the other copies (panel row, Connections) to read again; this one already shows the change.
  const announce = useCallback(() => window.dispatchEvent(new CustomEvent(COMPANY_APPS_CHANGED_EVENT, { detail: self.current })), [])
  const load = useCallback(async () => {
    if (!enabled || !workspacePath) return
    try {
      const next = await companyAppsApi.mine(workspacePath)
      if (!alive.current) return
      const apps = Array.isArray(next?.apps) ? next.apps : []
      setData({ ...next, apps })
      // A sign-in that finished elsewhere shows here as soon as the server says so.
      setPending(current => Object.fromEntries(Object.entries(current).filter(([name, step]) => step === 'working' || apps.find(app => app.name === name)?.state !== 'connected')))
      setSignInUrls(current => Object.fromEntries(Object.entries(current).filter(([name]) => apps.find(app => app.name === name)?.state !== 'connected')))
    } catch (cause) {
      // No Vault access or no project access: the apps are simply not offered here.
      console.info('[COMPANY_APPS]', { event: 'list_unavailable', workspace: workspacePath, reason: errorText(cause, 'unavailable') })
      if (alive.current) setData({ apps: [], collapsed: false, panel_hidden: false, to_connect: 0 })
    }
  }, [workspacePath, enabled])
  useEffect(() => { alive.current = true; void load(); return () => { alive.current = false } }, [load])
  useEffect(() => {
    const reload = (event: Event) => { if ((event as CustomEvent).detail !== self.current) void load() }
    // GitHub on the list is the project's GitHub connection: a sign-in finished in another tab reads it again.
    const githubChanged = () => { void load() }
    window.addEventListener(COMPANY_APPS_CHANGED_EVENT, reload)
    window.addEventListener(githubConnectionChanged, githubChanged)
    return () => { window.removeEventListener(COMPANY_APPS_CHANGED_EVENT, reload); window.removeEventListener(githubConnectionChanged, githubChanged) }
  }, [load])
  const signingIn = Object.values(pending).includes('signing_in')
  useEffect(() => {
    if (!signingIn) return
    const refresh = () => { if (document.visibilityState === 'visible') void load() }
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    // The sign-in can end in another app (the Mac's browser) without this window losing focus: check a few times while
    // it is open, for at most three minutes.
    const started = Date.now()
    // A sign-in left unfinished goes back to Connect after the three minutes instead of "Finish signing in…" for good.
    const giveUp = () => {
      window.clearInterval(timer)
      if (!alive.current) return
      setPending(current => Object.fromEntries(Object.entries(current).filter(([, step]) => step !== 'signing_in')))
      setSignInUrls({})
      setNote('Sign-in wasn’t finished. Connect again any time.')
      console.info('[COMPANY_APPS]', { event: 'sign_in_expired', workspace: workspacePath })
    }
    const timer = window.setInterval(() => { if (Date.now() - started > SIGN_IN_WAIT_MS) giveUp(); else refresh() }, 5_000)
    return () => { window.removeEventListener('focus', refresh); document.removeEventListener('visibilitychange', refresh); window.clearInterval(timer) }
  }, [signingIn, load, workspacePath])

  const saveView = useCallback(async (change: CompanyAppsChange) => {
    setData(current => current && {
      ...current,
      collapsed: change.collapsed ?? current.collapsed,
      panel_hidden: change.panel_hidden ?? current.panel_hidden,
      apps: current.apps.map(app => change.name === app.name && change.hidden !== undefined ? { ...app, hidden: change.hidden } : app),
    })
    try { await companyAppsApi.view(change); announce() }
    catch (cause) { setError(errorText(cause, 'Could not save that change.')); void load() }
  }, [load, announce])

  const connect = useCallback(async (app: PersonCompanyApp) => {
    setError(''); setNote('')
    setPending(current => ({ ...current, [app.name]: 'working' }))
    const drop = () => {
      setPending(current => { const next = { ...current }; delete next[app.name]; return next })
      setSignInUrls(current => { const next = { ...current }; delete next[app.name]; return next })
    }
    try {
      const result = await companyAppsApi.connect(workspacePath, app.name)
      const signIn = safeSignInURL(result.auth_url)
      if (signIn) {
        window.open(signIn, '_blank', 'noopener,noreferrer')
        setPending(current => ({ ...current, [app.name]: 'signing_in' }))
        setSignInUrls(current => ({ ...current, [app.name]: signIn }))
        setNote(`${app.name} sign-in opened in a new tab. Sign in, then come back here.`)
      } else {
        drop()
        // Google and Slack connect in their own setup screen in the project (the server says which).
        // A screen this project doesn't have must not leave the click silent (RTS, 9 Dec: Slack's Connect did nothing).
        if (result.open) {
          if (openSetup.current?.(result.open) === false || !openSetup.current) {
            console.info('[COMPANY_APPS]', { event: 'setup_screen_missing', name: app.name, screen: result.open })
            setError(result.message || `Couldn’t open ${app.name}’s setup here. Open Connections › ${app.name} to connect it.`)
          } else if (result.message) setNote(result.message)
        }
        else if (result.setup) setError(result.setup.message || `${app.name} needs its company app before you can connect.`)
        else if (result.asked) setNote(result.message || 'Asked. An administrator will give you access.')
        else if (result.connected) {
          const keySuffix = result.linked_key ? ` Linked key ${result.linked_key} was also attached.` : ''
          setNote(
            app.name === 'Brain'
              ? 'Brain is on in this project. Agents here can search and read company knowledge.'
              : app.company_account
                ? `This project now uses the company’s ${app.name} account. Nothing to sign in.${keySuffix}`
                : `${app.name} connected and added to this project.${keySuffix}`,
          )
        }
      }
      await load()
      announce()
    } catch (cause) {
      drop()
      setError(errorText(cause, `Could not connect ${app.name}. Try again.`))
      void load()
    }
  }, [workspacePath, load, announce])

  // Use here for a company Vault item shared with the person (vault: prefix keeps it apart from app names).
  const addVaultItem = useCallback(async (item: CompanyVaultShared) => {
    const key = `vault:${item.kind}:${item.id}`
    setError(''); setNote('')
    setPending(current => ({ ...current, [key]: 'working' }))
    try {
      await companyAppsApi.vaultUse(workspacePath, item)
      setNote(`${item.name} is now used in this project.`)
      await load()
      announce()
    } catch (cause) {
      setError(errorText(cause, `Could not use ${item.name} here. Try again.`))
      void load()
    } finally {
      setPending(current => { const next = { ...current }; delete next[key]; return next })
    }
  }, [workspacePath, load, announce])

  return { data, pending, signInUrls, error, reportError: setError, note, connect, saveView, addVaultItem, reload: load }
}
