#!/usr/bin/env bash
# Verify one commit on the build host instead of GitHub: the same steps as .github/workflows/verify-change.yml, much faster.
#
#   verify-change.sh --url <https git url> --sha <40-hex> [--builds-dir /srv/_builds]
#
# Runs on the Linux build host (see deploy/common/build-once.sh, verify_change_remote). It
#   1. checks build disk free space, fetches the commit and main into a kept mirror (<builds-dir>/.verify-mirror, only new objects
#      each time), clones it locally, and inspects what changed against main and the Verify-* lines of the commit message;
#   2. takes a slot lock before running heavy checks (it does NOT take the build lock: builds stay unblocked):
#      - Go runs take one of VERIFY_SLOTS (default 4) locks <builds-dir>/.verify.lock.<n> (each owns its own GOCACHE);
#      - frontend-only runs take one of VERIFY_FRONTEND_SLOTS (default 2) locks <builds-dir>/.verify-frontend.lock.<n> so they do
#        not starve or wait on Go slots;
#      - while any deploy holds its lock (<builds-dir>/.deploys/*), all Go and frontend verifies share VERIFY_DEPLOY_SLOTS
#        (default 2) of the Go locks, so a deploy build keeps most of the CPU without one verify queueing everyone;
#   3. Go (when agent_go, workspace, mcp-gateway, mcpagent or multi-llm-provider-go changed, or a Verify-Test line exists):
#      LRU-trims that slot's Linux GOCACHE when over cap (default 3 GiB -> 2 GiB target, keeping 4 slots within the ~12 GiB budget),
#      builds ./..., vets changed packages (each library in its own module), cross-builds and vets the macOS CLI in parallel
#      (arm64 + amd64, with its own isolated darwin GOCACHE) only when ./cmd/agentworks or one of its real dependencies changed,
#      then runs each Verify-Test line as `go test <line> -count=1` (a line starting with workspace, mcp-gateway, mcpagent or
#      multi-llm-provider-go runs there);
#   4. website (when frontend/ changed or a Verify-Vitest line exists): links cached node_modules keyed by
#      sha256(frontend/package-lock.json) (building under lock on cache miss, pruning old hashes, with per-run writable .tmp/.vite),
#      semantic theme contract, tsc -b, Verify-Vitest files, and `npm run build` with Verify-Frontend-Build: true;
#      when both Go and website checks are needed, they run in parallel with separate non-interleaved failure logs;
#   5. prints VERIFY: PASSED or VERIFY: FAILED.
# Batching (#7357): a verify that cannot get a slot at once waits in <builds-dir>/.verify-queue/<sha>.<pid>.req. Whoever gets a
# slot takes the queued requests that use the same verify-change.sh (up to VERIFY_BATCH_MAX, default 8, itself included; a
# frontend-only slot takes frontend-only requests) and checks them together: main with each commit merged in
# (frontend/src/version.ts conflicts take main's; any other conflict sends that commit back to be verified alone), the shared
# steps once (go build, vet of the union of changed packages, macOS CLI, frontend tsc/build), then each commit's own
# Verify-Deploy / Verify-Test / Verify-Vitest lines and MCP E2E guardrail. A shared failure splits the batch: each commit is
# verified alone as before. Every caller still prints its own VERIFY: PASSED/FAILED; [VERIFY_BATCH] lines (also appended to
# <builds-dir>/.verify-logs/verify-batch.log) record queued/started/result/split with wait times.
# verify-batch-protocol: 1
# Not run here: golangci-lint (new issues only) and Verify-Browser; use scripts/verify-remote.sh (GitHub) when those matter.
# Tests run as an unprivileged account (VERIFY_AS, default nobody): as root, permission tests would pass or fail for the wrong reason.
# Go, npm and node_modules caches live in <builds-dir>/.verify-cache (kept between runs; only verification uses them).
set -euo pipefail
umask 022

URL=""; SHA=""; BUILDS="${BUILDS_DIR:-/srv/_builds}"; INNER=0; WORK=""; BATCH=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --url) URL="$2"; shift 2 ;;
    --sha) SHA="$2"; shift 2 ;;
    --builds-dir) BUILDS="$2"; shift 2 ;;
    --inner) INNER=1; shift ;;
    --batch) BATCH=1; shift ;;
    --work) WORK="$2"; shift 2 ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done
[[ -n "$URL" && "$SHA" =~ ^[0-9a-f]{40}$ ]] || { echo "--url and a full 40-hex --sha are required" >&2; exit 2; }
USER_AS="${VERIFY_AS:-nobody}"
export PATH="$BUILDS/.toolchain/go/bin:$HOME/.local/go/bin:/usr/local/go/bin:$PATH"
STARTED="${VERIFY_STARTED:-$(date +%s)}"
step() { echo "==> [${STEP_LABEL:-${SHA:0:8}}] $* ($(( $(date +%s) - STARTED ))s)"; }

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

detect_needed_checks() { # changed_file message_file -> sets go_needed, frontend_needed
  local changed="$1" message="$2"
  go_needed=false; frontend_needed=false
  if grep -qE '^(agent_go|workspace|mcp-gateway|mcpagent|multi-llm-provider-go)/' "$changed" || grep -q '^Verify-Test:' "$message"; then
    go_needed=true
  fi
  # The pre-commit hook bumps frontend/src/version.ts on every commit; that alone does not need a website check.
  if { grep '^frontend/' "$changed" || true; } | grep -qvx 'frontend/src/version.ts' || grep -q '^Verify-Vitest:' "$message"; then
    frontend_needed=true
  fi
}

# #3035: check the actual build filesystem before downloads or compilation.
# Embedded in both standalone launchers: neither has a source checkout yet.
check_build_disk() {
python3 - "$BUILDS" <<'DISK_CHECK'
import math, os, shutil, sys
minimum = os.environ.get("BUILD_DISK_MIN_FREE_GIB", "10")
try:
    minimum = float(minimum)
    if not math.isfinite(minimum) or minimum < 0:
        raise ValueError()
except ValueError:
    print("[DISK_CHECK] event=refused reason=invalid_minimum BUILD_DISK_MIN_FREE_GIB must be a nonnegative number", file=sys.stderr)
    raise SystemExit(2)
if "BUILD_DISK_MIN_FREE_GIB" in os.environ:
    print(f"[DISK_CHECK] event=operator_override minimum_free_gib={minimum:g}", file=sys.stderr)
try:
    usage = shutil.disk_usage(sys.argv[1])
except OSError as exc:
    print(f"[DISK_CHECK] event=refused reason=check_failed error={exc}", file=sys.stderr)
    raise SystemExit(2)
free_gib = usage.free / (1024 ** 3)
percent = math.ceil(100 * usage.used / max(1, usage.used + usage.free))
print(f"[DISK_CHECK] used_percent={percent} free_gib={free_gib:.2f}", file=sys.stderr)
if percent >= 85:
    print("WARNING: build disk is at least 85% full. Cleanup is needed.", file=sys.stderr)
if usage.free < minimum * 1024 ** 3:
    print(f"Build not started: less than {minimum:g} GiB free on the build disk. Free space and retry.", file=sys.stderr)
    raise SystemExit(2)
DISK_CHECK
}

