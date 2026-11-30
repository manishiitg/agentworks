#!/usr/bin/env bash
# Daily backup of the server's own databases (owner, 2026-11-04): chat events, costs, the AgentBridge mailbox,
# schedules, sign-in stores, Vault (its configuration database, its key and its audit log) and the Brain access store. Each live SQLite file is copied with SQLite's online backup
# (safe while the server writes, WAL included), gzip-compressed, into $STATE_ROOT/backups/daily/<date>/, mode 0600.
# Seven days are kept. Run by the <prefix>-system-backup.timer that activate_release installs.
set -euo pipefail
: "${DOCS_ROOT:?}" "${STATE_ROOT:?}"
KEEP_DAYS="${BACKUP_KEEP_DAYS:-7}"
command -v sqlite3 >/dev/null || { echo "system backup: sqlite3 is not installed; nothing backed up" >&2; exit 1; }
umask 077
day="$(date -u +%Y-%m-%d)"
out="$STATE_ROOT/backups/daily/$day"
mkdir -p "$out"
chmod 0700 "$STATE_ROOT/backups" "$STATE_ROOT/backups/daily" "$out"

# The live stores only: one level deep in each folder, so one-off operator and migration copies are not copied again.
failed=0 copied=0
while IFS= read -r src; do
  [[ -n "$src" ]] || continue
  name="$(printf '%s' "${src#/}" | tr '/' '_')"
  tmp="$out/$name.partial"
  if sqlite3 "$src" ".timeout 30000" ".backup '$tmp'" && gzip -f "$tmp"; then
    mv -f "$tmp.gz" "$out/$name.gz"
    copied=$((copied + 1))
  else
    rm -f "$tmp" "$tmp.gz"
    echo "system backup: could not copy $src" >&2
    failed=$((failed + 1))
  fi
done < <(
  # server-state holds the user directory (#3156); schedule-history the timer run history. Both are one
  # database per docs root, one folder further down.
  # Vault keeps its configuration database in its chat project (GATEWAY_WORKSPACE_DIR/db, install-vault-service.py) and
  # Brain its access store under knowledgebase/<id>/private: both were missed (#4961).
  for dir in "$STATE_ROOT" "$STATE_ROOT/auth" "$STATE_ROOT/vault" "$DOCS_ROOT/_system" "$DOCS_ROOT/_system/agent_messages" "$STATE_ROOT"/server-state/* "$STATE_ROOT"/schedule-history/* "$DOCS_ROOT/Chats/CapLayer/db" "$STATE_ROOT"/knowledgebase/*/private; do
    [[ -d "$dir" ]] && find "$dir" -maxdepth 1 -type f -name '*.sqlite'
  done | sort -u
)
# Vault's configuration database is encrypted with this key; a copy without it cannot be restored (#4961).
key="$STATE_ROOT/vault/gateway.sqlite.key"
if [[ -f "$key" ]]; then
  if cp "$key" "$out/$(printf '%s' "${key#/}" | tr '/' '_')"; then copied=$((copied + 1)); else echo "system backup: could not copy $key" >&2; failed=$((failed + 1)); fi
fi
find "$STATE_ROOT/backups/daily" -mindepth 1 -maxdepth 1 -type d -mtime "+$((KEEP_DAYS - 1))" -exec rm -rf {} +
echo "system backup: $day copied=$copied failed=$failed size=$(du -sh "$out" | cut -f1) kept_days=$KEEP_DAYS"
[[ "$failed" -eq 0 ]]
