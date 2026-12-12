import { Check } from 'lucide-react'
import { ACCOUNT_ACCENT_COLORS } from './AccountManageDrawer'
import { accountRelation } from './ProviderAccounts'
import { llmConfigService, type ProviderConnection } from '../../services/llm-config-api'
import { serverAccounts } from '../../services/serverAccounts'

export const ACCOUNT_COLOR_LABELS: Record<string, string> = {
  '#2f5d46': 'Forest',
  '#7c5cd6': 'Violet',
  '#2563eb': 'Blue',
  '#c2410c': 'Rust',
  '#b45309': 'Amber',
  '#0f766e': 'Teal',
}

/** Whether the current caller can change an account's accent colour in this place. */
export function canEditAccountColor(record: ProviderConnection): boolean {
  if (record.can_manage === true) return true
  return accountRelation(record) === 'own'
}

/** Save an account's accent colour (or "" to reset to server auto / none) on the right backend. */
export async function saveAccountAccentColor(
  record: ProviderConnection,
  hex: string,
  connection?: string,
): Promise<void> {
  if (connection) {
    await serverAccounts(connection).updateAccount(record.id, { accent_color: hex })
  } else if (accountRelation(record) === 'server') {
    await llmConfigService.updateServerAccount(record.provider, { accent_color: hex })
  } else {
    await llmConfigService.updateProviderConnection(record.id, { accent_color: hex })
  }
  window.dispatchEvent(new CustomEvent('provider-connections-changed', { detail: { refresh: false } }))
}

interface AccountColorSwatchesProps {
  pickedHex: string
  autoHex?: string
  disabled?: boolean
  size?: 'sm' | 'md'
  onSelect: (hex: string) => void
  testId?: string
}

/** Compact 1-click 6-swatch + Auto/None row matching the approved account-color-picker-ux mockup. */
export function AccountColorSwatches({
  pickedHex,
  autoHex = '',
  disabled = false,
  size = 'md',
  onSelect,
  testId,
}: AccountColorSwatchesProps) {
  const swatchSize = size === 'sm' ? 'h-4 w-4' : 'h-5 w-5'
  const checkSize = size === 'sm' ? 'h-2.5 w-2.5' : 'h-3 w-3'
  const pickedLower = pickedHex.toLowerCase()
  const autoLower = autoHex.toLowerCase()
  const resetLabel = autoHex ? 'Auto' : 'None'

  return (
    <div className="flex flex-wrap items-center gap-1.5" data-testid={testId}>
      {ACCOUNT_ACCENT_COLORS.map(hex => {
        const lower = hex.toLowerCase()
        const isPicked = pickedLower === lower
        const isAuto = !pickedLower && autoLower === lower
        const colorName = ACCOUNT_COLOR_LABELS[lower] || hex
        return (
          <button
            key={hex}
            type="button"
            disabled={disabled}
            aria-label={`Set colour ${colorName} (${hex})`}
            aria-pressed={isPicked}
            title={colorName}
            onPointerDown={event => event.stopPropagation()}
            onClick={event => {
              event.preventDefault()
              event.stopPropagation()
              onSelect(isPicked ? '' : hex)
            }}
            className={`flex ${swatchSize} items-center justify-center rounded-full border-2 transition-transform hover:scale-110 disabled:opacity-50 ${
              isPicked
                ? 'scale-110 border-foreground'
                : isAuto
                  ? 'border-foreground/60 ring-2 ring-foreground/20'
                  : 'border-transparent'
            }`}
            style={{ backgroundColor: hex }}
          >
            {isPicked && <Check className={`${checkSize} text-primary-foreground`} aria-hidden="true" />}
          </button>
        )
      })}
      <button
        type="button"
        disabled={disabled}
        aria-pressed={!pickedLower}
        onPointerDown={event => event.stopPropagation()}
        onClick={event => {
          event.preventDefault()
          event.stopPropagation()
          onSelect('')
        }}
        className={`rounded-full border px-2 py-0.5 text-[11px] transition-colors disabled:opacity-50 ${
          !pickedLower
            ? 'border-primary bg-primary/10 font-medium text-foreground'
            : 'border-border bg-muted text-muted-foreground hover:text-foreground'
        }`}
      >
        {resetLabel}
      </button>
    </div>
  )
}
