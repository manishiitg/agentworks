#!/usr/bin/env bash
# Generate a local .env for the Local Team Tunnel POC with fresh random secrets
# and 3 bootstrap team accounts (alice = admin, bob, carol).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="$SCRIPT_DIR/.env"
FORCE=0
PUBLIC_URL_ARG=""

usage() {
  cat <<'EOF'
Usage: ./init.sh [--public-url https://team.example.com] [--force]

Generates deploy/local-team-poc/.env (mode 600) with random AUTH_SECRET,
WORKSPACE_API_TOKEN, and passwords for alice (admin), bob, and carol.
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --public-url)
      [[ $# -ge 2 ]] || { echo "error: --public-url requires a value" >&2; exit 2; }
      PUBLIC_URL_ARG="${2%/}"
      shift 2
      ;;
    --force)
      FORCE=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown option: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ -e "$ENV_FILE" && "$FORCE" -ne 1 ]]; then
  echo "error: $ENV_FILE already exists (pass --force to regenerate)." >&2
  exit 1
fi

command -v openssl >/dev/null || { echo "error: openssl is required." >&2; exit 1; }

rand_hex() { openssl rand -hex 32; }
rand_pass() { openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | cut -c1-16; }

auth_secret="$(rand_hex)"
workspace_token="$(rand_hex)"
alice_pass="$(rand_pass)"
bob_pass="$(rand_pass)"
carol_pass="$(rand_pass)"
public_url="${PUBLIC_URL_ARG:-http://127.0.0.1:18090}"

umask 077
cat > "$ENV_FILE" <<EOF
POC_PUBLIC_URL=$public_url
POC_GATEWAY_PORT=18090
AUTH_SECRET=$auth_secret
WORKSPACE_API_TOKEN=$workspace_token
AUTH_USERS=alice:$alice_pass,bob:$bob_pass,carol:$carol_pass
ADMIN_USERS=alice
CLOUDFLARE_TUNNEL_TOKEN=
ANTHROPIC_API_KEY=
OPENAI_API_KEY=
GEMINI_API_KEY=
EOF
chmod 600 "$ENV_FILE"

cat <<EOF
Created $ENV_FILE (chmod 600).

Bootstrap accounts (seeded once into config/users.json on first boot):
  alice (admin): $alice_pass
  bob:           $bob_pass
  carol:         $carol_pass

Next steps:
  1. Set POC_PUBLIC_URL (and CLOUDFLARE_TUNNEL_TOKEN if using Cloudflare) in $ENV_FILE.
  2. Start the stack (build from source):
       Named Cloudflare Tunnel: docker compose --profile cloudflare up -d --build
       Tailscale Serve:         docker compose up -d --build && tailscale serve --bg http://127.0.0.1:18090
     Or zero-build prebuilt mode (see README.md):
       ./fetch-prebuilt.sh <build-tag> <manifest-sha256>
       docker compose -f docker-compose.prebuilt.yml --profile cloudflare up -d --build
EOF
