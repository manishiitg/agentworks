import { useState, type FormEvent } from 'react'
import { Copy } from 'lucide-react'
import { Button } from '../ui/Button'
import { Input } from '../ui/Input'
import { SecretField } from '../ui/SecretField'

export interface SlackConnectPayload {
  label?: string
  client_id?: string
  client_secret?: string
}

export function SlackConnectForm({
  hasAccount,
  signInReady,
  redirectURI,
  busy,
  onCancel,
  onSubmit,
}: {
  hasAccount: boolean
  signInReady: boolean
  redirectURI?: string
  busy: boolean
  onCancel: () => void
  onSubmit: (payload: SlackConnectPayload) => Promise<void>
}) {
  const [mode, setMode] = useState<'default' | 'custom'>(signInReady && !hasAccount ? 'default' : signInReady ? 'custom' : 'custom')
  const [label, setLabel] = useState('')
  const [clientID, setClientID] = useState('')
  const [clientSecret, setClientSecret] = useState('')
  const [copyNotice, setCopyNotice] = useState('')

  const effectiveMode = signInReady ? mode : 'custom'
  const callbackURL = redirectURI || (typeof window !== 'undefined' ? `${window.location.origin}/api/oauth/callback` : '')
  const canContinue = !busy && (effectiveMode === 'default' || (!!clientID.trim() && !!clientSecret.trim()))

  const copyCallback = async () => {
    if (!callbackURL) return
    try {
      await navigator.clipboard.writeText(callbackURL)
      setCopyNotice('Redirect URL copied.')
    } catch {
      setCopyNotice('Select the redirect URL above and copy it.')
    }
  }

  const handleSubmit = async (event: FormEvent) => {
    event.preventDefault()
    if (!canContinue) return
    if (effectiveMode === 'default') {
      await onSubmit(label.trim() ? { label: label.trim() } : {})
      return
    }
    await onSubmit({
      ...(label.trim() ? { label: label.trim() } : {}),
      client_id: clientID.trim(),
      client_secret: clientSecret.trim(),
    })
  }

  return (
    <form
      aria-label={hasAccount ? 'Connect another Slack workspace' : 'Connect your Slack workspace'}
      className="space-y-3 rounded-lg border border-border bg-muted/20 p-4 text-sm"
      onSubmit={event => { void handleSubmit(event) }}
    >
      <div className="flex items-center justify-between gap-2">
        <p className="text-sm font-medium">
          {hasAccount ? 'Connect another Slack workspace' : 'Connect your Slack workspace'}
        </p>
        <Button type="button" size="xs" variant="ghost" disabled={busy} onClick={onCancel}>
          Cancel
        </Button>
      </div>

      {signInReady && (
        <label className={`flex cursor-pointer items-start gap-2.5 rounded-md border p-3 ${effectiveMode === 'default' ? 'border-primary bg-background' : 'border-border bg-background/60'}`}>
          <input
            type="radio"
            name="slack-connect-mode"
            value="default"
            checked={effectiveMode === 'default'}
            disabled={busy}
            onChange={() => setMode('default')}
            className="mt-0.5"
          />
          <span className="min-w-0 flex-1">
            <span className="block text-xs font-medium">Use saved Slack sign-in app</span>
            <span className="block text-xs text-muted-foreground">Fastest if your default Slack app supports this workspace.</span>
          </span>
        </label>
      )}

      <label className={`flex cursor-pointer items-start gap-2.5 rounded-md border p-3 ${effectiveMode === 'custom' ? 'border-primary bg-background' : 'border-border bg-background/60'}`}>
        <input
          type="radio"
          name="slack-connect-mode"
          value="custom"
          checked={effectiveMode === 'custom'}
          disabled={busy}
          onChange={() => setMode('custom')}
          className="mt-0.5"
        />
        <span className="min-w-0 flex-1">
          <span className="block text-xs font-medium">Use a different Slack app for this workspace</span>
          <span className="block text-xs text-muted-foreground">For a separate internal Slack workspace. Keeps your other Slack workspaces and default app unchanged.</span>
        </span>
      </label>

      {effectiveMode === 'custom' && (
        <div className="space-y-3 pt-1">
          {callbackURL && (
            <div className="space-y-1.5 text-xs">
              <p className="text-muted-foreground">
                In that workspace’s Slack app (<b>OAuth &amp; Permissions → Redirect URLs</b>), add:
              </p>
              <div className="flex items-start gap-2 rounded-md border border-border bg-background p-2">
                <code className="min-w-0 flex-1 break-all">{callbackURL}</code>
                <Button type="button" variant="ghost" size="xs" aria-label="Copy workspace Slack redirect URL" onClick={() => void copyCallback()}>
                  <Copy className="mr-1 h-3.5 w-3.5" />
                  Copy
                </Button>
              </div>
              {copyNotice && <p role="status" className="text-xs text-muted-foreground">{copyNotice}</p>}
            </div>
          )}
          <label className="block text-xs font-medium">
            Workspace name (optional)
            <Input
              aria-label="Workspace name"
              className="mt-1"
              value={label}
              disabled={busy}
              onChange={event => setLabel(event.target.value)}
              placeholder="e.g. Northstar Labs"
              autoComplete="off"
            />
          </label>
          <label className="block text-xs font-medium">
            Client ID
            <Input
              aria-label="Workspace Slack client ID"
              className="mt-1"
              value={clientID}
              disabled={busy}
              onChange={event => setClientID(event.target.value)}
              placeholder="From Basic Information → App Credentials"
              autoComplete="off"
            />
          </label>
          <SecretField
            label="Client secret"
            value={clientSecret}
            onChange={setClientSecret}
            disabled={busy}
            placeholder="Stored sealed for this workspace only"
          />
        </div>
      )}

      <div className="flex flex-wrap items-center gap-3 pt-1">
        <Button type="submit" size="sm" disabled={!canContinue}>
          {busy ? 'Opening Slack…' : 'Continue in Slack'}
        </Button>
        {effectiveMode === 'custom' && (!clientID.trim() || !clientSecret.trim()) && (
          <span className="text-xs text-muted-foreground">Enter this workspace’s Client ID and secret to continue.</span>
        )}
      </div>
    </form>
  )
}
