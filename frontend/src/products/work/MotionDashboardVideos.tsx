import { useCallback, useEffect, useRef, useState } from 'react'
import { Clapperboard, Download, Film, Loader2, Play, X } from 'lucide-react'
import api from '../../services/api'
import { useChatStore } from '../../stores/useChatStore'

/** A motion dashboard's videos (owner, 9 Dec, approved mockup `motion-dashboards`): "Export video" for the people who
 * build the project, and "Videos (N)" for everyone who can open the dashboard. The server decides who may export and
 * which videos are listed; this only shows them. */

type Video = { export_id: string; status: 'completed' | 'running' | 'failed'; created_by_name: string; created_at: number; duration_s?: number; theme?: string; width?: number; height?: number; error?: string }
type Page = { dashboardId: string; resourceId: string }

const headerButton = 'inline-flex h-8 items-center gap-1.5 rounded-md border border-border bg-background/95 px-2.5 text-xs font-medium text-muted-foreground shadow-sm backdrop-blur-sm transition-colors hover:bg-muted hover:text-foreground'

/** The open page's dashboard when it is a motion dashboard, from the same list the left menu reads. */
export function useMotionPage(workspace: string, path?: string): Page | null {
  const [page, setPage] = useState<Page | null>(null)
  useEffect(() => {
    let active = true
    setPage(null)
    void api.post<{ dashboards?: { dashboard_id?: string; document_path?: string; motion?: boolean; resource_id?: string }[] }>('/api/dashboards', { workspace, action: 'list' })
      .then(({ data }) => {
        const row = (data.dashboards || []).find(item => path ? item.document_path === path : item.dashboard_id === 'overview')
        if (active && row?.motion && row.dashboard_id && row.resource_id) setPage({ dashboardId: row.dashboard_id, resourceId: row.resource_id })
      }).catch(() => { /* an ordinary page without videos */ })
    return () => { active = false }
  }, [workspace, path])
  return page
}

function videoFile(page: Page, id: string, file: 'animation.mp4' | 'final-frame.png') {
  return `/api/dashboards/${encodeURIComponent(page.resourceId)}/videos/${encodeURIComponent(id)}/${file}`
}

function useBlobURL(url: string | null) {
  const [src, setSrc] = useState<string>()
  useEffect(() => {
    if (!url) return
    let made = ''
    let active = true
    void api.get<Blob>(url, { responseType: 'blob' }).then(({ data }) => { if (active) { made = URL.createObjectURL(data); setSrc(made) } }).catch(() => {})
    return () => { active = false; if (made) URL.revokeObjectURL(made) }
  }, [url])
  return src
}