# Trim one slot's GOCACHE oldest-first (LRU) down to target_mib when it exceeds max_mib,
# instead of wiping the entire cache to 0 bytes.
trim_gocache() { # dir max_mib target_mib
python3 - "$1" "$2" "$3" <<'GOCACHE_TRIM'
import os, sys

cache_dir = sys.argv[1]
max_bytes = int(float(sys.argv[2]) * 1024 * 1024)
target_bytes = int(float(sys.argv[3]) * 1024 * 1024)
if target_bytes > max_bytes:
    target_bytes = max_bytes
if not os.path.isdir(cache_dir):
    raise SystemExit(0)

entries = []
total = 0

def scan(path, is_root=False):
    global total
    try:
        with os.scandir(path) as it:
            for entry in it:
                if is_root and entry.name in ("README", "trim.txt"):
                    continue
                try:
                    if entry.is_dir(follow_symlinks=False):
                        scan(entry.path, False)
                    elif entry.is_file(follow_symlinks=False):
                        st = entry.stat(follow_symlinks=False)
                        last_used = max(st.st_mtime, st.st_atime)
                        entries.append((last_used, st.st_mtime, st.st_size, entry.path))
                        total += st.st_size
                except OSError:
                    pass
    except OSError:
        pass

scan(cache_dir, True)
if total <= max_bytes:
    raise SystemExit(0)

entries.sort(key=lambda item: (item[0], item[1]))
before = total
removed = 0
for _, _, size, path in entries:
    if total <= target_bytes:
        break
    try:
        os.unlink(path)
        total -= size
        removed += 1
    except OSError:
        pass

gib = 1024 ** 3
print(
    f"[GOCACHE_TRIM] dir={os.path.basename(cache_dir)} "
    f"before_gib={before / gib:.2f} after_gib={total / gib:.2f} removed={removed}",
    file=sys.stderr,
)
GOCACHE_TRIM
}

# One non-blocking try for a slot lock on fd 8 according to the commit's workload:
#   - go:       one of VERIFY_SLOTS (default 4) locks .verify.lock.<n>
#   - frontend: one of VERIFY_FRONTEND_SLOTS (default 2) locks .verify-frontend.lock.<n>
# While any deploy holds its lock (<builds>/.deploys/*), both Go and frontend share .verify.lock.1..VERIFY_DEPLOY_SLOTS (default 2).
try_verify_slot() { # mode (go|frontend) -> 0 with slot set and fd 8 held, or 1 (slots_in_use says how many were tried)
  local mode="$1" lock_prefix n
  deploy_active=false
  slot=""
  if compgen -G "$BUILDS/.deploys/*" >/dev/null; then
    deploy_active=true
  fi
  if [[ "$deploy_active" == true ]]; then
    slots_in_use="${VERIFY_DEPLOY_SLOTS:-2}"
    lock_prefix="$BUILDS/.verify.lock"
  elif [[ "$mode" == frontend ]]; then
    slots_in_use="${VERIFY_FRONTEND_SLOTS:-2}"
    lock_prefix="$BUILDS/.verify-frontend.lock"
  else
    slots_in_use="${VERIFY_SLOTS:-4}"
    lock_prefix="$BUILDS/.verify.lock"
  fi
  for n in $(seq 1 "$slots_in_use"); do
    exec 8>"${lock_prefix}.${n}"
    if flock -n 8; then
      if [[ "$mode" == frontend && "$deploy_active" == false ]]; then
        slot="frontend-$n"
      else
        slot="$n"
      fi
      return 0
    fi
    exec 8>&-
  done
  return 1
}

# ---- verify queue (#7357) -------------------------------------------------------------------------------------------------
# Entry <queue>/<sha>.<pid>: .req while waiting (url, sha, mode, enqueued, pid, alone, reason), renamed to .claimed by the run
# that verifies it (rename = atomic claim; it appends leader=<pid>), then .log and .rc hold the result for the waiting caller.
batch_note() { echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) [VERIFY_BATCH] $*" >> "$BUILDS/.verify-logs/verify-batch.log" 2>/dev/null || true; }
batch_log() { echo "[VERIFY_BATCH] $*"; batch_note "$@"; }
req_field() { sed -n "s/^$2=//p" "$1" 2>/dev/null | head -n 1; }
alive() { [[ -n "$1" ]] && kill -0 "$1" 2>/dev/null; }

enqueue_self() {
  local tmp="$QUEUE/.tmp-$$-$RANDOM"
  printf 'url=%s\nsha=%s\nmode=%s\nenqueued=%s\npid=%s\nalone=0\n' "$URL" "$SHA" "$slot_mode" "$enqueued" "$$" > "$tmp"
  mv -f "$tmp" "$REQ.req"
}

requeue() { # entry alone reason: give a claimed entry back to the queue (alone=1: only its own caller verifies it, alone)
  local tmp="$QUEUE/.tmp-$$-$RANDOM"
  sed -e '/^leader=/d' -e '/^alone=/d' -e '/^reason=/d' "$1.claimed" > "$tmp"
  printf 'alone=%s\nreason=%s\n' "$2" "$3" >> "$tmp"
  mv -f "$tmp" "$1.req"
  rm -f "$1.claimed"
}

# Wait in the queue until a batch reports this commit's result (printed, then exit with it), or until this run gets a slot
# itself (returns holding it; own_alone/own_reason come from its entry).
wait_in_queue() {
  local wait_step="${VERIFY_SLOT_WAIT_SECONDS:-5}" wait_timeout="${VERIFY_SLOT_TIMEOUT_SECONDS:-1800}" unclaimed=0 unsure=0 rc
  enqueued="$(date +%s)"
  enqueue_self
  step "Waiting for a free $slot_mode verify slot ($slots_in_use in use)"
  batch_log "event=queued sha=${SHA:0:8} mode=$slot_mode slots=$slots_in_use"
  while true; do
    if [[ -f "$REQ.rc" ]]; then
      rc="$(cat "$REQ.rc")"
      if [[ "$rc" == 0 ]]; then cat "$REQ.log"; else cat "$REQ.log" >&2; fi
      exit "$rc"
    elif [[ -f "$REQ.req" ]]; then
      unsure=0
      if try_verify_slot "$slot_mode"; then
        if mv "$REQ.req" "$REQ.claimed" 2>/dev/null; then
          own_alone="$(req_field "$REQ.claimed" alone)"
          own_reason="$(req_field "$REQ.claimed" reason)"
          return 0
        fi
        exec 8>&-
        slot=""
        continue
      fi
      unclaimed="$(awk -v a="$unclaimed" -v b="$wait_step" 'BEGIN { print a + b }')"
      if awk -v a="$unclaimed" -v b="$wait_timeout" 'BEGIN { exit !(a >= b) }'; then
        batch_log "event=timeout sha=${SHA:0:8} waited_s=$(( $(date +%s) - enqueued )) reason=no_free_slot"
        echo "No free verify slot for ${wait_timeout}s" >&2
        exit 1
      fi
    elif [[ -f "$REQ.claimed" ]] && alive "$(req_field "$REQ.claimed" leader)"; then
      unsure=0
    else
      # The run that claimed it is gone (or two renames are in flight): after three checks, queue it again.
      unsure=$((unsure + 1))
      if [[ "$unsure" -ge 3 ]]; then
        if [[ -f "$REQ.claimed" ]]; then requeue "$REQ" "$(req_field "$REQ.claimed" alone)" leader_gone; else enqueue_self; fi
        batch_log "event=requeued sha=${SHA:0:8} reason=leader_gone"
        unsure=0
      fi
    fi
    sleep "$wait_step"
  done
}

