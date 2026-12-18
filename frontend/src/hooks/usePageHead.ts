import { useEffect } from 'react'

/** The title and icon a saved page's head names (#8954): the server writes them from what the agent set. */
export function pageHeadOf(html: string | undefined): { title?: string; icon?: string } {
  if (!html) return {}
  const head = html.slice(0, Math.max(0, html.search(/<\/head|<body|<svg/i)) || html.length)
  const doc = new DOMParser().parseFromString(head, 'text/html')
  const icon = doc.querySelector<HTMLLinkElement>('link[rel~="icon"]')?.getAttribute('href') ?? undefined
  return { title: doc.title.trim() || undefined, icon: icon && /^data:image\//.test(icon) ? icon : undefined }
}

/**
 * While a page is open on its own (a /d/ link or the page view), the browser tab shows the page's title and icon,
 * and goes back to the app's when it closes.
 */
export function usePageHead(html: string | undefined, active = true) {
  const { title, icon } = pageHeadOf(active ? html : undefined)
  useEffect(() => {
    if (!title && !icon) return
    const previousTitle = document.title
    const link = document.querySelector<HTMLLinkElement>('link[rel~="icon"]')
    const previousIcon = link?.getAttribute('href') ?? null
    const previousType = link?.getAttribute('type') ?? null
    let added: HTMLLinkElement | null = null
    if (title) document.title = title
    if (icon) {
      const target = link ?? (added = Object.assign(document.createElement('link'), { rel: 'icon' }))
      if (added) document.head.appendChild(added)
      target.removeAttribute('type')
      target.href = icon
    }
    return () => {
      if (title) document.title = previousTitle
      if (added) added.remove()
      else if (link && icon) {
        if (previousIcon !== null) link.setAttribute('href', previousIcon)
        if (previousType !== null) link.setAttribute('type', previousType)
      }
    }
  }, [title, icon])
}
