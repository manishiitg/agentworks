import { useEffect, useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { Button } from '../ui/Button'

/** Log when a person copies a Google sign-in link (surface only; never log URL or token). */
export function logGoogleConnectLinkCopied(surface: string) {
  console.info('[GOOGLE_CONNECT] event=link_copied', { surface })
}

/** Small inline copy-link icon button shown next to "Finish signing in…" so people can open OAuth in another browser. */
export function SignInCopyIconButton({ url, appName, onCopied, onCopyError }: {
  url: string
  appName: string
  onCopied?: () => void
  onCopyError?: (message: string) => void
}) {
  const [copied, setCopied] = useState(false)
  useEffect(() => { setCopied(false) }, [url])
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 2000)
    return () => window.clearTimeout(timer)
  }, [copied])

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(url)
      setCopied(true)
      onCopied?.()
    } catch {
      onCopyError?.(`Could not copy the ${appName} sign-in link.`)
    }
  }

  return (
    <button
      type="button"
      aria-label={`Copy ${appName} sign-in link`}
      title={copied ? 'Link copied' : 'Copy sign-in link'}
      onClick={() => void copy()}
      className="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      {copied ? <Check className="h-3 w-3 text-success" aria-hidden="true" /> : <Copy className="h-3 w-3" aria-hidden="true" />}
    </button>
  )
}

/** Sign-in link with a one-click Copy link button for opening OAuth in another browser profile. */
export function SignInLinkRow({ url, label, copyLabel = 'Copy link', size = 'sm', onCopied, onCopyError }: {
  url: string
  label: string
  copyLabel?: string
  size?: 'xs' | 'sm'
  onCopied?: () => void
  onCopyError?: (message: string) => void
}) {
  const [copied, setCopied] = useState(false)
  useEffect(() => { setCopied(false) }, [url])
  useEffect(() => {
    if (!copied) return
    const timer = window.setTimeout(() => setCopied(false), 2000)
    return () => window.clearTimeout(timer)
  }, [copied])

  const copyLink = async () => {
    try {
      await navigator.clipboard.writeText(url)
      setCopied(true)
      onCopied?.()
    } catch {
      onCopyError?.('Could not copy the sign-in link. Right-click the link to copy it.')
    }
  }

  return (
    <div className="flex flex-wrap items-center gap-3">
      <a
        href={url}
        target="_blank"
        rel="noopener noreferrer"
        className={`inline-flex text-primary underline ${size === 'xs' ? 'text-xs' : 'text-sm'}`}
      >
        {label}
      </a>
      <Button type="button" size="xs" variant="outline" onClick={() => void copyLink()}>
        {copied ? <Check className="mr-1 h-3 w-3" aria-hidden="true" /> : <Copy className="mr-1 h-3 w-3" aria-hidden="true" />}
        {copied ? 'Link copied' : copyLabel}
      </Button>
    </div>
  )
}