# Take queued requests that can be verified with this run's commit (sets members: entry paths without suffix).
claim_queued() {
  local cap="${VERIFY_BATCH_MAX:-8}" count=1 own_blob f name m_sha
  members=""
  [[ -d "$QUEUE" ]] || return 0
  find "$QUEUE" -maxdepth 1 -type f -mmin +1440 -delete 2>/dev/null || true
  own_blob="$(git -C "$WORK/repo" rev-parse -q --verify "HEAD:deploy/common/verify-change.sh")" || return 0
  for f in $(for f in "$QUEUE"/*.req; do if [[ -f "$f" ]]; then echo "$(req_field "$f" enqueued) $f"; fi; done | sort -n | cut -d' ' -f2-); do
    [[ "$count" -lt "$cap" ]] || break
    name="${f%.req}"
    [[ "$name" != "$REQ" ]] || continue
    if ! alive "$(req_field "$f" pid)"; then rm -f "$f"; continue; fi
    [[ "$(req_field "$f" alone)" != 1 ]] || continue
    [[ "$slot_mode" == go || "$(req_field "$f" mode)" == frontend ]] || continue
    m_sha="$(req_field "$f" sha)"
    # Batch only commits that carry this run's verifier: the batch runs one copy of it for all of them.
    [[ "$(git -C "$MIRROR" rev-parse -q --verify "$m_sha:deploy/common/verify-change.sh" 2>/dev/null || true)" == "$own_blob" ]] || continue
    mv "$f" "$name.claimed" 2>/dev/null || continue
    echo "leader=$$" >> "$name.claimed"
    members="$members $name"
    count=$((count + 1))
  done
}

batch_git() { git -C "$BATCH_REPO" -c user.name=verify -c user.email=verify@example.invalid "$@"; }
merge_into_batch() { # sha -> 0 when merged into $BATCH_REPO (a conflict only in frontend/src/version.ts takes main's), 1 otherwise
  local conflicts
  if batch_git merge -q --no-ff --no-edit -m "verify batch: ${1:0:8}" "$1" >/dev/null 2>&1; then
    return 0
  fi
  conflicts="$(batch_git diff --name-only --diff-filter=U 2>/dev/null || true)"
  if [[ "$conflicts" == "frontend/src/version.ts" ]] && batch_git checkout -q --ours -- frontend/src/version.ts \
     && batch_git add frontend/src/version.ts && batch_git commit -q --no-edit >/dev/null 2>&1; then
    return 0
  fi
  batch_git merge --abort >/dev/null 2>&1 || batch_git reset -q --hard HEAD >/dev/null 2>&1 || true
  return 1
}

run_inner() { # work_dir [--batch]: the checks as the unprivileged account, with this run's copy of the verifier
  local work="$1"; shift
  if [[ "$(id -u)" == 0 ]]; then
    runuser -u "$USER_AS" -- env "PATH=$PATH" "HOME=$work/home" "VERIFY_STARTED=$STARTED" "VERIFY_CACHE=$CACHE" "VERIFY_SLOT=${slot:-none}" \
      bash "$WORK/verify-change.sh" --inner --work "$work" --url "$URL" --sha "$SHA" --builds-dir "$BUILDS" "$@"
  else
    env "PATH=$PATH" "HOME=$work/home" "VERIFY_STARTED=$STARTED" "VERIFY_CACHE=$CACHE" "VERIFY_SLOT=${slot:-none}" \
      bash "$WORK/verify-change.sh" --inner --work "$work" --url "$URL" --sha "$SHA" --builds-dir "$BUILDS" "$@"
  fi
}

# Verify this commit together with the claimed members. Exits with this commit's result, or returns when this commit must be
# verified alone (own_reason says why); members that cannot stay in the batch go back to the queue.
run_batch() {
  local B="$WORK/b" batch_id idx=0 name m_sha size started_at shas m_rc result enq line
  batch_id="$(date -u +%H%M%S)-${SHA:0:6}"
  started_at="$(date +%s)"
  mkdir -p "$B/m"
  BATCH_REPO="$B/repo"
  git clone -q --shared --no-checkout "$MIRROR" "$B/repo"
  git -C "$B/repo" -c advice.detachedHead=false checkout -q --detach origin/main
  if ! merge_into_batch "$SHA"; then
    for name in $members; do requeue "$name" 0 ""; done
    batch_log "event=split sha=${SHA:0:8} batch=$batch_id reason=merge_conflict"
    own_reason=merge_conflict
    rm -rf "$B"
    return 0
  fi
  echo "0 $SHA self ${enqueued:-$slot_wait_started}" > "$B/members.txt"
  for name in $members; do
    m_sha="$(req_field "$name.claimed" sha)"
    if merge_into_batch "$m_sha"; then
      idx=$((idx + 1))
      echo "$idx $m_sha $name $(req_field "$name.claimed" enqueued)" >> "$B/members.txt"
    else
      batch_log "event=split sha=${m_sha:0:8} batch=$batch_id reason=merge_conflict"
      requeue "$name" 1 merge_conflict
    fi
  done
  size="$(wc -l < "$B/members.txt" | tr -d ' ')"
  if [[ "$size" == 1 ]]; then
    rm -rf "$B"
    return 0
  fi
  shas="$(awk '{ printf "%s%s", (NR > 1 ? "," : ""), substr($2, 1, 8) }' "$B/members.txt")"
  while read -r idx m_sha name enq; do
    mkdir -p "$B/m/$idx"
    git -C "$B/repo" diff --name-only "$(git -C "$B/repo" merge-base origin/main "$m_sha")" "$m_sha" > "$B/m/$idx/changed.txt"
    git -C "$B/repo" log -1 --format=%B "$m_sha" > "$B/m/$idx/message.txt"
    batch_note "event=claimed sha=${m_sha:0:8} batch=$batch_id waited_s=$(( started_at - enq ))"
  done < "$B/members.txt"
  # The shared steps see the union of the changed files and of the Verify-* lines (they run no tests; each commit's own
  # lines run later with its own message). The website build runs when any commit would have run it alone.
  cat "$B"/m/*/changed.txt | sort -u > "$B/changed.txt"
  grep -hE '^Verify-(Test|Vitest|Deploy):' "$B"/m/*/message.txt > "$B/message.txt" || true
  for d in "$B"/m/*; do
    if grep -q '^frontend/' "$d/changed.txt" && grep -q 'Verify-Frontend-Build: true' "$d/message.txt"; then
      echo 'Verify-Frontend-Build: true' >> "$B/message.txt"
      break
    fi
  done
  batch_log "event=started batch=$batch_id size=$size shas=$shas slot=${slot:-none}"
  if [[ "$(id -u)" == 0 ]]; then
    chown -R "$USER_AS:$GROUP_AS" "$B"
  fi
  run_inner "$B" --batch || true
  if [[ "$(cat "$B/shared.rc" 2>/dev/null || echo 1)" != 0 ]]; then
    cp "$B/shared.log" "$BUILDS/.verify-logs/batch-$batch_id.log" 2>/dev/null || true
    echo "Batch $batch_id ($shas) failed at a shared step; each commit is verified alone. Shared log: $BUILDS/.verify-logs/batch-$batch_id.log"
    tail -n 20 "$B/shared.log" 2>/dev/null || true
    while read -r idx m_sha name enq; do
      batch_log "event=split sha=${m_sha:0:8} batch=$batch_id size=$size reason=shared_failed"
      [[ "$name" == self ]] || requeue "$name" 1 shared_failed
    done < "$B/members.txt"
    own_reason=shared_failed
    rm -rf "$B"
    return 0
  fi
  while read -r idx m_sha name enq; do
    m_rc="$(cat "$B/m/$idx/rc" 2>/dev/null || echo 1)"
    result=passed; [[ "$m_rc" == 0 ]] || result=failed
    line="event=result sha=${m_sha:0:8} batch=$batch_id size=$size waited_s=$(( started_at - enq )) total_s=$(( $(date +%s) - enq )) result=$result"
    {
      echo "==> Verified in batch $batch_id: main with $size waiting commits merged in ($shas)"
      cat "$B/shared.log"
      echo "--- own checks of ${m_sha:0:8} ---"
      cat "$B/m/$idx/own.log" 2>/dev/null || echo "VERIFY: FAILED at: batch checks did not finish"
      echo "[VERIFY_BATCH] $line"
    } > "$B/m/$idx/result.log"
    batch_note "$line"
    if [[ "$name" != self ]]; then
      cp "$B/m/$idx/result.log" "$name.log.tmp" && mv -f "$name.log.tmp" "$name.log"
      echo "$m_rc" > "$name.rc.tmp" && mv -f "$name.rc.tmp" "$name.rc"
    fi
  done < "$B/members.txt"
  m_rc="$(cat "$B/m/0/rc" 2>/dev/null || echo 1)"
  if [[ "$m_rc" == 0 ]]; then cat "$B/m/0/result.log"; else cat "$B/m/0/result.log" >&2; fi
  exit "$m_rc"
}

# Create/own only top-level cache directories (O(1), never recursive chown -R over $CACHE).
ensure_cache_dirs() { # user group dir...
  local user="$1" group="$2"
  shift 2
  local d
  for d in "$@"; do
    if [[ "$(id -u)" == 0 ]]; then
      install -d -o "$user" -g "$group" -m 0755 "$d"
    else
      mkdir -p "$d"
    fi
  done
}

if [[ "$INNER" == 0 ]]; then
  # ---- outer (root): check disk, fetch, pick slot, hand checkout to an unprivileged account --------------------------------
  install -d -m 0755 "$BUILDS"
  check_build_disk
  if [[ "$(id -u)" == 0 ]]; then
    id -u "$USER_AS" >/dev/null 2>&1 || { echo "Account $USER_AS does not exist; set VERIFY_AS" >&2; exit 1; }
  fi
  WORK="$BUILDS/.work/verify-${SHA:0:8}-$(date -u +%Y%m%d%H%M%S)-$$"
  CACHE="$BUILDS/.verify-cache"
  mkdir -p "$WORK"
  # Full logs of failing steps stay for two days (the scratch folder is deleted with the run).
  install -d -m 1777 "$BUILDS/.verify-logs"
  find "$BUILDS/.verify-logs" -type f -mtime +2 -delete 2>/dev/null || true
  QUEUE="$BUILDS/.verify-queue"
  install -d -m 0755 "$QUEUE"
  REQ="$QUEUE/$SHA.$$"
  trap 'rm -rf "$WORK"; rm -f "$REQ.req" "$REQ.claimed" "$REQ.log" "$REQ.rc"' EXIT
  step "Fetching the commit and main"
  MIRROR="$BUILDS/.verify-mirror"
  (
    flock -w 600 9 || { echo "The verify mirror has been busy for 10 minutes" >&2; exit 1; }
    [[ -d "$MIRROR/objects" ]] || git init -q --bare "$MIRROR"
    git -C "$MIRROR" remote get-url origin >/dev/null 2>&1 || git -C "$MIRROR" remote add origin "$URL"
    git -C "$MIRROR" remote set-url origin "$URL"
    GIT_TERMINAL_PROMPT=0 git -C "$MIRROR" fetch -q origin "+refs/heads/main:refs/heads/main" "$SHA"
  ) 9>"$BUILDS/.verify-mirror.lock"
  # --shared reads objects from the mirror; the mirror only grows, so no object can vanish under a running verification.
  git clone -q --shared --no-checkout "$MIRROR" "$WORK/repo"
  git -C "$WORK/repo" -c advice.detachedHead=false checkout -q --detach "$SHA"
  [[ "$(git -C "$WORK/repo" rev-parse HEAD)" == "$SHA" ]] || { echo "Checked out the wrong commit" >&2; exit 1; }

  # Classify the commit before queueing so frontend-only runs do not hold or wait on Go slots.
  base="$(git -C "$WORK/repo" merge-base HEAD origin/main)"
  git -C "$WORK/repo" diff --name-only "$base" HEAD > "$WORK/changed.txt"
  git -C "$WORK/repo" log -1 --format=%B > "$WORK/message.txt"
  detect_needed_checks "$WORK/changed.txt" "$WORK/message.txt"

  slot_mode="none"
  if [[ "$go_needed" == true ]]; then
    command -v go >/dev/null || { echo "No Go toolchain on this host: run ./deploy.sh build once (it installs one)." >&2; exit 1; }
    slot_mode="go"
  elif [[ "$frontend_needed" == true ]]; then
    slot_mode="frontend"
  fi
  slot=""; slots_in_use=0; deploy_active=false; enqueued=""; own_alone=0; own_reason=""; members=""
  slot_wait_started="$(date +%s)"
  if [[ "$slot_mode" != none ]]; then
    if ! try_verify_slot "$slot_mode"; then
      wait_in_queue
    fi
    step "Acquired verify slot $slot"
  fi
  waited_s=$(( $(date +%s) - ${enqueued:-$slot_wait_started} ))
  if [[ "$slot_mode" != none ]]; then
    echo "[VERIFY_SLOT] event=acquired sha=${SHA:0:8} mode=$slot_mode slot=$slot deploy_active=$deploy_active slots=$slots_in_use waited_s=$waited_s"
  fi

  GROUP_AS=""
  if [[ "$(id -u)" == 0 ]]; then
    GROUP_AS="$(id -gn "$USER_AS")"
  fi
  cache_dirs=("$CACHE" "$CACHE/gomod" "$CACHE/npm" "$CACHE/node_modules")
  [[ "$slot_mode" != go ]] || cache_dirs+=("$CACHE/go-build-$slot")
  ensure_cache_dirs "$USER_AS" "$GROUP_AS" "${cache_dirs[@]}"

  # Only chown the fresh scratch checkout, never recursively walk $CACHE.
  if [[ "$(id -u)" == 0 ]]; then
    chown -R "$USER_AS:$GROUP_AS" "$WORK"
  fi
  # A queued caller may replace the shared launcher; test this commit's script.
  cp "$WORK/repo/deploy/common/verify-change.sh" "$WORK/verify-change.sh"; chmod 0755 "$WORK/verify-change.sh"
  if [[ "$(id -u)" == 0 ]]; then
    chown "$USER_AS:$GROUP_AS" "$WORK/verify-change.sh"
  fi
  step "Verifier hashes: checkout=$(sha256_file "$WORK/repo/deploy/common/verify-change.sh") inner=$(sha256_file "$WORK/verify-change.sh")"
  # Whoever holds a slot takes the waiting requests along (a request sent back to be verified alone takes none).
  if [[ "$slot_mode" != none && "$own_alone" != 1 ]] && grep -qx '# verify-batch-protocol: 1' "$WORK/verify-change.sh"; then
    claim_queued
  fi
  if [[ -n "$members" ]]; then
    run_batch
  fi
  # Not exec: the trap must still remove the scratch folder and the lock (fd 8) stays held.
  rc=0
  run_inner "$WORK" || rc=$?
  result=passed; [[ "$rc" == 0 ]] || result=failed
  if [[ "$slot_mode" != none ]]; then
    batch_log "event=result sha=${SHA:0:8} batch=none size=1 waited_s=$waited_s total_s=$(( $(date +%s) - ${enqueued:-$slot_wait_started} )) result=$result${own_reason:+ reason=$own_reason}"
  fi
  exit "$rc"
fi

# ---- inner (unprivileged): the checks ------------------------------------------------------------------------------------------
mkdir -p "$WORK/home"
CACHE="${VERIFY_CACHE:?}"
export GOMODCACHE="$CACHE/gomod" npm_config_cache="$CACHE/npm"
export GOWORK=off GOTOOLCHAIN=local GOFLAGS="-modcacherw" NODE_OPTIONS=--max-old-space-size=4096
cd "$WORK/repo"
# VERIFY_PHASE: all (one commit), shared (a batch's build/vet/tsc on the merged tree) or own (one batch commit's own lines).
CHANGED="$WORK/changed.txt"; MESSAGE="$WORK/message.txt"; MEMBER_DIR="$WORK"
if [[ "$BATCH" == 0 ]]; then
  base="$(git merge-base HEAD origin/main)"
  git diff --name-only "$base" HEAD > "$CHANGED"
  git log -1 --format=%B > "$MESSAGE"
fi
echo "changed files:"; sed 's/^/  /' "$CHANGED"

fail() { echo; echo "VERIFY: FAILED at: $*" >&2; exit 1; }
run() { # run <label> <command...>: prints the last lines of the output when it fails
  local label="$1" log="${VERIFY_STEP_LOG:-$WORK/step.log}"; shift
  step "$label"
  if ! "$@" >"$log" 2>&1; then
    # The first failures and the name of a hanging test come before the long tail, so print them first.
    grep -E '^(--- FAIL|    --- FAIL|FAIL|panic: |running tests:|	Test[A-Za-z0-9_]+ \()' "$log" | head -n 60 >&2 || true
    echo "---- last lines ----" >&2
    tail -n 40 "$log" >&2
    kept="$BUILDS/.verify-logs/${SHA:0:8}-$(date +%H%M%S)-${VERIFY_TRACK:-main}-$$.log"
    cp "$log" "$kept" 2>/dev/null && echo "full log kept on the build host: $kept" >&2
    fail "$label"
  fi
  # Focused tests may publish non-sensitive measurements explicitly. Keep
  # these visible on success too: step.log is overwritten by the next step.
  grep -E 'VERIFY-METRIC: ' "$log" || true
}

# Populate $CACHE/node_modules/<sha256>/node_modules under lock on miss, prune old hashes,
# and link top-level entries into $WORK/repo/frontend/node_modules (keeping .tmp/.vite writable per run).
prepare_frontend_node_modules() {
  local frontend_dir="$1"
  local lockfile="$frontend_dir/package-lock.json"
  if [[ ! -f "$lockfile" ]]; then
    run "npm ci" npm ci --no-audit --no-fund
    return 0
  fi
  local nm_root="$CACHE/node_modules"
  mkdir -p "$nm_root"
  local lock_hash node_ver entry_dir ready_file cached_nm keep min_prune_age cache_status
  lock_hash="$(sha256_file "$lockfile")"
  node_ver="$(node -v)"
  entry_dir="$nm_root/$lock_hash"
  ready_file="$entry_dir/.verify-ready"
  cached_nm="$entry_dir/node_modules"
  keep="${VERIFY_NODE_MODULES_KEEP:-2}"
  min_prune_age="${VERIFY_NODE_MODULES_PRUNE_AGE_SECONDS:-1800}"

  cache_status="hit"
  exec 7>"$nm_root/.lock"
  flock -w 600 7 || { exec 7>&-; fail "node_modules cache lock busy for 10 minutes"; }

  # Clean stale staging directories from interrupted runs.
  python3 - "$nm_root" <<'STALE_STAGE'
import os, shutil, sys, time
root = sys.argv[1]
now = time.time()
try:
    with os.scandir(root) as it:
        for entry in it:
            if entry.name.startswith(".stage-") and entry.is_dir(follow_symlinks=False):
                try:
                    if now - entry.stat(follow_symlinks=False).st_mtime > 3600:
                        shutil.rmtree(entry.path, ignore_errors=True)
                except OSError:
                    pass
except OSError:
    pass
STALE_STAGE

  if [[ -f "$ready_file" && -d "$cached_nm" && "$(cat "$ready_file" 2>/dev/null || true)" == "$node_ver" ]]; then
    touch "$ready_file"
  else
    cache_status="miss"
    local stage="$nm_root/.stage-${lock_hash:0:12}-$$"
    rm -rf "$stage"
    mkdir -p "$stage"
    cp "$frontend_dir/package.json" "$lockfile" "$stage/"
    if ! ( cd "$stage" && run "npm ci (cache build ${lock_hash:0:12})" npm ci --no-audit --no-fund ); then
      rm -rf "$stage"
      exec 7>&-
      exit 1
    fi
    printf '%s\n' "$node_ver" > "$stage/.verify-ready"
    if [[ -e "$entry_dir" ]]; then
      local old="$nm_root/.old-${lock_hash:0:12}-$$"
      mv "$entry_dir" "$old" 2>/dev/null || rm -rf "$entry_dir"
      mv "$stage" "$entry_dir"
      rm -rf "$old"
    else
      mv "$stage" "$entry_dir"
    fi
  fi

  # Prune old lockfile hashes beyond keep (default 2), skipping recently used hashes still needed by concurrent runs.
  python3 - "$nm_root" "$lock_hash" "$keep" "$min_prune_age" <<'NM_PRUNE'
import os, re, shutil, sys, time

root, current, keep, min_age = sys.argv[1], sys.argv[2], int(sys.argv[3]), float(sys.argv[4])
now = time.time()
hex64 = re.compile(r"^[0-9a-f]{64}$")
entries = []
try:
    with os.scandir(root) as it:
        for entry in it:
            if not entry.is_dir(follow_symlinks=False) or not hex64.match(entry.name):
                continue
            ready = os.path.join(entry.path, ".verify-ready")
            try:
                mtime = os.stat(ready).st_mtime if os.path.isfile(ready) else entry.stat(follow_symlinks=False).st_mtime
            except OSError:
                mtime = 0.0
            entries.append((mtime, entry.name, entry.path))
except OSError:
    raise SystemExit(0)

entries.sort(key=lambda item: item[0], reverse=True)
for idx, (mtime, name, path) in enumerate(entries):
    if name == current or idx < keep:
        continue
    if now - mtime < min_age:
        continue
    shutil.rmtree(path, ignore_errors=True)
    print(f"[NODE_MODULES_CACHE] pruned={name[:12]}", file=sys.stderr)
NM_PRUNE
  exec 7>&-

  # Real node_modules dir with symlinks to top-level cached packages so .tmp (tsc -b) and .vite stay isolated per run.
  rm -rf "$frontend_dir/node_modules"
  mkdir -p "$frontend_dir/node_modules"
  python3 - "$cached_nm" "$frontend_dir/node_modules" <<'NM_LINK'
import os, sys

src, dst = sys.argv[1], sys.argv[2]
skip = {".tmp", ".vite", ".vite-temp", ".cache", ".verify-ready"}
with os.scandir(src) as it:
    for entry in it:
        if entry.name in skip:
            continue
        os.symlink(entry.path, os.path.join(dst, entry.name))
NM_LINK
  step "frontend node_modules cache $cache_status (${lock_hash:0:12})"
}

# Decide whether ./cmd/agentworks needs macOS cross-build + vet by intersecting changed files
# against the actual darwin dependency closure of ./cmd/agentworks (plus go.mod/go.sum).
# Falls back safely to running the CLI check if `go list` fails or yields no local repo dirs.
macos_cli_needed() { # changed_file repo_dir -> 0 if needed, 1 to skip
  local changed="$1" repo="$2"
  if ! grep -E '^(agent_go|workspace|mcpagent|multi-llm-provider-go)/' "$changed" | grep -qvE '^agent_go/cmd/server/'; then
    return 1
  fi
  if grep -qE '^(agent_go|workspace|mcpagent|multi-llm-provider-go)/(.*/)?go\.(mod|sum)$' "$changed"; then
    return 0
  fi
  local dep_dirs
  if ! dep_dirs="$(cd "$repo/agent_go" && GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go list -deps -f '{{.Dir}}' ./cmd/agentworks 2>/dev/null)" || [[ -z "$dep_dirs" ]]; then
    return 0
  fi
  python3 - "$changed" "$repo" "$dep_dirs" <<'CLI_DEPS'
import os, sys

changed_file, repo_root, raw_dirs = sys.argv[1], os.path.realpath(sys.argv[2]), sys.argv[3]
dep_rel_dirs = set()
for line in raw_dirs.splitlines():
    line = line.strip()
    if not line:
        continue
    real = os.path.realpath(line)
    if real == repo_root:
        dep_rel_dirs.add("")
    elif real.startswith(repo_root + os.sep):
        dep_rel_dirs.add(os.path.relpath(real, repo_root).replace(os.sep, "/"))

if not dep_rel_dirs:
    # Unrecognized or stubbed `go list` output: fail safe and run the CLI check.
    raise SystemExit(0)

with open(changed_file, encoding="utf-8") as fh:
    for raw in fh:
        path = raw.strip().replace("\\", "/")
        if not path:
            continue
        d = os.path.dirname(path)
        while True:
            if d in dep_rel_dirs:
                raise SystemExit(0)
            if not d:
                break
            d = os.path.dirname(d)
raise SystemExit(1)
CLI_DEPS
}

