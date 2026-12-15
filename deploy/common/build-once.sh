#!/usr/bin/env bash
# Build once, deploy everywhere (PLAT-426): the local half, sourced by deploy.sh (needs REPO_ROOT, the repository root of this checkout).
# Talks to the build host over ssh (BUILD_HOST, BUILD_PORT, BUILD_USER, BUILD_SSH_KEY, BUILDS_DIR) to build, list, select and ship
# a release made by deploy/common/build-release.sh. Written for bash 3.2 (macOS): no associative arrays, no ${var@Q}.

BUILDS_DIR="${BUILDS_DIR:-/srv/_builds}"

# An operator may temporarily lower the default 10 GiB floor to ship cleanup.
# Validate before constructing a remote command; never pass shell text through.
build_disk_override_arg() {
  [[ -n "${BUILD_DISK_MIN_FREE_GIB+x}" ]] || return 0
  [[ "$BUILD_DISK_MIN_FREE_GIB" =~ ^[0-9]+([.][0-9]+)?$ ]] || {
    echo "BUILD_DISK_MIN_FREE_GIB must be a nonnegative number" >&2; return 2;
  }
  printf ' --setenv=BUILD_DISK_MIN_FREE_GIB=%s' "$BUILD_DISK_MIN_FREE_GIB"
}

build_ssh() {
  local key=()
  [[ -z "${BUILD_SSH_KEY:-}" ]] || key=(-i "$BUILD_SSH_KEY")
  ssh -p "${BUILD_PORT:?set BUILD_PORT in the private deployments/deploy.env}" -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=30 -o ServerAliveCountMax=6 -o StrictHostKeyChecking=accept-new ${key[@]+"${key[@]}"} \
    "${BUILD_USER:-root}@${BUILD_HOST:?set BUILD_HOST in the private deployments/deploy.env}" "$@"
}

# DEPLOY_BRANCH chooses what a deploy ships: only main is supported (dev is retired).
deploy_branch() {
  case "${DEPLOY_BRANCH:-main}" in
    main) printf 'main\n' ;;
    *) echo "DEPLOY_BRANCH must be main (got '${DEPLOY_BRANCH}'; dev is retired)" >&2; return 1 ;;
  esac
}

# branch_ref <dir>: origin/<DEPLOY_BRANCH> of that checkout (fetched when missing).
branch_ref() {
  local branch
  branch="$(deploy_branch)" || return 1
  if git -C "$1" rev-parse -q --verify "refs/remotes/origin/$branch^{commit}" >/dev/null 2>&1; then echo "origin/$branch"; return; fi
  git -C "$1" fetch -q origin "+refs/heads/$branch:refs/remotes/origin/$branch" >/dev/null 2>&1 \
    && git -C "$1" rev-parse -q --verify "refs/remotes/origin/$branch^{commit}" >/dev/null 2>&1 \
    && { echo "origin/$branch"; return; }
  echo "DEPLOY_BRANCH=$branch: this repository has no origin/$branch (cannot fetch it); refusing." >&2
  return 1
}

# commit_on_branch <dir> <sha>: the pushed deploy branch (branch_ref) holds this commit, or the commit is an older commit of it plus
# changes that are each already on it. The second case lets a release carry finished fixes without newer work that a server cannot
# take yet. Nothing that has not landed on that pushed branch passes, never an arbitrary local commit. The version file is left out
# of the comparison: every commit bumps it, so it always differs.
# Go test files are left out too (reviewer, 7 Nov): deploy builds do not compile tests, and a test file often cannot cherry-pick
# cleanly because the branch's earlier test edits sit in its context. All production code in a pinned build must still be on the branch.
patch_id() {
  git -C "$1" diff-tree -p "$2" -- . ':(exclude)frontend/src/version.ts' ':(exclude)*_test.go' | git patch-id --stable | cut -d' ' -f1
}
commit_on_branch() {
  local dir="$1" sha="$2" ref base commit landed id
  ref="$(branch_ref "$dir")" || return 1
  git -C "$dir" merge-base --is-ancestor "$sha" "$ref" 2>/dev/null && return 0
  base="$(git -C "$dir" merge-base "$sha" "$ref" 2>/dev/null)" || return 1
  [[ -z "$(git -C "$dir" rev-list --merges "$base..$sha")" ]] || return 1
  landed="$(for commit in $(git -C "$dir" rev-list --no-merges "$base..$ref"); do patch_id "$dir" "$commit"; done)"
  for commit in $(git -C "$dir" rev-list "$base..$sha"); do
    id="$(patch_id "$dir" "$commit")"
    # No ID: the commit changes only the version file or test files, so it carries no production code to compare.
    [[ -n "$id" ]] || { echo "pin check: ${commit:0:10} changes no production code (version or test files only); skipped" >&2; continue; }
    grep -qxF "$id" <<<"$landed" || return 1
  done
}

