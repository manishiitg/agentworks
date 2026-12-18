import test from 'node:test'
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { mkdtempSync, writeFileSync, rmSync, symlinkSync, utimesSync } from 'node:fs'
import { join } from 'node:path'
import { report } from './qa.mjs'

const now = new Date(2026, 4, 12, 10, 11, 12).getTime()
const stamp = '2026/05/12 10:11:00.123456 '
function setup(t) {
  const dir = mkdtempSync(join(import.meta.dirname, '.qa-test-'))
  t.after(() => rmSync(dir, { recursive: true }))
  return dir
}

test('CLI reads the configured log directory and prints a pasteable report', t => {
  const dir = setup(t)
  const date = new Date()
  const pad = n => String(n).padStart(2, '0')
  const day = [date.getFullYear(), date.getMonth() + 1, date.getDate()].map(pad).join('/')
  const time = [date.getHours(), date.getMinutes(), date.getSeconds()].map(pad).join(':')
  writeFileSync(join(dir, 'server_debug.log'),
    day + ' ' + time + ' [CONTINUE_ONLINE] event=git_prepare checkout_only=false ok=false reason=project_github_push_failed err=private\n')
  const result = execFileSync(process.execPath, [join(import.meta.dirname, 'qa.mjs')], {
    cwd: dir, encoding: 'utf8', env: { ...process.env, AGENTWORKS_LOG_DIR: dir },
  })
  assert.match(result, /^QA · checkout .* UTC · last 10 min\n\d\d:\d\d:\d\d CONTINUE_ONLINE git_prepare ok=false checkout_only=false project_github_push_failed\n$/)
})

test('combines the previous and current run, emitting only known codes', t => {
  const dir = setup(t)
  writeFileSync(join(dir, 'server_debug.log.1'), [
    '2026/05/12 10:01:11 [TEAM_SHARE] event=expire_full_chat',
    stamp + '[CONTINUE_ONLINE] event=git_prepare ok=false reason=project_github_push_failed',
  ].join('\n'))
  writeFileSync(join(dir, 'server_debug.log'), [
    stamp + '[CONTINUE_ONLINE] event=move_failed project=private step=2 reason=git_failed err="private details"',
    stamp + '[TEAM_SHARE] event=refused actor=private reason=pair_expired',
    stamp + '[CLIENT_EVENT] username=private@example.com kind=screen_error detail=private',
    stamp + '[CONTINUE_ONLINE] event=handoff_refused reason="private free text" path=/private',
    stamp + '[CONTINUE_ONLINE] event=private reason=private',
    stamp + '[CHAT] [TEAM_SHARE] event=set_timer',
    '2026/05/12 10:12:00 [TEAM_SHARE] event=clear_timer',
  ].join('\n'))
  const result = report(dir, now)
  assert.doesNotMatch(result, /private|expire_full_chat|set_timer|clear_timer/)
  assert.deepEqual(result.split('\n').slice(1).map(line => line.slice(9)), [
    'CONTINUE_ONLINE git_prepare ok=false project_github_push_failed',
    'CONTINUE_ONLINE move_failed git_failed',
    'TEAM_SHARE refused pair_expired',
    'screen error',
    'CONTINUE_ONLINE handoff_refused reason omitted',
  ])
})

test('reports the last completed setup phase without exposing local setup output', t => {
  const dir = setup(t)
  const path = join(dir, 'startup-20260512-101000.abcdef')
  writeFileSync(path, 'private setup text\n[STARTUP_PHASE] step=backend_build seconds=1 since_launch=4\n')
  utimesSync(path, now / 1000, now / 1000)
  assert.match(report(dir, now), /Last launcher step: backend_build\nNo matching events/)
  assert.doesNotMatch(report(dir, now + 601000), /backend_build|private/)
})

test('bounded output, collapses repeats and skips symlinks and unrelated log files', t => {
  const dir = setup(t)
  assert.match(report(dir, now), /No matching events/)
  writeFileSync(join(dir, 'llm_debug.log'), stamp + '[TEAM_SHARE] event=refused')
  if (process.platform !== 'win32') symlinkSync('llm_debug.log', join(dir, 'server_debug.log.1'))
  assert.match(report(dir, now), /No matching events/)
  const lines = [stamp + '[TEAM_SHARE] event=set_timer', stamp + '[TEAM_SHARE] event=end_session']
  writeFileSync(join(dir, 'server_debug.log'), [...Array(20).fill(lines).flat(), ...Array(30).fill(lines[1])].join('\n'))
  const text = report(dir, now)
  assert.equal(text.split('\n').length, 13)
  assert.equal(text.match(/end_session/g).length, 6)
})
