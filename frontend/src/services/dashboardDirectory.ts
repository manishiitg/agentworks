import api from './api'
import { sharedReportLink } from '../utils/sharedLinks'
import { currentProductRoute } from '../utils/productRoutes'

export type DashboardDirectoryEntry = {
  dashboard_id: string
  project_id?: string
  product: 'crew' | 'workflow'
  title?: string
  /** The page's own description and icon (emoji or data:image URL), and whether it has a cover image (#8954, #8960). */
  description?: string
  icon?: string
  has_image?: boolean
  resource_id?: string
  workspace: string
  project_title?: string
  document_path: string
  short_path?: string
  can_edit?: boolean
  artifact?: boolean
  motion?: boolean
  managed?: boolean
  shared_with_me: boolean
}

type DashboardPage = {
  dashboards: DashboardDirectoryEntry[]
  next_offset: number
  has_more: boolean
  unavailable_projects?: string[]
}

export function dashboardDisplayName(row: DashboardDirectoryEntry): string {
  const title = row.title?.trim()
  return (!title || /^index(?:\.html?)?$/i.test(title)) ? row.project_title?.trim() || 'Artifact' : title
}

export function dashboardDirectoryLink(row: DashboardDirectoryEntry): string {
  return row.short_path || sharedReportLink(window.location.origin, row.workspace, row.document_path)
}

/** The website directory and Ctrl+K use the same current-access inventory.
 * No global cache: rows must not survive a server/account switch. */
export async function loadDashboardDirectory(signal?: AbortSignal): Promise<{ dashboards: DashboardDirectoryEntry[]; partial: boolean }> {
  const dashboards: DashboardDirectoryEntry[] = []
  let offset = 0
  let partial = false
  for (;;) {
    const { data } = await api.post<DashboardPage>('/api/dashboards', { action: 'list', limit: 200, offset }, { signal })
    signal?.throwIfAborted()
    dashboards.push(...data.dashboards)
    partial ||= Boolean(data.unavailable_projects?.length)
    if (!data.has_more) return { dashboards, partial }
    if (data.next_offset <= offset) throw new Error('App list did not advance')
    offset = data.next_offset
  }
}

/** Only report links clicked inside a product workspace use its app panel.
 * The standalone report route remains the entry point for shared links. */
export function dashboardWorkspaceLink(href: string): { workspace: string; document: string } | { code: string } | null {
  if (!currentProductRoute()) return null
  try {
    const url = new URL(href, window.location.href)
    const short = /^\/d\/([2-9a-hj-km-np-z]{10})$/.exec(url.pathname)
    // On the Mac app, an Artifact's link is its Team server copy (#8988): same code, so it still reads as this
    // project's page (and gets its Team chip, which the Mac's server answers only for its own pages).
    const teamCopy = short && url.protocol === 'https:' && MAC_LOCAL_HOSTS.has(window.location.hostname)
    if (url.origin !== window.location.origin && !teamCopy) return null
    if (short) return { code: short[1] }
    if (url.pathname !== '/report') return null
    const encoded = url.searchParams.get('path')
    if (!encoded) return null
    const workspace = new TextDecoder('utf-8', { fatal: true }).decode(Uint8Array.from(atob(encoded), ch => ch.charCodeAt(0)))
    return { workspace, document: url.searchParams.get('document') || 'db/reports/index.html' }
  } catch { return null }
}

const MAC_LOCAL_HOSTS = new Set(['localhost', '127.0.0.1', '[::1]'])

/** Rewrites an app or artifact link inside a Mac-relayed chat (including Mac localhost URLs)
 * to a same-origin route carrying `mac_project` so mobile/web can stream it from the owner's Mac (#6517). */
export function macRelayedDashboardLink(href: string, macProjectId?: string): { path: string; isLocalHost: boolean } | null {
  const project = macProjectId?.trim()
  if (!project) return null
  try {
    const url = new URL(href, window.location.href)
    const isLocalHost = MAC_LOCAL_HOSTS.has(url.hostname) && url.origin !== window.location.origin
    const isSameOrigin = url.origin === window.location.origin
    if (!isLocalHost && !isSameOrigin) return null
    if (/^\/d\/[2-9a-hj-km-np-z]{10}$/.test(url.pathname)) {
      const params = new URLSearchParams(url.search)
      params.set('mac_project', project)
      return { path: `${url.pathname}?${params.toString()}${url.hash}`, isLocalHost }
    }
    if (url.pathname === '/report' && url.searchParams.has('path')) {
      const params = new URLSearchParams(url.search)
      params.set('mac_project', project)
      return { path: `/report?${params.toString()}${url.hash}`, isLocalHost }
    }
    return null
  } catch { return null }
}

/** A teammate's Artifact link: the maker's own address (often their Mac's localhost) becomes this app's /d/<code>,
 * which opens the Team copy. owner names whom to ask when there is none. */
export function teammateArtifactLink(href: string, owner?: string): string | null {
  try {
    const url = new URL(href, window.location.href)
    const here = url.origin === window.location.origin
    const theirMac = MAC_LOCAL_HOSTS.has(url.hostname) && !MAC_LOCAL_HOSTS.has(window.location.hostname)
    if (!(here && owner) && !theirMac) return null
    if (!/^\/d\/[2-9a-hj-km-np-z]{10}$/.test(url.pathname)) return null
    return `${window.location.origin}${url.pathname}${owner ? `?owner=${encodeURIComponent(owner)}` : ''}`
  } catch { return null }
}
