import { productReturnPath, safeRelativeAppPath } from '../utils/productRoutes'
import { useState, useEffect } from 'react'
import { useAuthStore } from '../stores/useAuthStore'
import { Button } from '../components/ui/Button'
import { Input } from '../components/ui/Input'
import { Card, CardHeader, CardTitle, CardDescription, CardContent, CardFooter } from '../components/ui/Card'
import { Alert, AlertDescription } from '../components/ui/alert'
import { Loader2, KeyRound, Mail, User, Lock, AlertCircle, Github, Smartphone } from 'lucide-react'
import { authApi, type AuthProvider } from '../services/api'
import { RunloopMark } from '../components/branding/RunloopLogo'
import { getRuntimeAppName, runtimeBrandAsset, runtimeLoginNote } from '../runtime-branding'
import { hasGatewaySSO } from '../products/productSurfaceConfig'
import {
  formatPhoneShortCodeInput,
  isStandaloneWebApp,
  normalizePhoneShortCode,
  PHONE_SHORT_CODE_LENGTH,
} from '../utils/phoneShortCode'

const runtimeAppName =
  getRuntimeAppName(
    typeof window !== 'undefined'
      ? (window as Window & { __APP_RUNTIME_CONFIG__?: { appName?: unknown } }).__APP_RUNTIME_CONFIG__
      : undefined
  ) ?? 'AgentWorks'

// AWS Cognito icon (official mark)
const CognitoIcon = () => (
  <svg className="w-5 h-5" viewBox="0 0 40 40" xmlns="http://www.w3.org/2000/svg">
    <defs>
      <linearGradient x1="0%" y1="100%" x2="100%" y2="0%" id="cognito-a">
        <stop stopColor="#BD0816" offset="0%"/>
        <stop stopColor="#FF5252" offset="100%"/>
      </linearGradient>
    </defs>
    <g fill="none" fillRule="evenodd">
      <path d="M0 0h40v40H0z" fill="url(#cognito-a)"/>
      <path d="M20 8c-4.42 0-8 3.58-8 8 0 2.8 1.44 5.26 3.62 6.7L14 28h12l-1.62-5.3A7.97 7.97 0 0028 16c0-4.42-3.58-8-8-8zm0 2a6 6 0 110 12 6 6 0 010-12zm-4 20h8v2h-8v-2z" fill="#FFF"/>
    </g>
  </svg>
)

// Google "G" icon (official mark colors)
const GoogleIcon = () => (
  <svg className="w-5 h-5" viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg">
    <path fill="#4285F4" d="M23.49 12.27c0-.79-.07-1.54-.19-2.27H12v4.51h6.47c-.29 1.48-1.14 2.73-2.4 3.58v3h3.86c2.26-2.09 3.56-5.17 3.56-8.82z"/>
    <path fill="#34A853" d="M12 24c3.24 0 5.95-1.08 7.93-2.91l-3.86-3c-1.08.72-2.45 1.16-4.07 1.16-3.13 0-5.78-2.11-6.73-4.96H1.29v3.09C3.26 21.3 7.31 24 12 24z"/>
    <path fill="#FBBC05" d="M5.27 14.29c-.25-.72-.38-1.49-.38-2.29s.14-1.57.38-2.29V6.62H1.29C.47 8.24 0 10.06 0 12s.47 3.76 1.29 5.38l3.98-3.09z"/>
    <path fill="#EA4335" d="M12 4.75c1.77 0 3.35.61 4.6 1.8l3.42-3.42C17.95 1.19 15.24 0 12 0 7.31 0 3.26 2.7 1.29 6.62l3.98 3.09C6.22 6.86 8.87 4.75 12 4.75z"/>
  </svg>
)

