import { useEffect, useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { Button } from '../ui/Button'
import { logGoogleConnectLinkCopied } from './SignInLinkRow'

/**
 * An open Slack sign-in, shown inside the card of the workspace it belongs to (#7318). Sign-in opens the default
 * browser; people signed in to Slack in another browser copy the link instead, so Copy is the main action.
 */
export function SlackSignInWait({ url, workspace, redirectURI, onCancel, onCopyError, compact = false, service = 'Slack' }: {
  url: string
  /** The service signing in: Slack (default) or Google (#7349). */
  service?: 'Slack' | 'Google'
  /** The workspace the link signs in to, when known. Shown so the link can't be mistaken for another card's. */
  workspace?: string
  redirectURI?: string
  onCancel: () => void
  onCopyError?: (message: string) => void
  compact?: boolean
}) {
  const [copied, setCopied] = useState<'link' | 'redirect' | ''>('')
  useEffect(() => { setCopied('') }, [url])
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(''), 2000)
    return () => window.clearTimeout(timer)
  }, [copied])
  const copy = async (text: string, what: 'link' | 'redirect') => {
    try {
      await navigator.clipboard.writeText(text)
      setCopied(what)
      if (what === 'link' && service === 'Google') logGoogleConnectLinkCopied('personal_accounts')
    } catch { onCopyError?.(what === 'link' ? 'Could not copy the sign-in link. Use Open again, or right-click it to copy.' : 'Could not copy the address. Select it and copy it.') }
  }
  const named = workspace?.trim()
  return <div role="group" aria-label={named ? `Sign-in link for ${named}` : `${service} sign-in link`} className={`${compact ? 'mt-2' : 'mt-3'} rounded-md border border-primary/40 bg-primary/5 p-3 text-sm`}>
    <p className="font-medium">{named ? <>This link is for <b>{named}</b></> : `Finish signing in to ${service}`}</p>
    <p className="mt-0.5 text-xs text-muted-foreground">
      We opened {service} in your default browser. Signed in to {service} in another browser? Copy the link and open it there.
      {service === 'Google' ? ' Pick your organization account, then click Allow.' : named ? <> On Slack’s page, check the top right says <b>{named}</b>, then click Allow.</> : ' Pick your workspace at the top right, then click Allow.'} This updates by itself.
    </p>
    <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-2 text-xs">
      <Button type="button" size="xs" onClick={() => void copy(url, 'link')}>
        {copied === 'link' ? <Check className="mr-1 h-3 w-3" aria-hidden="true"/> : <Copy className="mr-1 h-3 w-3" aria-hidden="true"/>}
        {copied === 'link' ? 'Link copied' : named ? `Copy sign-in link for ${named}` : 'Copy sign-in link'}
      </Button>
      <a href={url} target="_blank" rel="noopener noreferrer" className="text-primary underline">Open again</a>
      <button type="button" className="text-primary underline" onClick={onCancel}>Cancel</button>
    </div>
    {redirectURI && <details className="mt-2 text-xs">
      <summary className="cursor-pointer text-muted-foreground">Slack showed an error?</summary>
      <div className="mt-1.5 space-y-1.5">
        <p>If it says <b>redirect_uri did not match</b>, the Slack app needs this address under <b>OAuth &amp; Permissions → Redirect URLs</b>. Send it to whoever manages your Slack app.</p>
        <div className="flex items-start gap-2 rounded-md border border-border bg-background p-2">
          <code className="min-w-0 flex-1 break-all">{redirectURI}</code>
          <Button type="button" size="xs" variant="ghost" aria-label="Copy Slack redirect address" onClick={() => void copy(redirectURI, 'redirect')}>{copied === 'redirect' ? 'Copied' : 'Copy'}</Button>
        </div>
      </div>
    </details>}
  </div>
}
