import { lazy, Suspense } from 'react'
import { X } from 'lucide-react'
import ModalPortal from './ui/ModalPortal'
import { useAppStore } from '../stores/useAppStore'
import { useAuthStore } from '../stores/useAuthStore'

const McpConnectBody = lazy(() => import('./topbar/McpConnectBody'))

/** Connect Claude, ChatGPT, Grok or another app to AgentWorks: one dialog, opened from a chat's More menu (#8639). */
export default function ConnectAiAppDialog() {
  const open = useAppStore(state => state.connectAiAppOpen)
  const setOpen = useAppStore(state => state.setConnectAiAppOpen)
  const user = useAuthStore(state => state.user)
  const isMultiUserMode = useAuthStore(state => state.isMultiUserMode)
  if (!open || !user) return null
  const close = () => setOpen(false)
  const codeReview = user.is_crew_reviewer === true || (user.is_admin === true && isMultiUserMode)
  return <ModalPortal><div className="fixed inset-0 z-[100] flex items-center justify-center bg-background/70 p-3 sm:p-8" onMouseDown={event => { if (event.target === event.currentTarget) close() }}>
    <div role="dialog" aria-modal="true" aria-labelledby="connect-ai-app-title" data-testid="connect-ai-app-dialog" onKeyDown={event => { if (event.key === 'Escape') { event.stopPropagation(); close() } }}
      className="flex max-h-[90dvh] w-full max-w-2xl flex-col rounded-xl border border-border bg-background p-4 shadow-xl sm:p-6">
      <header className="mb-4 flex items-start justify-between gap-3">
        <div><h2 id="connect-ai-app-title" className="text-xl font-semibold">Connect Claude, ChatGPT or Grok</h2><p className="mt-1 text-sm text-muted-foreground">Use AgentWorks from your own AI app with your own access.</p></div>
        <button type="button" aria-label="Close" onClick={close} className="rounded-md p-2 hover:bg-muted"><X className="h-4 w-4" /></button>
      </header>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <Suspense fallback={<p role="status" className="text-sm text-muted-foreground">Loading connection setup…</p>}><McpConnectBody codeReview={codeReview} onNavigate={close} /></Suspense>
      </div>
    </div>
  </div></ModalPortal>
}