// Provider display configuration
const providerConfig: Record<string, {
  displayName: string
  icon: React.ReactNode
  description: string
  buttonClass?: string
}> = {
  simple: {
    displayName: 'Username & Password',
    icon: <KeyRound className="w-5 h-5" />,
    description: 'Sign in with your credentials'
  },
  cognito: {
    displayName: 'AWS Cognito',
    icon: <CognitoIcon />,
    description: 'Sign in with your work account via AWS Cognito',
    buttonClass: 'bg-white hover:bg-gray-50 text-gray-700 border border-gray-300 dark:bg-gray-800 dark:hover:bg-gray-700 dark:text-gray-200 dark:border-gray-600'
  },
  supabase: {
    displayName: 'Email & password',
    icon: <KeyRound className="w-5 h-5" />,
    description: 'Sign in with your email and password'
  },
  'supabase-google': {
    displayName: 'Google',
    icon: <GoogleIcon />,
    description: 'Sign in with your Google account',
    buttonClass: 'bg-white hover:bg-gray-50 text-gray-700 border border-gray-300 dark:bg-gray-800 dark:hover:bg-gray-700 dark:text-gray-200 dark:border-gray-600'
  },
  'supabase-github': {
    displayName: 'GitHub',
    icon: <Github className="w-5 h-5" />,
    description: 'Sign in with your GitHub account',
    buttonClass: 'bg-white hover:bg-gray-50 text-gray-700 border border-gray-300 dark:bg-gray-800 dark:hover:bg-gray-700 dark:text-gray-200 dark:border-gray-600'
  }
}

// A successful sign-in leaves the browser wherever the gateway's 401 landed
// it (e.g. /login?next=%2F, set in gatewayAuth.ts's redirectToGatewayLogin).
// The app re-renders as authenticated without navigating anywhere, so
// without this the address bar keeps showing /login?next=... indefinitely.
// Same "must be an absolute in-app path" check the gateway itself applies to
// `next` (deploy/aws-ec2/server/auth-gateway.go's safeNext) -- an open value
// here would let a crafted link rewrite history to an attacker's URL.
function cleanUpLoginUrl() {
  if (typeof window === 'undefined') return
  if (['/file', '/folder', '/report', '/oauth/consent', '/oauth/vault', '/oauth/cli', '/desktop/connect'].includes(window.location.pathname)) return
  if (window.location.pathname.startsWith('/d/')) return
  const next = new URLSearchParams(window.location.search).get('next')
  const target = safeRelativeAppPath(next) || productReturnPath(window.location.pathname + window.location.search) || '/'
  window.history.replaceState(null, '', target)
  window.dispatchEvent(new PopStateEvent('popstate'))
}

