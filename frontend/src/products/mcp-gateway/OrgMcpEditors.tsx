import { useState } from 'react'
import { Copy } from 'lucide-react'
import { Button } from '../../components/ui/Button'
import { Checkbox } from '../../components/ui/checkbox'
import { Input } from '../../components/ui/Input'
import { SecretField } from '../../components/ui/SecretField'
import { companyAppsApi } from '../../api/companyApps'
import type { CompanyMCPAccessTarget } from './gatewayAdminApi'
import { gatewayErrorMessage } from './gatewayConsoleUtils'

function toggleTarget(list: string[], id: string): string[] {
  return list.includes(id) ? list.filter(x => x !== id) : [...list, id]
}

export function OrgMcpAccessEditor({
  testId,
  name,
  accessMode,
  onAccessModeChange,
  accessTeams,
  onAccessTeamsChange,
  accessUsers,
  onAccessUsersChange,
  linkedKey,
  onLinkedKeyChange,
  availableTeams,
  availableUsers,
  availableKeys,
  showReadOnly,
  readOnly,
  onReadOnlyChange,
  legacyGroups,
  saving,
  onSave,
  onCancel,
  switchToEachLabel,
  onSwitchToEach,
}: {
  testId: string
  name: string
  accessMode: 'organization' | 'scoped'
  onAccessModeChange: (mode: 'organization' | 'scoped') => void
  accessTeams: string[]
  onAccessTeamsChange: (next: string[]) => void
  accessUsers: string[]
  onAccessUsersChange: (next: string[]) => void
  linkedKey: string
  onLinkedKeyChange: (next: string) => void
  availableTeams: CompanyMCPAccessTarget[]
  availableUsers: CompanyMCPAccessTarget[]
  availableKeys: string[]
  showReadOnly?: boolean
  readOnly?: boolean
  onReadOnlyChange?: (next: boolean) => void
  legacyGroups?: string[]
  saving: boolean
  onSave: () => void | Promise<void>
  onCancel: () => void
  switchToEachLabel?: string
  onSwitchToEach?: () => void | Promise<void>
}) {
  return (
    <div className="mt-3 space-y-3 rounded-lg border border-border bg-muted/25 p-3" data-testid={testId}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="inline-flex rounded-md bg-muted p-0.5 text-xs">
          <button
            type="button"
            onClick={() => onAccessModeChange('organization')}
            className={`rounded px-2.5 py-1 font-medium ${accessMode === 'organization' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
          >
            Everyone
          </button>
          <button
            type="button"
            onClick={() => onAccessModeChange('scoped')}
            className={`rounded px-2.5 py-1 font-medium ${accessMode === 'scoped' ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground'}`}
          >
            Specific teams &amp; people
          </button>
        </div>
        {showReadOnly && onReadOnlyChange && (
          <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-foreground">
            <Checkbox checked={readOnly === true} onCheckedChange={checked => onReadOnlyChange(checked === true)} />
            <span>Read tools only</span>
          </label>
        )}
      </div>

      {accessMode === 'scoped' && (
        <div className="space-y-2.5">
          <div>
            <p className="mb-1.5 text-[11px] font-medium text-muted-foreground">Organization teams</p>
            {availableTeams.length === 0 ? (
              <p className="text-xs text-muted-foreground">No Organization teams yet. Create one in Organization › Teams.</p>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {availableTeams.map(team => {
                  const selected = accessTeams.includes(team.id)
                  return (
                    <button
                      key={team.id}
                      type="button"
                      aria-pressed={selected}
                      onClick={() => onAccessTeamsChange(toggleTarget(accessTeams, team.id))}
                      className={`rounded-full border px-2.5 py-1 text-xs font-medium transition-colors ${
                        selected
                          ? 'border-primary bg-primary/10 text-primary'
                          : 'border-border bg-background text-muted-foreground hover:text-foreground'
                      }`}
                    >
                      {team.name}
                    </button>
                  )
                })}
              </div>
            )}
          </div>

          <div>
            <p className="mb-1.5 text-[11px] font-medium text-muted-foreground">People</p>
            {availableUsers.length === 0 ? (
              <p className="text-xs text-muted-foreground">No active users found.</p>
            ) : (
              <div className="flex flex-wrap gap-1.5">
                {availableUsers.map(person => {
                  const selected = accessUsers.includes(person.id)
                  const label = person.name || person.email || person.id
                  return (
                    <button
                      key={person.id}
                      type="button"
                      aria-pressed={selected}
                      onClick={() => onAccessUsersChange(toggleTarget(accessUsers, person.id))}
                      className={`rounded-full border px-2.5 py-1 text-xs font-medium transition-colors ${
                        selected
                          ? 'border-primary bg-primary/10 text-primary'
                          : 'border-border bg-background text-muted-foreground hover:text-foreground'
                      }`}
                    >
                      {label}
                    </button>
                  )
                })}
              </div>
            )}
          </div>
        </div>
      )}

      <div>
        <label className="mb-1 block text-[11px] font-medium text-muted-foreground" htmlFor={`${testId}-linked-key`}>
          Linked Vault key (optional)
        </label>
        <select
          id={`${testId}-linked-key`}
          aria-label={`Linked Vault key for ${name}`}
          value={linkedKey}
          onChange={e => onLinkedKeyChange(e.target.value)}
          className="h-8 w-full max-w-xs rounded-md border border-input bg-background px-2 text-xs"
        >
          <option value="">None — no key linked</option>
          {linkedKey && !availableKeys.includes(linkedKey) && (
            <option value={linkedKey}>{linkedKey}</option>
          )}
          {availableKeys.map(keyName => (
            <option key={keyName} value={keyName}>
              {keyName}
            </option>
          ))}
        </select>
        <p className="mt-1 text-[11px] text-muted-foreground">
          {availableKeys.length > 0
            ? 'Automatically attached to a project when someone uses this MCP (for users who have access to that key).'
            : 'Add a key in Organization › Vault › Keys to link it here.'}
        </p>
      </div>

      {legacyGroups && legacyGroups.length > 0 && (
        <p className="text-[11px] text-muted-foreground">
          Currently granted via legacy access ({legacyGroups.join(', ')}). Saving replaces that with your selection above.
        </p>
      )}

      <div className="flex flex-wrap items-center gap-2 pt-1">
        <Button size="sm" disabled={saving} onClick={() => void onSave()}>
          {saving ? 'Saving…' : 'Save access'}
        </Button>
        <Button size="sm" variant="ghost" disabled={saving} onClick={onCancel}>
          Cancel
        </Button>
        {switchToEachLabel && onSwitchToEach && (
          <Button
            size="sm"
            variant="outline"
            className="ml-auto"
            disabled={saving}
            onClick={() => void onSwitchToEach()}
          >
            {switchToEachLabel}
          </Button>
        )}
      </div>
    </div>
  )
}

export function OrgAppOAuthSetupForm({
  name,
  appKey,
  configured,
  redirectURI,
  onSaved,
  onCancel,
}: {
  name: string
  appKey: string
  configured: boolean
  redirectURI: string
  onSaved: () => Promise<void>
  onCancel: () => void
}) {
  const [clientID, setClientID] = useState('')
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [copied, setCopied] = useState('')
  const canSave = !busy && !!clientID.trim() && !!secret.trim()

  const save = async () => {
    if (!canSave) return
    setBusy(true)
    setError('')
    try {
      await companyAppsApi.saveApp(appKey, clientID.trim(), secret.trim())
      setSecret('')
      await onSaved()
    } catch (cause) {
      setError(gatewayErrorMessage(cause))
    } finally {
      setBusy(false)
    }
  }

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(redirectURI)
      setCopied('Copied.')
    } catch {
      setCopied('Could not copy. Select the address and copy it.')
    }
  }

  return (
    <form
      aria-label={`${name} organization OAuth app`}
      data-testid={`org-app-oauth-${name}`}
      className="mt-3 space-y-3 rounded-lg border border-border bg-muted/25 p-3 text-sm"
      onSubmit={event => {
        event.preventDefault()
        void save()
      }}
    >
      <ol className="list-decimal space-y-2 pl-5 text-xs leading-5">
        <li>
          Create an OAuth app in {name}’s developer settings and add this redirect address:
          {redirectURI && (
            <div className="mt-1.5 flex items-start gap-2 rounded-md border border-border bg-background p-2">
              <code className="min-w-0 flex-1 break-all text-xs">{redirectURI}</code>
              <Button type="button" variant="ghost" size="xs" aria-label={`Copy ${name} redirect URL`} onClick={() => void copy()}>
                <Copy aria-hidden="true" className="h-3.5 w-3.5" />
                Copy
              </Button>
            </div>
          )}
          {copied && (
            <p role="status" className="mt-1 text-[11px] text-muted-foreground">
              {copied}
            </p>
          )}
        </li>
        <li>Paste the app’s client ID and secret.</li>
      </ol>
      <label className="block text-xs font-medium">
        Client ID
        <Input
          aria-label={`${name} client ID`}
          value={clientID}
          disabled={busy}
          onChange={event => setClientID(event.target.value)}
          autoComplete="off"
        />
      </label>
      <SecretField
        label="Client secret"
        value={secret}
        onChange={setSecret}
        disabled={busy}
        placeholder={configured ? 'Saved · enter a new secret to change it' : 'Never shown again after saving'}
      />
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" size="sm" disabled={!canSave}>
          {busy ? 'Saving…' : `Save ${name} app`}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
      </div>
    </form>
  )
}