to_https_url() {
  local url="$1"
  url="${url/ssh:\/\/git@github.com\//https://github.com/}"
  url="${url/git@github.com:/https://github.com/}"
  url="${url%.git}"
  [[ "$url" =~ ^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo "Unsupported repository URL: $1" >&2; return 1; }
  printf '%s\n' "$url"
}

# Builds on the build host, printing the build's name on stdout (progress on stderr). Reuses the build of the same revision.
build_release_remote() {
  local disk_override
  disk_override="$(build_disk_override_arg)" || return $?
  local branch url sha args=() out name source=""
  branch="$(deploy_branch)" || return 1
  url="$(to_https_url "$(git -C "$REPO_ROOT" remote get-url origin)")" || return 1
  # DEPLOY_SHA_MCP_AGENT_BUILDER_GO builds that commit instead of the branch head, so a release can leave out work still landing on the branch.
  # It must pass commit_on_branch.
  if [[ -n "${DEPLOY_SHA_MCP_AGENT_BUILDER_GO:-}" ]]; then
    [[ "$DEPLOY_SHA_MCP_AGENT_BUILDER_GO" =~ ^[0-9a-f]{40}$ ]] || { echo "DEPLOY_SHA_MCP_AGENT_BUILDER_GO must be a full 40-hex commit" >&2; return 1; }
    commit_on_branch "$REPO_ROOT" "$DEPLOY_SHA_MCP_AGENT_BUILDER_GO" \
      || { echo "DEPLOY_SHA_MCP_AGENT_BUILDER_GO ${DEPLOY_SHA_MCP_AGENT_BUILDER_GO:0:10} is not an ancestor of $(branch_ref "$REPO_ROOT"), and not an ancestor plus changes already on it; refusing." >&2; return 1; }
    sha="$DEPLOY_SHA_MCP_AGENT_BUILDER_GO" source=" (pinned)"
  else
    sha="$(git ls-remote "$url" "refs/heads/$branch" | awk '{print $1}')"
  fi
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] || { echo "Cannot resolve $branch of $url" >&2; return 1; }
  echo "  $branch = ${sha:0:10}$source" >&2
  args+=(--source mcp-agent-builder-go "$url" "$sha")
  [[ "${DEPLOY_FORCE_BUILD:-0}" != 1 ]] || args+=(--force)
  local quoted="" arg
  for arg in "${args[@]}"; do quoted+=" $(printf '%q' "$arg")"; done
  echo "==> Building the release once on ${BUILD_HOST:-the build host} (reused when this revision was already built)" >&2
  build_ssh "install -d -m 0755 '$BUILDS_DIR' && cat > '$BUILDS_DIR/.build-release.sh' && chmod 0755 '$BUILDS_DIR/.build-release.sh'" < "$REPO_ROOT/deploy/common/build-release.sh"
  # CPU and memory limits keep the live products on this box responsive (override with BUILD_CPU_QUOTA / BUILD_MEMORY_MAX).
  local unit="agentworks-build-$(date +%s)-$$"
  deploy_lock_phase building "$unit"
  out="$(build_ssh "systemd-run --unit='$unit' --quiet --wait --pipe --collect --setenv=HOME=/root$disk_override --setenv=BUILDS_DIR='$BUILDS_DIR' -p CPUQuota=${BUILD_CPU_QUOTA:-800%} -p MemoryMax=${BUILD_MEMORY_MAX:-12G} -p Nice=10 bash '$BUILDS_DIR/.build-release.sh'$quoted" | tee /dev/stderr)" || true
  name="$(printf '%s\n' "$out" | sed -n 's/^BUILD_NAME=//p' | tail -n 1)"
  if [[ -z "$name" ]] && deploy_build_cancelled; then echo "[DEPLOY] build cancelled by a newer request" >&2; return 75; fi
  [[ -n "$name" ]] || { echo "The build did not report a build name" >&2; return 1; }
  deploy_lock_phase activating
  printf '%s\n' "$name"
}