function MacCodeSignInSection({
  defaultExpanded = false,
  showDivider = false,
  inlineError = false,
}: {
  defaultExpanded?: boolean
  showDivider?: boolean
  inlineError?: boolean
}) {
  const { exchangePhoneLoginCode, clearError, error } = useAuthStore()
  const [expanded, setExpanded] = useState(defaultExpanded)
  const [codeInput, setCodeInput] = useState('')
  const [busy, setBusy] = useState(false)
  const [localError, setLocalError] = useState<string | null>(null)

  const rawChars = codeInput.replace(/[\s-]+/g, '')
  const normalized = normalizePhoneShortCode(codeInput)
  const hasInvalidAlphabetChar = rawChars.length === PHONE_SHORT_CODE_LENGTH && !normalized
  const displayedError = localError || (inlineError ? error : null)

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!normalized || busy) return
    clearError()
    setLocalError(null)
    setBusy(true)
    try {
      const returnTo = await exchangePhoneLoginCode(normalized)
      if (returnTo) {
        window.history.replaceState(null, '', returnTo)
        window.dispatchEvent(new PopStateEvent('popstate'))
      } else {
        cleanUpLoginUrl()
      }
    } catch (err) {
      const message = err instanceof Error && err.message
        ? err.message
        : 'This sign-in code expired or was already used.'
      setLocalError(message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="space-y-3" data-testid="mac-code-signin-section">
      {showDivider && (
        <div className="relative">
          <div className="absolute inset-0 flex items-center">
            <span className="w-full border-t border-border" />
          </div>
          <div className="relative flex justify-center text-xs uppercase">
            <span className="bg-card px-2 text-muted-foreground">or</span>
          </div>
        </div>
      )}

      {!expanded ? (
        <Button
          type="button"
          variant="outline"
          className="w-full h-11 gap-2"
          data-testid="mac-code-signin-toggle"
          onClick={() => {
            clearError()
            setLocalError(null)
            setExpanded(true)
          }}
        >
          <Smartphone className="h-4 w-4" aria-hidden="true" />
          Sign in with code from Mac
        </Button>
      ) : (
        <form
          onSubmit={handleSubmit}
          data-testid="mac-code-signin-form"
          className="space-y-3 rounded-lg border border-border bg-muted/30 p-3.5"
        >
          <div className="flex items-center justify-between gap-2">
            <label htmlFor="mac-signin-code" className="text-sm font-medium text-foreground">
              Code from Mac
            </label>
            {!defaultExpanded && (
              <button
                type="button"
                onClick={() => {
                  setExpanded(false)
                  setLocalError(null)
                }}
                className="text-xs text-muted-foreground hover:text-foreground"
              >
                Cancel
              </button>
            )}
          </div>
          <p className="text-xs text-muted-foreground">
            Open Remote Control → QR for phone on your Mac and enter the 8-character code shown below the QR.
          </p>
          {inlineError && displayedError && (
            <Alert variant="destructive">
              <AlertCircle className="h-4 w-4" />
              <AlertDescription>{displayedError}</AlertDescription>
            </Alert>
          )}
          <Input
            id="mac-signin-code"
            name="mac-signin-code"
            type="text"
            inputMode="text"
            autoComplete="one-time-code"
            autoCapitalize="characters"
            autoCorrect="off"
            spellCheck={false}
            maxLength={9}
            value={codeInput}
            onChange={(e) => {
              setCodeInput(formatPhoneShortCodeInput(e.target.value))
              if (localError) setLocalError(null)
              if (error) clearError()
            }}
            placeholder="XXXX-XXXX"
            className="h-11 text-center font-mono text-base tracking-[0.2em] uppercase"
          />
          {hasInvalidAlphabetChar && (
            <p role="alert" className="text-xs text-destructive">
              Codes use letters A–Z and digits 2–9 (no 0, 1, I, or O).
            </p>
          )}
          <Button
            type="submit"
            className="w-full h-11 text-sm font-medium"
            disabled={!normalized || busy}
          >
            {busy ? (
              <>
                <Loader2 className="h-4 w-4 animate-spin" />
                Signing in…
              </>
            ) : (
              'Sign in with code'
            )}
          </Button>
        </form>
      )}
    </div>
  )
}

