import { ChevronDown } from 'lucide-react'
import { type DirectRemoteMethod } from '../../services/api'
import { Button } from '../../components/ui/Button'
import { type RemoteServerBinding } from './DirectRemoteServerSection'
import { RemoteControlPhoneQr } from './RemoteControlPhoneQr'

interface RemoteControlQrSectionProps {
  projectId: string
  reachLink: string
  reachHost: string
  isLocalMode: boolean
  directConnectionId?: string
  serverBinding: RemoteServerBinding | null
  showQr: boolean
  onToggleQr: () => void
  onDirectRedeemed: () => void
}

export function RemoteControlQrSection({
  projectId,
  reachLink,
  reachHost,
  isLocalMode,
  directConnectionId,
  serverBinding,
  showQr,
  onToggleQr,
  onDirectRedeemed,
}: RemoteControlQrSectionProps) {
  return (
    <div className="border-t border-border pt-2.5">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-2 pb-2 text-sm">
        <div className="min-w-0 flex-1">
          <p className="font-semibold">Website and phone</p>
          <p className="truncate font-mono text-[11.5px] text-muted-foreground">{reachHost || reachLink}</p>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <Button
            className="h-7 rounded-full px-3"
            size="sm"
            variant="outline"
            onClick={() => window.open(reachLink, '_blank', 'noopener,noreferrer')}
          >
            Open
          </Button>
          <Button
            className="h-7 rounded-full px-3"
            size="sm"
            variant="outline"
            aria-expanded={showQr}
            aria-controls={`rc-phone-code-${projectId}`}
            onClick={onToggleQr}
          >
            {showQr ? 'Hide QR' : 'QR for phone'}
          </Button>
        </div>
      </div>

      {showQr && (
        <div id={`rc-phone-code-${projectId}`}>
          <RemoteControlPhoneQr
            reachLink={reachLink}
            targetProjectId={!isLocalMode && serverBinding?.peerProjectId ? serverBinding.peerProjectId : projectId}
            desktopConnectionId={!isLocalMode ? serverBinding?.connectionId : undefined}
            directRemote={isLocalMode}
            directRemoteConnectionId={isLocalMode ? directConnectionId : undefined}
            onRedeemed={isLocalMode ? onDirectRedeemed : undefined}
          />
        </div>
      )}
    </div>
  )
}

interface RemoteControlDetailsProps {
  isLocalMode: boolean
  isSSHMachine?: boolean
  activeDirectMethod: DirectRemoteMethod
  thisComputerLabel: string
  serverReach?: { who: string; how: string }[]
  serverKept?: string
  hasServerCopies: boolean
  onOpenTeam?: () => void
}

export function RemoteControlDetails({
  isLocalMode,
  isSSHMachine = false,
  activeDirectMethod,
  thisComputerLabel,
  serverReach,
  serverKept,
  hasServerCopies,
  onOpenTeam,
}: RemoteControlDetailsProps) {
  return (
    <details className="group border-t border-border pt-2">
      <summary className="flex cursor-pointer list-none items-center justify-between text-xs font-medium text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
        <span>Details · who can reach this</span>
        <ChevronDown aria-hidden="true" className="h-3.5 w-3.5 transition-transform group-open:rotate-180" />
      </summary>
      <div className="mt-2 space-y-2 text-xs">
        {isLocalMode ? (
          <dl className="divide-y divide-border">
            <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
              <dt className="font-medium text-foreground">You, from phone</dt>
              <dd className="text-muted-foreground">
                {activeDirectMethod === 'tailscale'
                  ? `From any device on your Tailscale network while ${thisComputerLabel} is ${isSSHMachine ? 'running (even when your laptop is off)' : 'awake'}.`
                  : `Scan a one-time QR code while ${thisComputerLabel} is ${isSSHMachine ? 'running (works even when your laptop is off)' : 'awake'}.`}
              </dd>
            </div>
            <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
              <dt className="font-medium text-foreground">Everyone else</dt>
              <dd className="text-muted-foreground">Blocked. Passwordless local login is off on this link.</dd>
            </div>
            <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
              <dt className="font-medium text-foreground">Your Team</dt>
              <dd className="text-muted-foreground">Add people under Team (uses a server).</dd>
            </div>
            <div className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
              <dt className="font-medium text-foreground">Kept online</dt>
              <dd className="text-muted-foreground">Nothing — direct tunnel only.</dd>
            </div>
          </dl>
        ) : (
          <>
            {!!serverReach?.length && (
              <dl className="divide-y divide-border">
                {serverReach.map(row => (
                  <div key={row.who} className="grid grid-cols-[38%_1fr] gap-2 py-1.5">
                    <dt className="font-medium text-foreground">{row.who}</dt>
                    <dd className="text-muted-foreground">{row.how}</dd>
                  </div>
                ))}
              </dl>
            )}
            {serverKept && (
              <p className="text-[11.5px] text-muted-foreground">
                {serverKept}
                {hasServerCopies && onOpenTeam && (
                  <> <button type="button" className="text-primary hover:underline" onClick={onOpenTeam}>What&apos;s kept on the server</button></>
                )}
              </p>
            )}
          </>
        )}
      </div>
    </details>
  )
}
