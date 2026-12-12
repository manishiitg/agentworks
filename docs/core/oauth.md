# OAuth Integration Guide

Complete guide for OAuth authentication with MCP servers.

## Table of Contents

1. [Quick Start](#quick-start)
2. [Auto-Detection](#auto-detection)
3. [UI Integration](#ui-integration)
4. [API Reference](#api-reference)
5. [Testing](#testing)
6. [Whose login: platform, Code and place connections](#whose-login-platform-code-and-place-connections)
7. [Architecture](#architecture)
8. [Troubleshooting](#troubleshooting)

---

## Quick Start

### Step 1: Add Server (Just URL - OAuth Auto-Detected)

```json
{
  "mcpServers": {
    "Notion": {
      "url": "https://mcp.notion.com/mcp"
    }
  }
}
```

No manual OAuth configuration needed - it's auto-detected from the 401 response.

### Step 2: Start Backend

```bash
cd agent_go
./run_server_with_logging.sh
```

### Step 3: Authenticate

1. Open http://localhost:5173
2. Click **MCP Servers** in sidebar
3. Expand server details
4. Click orange **Login** button next to Notion
5. Complete authentication in browser
6. Badge turns green: **OAuth ✓**

---

## Auto-Detection

OAuth servers advertise themselves via `401 Unauthorized` responses per OAuth 2.0 spec. We auto-detect this automatically.

### How It Works

```
┌──────────┐
│ Frontend │  1. Loads MCP servers
└────┬─────┘
     │
     │ 2. Triggers discovery
     ▼
┌──────────┐
│ Backend  │  3. Tries to connect to each server
└────┬─────┘
     │
     │ 4. GET https://mcp.notion.com/mcp
     ▼
┌──────────┐
│  Notion  │  5. Returns 401 Unauthorized
│   MCP    │     WWW-Authenticate: Bearer realm="..."
└────┬─────┘     Link: <...>; rel="token_endpoint"
     │
     │ 6. OAuth endpoints extracted
     ▼
┌──────────┐
│ Backend  │  7. Sets requires_oauth = true
└────┬─────┘
     │
     │ 8. Returns ToolStatus with OAuth info
     ▼
┌──────────┐
│ Frontend │  9. OAuthStatusBadge appears automatically
└──────────┘
```

### Discovery Methods

1. **RFC 9728** - OAuth Protected Resource Metadata (for Smithery-style servers)
2. **RFC 8414** - OAuth Authorization Server Metadata (`.well-known/oauth-authorization-server`)
3. **401 Response Headers** - `WWW-Authenticate` and `Link` headers

### API Response

The `/api/tools` endpoint returns OAuth info:

```json
{
  "name": "Notion",
  "server": "Notion",
  "status": "error",
  "error": "OAuth authentication required",
  "requires_oauth": true,
  "oauth_endpoints": {
    "auth_url": "https://auth.notion.com/oauth/authorize",
    "token_url": "https://auth.notion.com/oauth/token"
  }
}
```

### Benefits

- **No Manual Configuration** - Just add server URL
- **Works for Any OAuth Server** - Follows OAuth 2.0 spec (RFC 6750)
- **Graceful Fallback** - No badge shown if OAuth not detected

---

## UI Integration

### OAuth Badge States

| State | Appearance | Description |
|-------|------------|-------------|
| Not Authenticated | `[ ! Login ]` (orange) | Click to start OAuth flow |
| Authenticating | `[ ⟳ ... ]` | Flow in progress |
| Authenticated | `[ ✓ OAuth ] [ ↻ ] [ ✕ ]` (green) | Valid token, with refresh and logout buttons |

### Badge Location

In the MCP Servers section (sidebar), next to each OAuth-enabled server:

```
┌─────────────────────────────────────────────────┐
│ Notion                    15 tools  ● [OAuth ✓] │
│   [▶ Show] [Toggle]                              │
└─────────────────────────────────────────────────┘
```

### User Flow

```
User clicks "Login"
      │
      ▼
Browser opens automatically to auth page
      │
      ▼
User completes authentication
      │
      ▼
Returns to app
      │
      ▼
Badge updates to green "OAuth ✓"
      │
      ▼
Tools become available
```

### Using OAuthStatusBadge Component

```tsx
import { OAuthStatusBadge } from '@/components/OAuthStatusBadge';

function MyComponent() {
  return (
    <OAuthStatusBadge
      serverName="Notion"
      requiresOAuth={true}  // Optional - auto-detected if not provided
      onAuthChange={(valid) => {
        console.log('Auth changed:', valid);
        if (valid) refreshTools();
      }}
    />
  );
}
```

---

## API Reference

### Start OAuth Flow

```bash
POST /api/oauth/start
Content-Type: application/json

{"server_name": "Notion"}
```

**Response:**
```json
{
  "server_name": "Notion",
  "auth_url": "",
  "state": "",
  "message": "OAuth flow started - browser will open automatically"
}
```

### Check Token Status

```bash
GET /api/oauth/status?server_name=Notion
```

**Response:**
```json
{
  "server_name": "Notion",
  "valid": true,
  "expires_in": "23h59m30s",
  "token_path": "/Users/you/.config/mcpagent/tokens/notion.json"
}
```

### Logout

```bash
POST /api/oauth/logout
Content-Type: application/json

{"server_name": "Notion"}
```

**Response:**
```json
{
  "status": "success",
  "message": "Successfully logged out from Notion"
}
```

### Using OAuth API in TypeScript

```typescript
import { oauthApi } from '@/services/oauthApi';

// Check status
const status = await oauthApi.getOAuthStatus('Notion');
console.log(status.valid);      // true/false
console.log(status.expires_in); // "23h59m30s"

// Start login
await oauthApi.startOAuthFlow('Notion');

// Logout
await oauthApi.logout('Notion');
```

---

## Testing

### Quick Test with UI

1. Start backend: `./run_server_with_logging.sh`
2. Start frontend: `cd frontend && npm run dev`
3. Open http://localhost:5173
4. Click MCP Servers → Notion → Login
5. Complete auth → Badge turns green

### API Testing with curl

```bash
# Start flow
curl -X POST http://localhost:8000/api/oauth/start \
  -H "Content-Type: application/json" \
  -d '{"server_name": "Notion"}'

# Check status
curl "http://localhost:8000/api/oauth/status?server_name=Notion"

# Logout
curl -X POST http://localhost:8000/api/oauth/logout \
  -H "Content-Type: application/json" \
  -d '{"server_name": "Notion"}'
```

### Verify Auto-Detection in Logs

```bash
# Backend logs will show:
✅ Auto-detected OAuth for Notion: auth=https://auth.notion.com/oauth/authorize, token=https://auth.notion.com/oauth/token
```

---

## Whose login: platform, Code and place connections

The same OAuth flow serves three kinds of connection. They differ in whose
login is used and where it is stored:

| Connection | Added by | Login used by | Token stored at |
|---|---|---|---|
| **Platform** (Connectors page) | an admin | every workflow, Crew and chat that selects it | `<tokens>/_platform/<server>.json` |
| **Code personal** ([code_private_mcp.md](../design/code_private_mcp.md)) | any person, in a Code | only that person's own Code chats | their personal store, sealed |
| **Place** ([personal_mcp_attach.md](../design/personal_mcp_attach.md)) | someone who can edit a workflow or Crew | everyone who uses that workflow or Crew, Slack channels included | the personal store under a (person, place) id, sealed |

**Sign-in apps.** Providers without dynamic client registration (Google,
GitHub, Slack, Asana, Box, ...) need an OAuth app. An admin sets the Google
and Slack apps in **Company › Apps** (admins only; Google takes the
downloaded client file, #6306; one row per app under Built in, with its
set-up inside the row, #7339), from chat with the `sign_in_apps` tool, or
with `server set-mcp-app --key <k> < client_secret.json`, run as the service
user and never as root (shown as "Set during deployment"). The Google app is
always listed there, since people's own Google accounts (gog) sign in through
it even with no Google server in the catalog. Personal and
place connections then sign in with one click. The app's redirect URI must
include `<public URL>/api/oauth/callback`. Google's `human-feedback` callback
is for the Gmail bot channel, not MCP. The app is stored sealed at
`<tokens>/_platform/apps/<key>.json` and read live at every connect. Each
app's card has a step-by-step guide (open until it is set up) listing every
Google API and MCP service and every permission to add, taken from the
catalog servers and scopes the admin list returns (`servers`, `scopes`).

**Slack as me (#7318).** A project's Slack panel is one card for the
workspace the project uses, with one main action (Sign in with Slack, or
Sign in again). Rare actions sit in the card's ⋯ menu: sign in to another
workspace, sign in again, use the workspace's own Slack app (Client ID and
secret), stop using it in this project, disconnect. Sign-in opens the default
browser, and an open sign-in link sits inside the card of the workspace it
signs in to, named, with Copy sign-in link as its main button for people
signed in to Slack in another browser. The panel header never says
"Using …" while a sign-in link is open. The card checks every few seconds
(at most ten minutes) while a sign-in is open, so it updates by itself. A card with a problem (for example "Slack has not
allowed this app to use its tools yet") has a Refresh button: it loads the
workspace's tools again without a new sign-in (`manage_slack_account`
`refresh`, the same Vault sync as the end of a sign-in) and clears the
problem once it works (`[SLACK_ACCOUNTS] event=refresh ok=`).

**One chat's own Slack workspace (#7326).** Someone with two or more
connected Slack workspaces of their own sees a "This chat" picker on the card
(Same as project, or another of their workspaces). The choice is saved on
the chat (`slack_connection_id` in the person's conversation registry) and
the server swaps the project's personal Slack for it only on turns the
chat's owner types there (`personTypedChatTurn`); schedules, Watchers,
webhooks, bots and other people's asks keep the project's. It applies when
the project uses chosen Vault apps; with "Use all my apps automatically" every
workspace is already there. The composer shows "Slack: <workspace>" while a
chat has its own. From chat: `manage_slack_account` attach/detach with
`scope: chat` (always the chat the tool runs in). Logs:
`[SLACK_ACCOUNTS] event=chat_attach|chat_detach|chat_choice_refused reason=`
and, per turn, `event=chat_choice_turn replaced= reason=` or
`event=chat_choice_skipped reason=not_owner_typed_turn`.

**Company apps (#6340).** On the same **Company › Apps** tab an admin picks
the catalog apps the company uses (Linear, Notion, Jira, ...); the list is
`<tokens>/_platform/company_apps.json` (`GET` `/api/admin/company-apps`,
`PUT`/`DELETE` `/api/admin/company-apps/{name}`, or from chat with
`manage_vault_access` `company_apps` / `configure_company_app`). Google and
Slack catalog servers are not offered there: every project already lists
"Google apps" and "Slack as me". Every project's Connections list then shows
"Your company's apps" (`GET /api/company-apps?workspace_path=`, read only when
Connections opens, never by the panel poll). The server decides each app's
state for the person: Connected, Use here (connected, not used by this project),
Sign in again, Connect, or Waiting for your admin (the app needs a company
OAuth app that is not set yet; an admin sets it up inline, stored as the
sign-in app for its key). `POST /api/company-apps/connect` does the one-click
Connect: it starts the app's own sign-in into the person's own Vault and uses
the account in the project. Each person can fold the list or hide single apps
(`POST /api/company-apps/view`, saved in their `preferences/company_apps.json`);
hiding never disconnects anything. The project panel also shows a
"Company apps" row with the apps that need the person (`needs_you`, counted
in `to_connect`), then the connected ones, and a dot on the plug button; the person can hide the row
(`panel_hidden`) and the dot stays. **Google, Slack and GitHub** are built-in company apps:
listed and counted in every project once their sign-in app is set (no admin
pick needed); Google's and Slack's Connect starts their sign-in at once
(Google's asks for every Google app, #7349), Use here selects a saved
account. **One-click Google (#7349):** when the company Google app is set, a
project's Google card has one "Sign in with Google" button
(`manage_google_account` `connect` with `everything: true`): Gmail reads,
drafts and sends; Drive, Docs, Sheets, Slides and Calendar read and edit; the
project uses the account at once. Choose access… keeps the per-app form. If
Google left an app out (a box unticked on Google's page), the card names it
and offers "Sign in again to add …". Logged as `[GOOGLE_ACCOUNTS]
event=one_click_connect services=`. **Email has one sender (#7390):** every
email (`send_email`, workflows, the Google tools) goes from the Google account
the project uses to exactly the addresses the agent names. There is no
company on/off switch, no default recipients and no blocked-recipients list,
and no reminder emails for unanswered questions. "Send me a test email" in an
account's ⋯ menu sends to that account (`[GMAIL] event=test_send`).
**All-projects default & per-chat Google/Slack (#7447):** connecting your first
personal Google account or Slack workspace makes it your personal default
across all your projects automatically (yours-only on shared projects;
teammates use their own connected accounts or a company account, while existing
explicit project Google attaches continue to work for teammates until removed).
Each project uses at most one account at a time (`Use here` overrides just that
project, `Use default` resets, `Turn off here` disables just that project,
`Make default` changes your all-projects default). With two or more connected
accounts, a chat can pick another of the owner's connected Google accounts
(`This chat`, `Google: <email>` composer chip, `manage_google_account`
`scope: "chat"`) just like Slack (#7326); applies to `send_email` and Google
tools on owner-typed turns only while schedules, Watchers and other chats keep
the project account. Logged under `[GOOGLE_ACCOUNTS]` and `[SLACK_ACCOUNTS]`.
Apps people can't connect on the
server (no catalog sign-in) are left out of the list and flagged on
Company › Apps. **GitHub** on the list is each person's own GitHub
connection for the project (the one that clones, pushes and runs `gh` for
issues, pull requests and Actions), signed in through the company's GitHub
sign-in app; it is offered to the project's owner, who picks its GitHub
account, and not on an unlinked Mac project (gh login there). On the Mac app the list comes from the
company server: a Mac project paired with a server project asks that server
(`crew_id=` the server project) for its list and Connect, so the person's
server Vault and that project decide and sign-ins run on the server; an
unlinked Mac project lists the apps of the one server the Mac is signed in to,
with states from the Mac's own Vault (fold and hide stay on the Mac). Server
log lines: `[COMPANY_APPS] event=added|removed|refused|connect|connect_refused|
connect_forwarded|list|server_list_skipped|view_saved ... source= reason=`. **Brain** is a built-in company app wherever Brain is on: a person with a
Brain folder role sees it connected, or *Use here* when the project has Brain
off (the owner turns it on); without a role they *Ask for access*. An admin
can also make any company app **one company account**: a company Vault
connection or key (`signs_in=company`, `vault_kind`, `vault_item`); people
the Vault shares it with use it with *Use here*, others ask. Asks are kept in
`<tokens>/_platform/company_app_requests.json`, listed on Company › Apps and
closed by an admin or automatically once the person has access.

**From the company Vault** lists, under the company apps in a project's
Connections, the company Vault connections and keys shared with the person
(their company groups' grants, plus company keys for everyone), by name only,
each with its state here: *Used here*, *Use here*
(`POST /api/company-apps/vault-use`), *Used automatically* (an online
project's company keys) or *Not used here* (online projects use their Project
vault). It is info only and never counts toward the panel's dot. Admins see
each item's groups and people count on Company › Apps
(`GET /api/admin/company-apps-vault-shared`). Logs: `[COMPANY_APPS]
event=vault_shared_shown|vault_shared_skipped|vault_use|vault_use_refused|
vault_shared_admin_shown|vault_shared_admin_refused ... reason=`.

## Architecture

### Complete OAuth Flow

```mermaid
sequenceDiagram
    participant UI as Frontend
    participant API as Backend API
    participant OAuth as OAuth Manager
    participant Provider as OAuth Provider
    participant Cache as Cache Manager
    participant MCP as MCP Server

    UI->>API: POST /api/oauth/start {server_name}
    API->>Provider: Discover endpoints (.well-known)
    Provider-->>API: auth_url, token_url
    API->>Provider: Register client (DCR)
    Provider-->>API: client_id
    API->>OAuth: GenerateAuthURL() with PKCE
    OAuth-->>API: auth_url, state
    API-->>UI: {auth_url, state}

    UI->>Provider: Open browser to auth_url
    Provider->>Provider: User authorizes
    Provider->>API: GET /callback?code=XXX&state=YYY
    API->>OAuth: ExchangeCodeForToken(code)
    OAuth->>Provider: POST /token with PKCE verifier
    Provider-->>OAuth: access_token, refresh_token
    OAuth->>OAuth: SaveToken()

    API->>Cache: InvalidateByServer(server_name)
    Cache-->>API: Cache cleared
    API-->>UI: Success (via polling)

    UI->>API: Use MCP tools
    API->>OAuth: LoadToken()
    OAuth-->>API: Valid token
    API->>MCP: Request with OAuth token
    MCP-->>API: Tools available
    API->>Cache: Cache tools
```

### Key Files

#### Backend (Go)

| Component | File | Description |
|-----------|------|-------------|
| OAuth Routes | `agent_go/cmd/server/oauth_routes.go` | API endpoints |
| OAuth Manager | `mcpagent/oauth/manager.go` | Token exchange |
| Discovery | `mcpagent/oauth/discovery.go` | Endpoint discovery |
| Token Storage | `mcpagent/oauth/token_store.go` | Token persistence |

#### Frontend (TypeScript/React)

| Component | File | Description |
|-----------|------|-------------|
| OAuth API | `frontend/src/services/oauthApi.ts` | API client |
| OAuth Badge | `frontend/src/components/OAuthStatusBadge.tsx` | Smart badge component |

---

## Token Management

### Storage Location

```
~/.config/mcpagent/tokens/{server}.json
```

### File Permissions

`0600` (owner read/write only)

### Token Contents

```json
{
  "access_token": "...",
  "refresh_token": "...",
  "token_type": "Bearer",
  "expiry": "2024-01-15T12:00:00Z"
}
```

### Features

- **Auto-Refresh** - Tokens refresh automatically when expired using refresh token
- **Config Persistence** - OAuth endpoints saved to `_user.json` after successful auth
- **Zero-Expiry Handling** - Tokens with no expiry treated as indefinitely valid
- **Manual Refresh** - Click ↻ button to force status check

---

## Configuration

### Auto-Detection (Recommended)

```json
{
  "mcpServers": {
    "Notion": {
      "url": "https://mcp.notion.com/mcp"
    }
  }
}
```

### Manual Configuration (Optional)

If auto-detection doesn't work:

```json
{
  "mcpServers": {
    "Notion": {
      "url": "https://mcp.notion.com/mcp",
      "oauth": {
        "auth_url": "https://api.notion.com/v1/oauth/authorize",
        "token_url": "https://api.notion.com/v1/oauth/token",
        "use_pkce": true,
        "token_file": "~/.config/mcpagent/tokens/notion.json"
      }
    }
  }
}
```

### OAuth Config Fields

| Field | Required | Default | Purpose |
|-------|----------|---------|---------|
| `auto_discover` | No | `true` | Auto-discover OAuth endpoints |
| `use_pkce` | No | `true` | Use PKCE for enhanced security |
| `auth_url` | No* | - | Authorization endpoint |
| `token_url` | No* | - | Token endpoint |
| `client_id` | No | - | OAuth client ID (DCR can provide) |
| `redirect_url` | No | `http://localhost:8000/api/oauth/callback` | OAuth callback URL |
| `token_file` | No | Auto-generated | Where to store OAuth tokens |
| `scopes` | No | `[]` | OAuth scopes to request |

*Required if `auto_discover` is false

---

## Troubleshooting

### Badge Doesn't Appear

**Cause:** Server didn't return 401 or headers are missing

**Check:**
- Backend logs for "Auto-detected OAuth" message
- Run: `curl -I https://mcp.notion.com/mcp`

**Solution:** Server might not support OAuth, or add manual config

### "Login" Button Doesn't Work

**Cause:** Backend not running or CORS issue

**Solution:**
```bash
# Check backend is running
lsof -i :8000

# Restart backend
cd agent_go
./run_server_with_logging.sh
```

### Badge Shows Green but Can't Connect

**Cause:** Token expired or invalid

**Solution:**
1. Click "✕" to logout
2. Click "Login" again

### Browser Didn't Open

**Cause:** System doesn't have default browser configured

**Solution:** Check backend logs for auth URL and open manually

### "Failed to discover OAuth endpoints"

**Cause:** Cannot reach MCP server or no WWW-Authenticate header

**Solution:**
- Check internet connection
- Try: `curl -I https://mcp.notion.com/mcp`

### Badge Stuck on "Authenticating..."

**Cause:** User didn't complete auth in browser

**Solution:** Complete the auth flow or click "✕" to cancel and try again

### "Invalid redirect_uri"

**Cause:** Redirect URL not registered with OAuth provider

**Solution:** Ensure server allows `http://localhost:8000/api/oauth/callback`

### Tools Still Not Available After Auth

**Cause:** Waiting for cache invalidation

**Solution:** Automatic - wait 1-2 seconds and retry. Cache invalidates after successful auth.

---

## Key Features Summary

| Feature | Description |
|---------|-------------|
| RFC 9728 Support | OAuth Protected Resource Metadata discovery |
| RFC 8414 Support | Standard OAuth discovery |
| PKCE | Proof Key for Code Exchange for security |
| Auto-Discovery | No manual configuration needed |
| Token Persistence | Tokens saved securely to disk |
| Auto-Refresh | Tokens refresh automatically |
| Config Persistence | OAuth config saved after successful auth |
| Manual Refresh | Button to check status on demand |
| Zero-Expiry Handling | Tokens with no expiry treated as valid |
| Cache Invalidation | Automatic cache clearing after auth |
| DCR Support | Dynamic Client Registration when available |

---

## Key Constraints

- PKCE is recommended (no client secret needed)
- State parameter validates callbacks (CSRF protection)
- Tokens auto-refresh if refresh_token available
- Cache auto-invalidates after OAuth success
- Don't store client secrets in config (use PKCE instead)
- Don't skip state validation
