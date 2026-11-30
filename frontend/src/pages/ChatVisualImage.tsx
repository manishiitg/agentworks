import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { authorChatVisual } from '../components/ui/chatVisualAuthoring'
import { ChatElementBlock } from '../components/ui/ChatElement'
import { MarkdownRenderer } from '../components/ui/MarkdownRenderer'
import { applyAppearanceTokens } from '../contexts/appThemeTokens'
import { readTheme } from '../stores/appearanceTheme'
import { CHAT_VISUAL_IMAGE_WIDTH, decodeChatVisualImageFragment } from './chatVisualImageLink'

const PADDING = 24
const MAX_WIDTH = 2400

// Copy buttons, value toggles and scroll limits belong to the chat, not to the saved picture.
const imageStyles = `
  html, body { margin: 0; overflow: hidden; background: hsl(var(--background)); }
  [data-chat-visual-image] [data-diagram-export-controls] { display: none !important; }
  [data-chat-visual-image] [data-diagram-viewport] { max-height: none !important; overflow: visible !important; }
  [data-chat-visual-image] [data-chat-element="chart"] > details { display: none !important; }
  [data-chat-visual-image] figure, [data-chat-visual-image] section { margin-top: 0 !important; margin-bottom: 0 !important; }
`

/**
 * One chat visual alone, scaled to fit the window and centred, so a plain
 * window screenshot is the whole image (#4984): the Chrome extension captures
 * only the visible window, never the full page. It reads only its URL fragment
 * ({visual, theme}: the visual plus the person's mode, colours and fonts) and saves nothing.
 * `data-chat-visual-ready` on <html> reads "true" once drawn, "error" if not.
 */
export default function ChatVisualImage() {
  const { result, theme } = useMemo(() => {
    const link = decodeChatVisualImageFragment(window.location.hash) as { visual?: unknown; theme?: unknown } | null
    const result = link?.visual == null ? { error: 'This image link is incomplete. Ask the agent for a new one.' } : authorChatVisual(link.visual)
    return { result, theme: readTheme(link?.theme) }
  }, [])
  const source = 'markdown' in result ? result.markdown.replace(/^```chat-ui\n/, '').replace(/\n```$/, '') : ''
  const inner = useRef<HTMLDivElement>(null)
  const [layoutWidth, setLayoutWidth] = useState(CHAT_VISUAL_IMAGE_WIDTH)
  const [box, setBox] = useState({ scale: 1, width: 0, height: 0 })

  // The same mode class and colour tokens the app's ThemeProvider sets.
  useLayoutEffect(() => {
    const root = document.documentElement
    const mode = theme?.mode ?? 'light'
    root.classList.remove('light', 'dark'); root.classList.add(mode)
    root.dataset.theme = mode
    root.style.colorScheme = mode
    root.dataset.chatVisualReady = 'false'
    document.title = 'error' in result ? 'Visual unavailable' : 'Chat visual'
    return theme ? applyAppearanceTokens(root, theme, mode) : undefined
  }, [theme, result])

  // Fit the whole visual inside the window; offset sizes ignore the transform.
  useEffect(() => {
    const element = inner.current
    if (!element) return
    const measure = () => {
      // Narrow widgets (charts, cards) keep their chat width: crop the empty right side.
      const widget = element.querySelector<HTMLElement>('[data-chat-element]')
      const width = widget ? Math.min(element.offsetWidth, widget.offsetWidth + PADDING * 2) : element.offsetWidth
      const height = element.offsetHeight
      if (!width || !height) return
      const scale = Math.min(window.innerWidth / width, window.innerHeight / height)
      setBox({ scale, width: Math.floor(width * scale), height: Math.floor(height * scale) })
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    window.addEventListener('resize', measure)
    return () => { observer.disconnect(); window.removeEventListener('resize', measure) }
  }, [layoutWidth])

  // Ready once the widget is drawn, fonts are loaded and nothing still scrolls sideways.
  useEffect(() => {
    const root = document.documentElement
    if ('error' in result) { root.dataset.chatVisualReady = 'error'; return }
    let cancelled = false
    let stableSince = 0
    const started = Date.now()
    const timer = window.setInterval(() => {
      const element = inner.current
      if (cancelled || !element) return
      if (element.querySelector('[data-chat-element-error]')) { root.dataset.chatVisualReady = 'error'; window.clearInterval(timer); return }
      const drawn = element.querySelector('[data-chat-element]') && !element.querySelector('[data-chat-element-pending]')
      if (!drawn) { stableSince = 0; if (Date.now() - started > 15000) { root.dataset.chatVisualReady = 'error'; window.clearInterval(timer) } return }
      const viewport = element.querySelector<HTMLElement>('[data-diagram-viewport]')
      const overflow = viewport ? viewport.scrollWidth - viewport.clientWidth : 0
      if (overflow > 1 && layoutWidth < MAX_WIDTH) { stableSince = 0; setLayoutWidth(width => Math.min(MAX_WIDTH, width + overflow + 8)); return }
      if (!stableSince) { stableSince = Date.now(); return }
      if (Date.now() - stableSince < 400) return
      window.clearInterval(timer)
      // A timer, not animation frames: background tabs never run frames.
      void (document.fonts?.ready ?? Promise.resolve()).then(() => window.setTimeout(() => {
        if (!cancelled) root.dataset.chatVisualReady = 'true'
      }, 150))
    }, 100)
    return () => { cancelled = true; window.clearInterval(timer) }
  }, [result, layoutWidth])

  return <>
    <style>{imageStyles}</style>
    <main data-chat-visual-image className="flex h-screen w-screen items-center justify-center overflow-hidden bg-background text-foreground">
      <div style={{ width: box.width || undefined, height: box.height || undefined, overflow: 'hidden', flex: 'none' }}>
        <div ref={inner} style={{ width: layoutWidth, padding: PADDING, boxSizing: 'border-box', transform: `scale(${box.scale})`, transformOrigin: 'top left' }}>
          {'error' in result
            ? <p role="alert" className="text-sm">{result.error}</p>
            : <ChatElementBlock source={source} renderMarkdown={body => <MarkdownRenderer content={body} untrustedContent disablePathLinking />} />}
        </div>
      </div>
    </main>
  </>
}
