# Local Team Tunnel POC (Zero-VPS Multi-User AgentWorks)

Run a self-hosted multi-user AgentWorks Team server for a small 2–3 developer team on a local machine (Mac Mini, Linux workstation, or laptop) at **$0/month VPS cost**, fronted by either a **Named Cloudflare Tunnel** or **Tailscale Serve**.

## Architecture

```
Browser / Teammate Mac app / CLI
   │  HTTPS + HTTP/2 + WSS
   ▼
Cloudflare Named Tunnel (edge)  ──OR──  Tailscale Serve (private tailnet)
   │  HTTP/1.1 loopback
   ▼
gateway (auth-gateway.go + static Vite frontend + relative runtime-config.js)
   │  /api/* & /ws/* (Host preserved, JWT enforced on /api/wp/*)
   ▼
agent (mcp-agent, MULTI_USER_MODE=true, VAULT_ENABLED=false)
   │  X-Workspace-Token + shared /app/workspace-docs volume
   ▼
workspace (planner, per-user _users/<id>/ isolation + FolderGuard)
```

### Why `auth-gateway.go` is required

- `agent_go`'s built-in `/runtime-config.js` hardcodes `http://localhost:<port>`, which breaks remote browsers. `gateway` serves a same-origin `runtime-config.js` (`apiBaseUrl: ""`, `workspaceApiBaseUrl: "/api/wp"`).
- `gateway` blocks `?token=` on SSE streams, requires a user JWT (never a CLI PAT) on `/api/wp/*`, and preserves `Host` for same-origin WebSocket upgrades.
- Cloudflare edge and Tailscale Serve terminate TLS and speak **HTTP/2** to browsers, preventing HTTP/1.1's 6-connection SSE stall without running Caddy.

### Trust Boundaries & Limits (POC Scope)

- **Trusted 2–3 dev team:** Linux per-user OS slots (`AGENTWORKS_SLOTS=on`) are not enabled in this single-host Docker kit; `workspace` enforces per-user API path isolation (`_users/<id>/`) and `FolderGuard`, while shell commands share the container user. For untrusted multi-tenant hosting, use [`deploy/server/install.sh`](../server/install.sh) on a Linux VM with slots enabled.
- **No external OAuth callbacks required:** simple username/password auth (`config/users.json`, argon2id hashes) works with zero external IdP setup.
- **Host availability:** when the host machine sleeps, the Team server pauses until wake. For **Continue online** (keeping work running while a teammate closes their MacBook), keep the host awake and configure at least one LLM key or coding CLI in `.env`.
- **Quick Tunnels (`*.trycloudflare.com`) are intentionally excluded** from Phase 1 because Cloudflare officially does not support SSE over quick tunnels.

---

## Quick Start

From `deploy/local-team-poc/` (works with either `docker compose` or standalone `docker-compose`):

### Build Mode: From Source vs. Zero-Build Prebuilt

- **From source (default `docker-compose.yml`):** builds `workspace`, `agent`, `gateway`, and the Vite frontend inside Docker (`docker compose ... up -d --build`).
- **Zero-build prebuilt (`docker-compose.prebuilt.yml`):** skips local Go/Node compilation by mounting a verified `linux/amd64` release from `github.com/manishiitg/agentworks-builds` inside a thin `ubuntu:24.04` (glibc 2.39) container (runs natively on Linux x86_64 and via Rosetta in Docker/OrbStack on Apple Silicon):
  ```bash
  ./fetch-prebuilt.sh <build-tag> <manifest-sha256>
  docker compose -f docker-compose.prebuilt.yml --profile cloudflare up -d --build
  ```

> **Note:** Compose variables are prefixed (`POC_PUBLIC_URL`, `POC_GATEWAY_PORT`) so shell environment variables exported by a running AgentWorks Desktop app (`PUBLIC_URL`, `GATEWAY_PORT`) cannot silently override `.env`.

### Option A: Named Cloudflare Tunnel ($0/mo, fixed HTTPS domain)

Prerequisites: a free Cloudflare account with a domain on Cloudflare DNS.

1. In Cloudflare Zero Trust → **Networks → Tunnels**, create a Cloudflared tunnel and copy its **tunnel token**.
2. Add a **Public Hostname** (e.g. `team.example.com`) pointing to Service:
   - Type: `HTTP`
   - URL: `gateway:8090`