async function download(page: Page, video: Video) {
  try {
    const { data } = await api.get<Blob>(videoFile(page, video.export_id, 'animation.mp4'), { responseType: 'blob' })
    const url = URL.createObjectURL(data)
    const link = document.createElement('a')
    link.href = url
    link.download = `${page.dashboardId}-${new Date(video.created_at * 1000).toISOString().slice(0, 10)}.mp4`
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch {
    useChatStore.getState().addToast('Could not download this video.', 'error')
  }
}

const length = (seconds?: number) => seconds ? `${Math.floor(seconds / 60)}:${String(Math.round(seconds % 60)).padStart(2, '0')}` : ''
const when = (unix: number) => new Date(unix * 1000).toLocaleString([], { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })

function Picture({ page, video }: { page: Page; video: Video }) {
  const src = useBlobURL(video.status === 'completed' ? videoFile(page, video.export_id, 'final-frame.png') : null)
  return <div className="flex h-14 w-24 shrink-0 items-center justify-center overflow-hidden rounded-md border border-border bg-muted">
    {src ? <img src={src} alt="" className="h-full w-full object-cover"/> : <Film className="h-4 w-4 text-muted-foreground"/>}
  </div>
}

function Player({ page, video, onClose }: { page: Page; video: Video; onClose: () => void }) {
  const src = useBlobURL(videoFile(page, video.export_id, 'animation.mp4'))
  return <div className="space-y-2">
    <div className="flex items-center justify-between text-xs text-muted-foreground">
      <span>{when(video.created_at)} · {video.created_by_name}{video.duration_s ? ` · ${length(video.duration_s)}` : ''}</span>
      <button type="button" onClick={onClose} aria-label="Close video" className="rounded p-1 hover:bg-muted hover:text-foreground"><X className="h-3.5 w-3.5"/></button>
    </div>
    <div className="flex aspect-video items-center justify-center overflow-hidden rounded-md border border-border bg-muted">
      {src ? <video src={src} controls autoPlay className="h-full w-full"/> : <Loader2 className="h-5 w-5 animate-spin text-muted-foreground"/>}
    </div>
    <button type="button" onClick={() => void download(page, video)} className={headerButton}><Download className="h-3.5 w-3.5"/>Download</button>
  </div>
}

export function MotionDashboardVideoActions({ workspace, page }: { workspace: string; page: Page }) {
  const [videos, setVideos] = useState<Video[]>([])
  const [canExport, setCanExport] = useState(false)
  const [panel, setPanel] = useState<'export' | 'videos' | null>(null)
  const [playing, setPlaying] = useState<Video | null>(null)
  const [recording, setRecording] = useState<{ id: string; started: number } | null>(null)
  const [failure, setFailure] = useState('')
  const [now, setNow] = useState(Date.now())
  const [theme, setTheme] = useState<'dark' | 'light'>(() => document.documentElement.classList.contains('dark') ? 'dark' : 'light')
  const size = { width: Math.min(3840, Math.max(320, Math.round(window.innerWidth))), height: Math.min(3840, Math.max(180, Math.round(window.innerHeight))) }
  const timer = useRef<number | undefined>(undefined)

  const load = useCallback(async () => {
    const { data } = await api.get<{ videos: Video[]; can_export: boolean }>(`/api/dashboards/${encodeURIComponent(page.resourceId)}/videos`)
    setVideos(data.videos || [])
    setCanExport(Boolean(data.can_export))
    return data.videos || []
  }, [page.resourceId])
  useEffect(() => { void load().catch(() => {}) }, [load])
  useEffect(() => () => window.clearTimeout(timer.current), [])
  useEffect(() => {
    if (!recording) return
    const tick = window.setInterval(() => setNow(Date.now()), 1000)
    return () => window.clearInterval(tick)
  }, [recording])

  const poll = useCallback((id: string) => {
    timer.current = window.setTimeout(async () => {
      try {
        const { data } = await api.post<{ status: string; error?: string }>('/api/dashboards', { action: 'export_motion', workspace, dashboard_id: page.dashboardId, export_id: id })
        if (data.status === 'running') { poll(id); return }
        setRecording(null)
        const listed = await load()
        if (data.status === 'completed') { setPlaying(listed.find(video => video.export_id === id) || null); setPanel('videos') }
        else setFailure(data.error || 'The video could not be made.')
      } catch { poll(id) }
    }, 3000)
  }, [workspace, page.dashboardId, load])

  const start = async () => {
    setFailure('')
    try {
      const { data } = await api.post<{ export_id: string }>('/api/dashboards', { action: 'export_motion', workspace, dashboard_id: page.dashboardId, submission_id: crypto.randomUUID(), theme, viewport_width: size.width, viewport_height: size.height })
      setRecording({ id: data.export_id, started: Date.now() })
      setPanel('export')
      poll(data.export_id)
    } catch (error) {
      const message = (error as { response?: { data?: { message?: string; error?: string } } }).response?.data
      setFailure(message?.message || message?.error || 'The video could not be started.')
    }
  }

  const finished = videos.filter(video => video.status === 'completed')
  const elapsed = recording ? Math.max(0, Math.round((now - recording.started) / 1000)) : 0
  return <div className="relative flex flex-col gap-1 border-t border-border pt-1 [&>button]:border-0 [&>button]:shadow-none">
    {canExport && <button type="button" onClick={() => setPanel(panel === 'export' ? null : 'export')} className={headerButton} aria-expanded={panel === 'export'}>
      {recording ? <Loader2 className="h-3.5 w-3.5 animate-spin"/> : <Clapperboard className="h-3.5 w-3.5"/>}{recording ? 'Recording…' : 'Export video'}
    </button>}
    <button type="button" onClick={() => setPanel(panel === 'videos' ? null : 'videos')} className={headerButton} aria-expanded={panel === 'videos'}>
      <Film className="h-3.5 w-3.5"/>Videos ({finished.length})
    </button>
    {panel && <div className="absolute right-0 top-full z-40 max-h-[55dvh] w-[360px] max-w-[85vw] overflow-y-auto rounded-lg border border-border bg-popover p-3 text-popover-foreground shadow-lg">
      {panel === 'export' && <div className="space-y-3 text-xs">
        <p className="text-sm font-semibold">Export video</p>
        {recording ? <div className="space-y-2">
          <p className="flex items-center gap-2"><Loader2 className="h-3.5 w-3.5 animate-spin"/>Recording… {length(elapsed) || '0:00'}</p>
          <p className="text-muted-foreground">You can keep working; it plays here when it’s ready.</p>
        </div> : <>
          <div className="flex items-center justify-between"><span className="text-muted-foreground">Theme</span>
            <span className="inline-flex rounded-md border border-border p-0.5">{(['dark', 'light'] as const).map(choice => <button key={choice} type="button" onClick={() => setTheme(choice)} className={`rounded px-2 py-0.5 capitalize ${theme === choice ? 'bg-muted text-foreground' : 'text-muted-foreground'}`}>{choice}</button>)}</span>
          </div>
          <div className="flex items-center justify-between"><span className="text-muted-foreground">Size</span><span>{size.width} × {size.height} (this window)</span></div>
          <div className="flex items-center justify-between"><span className="text-muted-foreground">Length</span><span>The whole playback</span></div>
          {failure && <p role="alert" className="rounded-md border border-destructive/40 bg-destructive/10 p-2 text-destructive">{failure} If the page didn’t finish loading its data, ask the agent in the project chat to fix it, then try again.</p>}
          <button type="button" onClick={() => void start()} className="inline-flex h-8 w-full items-center justify-center gap-1.5 rounded-md bg-primary text-xs font-medium text-primary-foreground hover:bg-primary/90"><Play className="h-3.5 w-3.5"/>{failure ? 'Try again' : 'Start'}</button>
        </>}
      </div>}
      {panel === 'videos' && <div className="space-y-3">
        <div className="flex items-center justify-between"><p className="text-sm font-semibold">Videos</p>
          <button type="button" onClick={() => { setPanel(null); setPlaying(null) }} aria-label="Close videos" className="rounded p-1 text-muted-foreground hover:bg-muted hover:text-foreground"><X className="h-3.5 w-3.5"/></button>
        </div>
        {playing && <Player page={page} video={playing} onClose={() => setPlaying(null)}/>}
        {!finished.length && <p className="text-xs text-muted-foreground">No videos yet.{canExport ? ' Use Export video to make one.' : ' The people who build this project can make one.'}</p>}
        <div className="max-h-[50vh] space-y-2 overflow-y-auto">
          {finished.map(video => <div key={video.export_id} className="flex items-center gap-2.5">
            <button type="button" onClick={() => setPlaying(video)} aria-label="Play video" className="relative"><Picture page={page} video={video}/><Play className="absolute inset-0 m-auto h-4 w-4 text-primary-foreground drop-shadow"/></button>
            <div className="min-w-0 flex-1 text-xs">
              <p className="truncate font-medium">{when(video.created_at)}</p>
              <p className="truncate text-muted-foreground">{video.created_by_name}{video.duration_s ? ` · ${length(video.duration_s)}` : ''}{video.theme ? ` · ${video.theme}` : ''}</p>
            </div>
            <button type="button" onClick={() => void download(page, video)} aria-label="Download video" className="rounded p-1.5 text-muted-foreground hover:bg-muted hover:text-foreground"><Download className="h-3.5 w-3.5"/></button>
          </div>)}
        </div>
      </div>}
    </div>}
  </div>
}