# Fast compile-only check on the build host (deploy/common/compile-check.sh): changed Go packages (go build + go vet) and
# frontend tsc --noEmit only, using warm shared caches with no shared queue (target: 30-60s).
compile_check_remote() { # [ref]
  local ref="${1:-HEAD}" sha url branch="" pushed=0 rc=0
  sha="$(git -C "$REPO_ROOT" rev-parse --verify "${ref}^{commit}" 2>/dev/null || true)"
  if [[ ! "$sha" =~ ^[0-9a-f]{40}$ ]]; then
    git -C "$REPO_ROOT" fetch -q origin "$ref" >/dev/null 2>&1 || true
    sha="$(git -C "$REPO_ROOT" rev-parse --verify "FETCH_HEAD^{commit}" 2>/dev/null || git -C "$REPO_ROOT" rev-parse --verify "${ref}^{commit}" 2>/dev/null || true)"
  fi
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] || { echo "Cannot resolve commit ref: $ref" >&2; return 2; }
  url="$(to_https_url "$(git -C "$REPO_ROOT" remote get-url origin)")" || return 1
  if ! git -C "$REPO_ROOT" merge-base --is-ancestor "$sha" origin/main 2>/dev/null; then
    branch="hetzner-check/${sha:0:10}-$$"
    git -C "$REPO_ROOT" push -q -f origin "$sha:refs/heads/$branch" || { echo "Could not push $branch" >&2; return 1; }
    pushed=1
  fi
  echo "==> Compile-checking ${sha:0:10} on ${BUILD_HOST:-the build host}" >&2
  build_ssh "install -d -m 0755 '$BUILDS_DIR' && t=\$(mktemp '$BUILDS_DIR/.compile-check.XXXXXX') && cat > \"\$t\" && chmod 0755 \"\$t\" && mv -f \"\$t\" '$BUILDS_DIR/.compile-check.sh'" < "$REPO_ROOT/deploy/common/compile-check.sh" \
    || { [[ "$pushed" != 1 ]] || git -C "$REPO_ROOT" push -q origin --delete "$branch" >/dev/null 2>&1 || true; echo "Cannot reach the build host" >&2; return 1; }
  build_ssh "systemd-run --quiet --wait --pipe --collect --setenv=HOME=/root --setenv=BUILDS_DIR='$BUILDS_DIR' -p CPUQuota=${CHECK_CPU_QUOTA:-400%} -p MemoryMax=${CHECK_MEMORY_MAX:-6G} -p Nice=15 bash '$BUILDS_DIR/.compile-check.sh' --url '$url' --sha '$sha' --builds-dir '$BUILDS_DIR'" || rc=$?
  [[ "$pushed" != 1 ]] || git -C "$REPO_ROOT" push -q origin --delete "$branch" >/dev/null 2>&1 || true
  return "$rc"
}

# Runs compile_check_remote on a PR's head commit and merges with `gh pr merge --rebase` only if it compiles cleanly.
merge_pr_remote() { # <pr-number> [extra gh pr merge flags...]
  local pr="${1:-}"
  [[ -n "$pr" ]] || { echo "Usage: ./deploy.sh merge <pr-number> [gh pr merge flags...]" >&2; return 2; }
  shift
  local sha
  sha="$(gh pr view "$pr" --json headRefOid -q .headRefOid)" || { echo "Could not read PR #$pr head SHA" >&2; return 1; }
  [[ "$sha" =~ ^[0-9a-f]{40}$ ]] || { echo "Unexpected head SHA for PR #$pr: $sha" >&2; return 1; }
  compile_check_remote "$sha" || { echo "Merge blocked: PR #$pr (${sha:0:10}) failed compile-check." >&2; return 1; }
  gh pr merge "$pr" --rebase "$@"
}

