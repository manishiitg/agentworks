import { useEffect, useState } from 'react'
import type { LucideIcon } from 'lucide-react'
import api from '../../services/api'

/** A page's own icon (#8954), set by whoever saved it: an emoji, or a data:image URL. Without one, the fallback. */
export function PageIcon({ icon, fallback: Fallback, className = 'h-4 w-4' }: { icon?: string; fallback: LucideIcon; className?: string }) {
  if (icon && /^data:image\//.test(icon)) return <img src={icon} alt="" aria-hidden="true" className={`${className} shrink-0 object-contain`} />
  if (icon) return <span aria-hidden="true" className={`${className} inline-flex shrink-0 items-center justify-center text-[0.95em] leading-none`}>{icon}</span>
  return <Fallback aria-hidden="true" className={`${className} shrink-0 text-muted-foreground`} />
}

/** A page's cover picture (#8960), read as the signed-in person; undefined until loaded or when it has none. */
export function usePageCoverImage(resourceId?: string, hasImage?: boolean) {
  const [src, setSrc] = useState<string>()
  useEffect(() => {
    if (!resourceId || !hasImage) return
    let made = ''
    let active = true
    void api.get<Blob>(`/api/dashboards/${encodeURIComponent(resourceId)}/image`, { responseType: 'blob' })
      .then(({ data }) => { if (active) { made = URL.createObjectURL(data); setSrc(made) } })
      .catch(() => undefined)
    return () => { active = false; if (made) URL.revokeObjectURL(made) }
  }, [resourceId, hasImage])
  return src
}
