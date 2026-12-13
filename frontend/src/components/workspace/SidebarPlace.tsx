import { Cloud, Laptop, Server } from 'lucide-react'
import { useConnectedWorkStore } from '../../stores/useConnectedWorkStore'
import { isLocalDeployment } from '../../products/productSurfaceConfig'

export function SidebarPlace({connection}: {connection?:string}) {
  const target = useConnectedWorkStore(s => s.connections.find(c => c.id === connection))
  const machine = target?.kind === 'ssh'
  const local = !connection && isLocalDeployment()
  const Icon = machine ? Server : local ? Laptop : Cloud
  const label = machine ? target?.name || 'Dev box' : local ? 'This Mac' : connection && !target ? 'Remote' : 'Online'
  return <span title={target?.name || label} className="ml-auto inline-flex max-w-[46%] shrink-0 items-center gap-1 rounded bg-muted px-1.5 py-0.5 text-[11px] text-muted-foreground">
    <Icon className="size-3 shrink-0" aria-hidden="true"/><span className="truncate">{label}</span>
  </span>
}