# Verifies HEAD on the build host (deploy/common/verify-change.sh): the same build, vet and Verify-* tests as GitHub, faster.
# The commit must be pushed for the host to fetch it, so it goes to a throwaway branch hetzner-verify/<name> (not verify/*, which
# would also start the GitHub workflow) that is deleted afterwards.
verify_change_remote() {
  local disk_override
  disk_override="$(build_disk_override_arg)" || return $?
  local name="${1:-$(git -C "$REPO_ROOT" rev-parse --short HEAD)}" sha url branch rc
  sha="$(git -C "$REPO_ROOT" rev-parse HEAD)"
  branch="hetzner-verify/$name"
  url="$(to_https_url "$(git -C "$REPO_ROOT" remote get-url origin)")" || return 1
  git -C "$REPO_ROOT" push -q -f origin "HEAD:refs/heads/$branch" || { echo "Could not push $branch" >&2; return 1; }
  echo "==> Verifying ${sha:0:10} on ${BUILD_HOST:-the build host}" >&2
  # Replace the script with a new file (rename), never rewrite it in place: another verification may be running it.
  build_ssh "install -d -m 0755 '$BUILDS_DIR' && t=\$(mktemp '$BUILDS_DIR/.verify-change.XXXXXX') && cat > \"\$t\" && chmod 0755 \"\$t\" && mv -f \"\$t\" '$BUILDS_DIR/.verify-change.sh'" < "$REPO_ROOT/deploy/common/verify-change.sh" \
    || { git -C "$REPO_ROOT" push -q origin --delete "$branch" >/dev/null 2>&1; echo "Cannot reach the build host" >&2; return 1; }
  # Lower limits than a build so a verification never starves a deploy build that runs at the same time.
  rc=0
  build_ssh "systemd-run --quiet --wait --pipe --collect --setenv=HOME=/root$disk_override --setenv=BUILDS_DIR='$BUILDS_DIR' -p CPUQuota=${VERIFY_CPU_QUOTA:-400%} -p MemoryMax=${VERIFY_MEMORY_MAX:-8G} -p Nice=15 bash '$BUILDS_DIR/.verify-change.sh' --url '$url' --sha '$sha' --builds-dir '$BUILDS_DIR'" || rc=$?
  git -C "$REPO_ROOT" push -q origin --delete "$branch" >/dev/null 2>&1 || true
  return $rc
}

# Runs the full server test suite on the build host at idle CPU/IO priority (#4340) and reports only failures new since
# the previous run. Never deploys and never takes a verify slot lock. cmd/server runs as 6 side-by-side shards by default
# (--shards N; #7986): the tests mostly wait, so 6 shards fit the same 200% CPU cap (14 Dec: 1,582 s -> ~10 min).
nightly_tests_remote() {
  local disk_override
  disk_override="$(build_disk_override_arg)" || return $?
  local branch="main" sha="" packages="./..." timeout="30m" report_issue="" open_issue=0 include_baseline=0 no_save_state=0 shards="${NIGHTLY_SHARDS:-6}"
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --branch) branch="$2"; shift 2 ;;
      --sha) sha="$2"; shift 2 ;;
      --packages) packages="$2"; shift 2 ;;
      --timeout) timeout="$2"; shift 2 ;;
      --open-issue) open_issue=1; shift ;;
      --report-issue) report_issue="$2"; shift 2 ;;
      --include-baseline) include_baseline=1; shift ;;
      --no-save-state) no_save_state=1; shift ;;
      --shards) shards="$2"; shift 2 ;;
      *) echo "Unknown nightly-tests argument: $1" >&2; return 2 ;;
    esac
  done
  [[ -z "$sha" || "$sha" =~ ^[0-9a-f]{40}$ ]] || { echo "--sha must be a full 40-hex commit" >&2; return 2; }
  [[ -z "$report_issue" || "$report_issue" =~ ^[0-9]+$ ]] || { echo "--report-issue must be a GitHub issue number" >&2; return 2; }
  local url
  url="$(to_https_url "$(git -C "$REPO_ROOT" remote get-url origin)")" || return 1

  # Atomic replace so an in-flight run is never overwritten in place.
  build_ssh "install -d -m 0755 '$BUILDS_DIR' && t=\$(mktemp '$BUILDS_DIR/.nightly-tests.XXXXXX') && cat > \"\$t\" && chmod 0755 \"\$t\" && mv -f \"\$t\" '$BUILDS_DIR/.nightly-tests.sh'" < "$REPO_ROOT/deploy/common/nightly-tests.sh" \
    || { echo "Cannot reach the build host" >&2; return 1; }
  build_ssh "t=\$(mktemp '$BUILDS_DIR/.nightly_tests_report.XXXXXX') && cat > \"\$t\" && chmod 0644 \"\$t\" && mv -f \"\$t\" '$BUILDS_DIR/.nightly_tests_report.py'" < "$REPO_ROOT/deploy/common/nightly_tests_report.py" \
    || { echo "Cannot upload nightly report helper to the build host" >&2; return 1; }

  local args=(--url "$url" --branch "$branch" --builds-dir "$BUILDS_DIR" --packages "$packages" --timeout "$timeout" --report-script "$BUILDS_DIR/.nightly_tests_report.py")
  [[ -z "$sha" ]] || args+=(--sha "$sha")
  [[ "$no_save_state" != 1 ]] || args+=(--no-save-state)
  args+=(--shards "$shards")
  local quoted="" arg
  for arg in "${args[@]}"; do quoted+=" $(printf '%q' "$arg")"; done

  local unit="agentworks-nightly-tests-$(date +%s)-$$"
  local out rc=0
  out="$(build_ssh "systemd-run --unit='$unit' --quiet --wait --pipe --collect --setenv=HOME=/root$disk_override --setenv=BUILDS_DIR='$BUILDS_DIR' -p CPUQuota=${NIGHTLY_CPU_QUOTA:-200%} -p MemoryMax=${NIGHTLY_MEMORY_MAX:-6G} -p Nice=19 -p IOSchedulingClass=idle bash '$BUILDS_DIR/.nightly-tests.sh'$quoted")" || rc=$?
  if [[ "$rc" == 75 ]]; then
    echo "Nightly server tests already running on the build host; skipped." >&2
    return 0
  fi
  if [[ "$rc" != 0 ]]; then
    printf '%s\n' "$out" >&2
    return "$rc"
  fi

  local report_line
  report_line="$(printf '%s\n' "$out" | grep '^NIGHTLY_REPORT_JSON=' | tail -n 1 || true)"
  [[ -n "$report_line" ]] || { echo "Nightly test runner did not emit NIGHTLY_REPORT_JSON" >&2; return 1; }
  printf '%s\n' "$report_line"

  local fmt_args=(format-issue --report-json -)
  [[ "$include_baseline" != 1 ]] || fmt_args+=(--include-baseline)
  local title body
  title="$(printf '%s\n' "$report_line" | python3 "$REPO_ROOT/deploy/common/nightly_tests_report.py" "${fmt_args[@]}" --field title)"
  body="$(printf '%s\n' "$report_line" | python3 "$REPO_ROOT/deploy/common/nightly_tests_report.py" "${fmt_args[@]}" --field body)"

  if [[ -z "$body" ]]; then
    echo "No new failures since previous run." >&2
    return 0
  fi

  local repo_slug
  repo_slug="${url#https://github.com/}"
  if [[ "$open_issue" == 1 ]]; then
    printf '%s\n' "$body" | gh issue create -R "$repo_slug" --title "$title" --body-file - >&2
  elif [[ -n "$report_issue" ]]; then
    printf '%s\n' "$body" | gh issue comment "$report_issue" -R "$repo_slug" --body-file - >&2
  else
    printf '\n%s\n\n%s\n' "$title" "$body" >&2
  fi
  return 0
}

