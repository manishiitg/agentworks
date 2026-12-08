// "AI on this machine" (#6345): which coding tools an SSH machine has and whether each is signed in, with one click
// to install Claude Code (or Codex) for the machine's own account and sign it in. The machine's server decides what is
// installed and signed in (/api/llm-config/providers through the connection) and runs the install and the sign-in.
import { useCallback, useEffect, useState } from 'react'
import { CheckCircle2, CircleAlert, Loader2 } from 'lucide-react'
import GuidedProviderTerminal from '../../components/providers/GuidedProviderTerminal'
import { ServerSignIn } from '../../components/providers/ServerAccounts'
import llmConfigService, { providerApiErrorText, type ProviderSetupSession } from '../../services/llm-config-api'
import { serverAccounts } from '../../services/serverAccounts'
import type { DesktopConnection } from '../../services/desktopConnections'

/** The tools offered first when a machine has none: Claude Code first, Codex next; any other installable CLI follows. */
const PRIMARY_INSTALL_CHOICES = [{ id: 'claude-code', label: 'Claude Code' }, { id: 'codex-cli', label: 'Codex' }] as const
/** Every coding CLI whose own sign-in flow runs inside the app's terminal window (provider_setup.go). */
const CLI_SIGN_IN = new Set(['claude-code', 'codex-cli', 'cursor-cli', 'pi-cli', 'muse-cli', 'agy-cli'])

export type MachineTool = { id: string; label: string; installed: boolean; signedIn: boolean; canSignIn: boolean; installAvailable: boolean }

/** Every coding CLI the machine's server knows, in its own order, with what is installed and signed in there. */
export async function loadMachineTools(serverId: string): Promise<MachineTool[]> {
  const manifest = await llmConfigService.getProviderManifest(serverId)
  const order = manifest.provider_order || []
  return (manifest.providers || [])
    .filter(entry => entry.integration_kind === 'coding_agent' && entry.kind === 'local_cli')
    .sort((a, b) => (order.indexOf(a.id) + 1 || 999) - (order.indexOf(b.id) + 1 || 999))
    .map(entry => ({
      id: entry.id,
      label: entry.display_name || entry.id,
      installed: entry.runtime_available === true,
      signedIn: entry.runtime_available === true && entry.auth_configured === true,
      canSignIn: CLI_SIGN_IN.has(entry.id),
      installAvailable: entry.install_available === true,
    }))
}

/** True when the machine has at least one coding tool installed and signed in. */
export const machineReady = (tools: MachineTool[]) => tools.some(tool => tool.signedIn)

