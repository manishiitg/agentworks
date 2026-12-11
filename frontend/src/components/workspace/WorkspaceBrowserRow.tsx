import { Monitor } from 'lucide-react'
import { WorkspaceContextRow as Row } from './WorkspaceContextCard'

/** The Browser entry shows the same connection the Browser panel reports. */
export function WorkspaceBrowserRow({ status, onClick }: { onClick: () => void; status: { label: string; name?: string } }) {
  return <Row icon={Monitor} hint={status.name} detail={status.label} onClick={onClick}>Browser</Row>
}