# Removes old builds on the build host: all but the newest BUILD_KEEP (default 1), never a pinned one or one younger than 15 minutes. Run after every
# successful deploy; a pruning problem never fails a deploy.
prune_builds_remote() {
  build_ssh "install -d -m 0755 '$BUILDS_DIR' && cat > '$BUILDS_DIR/.build-release.sh' && chmod 0755 '$BUILDS_DIR/.build-release.sh'" < "$REPO_ROOT/deploy/common/build-release.sh" \
    || { echo "Build pruning skipped (cannot reach the build host)" >&2; return 0; }
  build_ssh "BUILDS_DIR='$BUILDS_DIR' '$BUILDS_DIR/.build-release.sh' --prune-only --builds-dir '$BUILDS_DIR' --keep '${BUILD_KEEP:-1}'" >&2 \
    || echo "Build pruning failed (the deploy itself succeeded)" >&2
}

# find_build <name|sha prefix>: prints "<name> <sha>" for the one matching build, or fails.
find_build() {
  [[ "$1" =~ ^[0-9A-Za-z._-]+$ ]] || { echo "Invalid build selector: $1" >&2; return 1; }
  build_ssh "python3 - find '$BUILDS_DIR' '$1'" < "$REPO_ROOT/deploy/common/release_manifest.py"
}

# A chosen (older) build may be deployed only if its revision passes commit_on_branch.
check_build_on_branch() { # name sha
  local name="$1" sha="$2" branch
  branch="$(deploy_branch)" || return 1
  git -C "$REPO_ROOT" fetch -q origin "+refs/heads/$branch:refs/remotes/origin/$branch" >/dev/null 2>&1 || { echo "Cannot fetch origin/$branch to check ancestry; refusing." >&2; return 1; }
  commit_on_branch "$REPO_ROOT" "$sha" \
    || { echo "Build $name holds ${sha:0:10}, which is not an ancestor of $(branch_ref "$REPO_ROOT"), nor one plus changes already on it; refusing." >&2; return 1; }
}