export function MachineAITools({ server, onReadyChange }: { server: DesktopConnection; onReadyChange?: (ready: boolean) => void }) {
  const [tools, setTools] = useState<MachineTool[] | null>(null)
  const [loadError, setLoadError] = useState('')
  const [installing, setInstalling] = useState<{ provider: string; session: ProviderSetupSession } | null>(null)
  const [installError, setInstallError] = useState<{ provider: string; text: string } | null>(null)
  const [signingIn, setSigningIn] = useState('')
  const api = serverAccounts(server.id)
  const label = (provider: string) => tools?.find(tool => tool.id === provider)?.label || PRIMARY_INSTALL_CHOICES.find(tool => tool.id === provider)?.label || provider

  const reload = useCallback(async () => {
    try {
      const next = await loadMachineTools(server.id)
      setTools(next); setLoadError('')
      onReadyChange?.(machineReady(next))
      return next
    } catch {
      setLoadError(`Couldn't check the AI tools on ${server.name}.`)
      return null
    }
  }, [server.id, server.name, onReadyChange])

  useEffect(() => { void reload() }, [reload])

  const install = async (provider: string) => {
    setInstallError(null); setSigningIn('')
    try {
      let session: ProviderSetupSession
      try { session = await api.startInstall(provider) } catch (error) {
        if ((error as { response?: { status?: number } })?.response?.status !== 409) throw error
        session = await api.startInstall(provider, true)
      }
      setInstalling({ provider, session })
    } catch (error) {
      setInstallError({ provider, text: providerApiErrorText(error, `Couldn't start installing ${label(provider)} on ${server.name}.`) })
    }
  }

  const installFinished = async (provider: string) => {
    setInstalling(null)
    const next = await reload()
    const tool = next?.find(item => item.id === provider)
    if (!tool?.installed) {
      setInstallError({ provider, text: `${label(provider)} didn't install on ${server.name}. The window above shows why; often the machine can't reach the internet. Install it on the machine yourself, then press Check again.` })
      return
    }
    // Installed: sign it in straight away, in the same place.
    if (!tool.signedIn) setSigningIn(provider)
  }

  if (loadError) return <div className="mt-2 text-xs text-destructive" role="alert">{loadError} <button type="button" className="underline" onClick={() => void reload()}>Check again</button></div>
  if (!tools) return <p className="mt-1 flex items-center gap-1.5 text-xs text-muted-foreground"><Loader2 className="h-3 w-3 animate-spin" />Checking the AI tools on {server.name}…</p>

  const shown = tools.filter(tool => tool.installed)
  // On Linux machines with npx, Pi reports runtime_available=true via npx fallback even when no coding CLI is
  // installed; keep the primary Install card visible until at least one non-Pi CLI (or any signed-in CLI) is present.
  const hasDedicatedCLI = shown.some(tool => tool.id !== 'pi-cli' || tool.signedIn)
  const installable = tools.filter(tool => !tool.installed && tool.installAvailable)
  const extraInstallable = installable.filter(tool => tool.id !== 'claude-code' && tool.id !== 'codex-cli')
  const other = installError?.provider === 'claude-code' ? 'codex-cli' : 'claude-code'
  return <div className="mt-2 space-y-2" data-testid="machine-ai-tools">
    {shown.length > 0 && <div className="divide-y divide-border rounded-lg border border-border">
      {shown.map(tool => <div key={tool.id} className="px-3 py-2">
        <div className="flex items-center gap-2">
          <div className="min-w-0 flex-1">
            <div className="text-sm font-medium">{tool.label}</div>
            <div className={`text-xs ${tool.signedIn ? 'text-emerald-600 dark:text-emerald-400' : 'text-amber-700 dark:text-amber-400'}`}>{tool.signedIn ? 'Signed in' : tool.canSignIn ? 'Installed, not signed in' : 'Installed. Add its key under Models & accounts.'}</div>
          </div>
          {!tool.signedIn && tool.canSignIn && signingIn !== tool.id && <button type="button" onClick={() => setSigningIn(tool.id)} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">Sign in</button>}
        </div>
        {signingIn === tool.id && <ServerSignIn server={server} provider={tool.id} accountId="" onDone={() => { setSigningIn(''); void reload() }} />}
      </div>)}
    </div>}

    {!hasDedicatedCLI && !installing && !installError && <div className="rounded-lg border border-border bg-muted/40 px-3 py-2.5">
      <div className="text-sm font-medium">Install Claude Code</div>
      <p className="mt-0.5 text-xs text-muted-foreground">For your account on this machine only. No admin rights needed. Then sign in from this Mac.</p>
      <div className="mt-2 flex flex-wrap gap-1.5">
        <button type="button" onClick={() => void install('claude-code')} className="rounded-lg bg-primary px-2.5 py-1 text-xs font-medium text-primary-foreground">Install Claude Code</button>
        <button type="button" onClick={() => void install('codex-cli')} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">Codex instead</button>
        {extraInstallable.map(tool => (
          <button key={tool.id} type="button" onClick={() => void install(tool.id)} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">{tool.label}</button>
        ))}
      </div>
    </div>}

    {hasDedicatedCLI && installable.length > 0 && !installing && !installError && <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
      <span className="text-xs text-muted-foreground">Install another:</span>
      {installable.map(tool => (
        <button key={tool.id} type="button" onClick={() => void install(tool.id)} className="rounded-lg border border-border px-2 py-0.5 text-xs hover:bg-muted">{tool.label}</button>
      ))}
    </div>}

    {installing && <div>
      <p className="mb-1 flex items-center gap-1.5 text-xs text-muted-foreground"><Loader2 className="h-3 w-3 animate-spin" />Installing {label(installing.provider)} on {server.name}…</p>
      <GuidedProviderTerminal session={installing.session} remote={{ streamUrl: api.signInStreamUrl, cancel: api.cancelSignIn }}
        onFinished={() => void installFinished(installing.provider)} onClose={() => void installFinished(installing.provider)} />
    </div>}

    {installError && !installing && <div className="flex gap-2 rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2.5" role="alert">
      <CircleAlert className="mt-0.5 h-4 w-4 shrink-0 text-destructive" />
      <div className="min-w-0 flex-1">
        <div className="text-sm font-medium">Couldn't install {label(installError.provider)}</div>
        <p className="mt-0.5 text-xs text-muted-foreground">{installError.text}</p>
        <div className="mt-2 flex flex-wrap items-center gap-1.5">
          <button type="button" onClick={() => void install(installError.provider)} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">Try again</button>
          <button type="button" onClick={() => { setInstallError(null); void reload() }} className="rounded-lg border border-border px-2.5 py-1 text-xs hover:bg-muted">Check again</button>
          <button type="button" onClick={() => void install(other)} className="text-xs text-primary underline-offset-2 hover:underline">{label(other)} instead</button>
        </div>
      </div>
    </div>}

    {machineReady(tools) && <p className="flex items-center gap-1.5 text-xs text-muted-foreground"><CheckCircle2 className="h-3.5 w-3.5 text-emerald-600 dark:text-emerald-400" />Your chats on {server.name} use these.</p>}
  </div>
}
