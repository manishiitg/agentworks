import { Server } from 'lucide-react'

// Start at icon width. Only the room left after the adjacent names goes to the machine.
export function SSHMachineBadge({ name, title, color, size = 'project' }: {
  name?: string
  title: string
  color?: string
  size?: 'chat' | 'project' | 'directory'
}) {
  const labelWidth = size === 'chat' ? 'max-w-12' : size === 'directory' ? 'max-w-20' : 'max-w-16'
  return (
    <span
      title={title}
      aria-label={title}
      onClick={async event => {
        if (!('pointerType' in event.nativeEvent) || event.nativeEvent.pointerType !== 'touch') return
        event.stopPropagation()
        // Terminal rows also import this badge without initializing chat.
        const { useChatStore } = await import('../stores/useChatStore')
        useChatStore.getState().addToast(title, 'info')
      }}
      className={`inline-flex flex-1 max-w-max ${color ? 'min-w-7' : 'min-w-5'} items-center gap-0.5 rounded bg-muted px-1 py-0.5 text-[10px] leading-none text-muted-foreground ${size === 'chat' ? 'font-normal' : 'font-medium'}`}
    >
      {color && <span className="h-1.5 w-1.5 shrink-0 rounded-full" style={{ backgroundColor: color }} aria-hidden="true" />}
      <Server aria-hidden="true" className="h-2.5 w-2.5 shrink-0" />
      {name && <span className={`truncate ${labelWidth}`}>{name}</span>}
    </span>
  )
}