export function Login() {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [creatingAccount, setCreatingAccount] = useState(false)
  const [signupBusy, setSignupBusy] = useState(false)
  const [signupError, setSignupError] = useState<string | null>(null)
  const [selectedProvider, setSelectedProvider] = useState<string | null>(null)
  const {
    login,
    loginWithOAuth,
    isLoading,
    error,
    clearError,
    providers,
    checkAuthMode,
    isQROnlyMode,
    isMultiUserModeChecked,
    registrationEnabled
  } = useAuthStore()

  // Check auth mode on mount to get available providers
  useEffect(() => {
    if (!isMultiUserModeChecked) {
      checkAuthMode()
    }
  }, [checkAuthMode, isMultiUserModeChecked])

  // Auto-select provider if only one is available
  useEffect(() => {
    if (providers.length === 1) {
      setSelectedProvider(providers[0].name)
    }
  }, [providers])

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault()
    clearError()
    setSignupError(null)
    setSignupBusy(true)
    try {
      if (creatingAccount) await authApi.register(username, password)
      await login(username, password, creatingAccount ? "simple" : selectedProvider || undefined)
      cleanUpLoginUrl()
    } catch (err) {
      const data = (err as { response?: { data?: { error?: string } } })?.response?.data
      setSignupError(data?.error || 'Could not sign in. Try again.')
    } finally { setSignupBusy(false) }
  }

  const handleOAuthLogin = async (provider: AuthProvider) => {
    clearError()
    try {
      await loginWithOAuth(provider.name)
      cleanUpLoginUrl()
    } catch (err) {
      console.error('OAuth login failed:', err)
    }
  }

  // Get credentials-based providers
  const credentialsProviders = providers.filter(p => p.type === 'credentials')
  const oauthProviders = providers.filter(p => p.type === 'oauth')

  // Check if we should show credentials form
  const showCredentialsForm = selectedProvider &&
    credentialsProviders.some(p => p.name === selectedProvider)

  // The credentials provider actually in effect right now -- either explicitly
  // selected, or the sole credentials provider when there's nothing to choose
  // between. Drives whether the identity field asks for an email or a plain
  // username (the "simple" AUTH_USERS provider has no email at all).
  const activeCredentialProviderName = showCredentialsForm
    ? selectedProvider
    : credentialsProviders.length === 1
      ? credentialsProviders[0].name
      : null
  const isSimpleCredentialProvider = activeCredentialProviderName === 'simple'

  // Loading state
  if (!isMultiUserModeChecked) {
    return (
      <div className="min-h-screen flex items-center justify-center bg-gradient-to-br from-background to-muted">
        <div className="flex flex-col items-center gap-4">
          <Loader2 className="w-8 h-8 animate-spin text-primary" />
          <p className="text-muted-foreground">Loading...</p>
        </div>
      </div>
    )
  }

  // No providers configured
  const standaloneApp = isStandaloneWebApp()
  if (providers.length === 0) {
    if (isQROnlyMode) {
      return (
        <div className="min-h-screen flex items-center justify-center bg-gradient-to-br from-background to-muted p-4">
          <Card className="w-full max-w-md">
            <CardHeader className="text-center">
              <div className="mx-auto w-14 h-14 bg-muted rounded-full flex items-center justify-center mb-3">
                <Lock className="w-6 h-6 text-foreground" />
              </div>
              <CardTitle>Sign in from your Mac</CardTitle>
              <CardDescription>
                Open Remote Control → QR for phone in {runtimeAppName} on your Mac, then scan the QR code or enter the 8-character code below.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <MacCodeSignInSection defaultExpanded inlineError />
              <Button variant="outline" onClick={() => void checkAuthMode()} disabled={isLoading}>Refresh</Button>
            </CardContent>
          </Card>
        </div>
      )
    }
    const gatewaySSO = hasGatewaySSO()
    const requestedNext = window.location.pathname === '/login'
      ? new URLSearchParams(window.location.search).get('next') || '/'
      : window.location.pathname + window.location.search
    const next = safeRelativeAppPath(requestedNext) || '/'
    return (
      <div className="min-h-screen flex items-center justify-center bg-gradient-to-br from-background to-muted p-4">
        <Card className="w-full max-w-md">
          <CardHeader className="text-center">
            <div className="mx-auto w-16 h-16 bg-destructive/10 rounded-full flex items-center justify-center mb-4">
              <AlertCircle className="w-8 h-8 text-destructive" />
            </div>
            <CardTitle>{gatewaySSO ? 'Sign in to continue' : error ? 'Could not check sign-in' : 'Configuration Error'}</CardTitle>
            <CardDescription>
              {gatewaySSO
                ? `${runtimeAppName} uses Google sign-in. Try again, or sign in with your approved Google account.`
                : error || 'No authentication providers have been configured. Please contact your administrator.'}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <Button onClick={() => void checkAuthMode()} disabled={isLoading}>Try again</Button>
            {gatewaySSO && (
              <a className="flex items-center justify-center gap-2 rounded-md border px-4 py-2 text-sm font-medium" href={`/auth/google/start?next=${encodeURIComponent(next)}`}>
                <GoogleIcon /> Continue with Google
              </a>
            )}
            <MacCodeSignInSection defaultExpanded={standaloneApp} showDivider inlineError />
          </CardContent>
        </Card>
      </div>
    )
  }

  return (
    <div className="min-h-screen flex items-center justify-center bg-gradient-to-br from-background to-muted p-4">
      <Card className="w-full max-w-md shadow-lg">
        <CardHeader className="text-center pb-2">
          {/* Logo / Branding */}
          <div className="mx-auto mb-4 flex h-20 w-20 items-center justify-center rounded-[1.75rem] bg-slate-950/95 shadow-[0_24px_60px_-30px_rgba(15,23,42,0.95)] ring-1 ring-slate-700/40">
            {runtimeBrandAsset('markUrl')
              ? <img src={runtimeBrandAsset('markUrl') ?? ''} alt={runtimeAppName} className="h-12 w-12" />
              : <RunloopMark className="h-14 w-14" />}
          </div>
          <CardTitle className="text-2xl">{creatingAccount ? "Join AgentBridge" : "Welcome"}</CardTitle>
          <CardDescription className="text-base">
            {creatingAccount ? "Create your own account on" : "Sign in to"} {runtimeAppName}
            {providers.length > 0 && (
              <span className="block text-xs text-muted-foreground/70 mt-1">
                via {providers.map(p => (providerConfig[p.name]?.displayName || p.label || p.name)).join(', ')}
              </span>
            )}
          </CardDescription>
        </CardHeader>

        <CardContent className="space-y-4">
          {!creatingAccount && runtimeLoginNote() && (() => {
            const note = runtimeLoginNote()!
            return <div role="note" aria-label="Sign-in note" className="rounded-md border border-border bg-muted/40 p-3 text-sm">
              {note.title && <p className="font-medium">{note.title}</p>}
              {note.rows.length > 0 && <dl className="mt-1 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
                {note.rows.map(([label, value]) => <div key={label} className="contents"><dt className="text-muted-foreground">{label}</dt><dd className="break-all font-mono select-all">{value}</dd></div>)}
              </dl>}
              {note.text && <p className="mt-2 text-xs text-muted-foreground">{note.text}</p>}
            </div>
          })()}
          {/* Error Alert */}
          {(signupError || error) && (
            <Alert variant="destructive">
              <AlertCircle className="h-4 w-4" />
              <AlertDescription>{signupError || error}</AlertDescription>
            </Alert>
          )}

          {/* OAuth Providers */}
          {oauthProviders.length > 0 && (
            <div className="space-y-3">
              {oauthProviders.map((provider) => {
                const config = providerConfig[provider.name] || {
                  displayName: provider.label || provider.name,
                  icon: <KeyRound className="w-5 h-5" />,
                  description: `Sign in with ${provider.label || provider.name}`
                }
                return (
                  <Button
                    key={provider.name}
                    onClick={() => handleOAuthLogin(provider)}
                    className={`w-full h-12 text-base font-medium gap-3 ${config.buttonClass || ''}`}
                    disabled={isLoading}
                    variant={config.buttonClass ? undefined : 'outline'}
                  >
                    {isLoading ? (
                      <Loader2 className="w-5 h-5 animate-spin" />
                    ) : (
                      config.icon
                    )}
                    {isLoading ? 'Redirecting...' : config.displayName}
                  </Button>
                )
              })}
            </div>
          )}

          {/* Divider */}
          {oauthProviders.length > 0 && credentialsProviders.length > 0 && (
            <div className="relative">
              <div className="absolute inset-0 flex items-center">
                <span className="w-full border-t border-border" />
              </div>
              <div className="relative flex justify-center text-xs uppercase">
                <span className="bg-card px-2 text-muted-foreground">
                  or continue with
                </span>
              </div>
            </div>
          )}

          {/* Provider Selection (if multiple credentials providers) */}
          {credentialsProviders.length > 1 && !showCredentialsForm && (
            <div className="space-y-3">
              {credentialsProviders.map((provider) => {
                const config = providerConfig[provider.name] || {
                  displayName: provider.label || provider.name,
                  icon: <KeyRound className="w-5 h-5" />,
                  description: `Sign in with ${provider.label || provider.name}`
                }
                return (
                  <Button
                    key={provider.name}
                    onClick={() => setSelectedProvider(provider.name)}
                    className="w-full h-11"
                    variant="outline"
                  >
                    {config.icon}
                    {config.displayName}
                  </Button>
                )
              })}
            </div>
          )}

          {/* Credentials Form */}
          {(credentialsProviders.length === 1 || showCredentialsForm) && (
            <form className="space-y-4" onSubmit={handleSubmit}>
              {/* Back button if multiple providers */}
              {credentialsProviders.length > 1 && (
                <button
                  type="button"
                  onClick={() => setSelectedProvider(null)}
                  className="text-sm text-primary hover:underline inline-flex items-center gap-1"
                >
                  <span>&larr;</span> Back to provider selection
                </button>
              )}

              <div className="space-y-4">
                <div className="space-y-2">
                  <label htmlFor="username" className="text-sm font-medium text-foreground">
                    {isSimpleCredentialProvider ? 'Username' : 'Email'}
                  </label>
                  <div className="relative">
                    {isSimpleCredentialProvider ? (
                      <User className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground" />
                    ) : (
                      <Mail className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground" />
                    )}
                    <Input
                      id="username"
                      name="username"
                      type={isSimpleCredentialProvider ? 'text' : 'email'}
                      autoComplete={isSimpleCredentialProvider ? 'username' : 'email'}
                      required
                      value={username}
                      onChange={(e) => setUsername(e.target.value)}
                      className="pl-10 h-11"
                      placeholder={isSimpleCredentialProvider ? 'Enter your username' : 'you@example.com'}
                    />
                  </div>
                </div>

                <div className="space-y-2">
                  <label htmlFor="password" className="text-sm font-medium text-foreground">
                    Password
                  </label>
                  <div className="relative">
                    <Lock className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-muted-foreground" />
                    <Input
                      id="password"
                      name="password"
                      type="password"
                      autoComplete={creatingAccount ? "new-password" : "current-password"}
                      minLength={creatingAccount ? 8 : undefined}
                      maxLength={256}
                      required
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      className="pl-10 h-11"
                      placeholder="Enter your password"
                    />
                  </div>
                </div>
              </div>

              <Button
                type="submit"
                className="w-full h-11 text-base font-medium"
                disabled={isLoading || signupBusy}
              >
                {isLoading || signupBusy ? (
                  <>
                    <Loader2 className="w-4 h-4 animate-spin" />
                    Signing in...
                  </>
                ) : (
                  creatingAccount ? 'Create account' : 'Sign in'
                )}
              </Button>
            </form>
          )}
          {!creatingAccount && (
            <MacCodeSignInSection defaultExpanded={standaloneApp} showDivider />
          )}
          {registrationEnabled && isSimpleCredentialProvider && <Button variant="link" className="w-full" onClick={() => { setCreatingAccount(!creatingAccount); setSignupError(null); clearError() }}>
            {creatingAccount ? "Already have an account? Sign in" : "New here? Create an account"}
          </Button>}
        </CardContent>

        <CardFooter className="flex flex-col gap-2 text-center text-sm text-muted-foreground">
          <p>
            By signing in, you agree to our terms of service and privacy policy.
          </p>
        </CardFooter>
      </Card>
    </div>
  )
}
