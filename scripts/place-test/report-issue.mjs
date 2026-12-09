#!/usr/bin/env node
// Keeps one rolling issue for the app test: opened when checks fail, commented on only when the failing checks change,
// closed when everything passes. Usage: node report-issue.mjs <out folder> (with gh signed in).
import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'

const TITLE = 'App test is failing'
const LABEL = 'agent:team-module-manager'
const out = process.argv[2]
const gh = (...args) => execFileSync('gh', args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim()
const read = name => { try { return fs.readFileSync(path.join(out, name), 'utf8') } catch { return '' } }

const run = `${process.env.GITHUB_SERVER_URL}/${process.env.GITHUB_REPOSITORY}/actions/runs/${process.env.GITHUB_RUN_ID}`
const commit = (process.env.GITHUB_SHA || '').slice(0, 10)
const results = JSON.parse(read('results.json') || '[]')
// No results at all: the app could not be built or the test itself crashed.
const failed = results.length ? results.filter(row => row.state === 'fail').map(row => `${row.place}: ${row.check}${row.reason ? ` — ${row.reason}` : ''}`) : ['The app could not be built or started']
// Only which checks fail decides whether this is news; a reason can differ from run to run.
const key = results.length ? results.filter(row => row.state === 'fail').map(row => `${row.place}/${row.check}`).sort().join('; ') : 'build'
const marker = `<!-- failing: ${key} -->`

const [open] = JSON.parse(gh('issue', 'list', '--label', LABEL, '--state', 'open', '--search', `"${TITLE}" in:title`, '--json', 'number,title,body,comments', '--limit', '20'))
  .filter(issue => issue.title === TITLE)

if (!failed.length) {
  if (open) gh('issue', 'close', String(open.number), '--comment', `Passing again at ${commit}: ${run}`)
  console.log(open ? `closed #${open.number}` : 'passing, no open issue')
} else {
  const tail = read('test.log').trim().split('\n').slice(-15).join('\n')
  const body = `The app test failed at ${commit}.\n\n${failed.map(line => `- ${line}`).join('\n')}\n\nRun, with screenshots and logs in its artifact: ${run}\n\n\`\`\`\n${tail}\n\`\`\`\n\n${marker}`
  const last = open && [open.body, ...open.comments.map(comment => comment.body)].filter(text => text.includes('<!-- failing:')).at(-1)
  if (!open) console.log(gh('issue', 'create', '--title', TITLE, '--label', LABEL, '--body', body))
  else if (!last?.includes(marker)) console.log(gh('issue', 'comment', String(open.number), '--body', body))
  else console.log(`#${open.number} already says this`)
}