run_go_checks() {
  export VERIFY_TRACK="go"
  export VERIFY_STEP_LOG="$WORK/step-go.log"
  # One Go build cache per verify slot: the slot lock is held for the whole run, so LRU trimming never removes objects
  # a concurrent verification is still linking (a shared cache wiped mid-build failed with "no such file", 2026-10-29).
  export GOCACHE="$CACHE/go-build-${VERIFY_SLOT:?}"
  mkdir -p "$GOCACHE"
  cd "$WORK/repo/agent_go"
  if [[ "${VERIFY_PHASE:-all}" != own ]]; then
    go_shared_checks
  fi
  if [[ "${VERIFY_PHASE:-all}" != shared ]]; then
    go_own_checks
  fi
}

# Build, vet and the macOS CLI check: once per batch (their cost is the same for one commit or several).
go_shared_checks() {
  # Keep 4 Go slots bounded to the same ~12 GiB disk budget as the old 2x6 GiB cap (#3035), trimming oldest files first
  # down to target size instead of wiping the whole cache to zero.
  trim_gocache "$GOCACHE" "${VERIFY_GOCACHE_MAX_MIB:-3072}" "${VERIFY_GOCACHE_TARGET_MIB:-2048}"

  local agent_go_build_needed=true
  if ! grep -qE '^(agent_go|workspace|mcpagent|multi-llm-provider-go)/' "$CHANGED" \
     && ! { grep -E '^Verify-Test:' "$MESSAGE" || true; } | sed 's/^Verify-Test:[[:space:]]*//' | grep -qvE '^mcp-gateway '; then
    if grep -q '^mcp-gateway/' "$CHANGED"; then
      agent_go_build_needed=false
    fi
  fi

  if [[ "$agent_go_build_needed" == true ]]; then
    run "go build ./..." go build ./...
  fi
  if grep -q '^mcp-gateway/' "$CHANGED" && [[ -d "$WORK/repo/mcp-gateway" ]]; then
    run "go build (mcp-gateway) ./..." env VERIFY_DIR="$WORK/repo/mcp-gateway" bash -c 'cd "$VERIFY_DIR" && go build ./...'
  fi
  pkgs="$(sed -n 's#^agent_go/\(.*\)/[^/]*\.go$#./\1#p' "$CHANGED" | sort -u)"
  existing=""
  nested_mods=""
  for pkg in $pkgs; do
    [[ -d "$pkg" ]] || continue
    # Skip packages inside a nested go.mod (e.g. agent_go/pkg/mcpoauth) from the parent module vet
    # and vet them in their own module directory instead.
    dir="$pkg"
    nested=""
    while [[ "$dir" != "." && "$dir" != "/" ]]; do
      if [[ -f "$dir/go.mod" ]]; then nested="$dir"; break; fi
      dir="$(dirname "$dir")"
    done
    if [[ -n "$nested" ]]; then
      nested_mods="$nested_mods $nested"
    else
      existing="$existing $pkg"
    fi
  done
  [[ -z "$existing" ]] || run "go vet$existing" go vet $existing
  for mod in $(printf '%s\n' $nested_mods | sort -u); do
    run "go vet (agent_go/${mod#./})" env VERIFY_DIR="$WORK/repo/agent_go/${mod#./}" bash -c 'cd "$VERIFY_DIR" && go vet ./...'
  done
  # The engine libraries are their own modules (agent_go/go.mod replaces them with these folders): vet their changed packages there.
  for module in mcpagent multi-llm-provider-go mcp-gateway; do
    pkgs="$(sed -n "s#^$module/\(.*\)/[^/]*\.go\$#./\1#p; s#^$module/[^/]*\.go\$#.#p" "$CHANGED" | sort -u)"
    existing=""
    for pkg in $pkgs; do [[ -d "$WORK/repo/$module/$pkg" ]] && existing="$existing $pkg"; done
    [[ -z "$existing" ]] || run "go vet ($module)$existing" env VERIFY_DIR="$WORK/repo/$module" bash -c 'cd "$VERIFY_DIR" && go vet "$@"' bash $existing
  done
  # Cross-build and vet the macOS CLI only when ./cmd/agentworks or one of its real dependencies changed,
  # using a separate darwin GOCACHE so cross-compile objects never evict hot Linux build cache entries.
  if macos_cli_needed "$CHANGED" "$WORK/repo"; then
    local darwin_cache="$CACHE/go-build-darwin-${VERIFY_SLOT:?}"
    mkdir -p "$darwin_cache"
    trim_gocache "$darwin_cache" "${VERIFY_DARWIN_GOCACHE_MAX_MIB:-1536}" "${VERIFY_DARWIN_GOCACHE_TARGET_MIB:-1024}"
    step "macOS CLI build and vet (arm64 + amd64 in parallel)"
    local arm_out="$WORK/cli-arm64.out" amd_out="$WORK/cli-amd64.out" arm_pid amd_pid arm_rc=0 amd_rc=0
    (
      export GOCACHE="$darwin_cache" VERIFY_STEP_LOG="$WORK/step-go-darwin-arm64.log"
      run "macOS CLI build and vet (arm64)" env GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 bash -c 'go build -o /dev/null ./cmd/agentworks && go vet ./cmd/agentworks ./pkg/agentworksclient'
    ) >"$arm_out" 2>&1 &
    arm_pid=$!
    (
      export GOCACHE="$darwin_cache" VERIFY_STEP_LOG="$WORK/step-go-darwin-amd64.log"
      run "macOS CLI build and vet (amd64)" env GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 bash -c 'go build -o /dev/null ./cmd/agentworks && go vet ./cmd/agentworks ./pkg/agentworksclient'
    ) >"$amd_out" 2>&1 &
    amd_pid=$!
    wait "$arm_pid" || arm_rc=$?
    wait "$amd_pid" || amd_rc=$?
    cat "$arm_out"
    cat "$amd_out"
    if [[ "$arm_rc" != 0 || "$amd_rc" != 0 ]]; then
      fail "macOS CLI build and vet"
    fi
  else
    echo "macOS CLI skipped: no changed file affects ./cmd/agentworks or its dependencies."
  fi
}

