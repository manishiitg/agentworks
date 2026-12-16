#!/usr/bin/env bash
# The computers and folders the app test uses, on a throwaway GitHub runner only.
# - "machine": the SSH machine's account, reached over this runner's own sshd with a key.
# - "otherperson": another account on that machine, which already owns the shared temp folder a browser tool uses.
#   Machines are often servers several people share; that folder being someone else's once stopped Terminal.
set -euo pipefail
[[ "${GITHUB_ACTIONS:-}" == "true" ]] || { echo "Runs on a GitHub runner only: it adds accounts." >&2; exit 1; }

for account in machine otherperson; do
  sudo useradd --create-home --shell /bin/bash "$account"
done
sudo -u otherperson mkdir -m 700 /tmp/.agent-browser

# GitHub's runners point every account's config folder at the runner's own account; a real machine doesn't.
sudo sed -i '/^XDG_CONFIG_HOME=/d' /etc/environment
# The machine's service may use a private AI endpoint (the fake one) and runs in the test ring for StageTest checks (#8510).
# Set for its user manager and for SSH sessions, so the app's own installer stays as it is.
sudo -u machine mkdir -p /home/machine/.config/environment.d
printf '%s\n' 'AGENTWORKS_BYOK_ALLOW_PRIVATE_ENDPOINTS=1' 'AGENTWORKS_INSTALL_RING=test' | sudo -u machine tee /home/machine/.config/environment.d/place-test.conf | sudo tee -a /etc/environment >/dev/null
# Give the simulated SSH machine its own minted device-id (desktop_install_id.go), so it never
# shares /etc/machine-id with Anna's desktop app on the same GitHub runner and collides on the relay.
sudo -u machine mkdir -p -m 700 /home/machine/.config/AgentWorks/state
openssl rand -hex 8 | sudo -u machine tee /home/machine/.config/AgentWorks/state/device-id >/dev/null
sudo -u machine chmod 600 /home/machine/.config/AgentWorks/state/device-id
sudo loginctl enable-linger machine

mkdir -p -m 700 ~/.ssh
ssh-keygen -q -t ed25519 -N '' -f ~/.ssh/place_test </dev/null
sudo -u machine mkdir -m 700 /home/machine/.ssh
sudo -u machine tee /home/machine/.ssh/authorized_keys < ~/.ssh/place_test.pub >/dev/null
sudo -u machine chmod 600 /home/machine/.ssh/authorized_keys
cat >> ~/.ssh/config <<EOF
Host testbox
  HostName 127.0.0.1
  User machine
  IdentityFile ~/.ssh/place_test
  IdentitiesOnly yes
EOF
chmod 600 ~/.ssh/config
sudo systemctl start ssh

# The Pi CLI carries the turns in both places.
# (Packages at least two days old: a release still being published can't be installed.)
sudo npm install -g --prefix /usr/local --before "$(date -u -d '2 days ago' +%F)" --ignore-scripts --no-audit --no-fund --loglevel=error @earendil-works/pi-coding-agent </dev/null
# A chat's sandbox reads programs under /usr, not the runner's own tool folder.
node="$(readlink -f "$(command -v node)")"
sudo rm -f /usr/local/bin/node
sudo cp "$node" /usr/local/bin/node
pi --version </dev/null

# A code folder in each place, with a file and a Claude Code chat the other place doesn't have.
seed() { # account home place
  local account="$1" home="$2" place="$3" folder="$2/place-folder" slug
  slug="$(printf %s "$folder" | tr -c 'a-zA-Z0-9' '-')"
  sudo -u "$account" env HOME="$home" bash -euo pipefail -c '
    mkdir -p "$1" "$HOME/.claude/projects/$2"
    cd "$1"
    git init -q -b main
    echo "This file is only here." > "only-on-$3.txt"
    git add -A
    git -c user.name=test -c user.email=test@example.com commit -qm start
    id="$(cat /proc/sys/kernel/random/uuid)"
    at="$(date -u +%Y-%m-%dT%H:%M:%S.000Z)"
    printf "%s\n" \
      "{\"type\":\"user\",\"uuid\":\"$(cat /proc/sys/kernel/random/uuid)\",\"parentUuid\":null,\"isSidechain\":false,\"userType\":\"external\",\"cwd\":\"$1\",\"sessionId\":\"$id\",\"version\":\"2.0.0\",\"gitBranch\":\"main\",\"timestamp\":\"$at\",\"message\":{\"role\":\"user\",\"content\":\"Old chat on $3\"}}" \
      "{\"type\":\"assistant\",\"uuid\":\"$(cat /proc/sys/kernel/random/uuid)\",\"parentUuid\":null,\"isSidechain\":false,\"userType\":\"external\",\"cwd\":\"$1\",\"sessionId\":\"$id\",\"version\":\"2.0.0\",\"gitBranch\":\"main\",\"timestamp\":\"$at\",\"message\":{\"role\":\"assistant\",\"model\":\"test\",\"content\":[{\"type\":\"text\",\"text\":\"Hello.\"}]}}" \
      > "$HOME/.claude/projects/$2/$id.jsonl"
  ' _ "$folder" "$slug" "$place"
}
seed "$USER" "$HOME" this-computer
seed machine /home/machine machine
echo "[place-test] machine ready"
