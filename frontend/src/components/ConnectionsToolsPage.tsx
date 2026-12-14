import { lazy, Suspense, useEffect, useState } from 'react'
import { Bell, Blocks, Cpu, Globe, KeyRound, Mic, Plug, Sparkles, Users, Terminal, Info, RotateCcw, DollarSign, Server, Palette, Smartphone, MessageSquare } from 'lucide-react'
import { WorkspacePageHeader } from './workspace/WorkspacePageHeader'
import { AccountWhatsAppPanel, AccountGitHubPanel, AccountComputerUsePanel } from './integrations/AccountConnectionPanels'
import { AccountSlackOverview } from './integrations/AccountSlackOverview'
import PersonalAccountsPanel from './integrations/PersonalAccountsPanel'
import { BrowserConnectionsPanel } from './BrowserConnectionsDialog'
import { useCanManageVault } from './integrations/OpenVaultButton'
import { APP_VERSION } from '../version'
import { isLocalDeployment } from '../products/productSurfaceConfig'
import { openLocalSetup } from '../utils/localSetupNavigation'
import AppearanceSettings from './workspace/AppearanceSettings'
import ProfileSettings from './workspace/ProfileSettings'
import VoiceSettings from './workspace/VoiceSettings'
import { useShowSkillsInSlashMenu, useSetShowSkillsInSlashMenu } from '../hooks/useShowSkillsInSlashMenu'
import { Switch } from './ui/Switch'
import { Button } from './ui/Button'
import { useCanReviewCode } from '../hooks/useCanReviewCode'
import { useAuthStore } from '../stores/useAuthStore'
import { useWorkspaceConnectionStore } from '../stores/useWorkspaceConnectionStore'

const UsersContent = lazy(() => import('./UsersPage').then(module => ({ default: module.UsersPageContent })))
const ConnectContent = lazy(() => import('./McpConnectPage').then(module => ({ default: module.McpConnectPageContent })))
const NotificationsContent = lazy(() => import('./NotificationsPage').then(module => ({ default: module.NotificationsPageContent })))
const SettingsAiAccounts = lazy(() => import('./providers/SettingsAiAccounts'))
const CostsOverview = lazy(() => import('./providers/CostsOverview'))
const VaultSecrets = lazy(() => import('./secrets/SecretSelectionSection'))
const AccountMcpPanel = lazy(() => import('./integrations/AccountMcpPanel'))
const MacRemoteControlSettings = lazy(() => import('./workspace/MacRemoteControlSettings'))
const categories = [
  { id: 'profile', label: 'Profile', icon: Users },
  { id: 'apps', label: 'Services', icon: Plug },
  { id: 'ai', label: 'AI accounts', icon: Cpu },
  { id: 'browser', label: 'Browser', icon: Globe },
  { id: 'mcp', label: 'MCP servers', icon: Blocks },
  { id: 'skills', label: 'Plugins & skills', icon: Sparkles },
  { id: 'secrets', label: 'Secrets', icon: KeyRound },
  { id: 'users', label: 'Users & access', icon: Users },
  { id: 'servers', label: 'Connected servers', icon: Server },
  { id: 'remote', label: 'Remote Control', icon: Smartphone },
  { id: 'costs', label: 'Costs', icon: DollarSign },
  { id: 'connect', label: 'Connect AI tools', icon: Terminal },
  { id: 'notifications', label: 'Notifications', icon: Bell },
  { id: 'chat', label: 'Chat', icon: MessageSquare },
  { id: 'voice', label: 'Voice', icon: Mic },
  { id: 'appearance', label: 'Appearance', icon: Palette },
  { id: 'about', label: 'About', icon: Info },
] as const
type Category = typeof categories[number]['id']

/** Account setup only: never pass a Crew path or alter a project's selections. */
export default function ConnectionsToolsPage({ initialSection }: { initialSection?: Category } = {}) {
  const actor = useAuthStore(state => state.user?.id)
  const workspace = useWorkspaceConnectionStore(state => state.activeWorkspaceId)
  // Remount personal inventories on account/network changes; no previous account's rows survive.
  return <ConnectionsToolsContent key={JSON.stringify([workspace, actor])} initialSection={initialSection} />
}