# The commit's own Verify-Test lines and MCP E2E guardrail (per commit in a batch).
go_own_checks() {
  local mcp_e2e_regex='^(agent_go/cmd/server/(.*(mcp|oauth|vault|bridge).*|server_routes\.go)|agent_go/pkg/mcpoauth/|mcp-gateway/|mcpagent/(agent/(coding_agents_bridge|connection_session|conversation|session|tool_discovery).*|cmd/mcpbridge/|executor/|mcpcache/|mcpclient/|oauth/)|multi-llm-provider-go/(internal/(clisandbox|slotfs)/|pkg/codingready/))'
  local auto_mcp_e2e=false
  if [[ "${VERIFY_SKIP_AUTO_MCP_E2E:-0}" != "1" ]] && grep -qE "$mcp_e2e_regex" "$CHANGED"; then
    auto_mcp_e2e=true
  fi
  if grep -qE '^Verify-Test:' "$MESSAGE" || [[ "$auto_mcp_e2e" == true ]]; then
    [[ -x "$WORK/landlock-runner" ]] || (cd "$WORK/repo/workspace" && go build -o "$WORK/landlock-runner" ./cmd/landlock-runner) >/dev/null 2>&1 || true
    [[ ! -x "$WORK/landlock-runner" ]] || export AGENTWORKS_LANDLOCK_RUNNER="$WORK/landlock-runner"
  fi
  # Exercise hosted-folder access outside the launcher's private /tmp grant (one folder per commit in a batch).
  mkdir -p "$MEMBER_DIR/linux-test-root"
  export AGENTWORKS_LINUX_TEST_ROOT="$MEMBER_DIR/linux-test-root"
  step "Verifier inner: sha256=$(sha256_file "${BASH_SOURCE[0]}") AGENTWORKS_LINUX_TEST_ROOT=$AGENTWORKS_LINUX_TEST_ROOT"
  while IFS= read -r line; do
    [[ -n "$line" ]] || continue
    case "$line" in
      'workspace '*|'mcp-gateway '*|'mcpagent '*|'multi-llm-provider-go '*|'agent_go/pkg/mcpoauth '*)
        module="${line%% *}"; args="${line#* }"
        # The line goes in through the environment, not the -c string, so its own quotes survive (same eval as the GitHub workflow).
        run "go test ($module) $args" env VERIFY_DIR="$WORK/repo/$module" VERIFY_ARGS="$args" bash -c 'cd "$VERIFY_DIR" && eval "go test $VERIFY_ARGS -count=1"' ;;
      *) run "go test $line" env VERIFY_ARGS="$line" bash -c 'eval "go test $VERIFY_ARGS -count=1"' ;;
    esac
  done < <(grep -E '^Verify-Test:' "$MESSAGE" | sed 's/^Verify-Test:[[:space:]]*//' || true)

  # Layer 1 MCP E2E guardrail: when any MCP/bridge/OAuth/Vault/sandbox/slotfs/codingready
  # file changes, automatically run the fast cross-module MCP E2E suite so cross-layer
  # regressions (such as bridge config <-> slotfs ACLs or gateway upstream recovery)
  # are caught even when a commit omits an explicit Verify-Test line.
  if [[ "$auto_mcp_e2e" == true ]]; then
    step "Auto Layer 1 MCP E2E guardrail triggered"
    if [[ -d "$WORK/repo/agent_go/cmd/server" ]]; then
      run "go test (auto MCP E2E: server)" env VERIFY_DIR="$WORK/repo/agent_go" bash -c 'cd "$VERIFY_DIR" && go test ./cmd/server -run "^TestMCPFullChainE2E" -count=1'
    fi
    if [[ -d "$WORK/repo/multi-llm-provider-go/internal/clisandbox" ]]; then
      run "go test (auto MCP E2E: slotfs/sandbox/ready)" env VERIFY_DIR="$WORK/repo/multi-llm-provider-go" bash -c 'cd "$VERIFY_DIR" && go test ./internal/clisandbox ./internal/slotfs ./pkg/codingready -run "^(TestMCPBridgeSlotLifecycleE2E|TestGrantLockedSkipsPathsOwnedBySlot|TestPrepareColdLaunch|TestWaitForMCPReadyFileAfter)" -count=1'
    fi
    if [[ -d "$WORK/repo/mcp-gateway/e2e" ]]; then
      run "go test (auto MCP E2E: mcp-gateway)" env VERIFY_DIR="$WORK/repo/mcp-gateway" bash -c 'cd "$VERIFY_DIR" && go test ./e2e -run "^(TestM0GovernedCallPath|TestMCPGatewayE2EUpstreamSessionRecovery)" -count=1'
    fi
    if [[ -d "$WORK/repo/agent_go/pkg/mcpoauth" ]]; then
      run "go test (auto MCP E2E: mcpoauth)" env VERIFY_DIR="$WORK/repo/agent_go/pkg/mcpoauth" bash -c 'cd "$VERIFY_DIR" && go test ./... -count=1'
    fi
  fi
}