# Prints the build name to deploy: the pinned one (a batch target), the chosen one (--build), or a build of the current branch head.
ensure_prebuilt_build() {
  local found
  if [[ -n "${DEPLOY_PREBUILT_NAME:-}" ]]; then printf '%s\n' "$DEPLOY_PREBUILT_NAME"; return; fi
  if [[ -n "${DEPLOY_BUILD:-}" ]]; then
    found="$(find_build "$DEPLOY_BUILD")" || { echo "No unique build matches '$DEPLOY_BUILD' (see ./deploy.sh builds)" >&2; return 1; }
    echo "==> Using existing build: $found" >&2
    # shellcheck disable=SC2086
    check_build_on_branch $found || return 1
    printf '%s\n' "${found%% *}"
    return
  fi
  build_release_remote
}

# Streams a trimmed copy of a build to server A (no mcpagent/provider source, no downloads/: that host never used them).
ship_build_to_aws_server() { # name remote_job_dir
  local name="$1" job="$2"
  build_ssh "tar -C '$BUILDS_DIR' --exclude='$name/source/mcp-agent-builder-go/mcpagent' --exclude='$name/source/mcp-agent-builder-go/multi-llm-provider-go' --exclude='$name/downloads' -cf - '$name' | gzip -3" \
    | "${SSH[@]}" "cd '$job' && tar -xzf - && mv '$name' build"
}


# Publishes a build to the public builds repository from the build host (deploy/common/publish-build.sh: idempotent; repairs a
# half upload; prunes old releases). Prints the release tag on stdout when the build is on GitHub, nothing when it is not (for
# example no upload token on the build host yet, which is only a message, never a failure). Progress goes to stderr.
publish_build_remote() { # name
  local name="$1" out
  build_ssh "install -d -m 0755 '$BUILDS_DIR' && cat > '$BUILDS_DIR/.publish-build.sh' && chmod 0755 '$BUILDS_DIR/.publish-build.sh'" < "$REPO_ROOT/deploy/common/publish-build.sh" || return 1
  out="$(build_ssh "BUILDS_DIR='$BUILDS_DIR' bash '$BUILDS_DIR/.publish-build.sh' '$BUILDS_DIR/$name'" | tee /dev/stderr)" || return 1
  printf '%s\n' "$out" | sed -n 's/^RELEASE_TAG=//p' | tail -n 1
}

# Gets the trimmed build onto the server A job folder as <job>/build. DEPLOY_BUILD_TRANSPORT: auto (default: Server A downloads the build from
# GitHub, and the old stream through this machine is the fallback when the release is missing or the download fails), github
# (never fall back), stream (the old path only). Needs SSH (the ssh command line to server A) like ship_build_to_aws_server.
deliver_build_to_aws_server() { # name remote_job_dir manifest_sha256
  local name="$1" job="$2" hash="$3" mode="${DEPLOY_BUILD_TRANSPORT:-auto}" tag="" why=""
  case "$mode" in auto|github|stream) ;; *) echo "DEPLOY_BUILD_TRANSPORT must be auto, github or stream (got '$mode')" >&2; return 1 ;; esac
  if [[ "$mode" != stream ]]; then
    tag="$(publish_build_remote "$name")" || tag=""
    if [[ -z "$tag" ]]; then
      why="the build is not on GitHub (no upload token on the build host yet, or the upload failed)"
    else
      echo "==> The AWS server downloads build $name itself from GitHub ($tag)" >&2
      if "${SSH[@]}" "cat > '$job/fetch-build.sh'" < "$REPO_ROOT/deploy/common/fetch-build.sh" \
         && "${SSH[@]}" "bash '$job/fetch-build.sh' '$tag' build-trimmed.tar.gz '$hash' '$job/build'"; then
        return 0
      fi
      why="The AWS server could not download and verify $tag"
    fi
    [[ "$mode" != github ]] || { echo "DEPLOY_BUILD_TRANSPORT=github: $why" >&2; return 1; }
    echo "==> Falling back to streaming the build through this machine: $why" >&2
  fi
  ship_build_to_aws_server "$name" "$job"
}

