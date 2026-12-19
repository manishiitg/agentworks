import type { ReactNode } from 'react'

/** An agent's own icon (#9057): its emoji or small picture, or what the list showed before when it has none. */
export function AgentFace({ icon, className = 'size-5 text-sm', children = null }: { icon?: string; className?: string; children?: ReactNode }) {
  if (!icon) return <>{children}</>
  if (icon.startsWith('data:image/')) return <img src={icon} alt="" data-testid="agent-face" className={`shrink-0 rounded-md object-cover ${className}`} />
  return <span aria-hidden="true" data-testid="agent-face" className={`inline-grid shrink-0 place-items-center leading-none ${className}`}>{icon}</span>
}

const SIDE = 64

/** A chosen picture as a small square the server accepts; the original never leaves the browser. */
export async function shrinkAgentPicture(file: File): Promise<string> {
  const url = URL.createObjectURL(file)
  try {
    const image = new Image()
    image.src = url
    await image.decode()
    const side = Math.min(image.naturalWidth, image.naturalHeight)
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = SIDE
    const ctx = canvas.getContext('2d')
    if (!ctx || !side) throw new Error('no picture')
    ctx.fillStyle = 'white'
    ctx.fillRect(0, 0, SIDE, SIDE)
    ctx.drawImage(image, (image.naturalWidth - side) / 2, (image.naturalHeight - side) / 2, side, side, 0, 0, SIDE, SIDE)
    return canvas.toDataURL('image/jpeg', 0.88)
  } finally {
    URL.revokeObjectURL(url)
  }
}