run_frontend_checks() {
  export VERIFY_TRACK="frontend"
  export VERIFY_STEP_LOG="$WORK/step-frontend.log"
  local phase="${VERIFY_PHASE:-all}"
  cd "$WORK/repo/frontend"
  if [[ "$phase" != own ]]; then
    prepare_frontend_node_modules "$WORK/repo/frontend"
    run "semantic theme contract" npm run check:theme-contract
    run "tsc -b" npx tsc -b
  elif [[ ! -d node_modules ]]; then
    prepare_frontend_node_modules "$WORK/repo/frontend"
  fi
  if [[ "$phase" != shared ]]; then
    files="$(grep -E '^Verify-Vitest:' "$MESSAGE" | sed 's/^Verify-Vitest:[[:space:]]*//' | tr '\n' ' ' || true)"
    if [[ -n "${files// }" ]]; then run "vitest $files" npx vitest run $files; else echo "No Verify-Vitest lines; type check only."; fi
  fi
  if [[ "$phase" != own ]] && grep -q '^frontend/' "$CHANGED" && grep -q 'Verify-Frontend-Build: true' "$MESSAGE"; then
    run "website build" npm run build
  fi
}

run_checks() { # the checks for $CHANGED / $MESSAGE in this VERIFY_PHASE
  detect_needed_checks "$CHANGED" "$MESSAGE"

  if [[ "${VERIFY_PHASE:-all}" != shared ]]; then
    while IFS= read -r file; do
      [[ -n "$file" ]] || continue
      [[ "$file" =~ ^deploy/(common|rootless-linux)/test_[a-z0-9_]+\.py$ && -f "$WORK/repo/$file" ]] || fail "Invalid deployment check: $file"
      run "deployment check $file" python3 "$WORK/repo/$file"
    done < <(grep -E '^Verify-Deploy:' "$MESSAGE" | sed 's/^Verify-Deploy:[[:space:]]*//' || true)
  fi

  if [[ "$go_needed" == true && "$frontend_needed" == true ]]; then
    step "Running Go and frontend checks in parallel"
    fe_out="$WORK/track-frontend.out"
    fe_pid=""
    trap '[[ -z "${fe_pid:-}" ]] || kill "$fe_pid" 2>/dev/null || true' EXIT
    ( run_frontend_checks ) >"$fe_out" 2>&1 &
    fe_pid=$!
    go_rc=0
    ( run_go_checks ) || go_rc=$?
    fe_rc=0
    wait "$fe_pid" || fe_rc=$?
    fe_pid=""
    trap - EXIT
    if [[ "$fe_rc" != 0 ]]; then
      echo "--- frontend checks (failed) ---" >&2
      cat "$fe_out" >&2
    else
      echo "--- frontend checks ---"
      cat "$fe_out"
    fi
    if [[ "$go_rc" != 0 && "$fe_rc" != 0 ]]; then
      fail "Go and frontend checks"
    elif [[ "$go_rc" != 0 ]]; then
      exit "$go_rc"
    elif [[ "$fe_rc" != 0 ]]; then
      exit "$fe_rc"
    fi
  elif [[ "$go_needed" == true ]]; then
    ( run_go_checks )
  elif [[ "$frontend_needed" == true ]]; then
    ( run_frontend_checks )
  fi

  [[ "$go_needed" == true || "$frontend_needed" == true ]] || grep -q '^Verify-Deploy:' "$MESSAGE" || echo "Nothing to verify: no Go or website changes and no Verify-Test or Verify-Vitest line."
}