# Gets a build onto a product host that cannot read the build host's folder (PREBUILT_DELIVERY=fetch) as
# dest (<app>/prebuilt/<name>). The host downloads the published release from GitHub and checks the manifest hash read
# from the build host; without a release (or when that fails) the build is streamed through this machine. Older copies
# in the same folder are removed first: each release copies what it needs. Needs SSH (the ssh command line to the host).
deliver_build_to_product_host() { # name dest
  local name="$1" dest="$2" parent hash tag=""
  parent="$(dirname "$dest")"
  "${SSH[@]}" "install -d -m 0700 '$parent' && find '$parent' -mindepth 1 -maxdepth 1 ! -name '$name' -exec rm -rf {} +"
  if "${SSH[@]}" "test -f '$dest/manifest.json'"; then
    echo "==> Build $name is already on the host" >&2
    return 0
  fi
  hash="$(build_ssh "sha256sum '$BUILDS_DIR/$name/manifest.json'" | awk '{print $1}')"
  [[ "$hash" =~ ^[0-9a-f]{64}$ ]] || { echo "Cannot read the manifest hash of $name" >&2; return 1; }
  tag="$(publish_build_remote "$name")" || tag=""
  if [[ -n "$tag" ]]; then
    echo "==> The host downloads build $name from GitHub ($tag)" >&2
    if "${SSH[@]}" "cat > '$parent/.fetch-build.sh'" < "$REPO_ROOT/deploy/common/fetch-build.sh" \
       && "${SSH[@]}" "bash '$parent/.fetch-build.sh' '$tag' build.tar.gz '$hash' '$dest'; rc=\$?; rm -f '$parent/.fetch-build.sh'; exit \$rc"; then
      return 0
    fi
  fi
  echo "==> Streaming build $name to the host through this machine" >&2
  build_ssh "tar -C '$BUILDS_DIR' -cf - '$name' | gzip -3" \
    | "${SSH[@]}" "set -e; t=\$(mktemp -d '$parent/.in.XXXXXX'); trap 'rm -rf \"\$t\"' EXIT; tar -xzf - -C \"\$t\"
      test \"\$(sha256sum \"\$t/$name/manifest.json\" | cut -d' ' -f1)\" = '$hash' || { echo 'streamed build: manifest hash mismatch' >&2; exit 1; }
      mv \"\$t/$name\" '$dest'"
}

# ---- One deploy per server at a time, visible to everyone who deploys -------------------------------------------------------------
# A deploy holds <builds-dir>/.deploys/<server> on the build host (every deploy already reaches it), with who holds it and since
# when. A second deploy to the same server waits and says whose deploy it is waiting for; `./deploy.sh queue` lists the holders.
# A holder older than DEPLOY_LOCK_STALE_MINUTES (default 40) is treated as abandoned. Agents stop coordinating deploys by message.
deploy_lock_who() {
  local rev
  rev="$(git -C "$REPO_ROOT" rev-parse --short=8 HEAD 2>/dev/null || echo unknown)"
  printf '%s@%s (%s) %s' "$(id -un)" "$(hostname -s)" "${DEPLOY_WHO:-$(basename "$REPO_ROOT")}" "$rev"
}

# Latest wins per server (owner, 17 Nov). Every deploy builds the branch head, so of the deploys waiting for one server only
# the newest needs to run: each waiter leaves its request in .deploys/.queue-<server>/, and an older waiter exits 0 as
# superseded as soon as a newer one is queued. A newer request also cancels a build that is still compiling (phase file
# "building", never once activation started), and a request whose commit was the last one deployed exits as superseded.
deploy_requested_sha() {
  if [[ -n "${DEPLOY_SHA_MCP_AGENT_BUILDER_GO:-}" ]]; then
    printf '%s\n' "$DEPLOY_SHA_MCP_AGENT_BUILDER_GO"
    return 0
  fi
  git -C "$REPO_ROOT" ls-remote origin "refs/heads/${DEPLOY_BRANCH:-main}" 2>/dev/null | awk '{print $1; exit}'
}

