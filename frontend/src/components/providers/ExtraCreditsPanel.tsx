import { useEffect, useRef, useState } from 'react'
import { ExternalLink, KeyRound, Loader2, Sparkles, X } from 'lucide-react'
import {
  llmConfigService,
  providerApiErrorText,
  type ProviderConnection,
  type ProviderSetupSession,
} from '../../services/llm-config-api'
import GuidedProviderTerminal from './GuidedProviderTerminal'
import { Button } from '../ui/Button'

export type ExtraCreditsKind = 'claude' | 'codex' | 'ultra'

const DISMISS_STORAGE_KEY = 'agentworks:extra-credits-dismissed'

export function readDismissedExtraCredits(): Record<string, boolean> {
  try {
    const raw = window.localStorage.getItem(DISMISS_STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    return {}
  }
}

export function dismissExtraCredits(kind: ExtraCreditsKind): Record<string, boolean> {
  const next = { ...readDismissedExtraCredits(), [kind]: true }
  try {
    window.localStorage.setItem(DISMISS_STORAGE_KEY, JSON.stringify(next))
  } catch {
    // Ignore storage quota / private-mode errors.
  }
  return next
}

const KEY_GUIDES: Record<'claude' | 'codex', {
  provider: string
  displayName: string
  title: string
  whatItIs: string
  linkLabel: string
  linkHref: string
  stepTwo: string
  placeholder: string
}> = {
  claude: {
    provider: 'claude-code',
    displayName: 'Claude Code · API credits',
    title: 'Use your free Anthropic API credits',
    whatItIs: 'Claude plans include free Anthropic API credits on top of your subscription. Create a key in Anthropic Console and paste it here to use those credits in AgentWorks.',
    linkLabel: 'Open Anthropic Console → API Keys',
    linkHref: 'https://console.anthropic.com/settings/keys',
    stepTwo: 'Click Create Key, copy the key (starts with sk-ant-api03- or sk-ant-usr-), and paste it below.',
    placeholder: 'sk-ant-api03-… or sk-ant-usr-…',
  },
  codex: {
    provider: 'codex-cli',
    displayName: 'Codex · API credits',
    title: 'Use your free OpenAI API credits',
    whatItIs: 'ChatGPT / Codex plans include free OpenAI API credits on top of your subscription. Create a key in OpenAI Platform and paste it here to use those credits in AgentWorks.',
    linkLabel: 'Open OpenAI Platform → API Keys',
    linkHref: 'https://platform.openai.com/api-keys',
    stepTwo: 'Click Create new secret key, copy the key (starts with sk-proj- or sk-), and paste it below.',
    placeholder: 'sk-proj-…',
  },
}

function isPiVersionBelow(version: string | undefined, minMajor: number, minMinor: number): boolean {
  if (!version) return false
  const match = version.trim().replace(/^v/i, '').match(/^(\d+)\.(\d+)/)
  if (!match) return false
  const major = Number(match[1])
  const minor = Number(match[2])
  return major < minMajor || (major === minMajor && minor < minMinor)
}

export function ExtraCreditsCard({
  kind,
  existingAccounts,
  piVersion,
  piInstallAvailable,
  onClose,
  onSaved,
}: {
  kind: ExtraCreditsKind
  existingAccounts: ProviderConnection[]
  piVersion?: string
  piInstallAvailable?: boolean
  onClose: () => void
  onSaved: () => void
}) {
  const [keyValue, setKeyValue] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [updateSession, setUpdateSession] = useState<ProviderSetupSession | null>(null)
  const [session, setSession] = useState<ProviderSetupSession | null>(null)
  const cardRef = useRef<HTMLElement>(null)

  useEffect(() => {
    cardRef.current?.scrollIntoView({ behavior: 'smooth', block: 'nearest' })
  }, [kind])

  const finish = () => {
    window.dispatchEvent(new Event('provider-connections-changed'))
    onSaved()
    onClose()
  }

  const handleSaveKey = async () => {
    if (kind === 'ultra') return
    const trimmed = keyValue.trim()
    if (!trimmed) {
      setError('Paste your API key first.')
      return
    }
    const guide = KEY_GUIDES[kind]
    setSaving(true)
    setError('')
    try {
      await llmConfigService.addProviderConnection({
        provider: guide.provider,
        display_name: guide.displayName,
        credential: trimmed,
        auth_method: 'api_key',
      })
      finish()
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not save this API key. Check the key and try again.'))
    } finally {
      setSaving(false)
    }
  }

  const handleStartUltraSignIn = async () => {
    setSaving(true)
    setError('')
    try {
      let target = existingAccounts.find(
        acc => acc.provider === 'pi-cli' && acc.auth_method === 'cli_login' && !acc.via_connection,
      )
      if (!target) {
        target = await llmConfigService.addProviderConnection({
          provider: 'pi-cli',
          display_name: 'Google AI Ultra (Pi)',
          auth_method: 'cli_login',
          underlying_provider: 'google-ai-ultra',
        })
      }
      const started = await llmConfigService.startProviderSetup(
        'pi-cli',
        'authenticate',
        100,
        24,
        undefined,
        true,
        target.id,
      )
      setSession(started)
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not start Google AI Ultra sign-in in Pi.'))
    } finally {
      setSaving(false)
    }
  }

  const handleUpdatePiThenSignIn = async () => {
    setSaving(true)
    setError('')
    try {
      const started = await llmConfigService.startProviderSetup('pi-cli', 'install', 100, 24)
      setUpdateSession(started)
    } catch (err) {
      setError(providerApiErrorText(err, 'Could not start Pi update.'))
    } finally {
      setSaving(false)
    }
  }

  if (kind === 'ultra') {
    const needsPiUpdate = isPiVersionBelow(piVersion, 1, 9)
    const canChainUpdate = needsPiUpdate && Boolean(piInstallAvailable)
    return (
      <section ref={cardRef} className="rounded-lg border border-primary/35 bg-card p-3.5 shadow-sm" aria-label="Use Google AI Ultra in Pi">
        <div className="flex items-start justify-between gap-3">
          <div className="flex items-start gap-2.5">
            <Sparkles className="mt-0.5 h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
            <div>
              <h3 className="text-sm font-semibold text-foreground">Use your Google AI Ultra plan in Pi</h3>
              <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
                Your Google AI Ultra plan includes a separate monthly allowance in Pi for Gemini 4 models (Neon, Carbon, Hydrogen, 3.5 Flash-Lite) at no extra $ cost.
              </p>
            </div>
          </div>
          <button type="button" onClick={onClose} aria-label="Close" className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground">
            <X className="h-4 w-4" />
          </button>
        </div>

        {needsPiUpdate && !session && !updateSession && (
          <div className="mt-3 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300">
            Pi <strong className="font-semibold">v{piVersion}</strong> is installed — Google AI Ultra sign-in requires <strong className="font-semibold">Pi 1.9.0+</strong>.
            {canChainUpdate ? ' Clicking below updates Pi first, then opens Google sign-in automatically.' : ' Update Pi to 1.9.0+ before signing in.'}
          </div>
        )}

        <ol className="mt-3 list-decimal space-y-1 pl-5 text-xs text-muted-foreground">
          <li>Click <strong className="text-foreground">{canChainUpdate ? 'Update Pi & sign in with Google' : 'Sign in with Google'}</strong> below — AgentWorks creates an isolated Pi account and starts <code className="rounded bg-muted px-1 py-0.5 text-foreground">/login google-ai-ultra</code> for you.</li>
          <li>Approve in your browser when the Google sign-in link appears (renews every 7 days).</li>
        </ol>

        {error && <p role="alert" className="mt-2.5 text-xs text-destructive">{error}</p>}

        {updateSession ? (
          <div className="mt-3 space-y-1.5">
            <p className="text-xs font-medium text-muted-foreground">Step 1 of 2 — Updating Pi to 1.9.0+ (Google sign-in opens automatically next)…</p>
            <GuidedProviderTerminal
              key={updateSession.id}
              session={updateSession}
              onFinished={done => {
                setUpdateSession(null)
                if (done.status === 'completed' || done.exit_code === 0) {
                  void handleStartUltraSignIn()
                } else if (done.status !== 'cancelled') {
                  setError(done.error || 'Pi update did not complete. Try again or run `pi update`.')
                }
              }}
              onClose={() => setUpdateSession(null)}
            />
          </div>
        ) : session ? (
          <div className="mt-3">
            <GuidedProviderTerminal
              key={session.id}
              session={session}
              initialCommand="/login google-ai-ultra"
              onFinished={finish}
              onClose={finish}
            />
          </div>
        ) : (
          <div className="mt-3 flex flex-wrap items-center gap-2">
            <Button
              size="sm"
              onClick={() => void (canChainUpdate ? handleUpdatePiThenSignIn() : handleStartUltraSignIn())}
              disabled={saving}
            >
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
              {canChainUpdate ? 'Update Pi & sign in with Google' : 'Sign in with Google'}
            </Button>
            <Button size="sm" variant="ghost" onClick={onClose} disabled={saving}>Cancel</Button>
          </div>
        )}
      </section>
    )
  }

  const guide = KEY_GUIDES[kind]
  return (
    <section ref={cardRef} className="rounded-lg border border-primary/35 bg-card p-3.5 shadow-sm" aria-label={guide.title}>
      <div className="flex items-start justify-between gap-3">
        <div className="flex items-start gap-2.5">
          <KeyRound className="mt-0.5 h-4 w-4 shrink-0 text-primary" aria-hidden="true" />
          <div>
            <h3 className="text-sm font-semibold text-foreground">{guide.title}</h3>
            <p className="mt-1 text-xs leading-relaxed text-muted-foreground">{guide.whatItIs}</p>
          </div>
        </div>
        <button type="button" onClick={onClose} aria-label="Close" className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground">
          <X className="h-4 w-4" />
        </button>
      </div>

      <ol className="mt-3 list-decimal space-y-1 pl-5 text-xs text-muted-foreground">
        <li>
          <a
            href={guide.linkHref}
            target="_blank"
            rel="noopener noreferrer"
            className="inline-flex items-center gap-1 font-medium text-primary hover:underline"
          >
            {guide.linkLabel}
            <ExternalLink className="h-3 w-3" aria-hidden="true" />
          </a>
        </li>
        <li>{guide.stepTwo}</li>
      </ol>

      <div className="mt-3 flex flex-wrap items-center gap-2">
        <input
          type="password"
          autoFocus
          value={keyValue}
          onChange={event => setKeyValue(event.target.value)}
          onKeyDown={event => { if (event.key === 'Enter') void handleSaveKey() }}
          placeholder={guide.placeholder}
          aria-label="API key"
          autoComplete="off"
          className="min-w-[240px] flex-1 rounded-lg border border-border bg-background px-3 py-1.5 text-xs text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none"
        />
        <Button size="sm" onClick={() => void handleSaveKey()} disabled={saving || !keyValue.trim()}>
          {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" aria-hidden="true" />}
          Save key
        </Button>
        <Button size="sm" variant="ghost" onClick={onClose} disabled={saving}>Cancel</Button>
      </div>
      {error && <p role="alert" className="mt-2 text-xs text-destructive">{error}</p>}
    </section>
  )
}
