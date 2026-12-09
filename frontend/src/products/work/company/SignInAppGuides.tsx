import { useState, type ReactNode } from 'react'
import { ChevronRight, Copy, ExternalLink } from 'lucide-react'
import { Button } from '../../../components/ui/Button'
import type { SignInApp } from './SignInAppsPanel'

/**
 * The full, numbered setup guides on Company › Sign-in apps (teammate, 9 Dec: "it doesn't show what all permissions
 * an admin should do", like the project panel's guides). Every API and permission listed comes from the server's
 * catalog (app.servers, app.scopes), so the guide always matches what AgentWorks asks for. Open until the app is set
 * up; folded afterwards, for checking or fixing.
 */

const GOOGLE_SCOPE_PREFIX = 'https://www.googleapis.com/auth/'
const link = 'inline-flex items-center gap-1 text-primary underline underline-offset-2 hover:no-underline'

function Ext({ href, children }: { href: string; children: ReactNode }) {
  return <a className={link} href={href} target="_blank" rel="noreferrer">{children}<ExternalLink aria-hidden="true" className="h-3 w-3"/></a>
}

function Step({ n, title, children }: { n: number; title: string; children: ReactNode }) {
  return <li className="grid grid-cols-[1.5rem_1fr] gap-x-2">
    <span className="flex h-5 w-5 items-center justify-center rounded-full bg-muted text-[11px] font-medium text-muted-foreground">{n}</span>
    <div className="min-w-0 space-y-1.5">
      <p className="text-xs font-medium text-foreground">{title}</p>
      <div className="space-y-1.5 text-xs text-muted-foreground">{children}</div>
    </div>
  </li>
}

// A mistake here shows up later as a confusing failure, not as an error at the step itself.
function Gotcha({ children }: { children: ReactNode }) {
  return <p className="rounded border border-amber-300/60 bg-amber-50 px-2 py-1.5 text-[11px] text-amber-900 dark:border-amber-700/60 dark:bg-amber-900/20 dark:text-amber-100">{children}</p>
}

export function CopyBox({ text, shown, label }: { text: string; shown?: string; label: string }) {
  const [copied, setCopied] = useState('')
  const copy = async () => {
    try { await navigator.clipboard.writeText(text); setCopied('Copied.') } catch { setCopied('Could not copy. Select the text and copy it.') }
  }
  return <div>
    <div className="flex items-start gap-2 rounded-md border border-border bg-muted/40 p-2">
      <code className="min-w-0 flex-1 whitespace-pre-wrap break-all text-[11px] text-foreground">{shown ?? text}</code>
      <Button type="button" variant="ghost" size="xs" aria-label={`Copy ${label}`} onClick={() => void copy()}><Copy aria-hidden="true" className="h-3.5 w-3.5"/>Copy</Button>
    </div>
    {copied && <p role="status" className="mt-1 text-[11px] text-muted-foreground">{copied}</p>}
  </div>
}

function Guide({ steps, startOpen, children }: { steps: number; startOpen: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(startOpen)
  return <div className="rounded-md border border-border">
    <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)}
      className="flex w-full items-center gap-2 px-3 py-2 text-left text-xs font-medium text-foreground hover:bg-muted/50">
      <ChevronRight aria-hidden="true" className={`h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform ${open ? 'rotate-90' : ''}`}/>
      Step-by-step setup<span className="font-normal text-muted-foreground">· {steps} steps · every permission AgentWorks asks for</span>
    </button>
    {open && <ol className="space-y-3 border-t border-border p-3">{children}</ol>}
  </div>
}

type Group = { label: string; match: (scope: string) => boolean }

/** groupScopes sorts scopes into plain-language groups, keeping the server's order; unknown ones go under "Other". */
export function groupScopes(scopes: string[], groups: Group[], short: (scope: string) => string = s => s): { label: string; scopes: string[] }[] {
  const out = groups.map(group => ({ label: group.label, scopes: [] as string[] }))
  const other: string[] = []
  for (const scope of scopes) {
    const index = groups.findIndex(group => group.match(short(scope)))
    if (index >= 0) out[index].scopes.push(scope)
    else other.push(scope)
  }
  return [...out, { label: 'Other', scopes: other }].filter(group => group.scopes.length > 0)
}

function ScopeGroups({ groups, short }: { groups: { label: string; scopes: string[] }[]; short: (scope: string) => string }) {
  return <>{groups.map(group => <div key={group.label}>
    <p className="text-[11px] font-medium text-foreground">{group.label}</p>
    <div className="mt-1 flex flex-wrap gap-1">{group.scopes.map(scope => <code key={scope} className="rounded bg-muted px-1.5 py-0.5 text-[11px] text-foreground">{short(scope)}</code>)}</div>
  </div>)}</>
}