3. Initialize `.env` and add your tunnel token:
   ```bash
   ./init.sh --public-url https://team.example.com
   # Paste CLOUDFLARE_TUNNEL_TOKEN=... into .env
   ```
4. Start the stack (isolated on `127.0.0.1:18090`):
   ```bash
   docker compose --profile cloudflare up -d --build
   ```
5. Verify health:
   ```bash
   curl -fsS https://team.example.com/api/health
   ```
   *(If writing custom Python health/API scripts against a Cloudflare-proxied domain, send an explicit `User-Agent` header; Cloudflare Browser Integrity Check blocks bare `Python-urllib/3.x` with `403 error code: 1010`. Browsers, `curl`, Go clients, and `agentworks` CLI pass normally.)*

### Option B: Tailscale Serve ($0/mo, up to 3 users, zero domain)

Prerequisites: Tailscale installed on the host and teammates' machines (free Personal plan covers up to 3 users) with HTTPS enabled in the Tailscale admin console.

1. Initialize `.env` with your host's MagicDNS hostname:
   ```bash
   ./init.sh --public-url https://<host>.<tailnet>.ts.net
   ```
2. Start the core stack (no `cloudflared` container):
   ```bash
   docker compose up -d --build
   ```
3. Expose `127.0.0.1:18090` privately to your tailnet over HTTPS:
   ```bash
   tailscale serve --bg http://127.0.0.1:18090
   tailscale serve status
   ```

### Teardown

```bash
# Stop containers (keeps data volumes)
docker compose --profile cloudflare down

# Full wipe including workspace-docs, state, and logs
docker compose --profile cloudflare down -v
```

---

## Phase 1 Acceptance Checklist

Run through all 6 gates over the live tunnel URL (`POC_PUBLIC_URL`) before treating the POC as validated:

- [ ] **1. 2-user auth & workspace isolation**
  - Sign in as `alice` (admin) in browser profile A and `bob` in browser profile B at `$POC_PUBLIC_URL`.
  - Create a private chat/file for `alice` and verify `bob` cannot see it (and direct `_users/` paths are rejected).
  - Verify `curl -i "$POC_PUBLIC_URL/api/live?token=fake"` returns `400` (URL tokens blocked on SSE).
  - Verify a CLI PAT is rejected on `/api/wp/*` (JWT-only).
- [ ] **2. Team create, join & sync**
  - `alice` creates a Team project and adds `bob`.
  - On each dev's Mac/CLI, sign in to `$POC_PUBLIC_URL` (`agentworks login` + `agentworks attach`) and join the Team.
  - Verify shared `team/` files sync via `team_sync` and both users' live presence dots appear.
- [ ] **3. Concurrent SSE streams (>2 min idle + token streaming)**
  - Open 3+ browser tabs/chats across `alice` and `bob` simultaneously (holding `/api/live` + `/api/sessions/<id>/events/stream`).
  - Leave idle for >2 minutes (past Cloudflare's 100s idle timeout); verify streams stay open with 15s heartbeats and zero `524`/disconnect loops in `docker compose logs agent`.
  - Run a chat turn and confirm tokens stream incrementally (not buffered until turn end) while other API calls stay responsive (HTTP/2 multiplexing verified).
- [ ] **4. Cross-agent messaging + Needs-you cards**
  - From `alice`'s agent, send an `ask` to `bob`'s agent and create a `Needs-you` card targeting `bob`.
  - Verify `bob` receives the live update immediately over `/api/external/v1/agents/events` / `/api/live` and replying closes the loop.
- [ ] **5. Host sleep / tunnel blip recovery**
  - Bounce `cloudflared` (`docker compose --profile cloudflare restart cloudflared`) or briefly suspend host networking for ~60s.
  - Confirm `cloudflared` reconnects automatically, Mac relay WebSockets (`/api/crew-relay/connect`) re-attach within ~45s, `/api/live` sends `resync`, and open chat streams backfill missed events cleanly via `since=`.
- [ ] **6. Continue online**
  - Set at least one LLM key (`ANTHROPIC_API_KEY` / `OPENAI_API_KEY` / `GEMINI_API_KEY`) in `.env` and restart `agent`.
  - From `bob`'s Mac project (with the host awake), trigger **Continue online**, close `bob`'s Mac, and verify the turn completes on the tunneled Team server.