if [[ "$BATCH" == 1 ]]; then
  # A batch (the outer wrote members.txt, the union changed.txt/message.txt and m/<n>/{changed,message}.txt): the shared steps
  # once on the merged tree; when they pass, each commit's own lines with its own files and message. Results go to files the
  # outer reads; background + wait keeps `set -e` active inside each part.
  ( STEP_LABEL="batch"; VERIFY_PHASE=shared; run_checks ) > "$WORK/shared.log" 2>&1 < /dev/null &
  rc=0; wait $! || rc=$?
  echo "$rc" > "$WORK/shared.rc"
  if [[ "$rc" == 0 ]]; then
    while read -r idx msha _; do
      (
        SHA="$msha"; CHANGED="$WORK/m/$idx/changed.txt"; MESSAGE="$WORK/m/$idx/message.txt"; MEMBER_DIR="$WORK/m/$idx"
        VERIFY_PHASE=own
        echo "changed files:"; sed 's/^/  /' "$CHANGED"
        run_checks
        echo
        step "VERIFY: PASSED"
      ) > "$WORK/m/$idx/own.log" 2>&1 < /dev/null &
      rc=0; wait $! || rc=$?
      echo "$rc" > "$WORK/m/$idx/rc"
    done < "$WORK/members.txt"
  fi
  exit 0
fi

run_checks
echo
step "VERIFY: PASSED"