// Google's API and MCP service for each Google app in the catalog (Google's "Configure the Google Workspace MCP
// servers" guide). Contacts uses one service for both.
const GOOGLE_SERVICES: Record<string, { app: string; api: string; mcp: string }> = {
  GoogleGmail: { app: 'Gmail', api: 'gmail.googleapis.com', mcp: 'gmailmcp.googleapis.com' },
  GoogleDrive: { app: 'Drive', api: 'drive.googleapis.com', mcp: 'drivemcp.googleapis.com' },
  GoogleCalendar: { app: 'Calendar', api: 'calendar-json.googleapis.com', mcp: 'calendarmcp.googleapis.com' },
  GoogleDocs: { app: 'Docs', api: 'docs.googleapis.com', mcp: 'docsmcp.googleapis.com' },
  GoogleSheets: { app: 'Sheets', api: 'sheets.googleapis.com', mcp: 'sheetsmcp.googleapis.com' },
  GoogleSlides: { app: 'Slides', api: 'slides.googleapis.com', mcp: 'slidesmcp.googleapis.com' },
  GoogleChat: { app: 'Chat', api: 'chat.googleapis.com', mcp: 'chatmcp.googleapis.com' },
  GooglePeople: { app: 'Contacts', api: 'people.googleapis.com', mcp: 'people.googleapis.com' },
}

/** googleServices is the API and MCP service of each Google app this server offers, in the catalog's order. */
export function googleServices(servers: string[] | undefined) {
  const names = servers?.length ? servers : Object.keys(GOOGLE_SERVICES)
  return names.map(name => GOOGLE_SERVICES[name]).filter((service): service is { app: string; api: string; mcp: string } => !!service)
}

const GOOGLE_GROUPS: Group[] = [
  { label: 'Gmail', match: s => s.startsWith('gmail.') },
  { label: 'Drive, Docs, Sheets and Slides', match: s => /^(drive|documents|spreadsheets|presentations)\b/.test(s) },
  { label: 'Calendar', match: s => s.startsWith('calendar') },
  { label: 'Chat', match: s => s.startsWith('chat.') },
  { label: 'Contacts and directory', match: s => /^(directory|userinfo|contacts)\b/.test(s) },
]
const googleShort = (scope: string) => scope.startsWith(GOOGLE_SCOPE_PREFIX) ? scope.slice(GOOGLE_SCOPE_PREFIX.length) : scope

export function GoogleSetupGuide({ app, redirectURI }: { app?: SignInApp; redirectURI: string }) {
  const services = googleServices(app?.servers)
  const apis = Array.from(new Set(services.flatMap(service => [service.api, service.mcp])))
  const scopes = app?.scopes ?? []
  return <Guide steps={6} startOpen={!app?.configured}>
    <Step n={1} title="Pick or create a Google Cloud project">
      <p>Use one project for the whole company. <Ext href="https://console.cloud.google.com/projectcreate">Create a project</Ext></p>
    </Step>
    <Step n={2} title={`Turn on the ${services.length} Google APIs and their MCP services`}>
      <p>Each Google app needs its API <b className="text-foreground">and</b> its MCP service turned on in this project.</p>
      <table className="w-full border-collapse text-[11px]"><thead><tr className="text-left"><th className="py-1 pr-2 font-medium">App</th><th className="py-1 pr-2 font-medium">API</th><th className="py-1 font-medium">MCP service</th></tr></thead>
        <tbody>{services.map(service => <tr key={service.app} className="border-t border-border align-top">
          <td className="py-1 pr-2 text-foreground">{service.app}</td>
          {service.api === service.mcp ? <td colSpan={2} className="py-1"><code>{service.api}</code> (one service for both)</td>
            : <><td className="py-1 pr-2"><code>{service.api}</code></td><td className="py-1"><code>{service.mcp}</code></td></>}
        </tr>)}</tbody></table>
      <p>Fastest: open <Ext href="https://shell.cloud.google.com/">Cloud Shell</Ext> and paste, with your project ID:</p>
      <CopyBox label="Google APIs command" text={`gcloud services enable ${apis.join(' ')} --project=YOUR_PROJECT_ID`}/>
      <p>Or turn each one on in the <Ext href="https://console.cloud.google.com/apis/library">API Library</Ext>.</p>
    </Step>
    <Step n={3} title="Set the consent screen to Internal">
      <p>In <b className="text-foreground">Google Auth Platform → Branding</b>, click <b className="text-foreground">Get started</b>, name the app (for example AgentWorks) and pick a support email. Under <b className="text-foreground">Audience</b>, choose <b className="text-foreground">Internal</b>. <Ext href="https://console.cloud.google.com/auth/branding">Open Google Auth Platform</Ext></p>
      <Gotcha><b>Internal</b> lets only your company’s Google Workspace accounts sign in, with no Google review. <b>External</b> needs every person added under <b>Audience → Test users</b> until Google verifies the app, or they see “Access blocked”.</Gotcha>
    </Step>
    <Step n={4} title={scopes.length ? `Add the ${scopes.length} permissions under Data access` : 'Add the permissions under Data access'}>
      <p>In <b className="text-foreground">Data access → Add or remove scopes</b>, paste them under <b className="text-foreground">Manually add scopes</b>, click <b className="text-foreground">Add to table</b>, then <b className="text-foreground">Update</b> and <b className="text-foreground">Save</b>.</p>
      <ScopeGroups groups={groupScopes(scopes, GOOGLE_GROUPS, googleShort)} short={googleShort}/>
      {scopes.length > 0 && <CopyBox label="all Google permissions" text={scopes.join(',\n')} shown={`${scopes.length} permissions, full addresses`}/>}
      <Gotcha>A permission AgentWorks asks for but that isn’t added here is <b>silently dropped</b>: sign-in works, then that app’s tools fail with “The caller does not have permission”.</Gotcha>
    </Step>
    <Step n={5} title="Create a Web application client for an AI agent">
      <p>In <b className="text-foreground">Clients → Create client</b>, choose <b className="text-foreground">Web application</b>, tick <b className="text-foreground">Use this client for an AI-powered agent</b>, and add this address under <b className="text-foreground">Authorized redirect URIs</b>:</p>
      <CopyBox label="Google redirect URL" text={redirectURI}/>
      <Gotcha>Without <b>Use this client for an AI-powered agent</b>, sign-in fails with a bare “invalid token”. You can turn it on later on the same client.</Gotcha>
    </Step>
    <Step n={6} title="Download the client file and add it below">
      <p>On the client’s page, click <b className="text-foreground">Download JSON</b> (<code>client_secret_….json</code>).</p>
      <p>If your Workspace limits third-party apps, a Workspace admin allows this client in <b className="text-foreground">Admin console → Security → API controls → App access control</b>. <Ext href="https://support.google.com/a/answer/7281227">Google’s help</Ext></p>
      <p><b className="text-foreground">If a person’s Google tools fail after sign-in:</b> an API or MCP service from step 2 is off, or a permission from step 4 is missing. Fix it in Google Cloud; people then click <b className="text-foreground">Sign in again</b>.</p>
    </Step>
  </Guide>
}

