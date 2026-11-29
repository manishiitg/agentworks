# Deploy

Deployment configs and scripts for Runloop. `./deploy.sh <server>` at the
repository root is the only local deployment entry point; each server's logic
is a function inside it. Scripts under `deploy/` are the server-side halves it
ships to the box (bootstrap, build-and-activate, release pruning, checks).

Incoming Gmail is configured per deployment and remains off until configured.
See [Gmail incoming conversations](../docs/gmail-inbound.md) for shared OAuth
topics, deployment-specific push subscriptions, and the test steps on the first server.

Every frontend release must pass `node frontend/scripts/check-release-assets.mjs <packaged-static-directory>`.
`npm run build` includes this gate. Repeat it against uploaded assets before
activation and configure the agent's `STATIC_DIR` to the checked directory.
See the [Linux release gate](ROOTLESS-LINUX-DEPLOYMENT-CHECKLIST.md#release-gate-report-preview-assets-every-release), including split-container requirements.

## Your own server, one command

On a fresh Ubuntu 22.04+ or Debian 12+ x86_64 machine (AWS, GCP, Hetzner or any VM; 2 vCPU, 4 GB RAM, 30 GB disk, ports 80
and 443 open), run as root:

```
curl -fsSL https://raw.githubusercontent.com/manishiitg/agentworks/main/deploy/server/install.sh | sudo bash
```

It downloads the newest published server build (nothing is compiled), sets up HTTPS with Caddy (your `DOMAIN=...`, or a free
`<ip>.sslip.io` name), creates one admin account and prints its password. Each person gets their own Linux account for their
agents' commands. Run it again to update. Settings are listed at the top of [`server/install.sh`](server/install.sh).

Add a teammate on the server (it creates their account and their own Linux account), then set their password in the app's
Users page:

```
sudo PRODUCT=agentworks SLOT_COUNT=20 bash /usr/local/libexec/agentworks-slot-repair-agentworks.sh adduser teammate@example.com
```

## Managed servers

| Target | Path | Description |
|--------|------|-------------|
| **Video Studio** (AWS EC2) | [deploy/aws-ec2/](aws-ec2/) | Isolated EC2 host, rootless `systemd --user`. Live URL: see the private deployments repo |
| **Rootless Linux products** | [deploy/rootless-linux/](rootless-linux/) | Shared deterministic deployer used by rootless products |

- **Video Studio** (the AWS EC2 server): `./deploy.sh <server>`. See [aws-ec2/README.md](aws-ec2/README.md). Every deploy of it ends with a CloudFront usage report (month-to-date requests and GB against the free tier, last-24h error rates); it never fails the deploy.
- **Named servers**: `./deploy.sh <server>`; the target names and how each is deployed live in the private deployments repository (`deploy-targets.sh`).
- **Example product**: `./deploy.sh example`.

Shared workflow deployments and Video Studio use the same rootless `systemd --user` +
host-level-Caddy + Landlock-sandboxed architecture. Before standing up a new
deployment on that pattern — or after any change to the shared `workspace`/
`agent_go` sandboxing or Caddy config — run through
[`ROOTLESS-LINUX-DEPLOYMENT-CHECKLIST.md`](ROOTLESS-LINUX-DEPLOYMENT-CHECKLIST.md).
It exists because a trading deployment, which then had no deploy script, independently
rediscovered every item on it as a live production incident.

The retired standalone trading product has no separate installer. Its existing host alias uses the shared rootless deployer and opens Goals. Host-specific configuration lives in the private deployments repository.
