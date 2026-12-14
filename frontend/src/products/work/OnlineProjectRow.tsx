import { useState } from 'react'
import { ChevronRight, Cloud } from 'lucide-react'
import { createOnlineProjectForMac, forgetOnlineProjects, teamChanged, teamFailure, teamRequest, type TeamOnlineProject, type TeamTabView, type TeamTarget } from './teamApi'

export function OnlineProjectRow({ target, teamName, current, onOpen }: {
  target: TeamTarget
  teamName: string
  current?: TeamOnlineProject
  onOpen: (id: string) => void
}) {
  const [busy, setBusy] = useState(false)
  const [notice, setNotice] = useState('')
  const mac = target.localProject
  if (!current && !mac) return null

  async function open() {
    if (current) return onOpen(current.project_id)
    if (!mac) return
    setBusy(true)
    setNotice('')
    try {
      const made = await createOnlineProjectForMac(mac, teamName + ' online')
      forgetOnlineProjects(mac)
      teamChanged(mac)
      // Creation can succeed even when adding the Team failed. Never present that private project as shared.
      const view = await teamRequest<TeamTabView>(target, '/tab')
      if (!view.online_projects?.some(p => p.project_id === made.project_id && p.space !== 'mine')) {
        setNotice('Project created, but the Team isn’t linked yet. Try again.')
        return
      }
      onOpen(made.project_id)
    } catch (err) {
      setNotice(teamFailure(err).message || 'Could not open the online project. Try again.')
    } finally {
      setBusy(false)
    }
  }

  return <>
    <button type="button" disabled={busy} onClick={() => void open()}
      className="flex w-full min-w-0 items-center gap-2 rounded-md px-1.5 py-1 text-left text-xs hover:bg-background/40 disabled:opacity-60">
      <Cloud aria-hidden className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1 truncate">{current ? current.name : busy ? 'Creating…' : 'Create online project'}</span>
      {current && <span className="shrink-0 text-muted-foreground">· Online 24/7</span>}
      <ChevronRight aria-hidden className="h-3 w-3 shrink-0 text-muted-foreground" />
    </button>
    {notice && !current && <p role="status" className="text-xs">{notice}</p>}
  </>
}