function ConnectionsToolsContent({ initialSection }: { initialSection?: Category }) {
  const user = useAuthStore(state => state.user)
  const multiUser = useAuthStore(state => state.isMultiUserMode)
  const canReview = useCanReviewCode()
  const localMac = window.electronAPI?.getDesktopConnection?.() === 'local'
  const availableCategories = categories.filter(item =>
    item.id === 'users'
      ? multiUser && user?.is_admin === true
      : item.id === 'servers'
        ? localMac
        : item.id === 'remote'
          ? isLocalDeployment()
          : item.id === 'costs'
            ? canReview
            : item.id !== 'connect' || Boolean(user),
  )
  const readSection = (): Category => {
    const section = new URLSearchParams(window.location.search).get('section')
    if (section === 'chat' || section === 'appearance' || section === 'notifications' || section === 'profile' || section === 'remote' || section === 'voice') return section
    return initialSection ?? 'apps'
  }
  const [category, setCategory] = useState<Category>(readSection)
  useEffect(() => { setCategory(readSection()) }, [initialSection])
  useEffect(() => { const read = () => setCategory(readSection()); window.addEventListener('popstate', read); return () => window.removeEventListener('popstate', read) }, [initialSection])
  const current = availableCategories.find(item => item.id === category) || availableCategories[0]
  const choose = (next: Category) => setCategory(next)
  return <section aria-label="Settings" className="flex h-full min-h-0 flex-col bg-background">
    <WorkspacePageHeader page="connections" title="Settings" icon={Plug} />
    <div className="flex min-h-0 flex-1 flex-col md:flex-row">
      <nav aria-label="Settings sections" className="flex shrink-0 gap-1 overflow-x-auto border-b border-border bg-muted/10 p-3 md:w-52 md:flex-col md:overflow-y-auto md:border-b-0 md:border-r md:px-3 md:py-7">
        {availableCategories.map(({ id, label, icon: Icon }) => <button key={id} type="button" aria-current={current.id === id ? 'page' : undefined} onClick={() => choose(id)} className={`flex shrink-0 items-center gap-2.5 rounded-md px-3 py-2 text-left text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${current.id === id ? 'bg-muted font-medium text-foreground' : 'text-muted-foreground hover:bg-muted/60 hover:text-foreground'}`}><Icon className="h-4 w-4 shrink-0" aria-hidden="true" />{label}</button>)}
      </nav>
      <main className="min-h-0 min-w-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-5xl space-y-7 px-5 py-7 sm:px-10 sm:py-10">
          {current.id !== 'ai' && current.id !== 'costs' && <h2 className="text-2xl font-semibold tracking-tight">{current.label}</h2>}
          <Suspense fallback={<p role="status" className="text-sm text-muted-foreground">Loading settings…</p>}>
            {current.id === 'apps' && <div className="space-y-4">
              <AccountSlackOverview />
              <PersonalAccountsPanel provider="google" hideHeading />
              {isLocalDeployment() && <AccountWhatsAppPanel />}
              <AccountGitHubPanel />
              <AccountComputerUsePanel />
            </div>}
            {current.id === 'ai' && <SettingsAiAccounts onCosts={canReview ? () => choose('costs') : undefined} />}
            {current.id === 'servers' && localMac && <SettingsAiAccounts serversOnly />}
            {current.id === 'remote' && isLocalDeployment() && <MacRemoteControlSettings />}
            {current.id === 'costs' && canReview && <CostsOverview />}
            {current.id === 'browser' && <BrowserConnectionsPanel open onClose={() => {}} inline startSetup />}
            {current.id === 'mcp' && <AccountMcpPanel />}
            {current.id === 'skills' && <div className="space-y-2 rounded-lg border border-border p-4"><h3 className="text-sm font-medium">Skills belong to your work</h3><p className="text-sm text-muted-foreground">Open a project’s Skills panel to view, add or manage its skills. Plugin and tool selections also stay with that project; there is no separate account-wide plugin library.</p></div>}
            {current.id === 'secrets' && <AccountVaultSecrets />}
            {current.id === 'users' && multiUser && user?.is_admin && <UsersContent />}
            {current.id === 'connect' && user && <ConnectContent />}
            {current.id === 'profile' && <ProfileSettings />}
            {current.id === 'notifications' && <NotificationsContent />}
            {current.id === 'chat' && <ChatSettings />}
            {current.id === 'voice' && <VoiceSettings />}
            {current.id === 'appearance' && <AppearanceSettings />}
            {current.id === 'about' && <div className="space-y-4"><div><h3 className="text-sm font-medium">AgentWorks</h3><p className="text-sm text-muted-foreground">Version {APP_VERSION}</p></div>{window.electronAPI?.getDesktopConnection?.() === 'local' && <Button variant="outline" size="sm" onClick={openLocalSetup}><RotateCcw className="h-4 w-4" />Run setup again</Button>}</div>}
          </Suspense>
        </div>
      </main>
    </div>
  </section>
}

function AccountVaultSecrets() {
  const canManage = useCanManageVault()
  return canManage
    ? <VaultSecrets mode="vault" />
    : <p role="status" className="text-sm text-muted-foreground">Secrets are managed by Vault managers. Ask a Vault manager to set up the secrets your project needs.</p>
}

function ChatSettings() {
  const show = useShowSkillsInSlashMenu()
  const save = useSetShowSkillsInSlashMenu()
  const [failed, setFailed] = useState(false)
  return <section className="max-w-lg space-y-3">
    <h3 className="font-semibold">Advanced</h3>
    <div className="flex items-center justify-between gap-4 rounded-lg border border-border p-4">
      <div className="space-y-1 text-sm">
        <label htmlFor="slash-skills" className="font-medium">Show skills in slash menu</label>
        <p id="slash-skills-help" className="text-muted-foreground">Turn off to show only commands when you type /. Type $ for skills anytime. This applies to all your projects on this device.</p>
      </div>
      <Switch id="slash-skills" aria-describedby="slash-skills-help" checked={show} onCheckedChange={next => setFailed(!save(next))} />
    </div>
    {failed && <p role="alert" className="text-sm text-destructive">Could not save this setting. Allow local storage and try again.</p>}
  </section>
}