const SLACK_GROUPS: Group[] = [
  { label: 'Read channels, groups and direct messages', match: s => /^(channels|groups|im|mpim):(read|history)$/.test(s) },
  { label: 'Send and react', match: s => s === 'chat:write' || /^(im|mpim):write$/.test(s) || s.startsWith('reactions:') },
  { label: 'Search', match: s => s.startsWith('search:') },
  { label: 'Files and canvases', match: s => s.startsWith('files:') || s.startsWith('canvases:') },
  { label: 'People', match: s => s.startsWith('users:') },
]

export function SlackSetupGuide({ app, redirectURI }: { app?: SignInApp; redirectURI: string }) {
  const scopes = app?.scopes ?? []
  return <Guide steps={6} startOpen={!app?.configured}>
    <Step n={1} title="Create a Slack app for your workspace">
      <p><Ext href="https://api.slack.com/apps">api.slack.com/apps</Ext> → <b className="text-foreground">Create New App → From scratch</b>, name it (for example AgentWorks) and pick your workspace.</p>
    </Step>
    <Step n={2} title="Add the redirect URL">
      <p>In <b className="text-foreground">OAuth &amp; Permissions → Redirect URLs</b>, add:</p>
      <CopyBox label="Slack redirect URL" text={redirectURI}/>
    </Step>
    <Step n={3} title={scopes.length ? `Add the ${scopes.length} User Token Scopes` : 'Add the User Token Scopes'}>
      <p>Still in <b className="text-foreground">OAuth &amp; Permissions</b>, add these under <b className="text-foreground">User Token Scopes</b>, not Bot Token Scopes: people act as themselves.</p>
      <ScopeGroups groups={groupScopes(scopes, SLACK_GROUPS)} short={s => s}/>
      {scopes.length > 0 && <CopyBox label="all Slack scopes" text={scopes.join('\n')} shown={`${scopes.length} scopes, one per line`}/>}
    </Step>
    <Step n={4} title="Turn on the Slack MCP Server">
      <p>Under <b className="text-foreground">Agents &amp; AI Apps</b>, turn on <b className="text-foreground">Slack MCP Server</b>. <Ext href="https://docs.slack.dev/ai/slack-mcp-server/#oauth-scopes-needed-on-user-token-for-different-tools">Slack’s guide</Ext></p>
    </Step>
    <Step n={5} title="Install the app to your workspace">
      <p><b className="text-foreground">OAuth &amp; Permissions → Install to Workspace</b>.</p>
      <Gotcha>If your workspace requires app approval, a Slack admin approves the app in <b>Manage apps</b> first. Adding scopes later means everyone clicks <b>Sign in again</b> once.</Gotcha>
    </Step>
    <Step n={6} title="Copy the Client ID and Client Secret below">
      <p>From <b className="text-foreground">Basic Information → App Credentials</b>. They are not the bot token or the app token.</p>
    </Step>
  </Guide>
}
