import type { ReactNode } from 'react'
import { ExternalLink } from 'lucide-react'
import { AI_APPS, type HostedAiApp } from './AiAppPicker'
import { CommandRow } from './LocalAgentSetupSteps'

const guides: Record<HostedAiApp, string> = {
  claude: 'https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp',
  chatgpt: 'https://help.openai.com/en/articles/12584461-connecting-custom-mcp-servers-in-chatgpt',
  grok: 'https://docs.x.ai/grok/connectors',
}

/** Opens Claude's Add custom connector with the name and address filled in where Claude supports it. Claude on the
 * web, the phone app, Cowork and Duet share the account's connectors, so one connection covers all of them. */
export function claudeConnectorLink(serviceName: string, endpoint: string) {
  return `https://claude.ai/customize/connectors?modal=add-custom-connector&connectorName=${encodeURIComponent(serviceName)}&connectorUrl=${encodeURIComponent(endpoint)}`
}

/** Hosted apps sign in through the existing OAuth consent flow, never a copied local key. */
export function HostedAiAppGuide({ app, endpoint, serviceName = 'AgentWorks', localServer = false, children }: { app: HostedAiApp; endpoint: string; serviceName?: string; localServer?: boolean; children?: ReactNode }) {
  const name = AI_APPS.find(item => item.id === app)!.name
  return <section aria-label={`Connect ${name}`} className="space-y-4 rounded-xl border border-border p-4 sm:p-5">
    <h3 className="text-sm font-semibold">Connect {name}</h3>
    {localServer ? <div className="space-y-2"><p className="text-sm">Open AgentWorks on your hosted workspace and connect {name} there.</p><p className="text-xs text-muted-foreground">{name} cannot reach this computer’s local address. Use your hosted workspace’s connection and sign in there. No local connection key is needed for that setup.</p></div>
      : <>
        <p className="text-xs text-muted-foreground">Already connected? {app === 'chatgpt' ? `In ChatGPT, open Plugins → ${serviceName} → Manage → Refresh tools, then start a new chat.` : `Use the existing ${serviceName} connection.`} Sign in again only if your app asks you to reconnect.</p>
        <ol className="space-y-4 text-sm">
          {app === 'claude' ? <li className="space-y-2"><p className="font-medium">1. Add {serviceName} to Claude</p><p className="text-xs text-muted-foreground">Opens Claude’s Add custom connector. If the address isn’t filled in, paste it, then choose Add.</p><a href={claudeConnectorLink(serviceName, endpoint)} target="_blank" rel="noreferrer" className="inline-flex min-h-9 items-center gap-2 rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"><ExternalLink className="h-4 w-4" aria-hidden="true" />Add to Claude</a><CommandRow label="Connection address" command={endpoint} /></li>
            : <>
              <li><p className="font-medium">1. Open {name}</p><p className="mt-1 text-xs text-muted-foreground">{app === 'chatgpt' ? 'In ChatGPT.com, open Plugins → + → Add custom MCP server. If your workspace uses the older Apps page, choose Apps → Create.' : `Open grok.com/connectors → New Connector → Custom. In Grok Bot, open Connect apps, or ask your Bot to add ${serviceName} as a custom MCP server.`}</p></li>
              <li className="space-y-2"><p className="font-medium">2. Add {serviceName}</p><p className="text-xs text-muted-foreground">Name the connection {serviceName}, paste this address and choose OAuth for sign-in.</p><CommandRow label="Connection address" command={endpoint} /></li>
            </>}
          <li><p className="font-medium">{app === 'claude' ? 2 : 3}. Sign in and approve</p><p className="mt-1 text-xs text-muted-foreground">{serviceName} opens in your browser. Sign in as yourself and approve. Your app then uses {serviceName} with your own access.</p></li>
          <li><p className="font-medium">{app === 'claude' ? 3 : 4}. Use it in a chat</p><p className="mt-1 text-xs text-muted-foreground">{app === 'claude' ? `The connection works in Claude on the web and phone, in Cowork and in Duet. Ask “What needs me in ${serviceName}?”` : app === 'chatgpt' ? `Select ${serviceName} in a chat. Your dot can use it too when ChatGPT plugins are on for your account.` : `Select ${serviceName} in a chat, or type @ in your Bot’s chat and select it.`}</p></li>
        </ol>
        <p className="text-xs text-muted-foreground">Your app saves the connection. Account, plan and workspace permissions still apply.</p>
        {children}
      </>}
    <a href={guides[app]} target="_blank" rel="noreferrer" className="inline-block text-xs text-primary underline">{name} connection help</a>
  </section>
}
