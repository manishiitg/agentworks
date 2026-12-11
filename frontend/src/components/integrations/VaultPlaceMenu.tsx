import { useState } from 'react'
import { ChevronDown, Laptop, MonitorSmartphone } from 'lucide-react'
import { setVaultItemPlace, type ProjectVaultItem } from '../../api/projectVault'
import ConfirmationDialog from '../ui/ConfirmationDialog'

const THIS_MAC = 'This Mac only'
const ALL = 'All my computers'
const pill = 'inline-flex shrink-0 items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium'
const tone = (everywhere: boolean) => everywhere ? 'border-sky-500/35 bg-sky-500/10 text-sky-700 dark:text-sky-300' : 'border-border bg-muted text-foreground'

type MoveResult = { needs_replace?: boolean; message: string }

/** Whether one of the person's own keys or apps is on this Mac or on all their computers (#7107). */
export function VaultPlaceMenu({ item, ...rest }: {
  item: ProjectVaultItem
  disabled?: boolean
  onMoved: (message: string) => void | Promise<unknown>
  onError: (message: string) => void
}) {
  return <PlaceMenu {...rest} name={item.name} everywhere={Boolean(item.everywhere)} canMove={Boolean(item.can_move)} move={(place, replace) => setVaultItemPlace(item, place, replace)} />
}

/** "This Mac only" or "All my computers" for something of the person's own. The server decides which can be switched. */
export function PlaceMenu({ name, everywhere, canMove, disabled, move: send, onMoved, onError }: {
  name: string
  everywhere: boolean
  canMove: boolean
  disabled?: boolean
  move: (place: 'mac' | 'all', replace: boolean) => Promise<MoveResult>
  onMoved: (message: string) => void | Promise<unknown>
  onError: (message: string) => void
}) {
  const [busy, setBusy] = useState(false)
  const [confirm, setConfirm] = useState<{ place: 'mac' | 'all'; message: string } | null>(null)
  const Icon = everywhere ? MonitorSmartphone : Laptop

  if (!canMove) {
    return everywhere ? <span data-testid="vault-place" className={`${pill} ${tone(true)}`}><Icon className="h-3 w-3" aria-hidden="true" />{ALL}</span> : null
  }

  const move = async (place: 'mac' | 'all', replace = false) => {
    setBusy(true)
    onError('')
    try {
      const result = await send(place, replace)
      if (result.needs_replace) {
        setConfirm({ place, message: result.message })
        return
      }
      setConfirm(null)
      await onMoved(result.message)
    } catch (cause) {
      setConfirm(null)
      const data = (cause as { response?: { data?: { error?: string } } })?.response?.data
      onError(data?.error || `${name} could not be moved. Try again.`)
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <span data-testid="vault-place" className={`${pill} ${tone(everywhere)} relative focus-within:ring-1 focus-within:ring-ring ${busy ? 'opacity-60' : ''}`}>
        <Icon className="h-3 w-3" aria-hidden="true" />
        {busy ? 'Moving…' : everywhere ? ALL : THIS_MAC}
        <ChevronDown className="h-3 w-3" aria-hidden="true" />
        <select
          aria-label={`Where ${name} can be used`}
          title={everywhere ? 'Kept on your company server, for every computer you are signed in on' : 'Kept on this Mac'}
          className="absolute inset-0 h-full w-full cursor-pointer opacity-0"
          value={everywhere ? 'all' : 'mac'}
          disabled={disabled || busy}
          onChange={event => { void move(event.target.value as 'mac' | 'all') }}
        >
          <option value="mac">{THIS_MAC}</option>
          <option value="all">{ALL}</option>
        </select>
      </span>
      <ConfirmationDialog
        isOpen={confirm !== null}
        onClose={() => setConfirm(null)}
        onConfirm={() => { if (confirm) void move(confirm.place, true) }}
        title={`Replace ${name}?`}
        message={confirm?.message ?? ''}
        confirmText="Replace"
        type="warning"
        isLoading={busy}
        loadingText="Moving…"
      />
    </>
  )
}
