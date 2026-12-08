import { useEffect, useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { Button } from '../ui/Button'

/** Sign-in link with a one-click Copy link button for opening OAuth in another browser profile. */
export function SignInLinkRow({ url, label, size = 'sm', onCopyError }: {
  url: string
  label: string
  size?: 'xs' | 'sm'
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
        {copied ? 'Link copied' : 'Copy link'}
      </Button>
    </div>
  )
}
