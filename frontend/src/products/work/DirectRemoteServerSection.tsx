interface RemoteServerRouteRowProps {
  activeServerLabel: string
  canSwitchServer: boolean
  showOptions: boolean
  onToggleOptions: () => void
}

export function RemoteServerRouteRow({
  activeServerLabel,
  canSwitchServer,
  showOptions,
  onToggleOptions,
}: RemoteServerRouteRowProps) {
  return (
    <div className="flex flex-wrap items-center gap-1.5 rounded-lg border border-border bg-muted/25 px-2.5 py-1.5 text-xs">
      <span className="text-muted-foreground">Server</span>
      <span className="min-w-0 flex-1 truncate font-medium text-foreground" title={activeServerLabel}>
        {activeServerLabel}
      </span>
      {canSwitchServer && (
        <button
          type="button"
          className="font-medium text-primary hover:underline"
          onClick={onToggleOptions}
        >
          {showOptions ? 'Hide' : 'Change'}
        </button>
      )}
    </div>
  )
}
