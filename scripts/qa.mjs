// Local source-build QA. Print a bounded timeline of known decisions, never log text.
import { execFileSync } from 'node:child_process'
import { closeSync, constants, fstatSync, lstatSync, openSync, readSync, readdirSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = fileURLToPath(new URL('../', import.meta.url))
const windowMs = 10 * 60 * 1000
const codes = s => new Set(s.trim().split(/\s+/))
const tags = codes('CONTINUE_ONLINE AGENT_DESTINATION ONLINE_SIBLING CONTINUE_ACCESS_DRAFT TEAM_SHARE CREW_TEAM CLIENT_EVENT')
const events = codes(`
  start proposed propose_failed propose_refused auto_start_refused move_started move_failed
  move_stopped move_finished git_prepare github_key_failed connection_check review
  review_refused destination destination_refused pick_refused picked places_unavailable
  server_unavailable side_open_failed destination_turn turn_route turn_failed turn_refused
  handoff_started handoff_failed handoff_refused history_failed setup_check setup_refused
  setup_verified access_applied access_refused refused agent_rule_saved agent_rule_refused
  agent_access agent_share set_timer extend_timer clear_timer end_session expire_full_chat
  expire_full_chat_failed
`)
const reasons = codes(`
  git_failed github_selection_changed checkout_only snapshot snapshot_failed push_failed
  project_github_snapshot project_github_push_failed repo_not_found needs_github_key
  machine_unavailable machine_changed team_unverified team_destination_changed
  create_project_failed project_changed account_check_unavailable private_destination_changed
  start_agent_failed destination_turn_failed selected_model_changed no_source not_ready
  pair_expired pair_timer_disabled pair_not_active not_shared not_builder not_online_agent
  chat_private write_failed
`)
const states = codes('checking moved missing not_ready ok incomplete ready failed refused blocked pending completed error')
const phases = codes(`
  ports_and_env log_truncate folder_cleanup setup_and_dependencies mcpbridge
  workspace_build_and_health vault_build_and_health dashboard_assets backend_build
  agent_health frontend_ready electron_started
`)

// Allow-list both keys and values. Do not include identifiers, paths, or even
// reason= verbatim: older builds put arbitrary error messages in that field.
function decision(tag, fields) {
  if (!tags.has(tag)) return
  const row = new Map()
  for (const field of fields.split(/\s+/)) {
    const [key, value] = field.split(/=(.*)/s)
    if (['detail', 'err', 'error', 'prompt'].includes(key)) break
    if (!row.has(key)) row.set(key, value)
  }
  if (tag === 'CLIENT_EVENT') return row.get('kind') === 'screen_error' ? 'screen error' : undefined
  const event = row.get('event')
  if (!events.has(event)) return
  const result = [tag, event]
  for (const key of ['outcome', 'state', 'status']) {
    if (states.has(row.get(key))) result.push(row.get(key))
  }
  for (const key of ['ok', 'completed', 'checkout_only', 'still_working']) {
    if (['true', 'false'].includes(row.get(key))) result.push(key + '=' + row.get(key))
  }
  if (row.has('reason')) result.push(reasons.has(row.get('reason')) ? row.get('reason') : 'reason omitted')
  return result.join(' ')
}

function readTail(path, limit) {
  if (!lstatSync(path).isFile()) return ''
  const fd = openSync(path, constants.O_RDONLY | (constants.O_NOFOLLOW ?? 0) | (constants.O_NONBLOCK ?? 0))
  try {
    const stat = fstatSync(fd)
    if (!stat.isFile()) return ''
    const buf = Buffer.alloc(Math.min(stat.size, limit))
    const start = stat.size - buf.length
    const text = buf.toString('utf8', 0, readSync(fd, buf, 0, buf.length, start))
    if (!start) return text
    const newline = text.indexOf('\n')
    return newline < 0 ? '' : text.slice(newline + 1)
  } finally {
    closeSync(fd)
  }
}

function checkout() {
  try {
    const sha = execFileSync('git', ['rev-parse', '--short=10', 'HEAD'], {
      cwd: root, stdio: ['ignore', 'pipe', 'ignore'], timeout: 2500, encoding: 'utf8',
    }).trim()
    if (/^[a-f0-9]{10,40}$/.test(sha)) return sha
  } catch { /* A source archive may have no Git metadata. */ }
  return 'unknown'
}

export function report(dir, now = Date.now()) {
  const header = 'QA · checkout ' + checkout() + ' · ' + process.platform + '/' + process.arch +
    ' · ' + new Date(now).toISOString().slice(0, 19) + ' UTC · last 10 min'
  const rows = []
  let startup
  try {
    const name = readdirSync(dir).filter(n => /^startup-\d{8}-\d{6}\.\w+$/.test(n)).sort().at(-1)
    if (name) {
      const path = join(dir, name)
      const age = now - lstatSync(path).mtimeMs
      if (age >= 0 && age <= windowMs) {
        for (const line of readTail(path, 65536).split('\n')) {
          const phase = line.match(/^\[STARTUP_PHASE\] step=(\w+) seconds=\d+ since_launch=\d+\s*$/)?.[1]
          if (phases.has(phase)) startup = 'Last launcher step: ' + phase
        }
      }
    }
  } catch { /* No launcher log for this run. */ }
  for (const file of ['server_debug.log.1', 'server_debug.log']) {
    let tail
    try { tail = readTail(join(dir, file), 2 * 1024 * 1024) } catch { continue }
    for (const line of tail.split('\n')) {
      const match = /^(\d{4}\/\d\d\/\d\d) (\d\d:\d\d:\d\d)(?:\.\d+)? \[([A-Z_]+)\] (.*)$/.exec(line)
      if (!match) continue
      const at = Date.parse(match[1].replaceAll('/', '-') + 'T' + match[2])
      if (!Number.isFinite(at) || at < now - windowMs || at > now) continue
      const event = decision(match[3], match[4])
      if (!event) continue
      const prev = rows.at(-1)
      if (prev?.event === event) rows.pop()
      rows.push({ at, event })
    }
  }
  const lines = rows.slice(-12).map(({ at, event }) => new Date(at).toISOString().slice(11, 19) + ' ' + event)
  if (!lines.length) lines.push('No matching events found. Report the step and time; do not attach raw logs.')
  return [header, startup, ...lines].filter(Boolean).join('\n')
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  console.log(report(resolve(root, 'agent_go', process.env.AGENTWORKS_LOG_DIR || 'logs')))
}
