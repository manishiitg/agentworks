import { useEffect, useState } from 'react'
import { Loader2, Users } from 'lucide-react'
import api from '../../services/api'
import { useChatStore } from '../../stores/useChatStore'

type TeamShare = { can_share: boolean; shared: boolean }

// One read per link for a minute: the same link is often in several messages.
const reads = new Map<string, { at: number; state: Promise<TeamShare> }>()

function readTeamShare(code: string): Promise<TeamShare> {
  const cached = reads.get(code)
  if (cached && Date.now() - cached.at < 60_000) return cached.state
  const state = api.get<TeamShare>(`/api/dashboards/by-code/${code}/team`).then(response => response.data)
  reads.set(code, { at: Date.now(), state })
  state.catch(() => reads.delete(code))
  return state
}

/** Next to an Artifact's link in your own chat: Share with Team, or the mark that the Team already has it. The server
 * says which; when the project has a Team its Artifacts go to it by themselves on save (#7062, #7316). */
export function ArtifactTeamShare({ code }: { code: string }) {
  const [share, setShare] = useState<TeamShare>()
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    let active = true
    readTeamShare(code).then(state => { if (active) setShare(state) }, () => undefined)
    return () => { active = false }
  }, [code])
  if (!share?.can_share) return null
  if (share.shared) return <span role="img" aria-label="Shared with the Team" title="Shared with the Team" className="ml-1.5 inline-flex align-middle text-muted-foreground"><Users aria-hidden="true" className="h-3.5 w-3.5" /></span>
  const onShare = async () => {
    setBusy(true)
    try {
      await api.post(`/api/dashboards/by-code/${code}/team`, { mode: 'on' })
      reads.delete(code)
      setShare({ can_share: true, shared: true })
      useChatStore.getState().addToast('Shared with the Team', 'success')
    } catch (error) {
      const message = (error as { response?: { data?: { error?: { message?: string } } } }).response?.data?.error?.message
      useChatStore.getState().addToast(message || "This page couldn't be shared with the Team.", 'error')
    } finally { setBusy(false) }
  }
  return <button type="button" disabled={busy} onClick={() => void onShare()}
    className="ml-1.5 inline-flex items-center gap-1 rounded-md border border-border px-1.5 py-0.5 align-middle text-xs font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60">
    {busy ? <Loader2 aria-hidden="true" className="h-3 w-3 animate-spin" /> : <Users aria-hidden="true" className="h-3 w-3" />}Share with Team
  </button>
}
