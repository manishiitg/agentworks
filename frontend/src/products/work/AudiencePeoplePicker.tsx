import { useState } from 'react'
import { Avatar } from '../../components/ui/Avatar'
import { Button } from '../../components/ui/Button'

export type AudienceMember = { user_id: string; name: string; avatar_url?: string; avatar_icon?: string; avatar_color?: string }

/**
 * Chosen people (#8197): tick the teammates who work in this chat. The server saves the list with the agent's one
 * sharing choice (POST /agent-rule share=chosen people=[…]) and checks each person is in the Team.
 */
export function AudiencePeoplePicker({ members, chosen, connection, busy, onSave, onCancel }: {
  members: AudienceMember[]
  chosen: string[]
  connection?: string
  busy?: boolean
  onSave: (people: string[]) => void
  onCancel: () => void
}) {
  const [picked, setPicked] = useState<string[]>(chosen)
  const toggle = (id: string) => setPicked(list => list.includes(id) ? list.filter(item => item !== id) : [...list, id])
  if (!members.length) return <div className="rounded-lg border border-border p-2.5 text-xs text-muted-foreground">
    <p>Nobody else is in this Team yet. Add people to the Team first.</p>
    <Button size="sm" variant="ghost" className="mt-2" onClick={onCancel}>Close</Button>
  </div>
  return <div role="group" aria-label="Choose people" className="rounded-lg border border-border p-2.5">
    <p className="text-xs font-medium text-foreground">Who works in this chat with you?</p>
    <ul className="my-1.5 max-h-40 overflow-y-auto">{members.map(person =>
      <li key={person.user_id}>
        <label className="flex cursor-pointer items-center gap-2 py-1 text-xs">
          <input type="checkbox" checked={picked.includes(person.user_id)} onChange={() => toggle(person.user_id)} />
          <Avatar {...person} connection={connection} className="h-5 w-5" />
          <span className="break-all">{person.name}</span>
        </label>
      </li>)}
    </ul>
    <div className="flex items-center gap-2">
      <Button size="sm" disabled={busy || !picked.length} onClick={() => onSave(picked)}>Share with {picked.length || 'them'}</Button>
      <Button size="sm" variant="ghost" onClick={onCancel}>Cancel</Button>
    </div>
  </div>
}