deploy_lock_take() { # server
  local server="$1" who out last="" sha id
  who="$(deploy_lock_who)"
  sha="$(deploy_requested_sha)"; sha="${sha:-unknown}"
  id="$(date +%s%N)-$$"
  DEPLOY_REQUESTED_SHA="$sha"; export DEPLOY_REQUESTED_SHA
  build_ssh "d='$BUILDS_DIR/.deploys'; install -d -m 0777 \"\$d/.queue-$server\" 2>/dev/null || mkdir -p \"\$d/.queue-$server\"; printf '%s\n' '$sha' > \"\$d/.queue-$server/$id\"" || return 1
  echo "[DEPLOY] queued server=$server sha=${sha:0:10}" >&2
  while :; do
    out="$(build_ssh "d='$BUILDS_DIR/.deploys'; q=\"\$d/.queue-$server\"; l=\"\$d/$server\"
      if [ -d \"\$l\" ] && [ \$(( \$(date +%s) - \$(stat -c %Y \"\$l\") )) -gt $(( ${DEPLOY_LOCK_STALE_MINUTES:-40} * 60 )) ]; then
        echo \"abandoned: \$(cat \"\$l/holder\" 2>/dev/null)\" >&2; rm -rf \"\$l\"
      fi
      touch \"\$q/$id\" 2>/dev/null; find \"\$q\" -type f -mmin +2 -delete 2>/dev/null  # a waiter that died stops counting
      newest=\$(ls \"\$q\" 2>/dev/null | sort | tail -n 1)
      if [ -n \"\$newest\" ] && [ \"\$newest\" != '$id' ]; then
        echo \"SUPERSEDED \$(cat \"\$q/\$newest\" 2>/dev/null)\"; rm -f \"\$q/$id\"; exit 0
      fi
      if [ \"\$(cat \"\$d/.last-$server\" 2>/dev/null)\" = '$sha' ] && [ '$sha' != unknown ] && [ '${DEPLOY_FORCE_BUILD:-0}' != 1 ]; then
        echo \"SUPERSEDED $sha\"; rm -f \"\$q/$id\"; exit 0
      fi
      if mkdir \"\$l\" 2>/dev/null; then printf '%s\n' '$who' > \"\$l/holder\"; printf '%s\n' '$sha' > \"\$l/sha\"; rm -f \"\$q/$id\"; echo TAKEN; exit 0; fi
      if [ \"\$(cut -d' ' -f1 \"\$l/phase\" 2>/dev/null)\" = building ] && [ \"\$(cat \"\$l/sha\" 2>/dev/null)\" != '$sha' ] && [ ! -e \"\$l/cancelled\" ]; then
        touch \"\$l/cancelled\"; systemctl stop \"\$(cut -d' ' -f2 \"\$l/phase\")\" >/dev/null 2>&1 || true
        echo \"CANCELLED \$(cat \"\$l/sha\" 2>/dev/null)\"; exit 0
      fi
      t=\$(stat -c %Y \"\$l\" 2>/dev/null || date +%s)  # the holder may finish between the checks above and here
      echo \"HELD \$(cat \"\$l/holder\" 2>/dev/null) since \$(date -u -d @\$t +%H:%MZ) (\$(( (\$(date +%s) - t) / 60 )) min)\"")" || return 1
    case "$out" in
      TAKEN) echo "[DEPLOY] started server=$server sha=${sha:0:10}" >&2; echo "==> Deploying $server (others wait until this deploy is live)" >&2; return 0 ;;
      SUPERSEDED*) echo "[DEPLOY] superseded server=$server sha=${sha:0:10} by ${out#SUPERSEDED }" >&2; exit 0 ;;
      CANCELLED*) echo "[DEPLOY] cancelled_build server=$server old=${out#CANCELLED } new=${sha:0:10}" >&2; continue ;;
    esac
    if [[ "${out%% since*}" != "$last" ]]; then
      echo "==> Waiting: $server is being deployed by ${out#HELD }" >&2
      last="${out%% since*}"
    fi
    sleep 15
  done
}

# Marks the holder's phase for waiters: "building <unit>" may be cancelled by a newer request, "activating" never is.
deploy_lock_phase() { # phase [unit]
  [[ -n "${DEPLOY_LOCK_NAME:-}" ]] || return 0
  build_ssh "l='$BUILDS_DIR/.deploys/$DEPLOY_LOCK_NAME'; [ -d \"\$l\" ] && printf '%s\n' '$1 ${2:-}' > \"\$l/phase\"" >/dev/null 2>&1 || true
}

deploy_build_cancelled() {
  [[ -n "${DEPLOY_LOCK_NAME:-}" ]] && build_ssh "test -e '$BUILDS_DIR/.deploys/$DEPLOY_LOCK_NAME/cancelled'" >/dev/null 2>&1
}

deploy_lock_release() { # server [rc]
  local done=""
  [[ "${2:-1}" == 0 && -n "${DEPLOY_REQUESTED_SHA:-}" ]] && done="printf '%s\n' '$DEPLOY_REQUESTED_SHA' > '$BUILDS_DIR/.deploys/.last-$1';"
  build_ssh "$done rm -rf '$BUILDS_DIR/.deploys/$1'" >/dev/null 2>&1 || true
}

deploy_lock_list() {
  build_ssh "cd '$BUILDS_DIR/.deploys' 2>/dev/null && for l in *; do [ -d \"\$l\" ] && echo \"\$l: \$(cat \"\$l/holder\" 2>/dev/null) since \$(date -u -d @\$(stat -c %Y \"\$l\") +%H:%MZ)\"; done" | grep . || echo "No deploy is running."
}
