#!/usr/bin/env node
// Starts the real desktop app, connects a machine the way a person does, then runs every check in checks.mjs on a chat
// in each place. See README.md. Usage: node run.mjs --exe <app> --out <folder>
import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { _electron } from 'playwright'
import { checks, Skip } from './checks.mjs'
import { MODEL, startFakeAI } from './fake-ai.mjs'

const arg = name => process.argv[process.argv.indexOf(`--${name}`) + 1]
const exe = path.resolve(arg('exe'))
const out = path.resolve(arg('out'))
fs.mkdirSync(path.join(out, 'screenshots'), { recursive: true })
const log = line => { console.log(line); fs.appendFileSync(path.join(out, 'test.log'), `${new Date().toISOString()} ${line}\n`) }

const userData = fs.mkdtempSync(path.join(os.tmpdir(), 'place-test-'))
const ai = await startFakeAI(log)
const MODEL_ID = `openai-compatible/${MODEL}`
const PROJECT = 'Place test'

// A place a chat can run in. run() runs a command as that place's account, to check what really happened on its disk.
const computer = {
  id: 'this-computer', label: 'This computer', user: os.userInfo().username, folder: path.join(os.homedir(), 'place-folder'),
  run: script => execFileSync('bash', ['-c', script], { encoding: 'utf8' }),
}
const machine = {
  id: 'machine', label: 'SSH machine', user: 'machine', folder: '/home/machine/place-folder', ssh: 'testbox',
  run: script => execFileSync('sudo', ['-u', 'machine', 'bash', '-c', script], { encoding: 'utf8', cwd: '/' }),
}
const places = [computer, machine]
for (const place of places) place.others = places.filter(item => item !== place)

const results = []
let page
const firstLine = error => {
  const lines = String(error?.message || error).replace(/\u001b\[[0-9;]*m/g, '').split('\n').map(line => line.trim()).filter(Boolean)
  return [lines[0], lines.find(line => line.startsWith('- waiting for'))?.slice(2)].filter(Boolean).join(' ').slice(0, 300)
}
const shot = async name => { await page?.screenshot({ path: path.join(out, 'screenshots', `${name}.png`) }).catch(() => {}) }
const record = (place, check, state, reason = '') => {
  results.push({ place, check, state, reason })
  log(`[${state}] ${place}: ${check}${reason ? ` (${reason})` : ''}`)
}

/** A request from the app's own window, with its own sign-in. */
const api = (method, route, body) => page.evaluate(async ({ method, route, body }) => {
  const base = window.electronAPI?.getDesktopApiBaseUrl?.() || ''
  const reply = await fetch(base + route, {
    method, headers: { Authorization: `Bearer ${localStorage.getItem('auth_token') || ''}`, 'Content-Type': 'application/json' },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  })
  const text = await reply.text()
  if (!reply.ok) throw new Error(`${method} ${route}: ${reply.status} ${text.slice(0, 200)}`)
  return text ? JSON.parse(text) : null
}, { method, route, body })
machine.api = (method, route, body) => api(method, `/api/connections/${machine.connection}${route}`, body)
computer.api = api

/** Both places' AI account is the fake one; a chat's model is chosen with the model picker's own request. */
async function addAccount(place) {
  const made = await place.api('POST', '/api/provider-connections', {
    provider: 'pi-cli', display_name: 'Test AI', credential: 'not-a-key', underlying_provider: 'openai-compatible',
    base_url: `http://127.0.0.1:${ai.port}/v1`, allowed_models: [MODEL_ID],
  })
  place.account = made.id
}

async function connectMachine() {
  const tid = id => page.getByTestId(id).filter({ visible: true }).first()
  await tid('sidebar-new-project').click()
  await tid('new-project-location').click()
  await page.getByRole('menuitem', { name: /Connect SSH machine/ }).click()
  await page.locator('#ssh-target-input').fill(machine.ssh)
  await page.getByRole('button', { name: 'Check machine' }).click()
  const trust = page.getByRole('button', { name: 'Trust this machine' })
  const setUp = page.getByRole('button', { name: /^(Set up & connect|Connect now)$/ })
  await trust.or(setUp).waitFor()
  if (await trust.isVisible()) await trust.click()
  await setUp.click()
  const done = page.getByRole('button', { name: /^(Skip for now|Start a chat)$/ })
  const failed = page.getByRole('button', { name: 'Retry setup' })
  await done.or(failed).first().waitFor({ timeout: 240_000 })
  await shot('machine-set-up')
  if (await failed.isVisible()) throw new Error('The machine could not be set up; see screenshots/machine-set-up.png')
  await done.first().click()
  const { connections } = await api('GET', '/api/desktop-connections')
  const found = connections.find(item => item.kind === 'ssh')
  if (!found) throw new Error('The machine is not in the list of connections')
  machine.connection = found.id
  machine.name = found.name
  log(`[setup] machine connected as ${found.name}`)
}

async function start() {
  fs.mkdirSync(path.join(userData, 'workspace-docs'), { recursive: true })
  const app = await _electron.launch({
    executablePath: exe, args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'], timeout: 120_000,
    env: {
      ...process.env, RUNLOOP_USER_DATA_DIR: userData, RUNLOOP_DOCS_DIR: path.join(userData, 'workspace-docs'), CLI_UPDATE_ENABLED: 'false',
      ELECTRON_ENABLE_LOGGING: '1', AGENTWORKS_BYOK_ALLOW_PRIVATE_ENDPOINTS: '1',
    },
  })
  page = await app.firstWindow()
  page.setDefaultTimeout(30_000)
  page.on('console', message => fs.appendFileSync(path.join(out, 'screen-console.log'), `${message.type()} ${message.text()}\n`))
  await app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0]?.setSize(1500, 950)).catch(() => {})
  await page.getByTestId('sidebar-new-project').first().waitFor({ timeout: 180_000 })
  // The first start's two setup steps.
  await page.getByRole('button', { name: 'Next' }).click()
  await page.getByRole('button', { name: 'Continue to Home' }).click()
  await shot('app-started')
  return app
}

async function setUp() {
  await connectMachine()
  for (const place of places) await addAccount(place)
  const project = await api('POST', '/api/agent-profiles/work/projects', {
    name: PROJECT, purpose: '', root_path: computer.folder,
    llm_config: { schema_version: 2, mode: 'explicit', builder_llm: { provider: 'pi-cli', connection_id: computer.account, model_id: MODEL_ID } },
  })
  computer.project = project.id
  await page.reload()
  await page.locator(`[data-testid="sidebar-project"][data-id="${project.id}"]`).first().click()
  // A project with no chats starts with its first message.
  await page.getByTestId('new-project-folder').filter({ visible: true, hasText: 'place-folder' }).first().waitFor()
  await page.getByTestId('new-project-input').filter({ visible: true }).first().fill('Hello, first message')
  await page.getByTestId('new-project-send').filter({ visible: true }).first().click()
  await page.getByTestId('agent-new').filter({ visible: true }).first().waitFor()
  await shot('first-chat')
}

/** The chat's model on the machine, whose folder became a project there when its first chat started. */
async function useTestAI(place, conversationKey) {
  await place.api('POST', '/api/agent-profiles/work/chat-models', {
    project_id: conversationKey.split(':chat:')[0], conversation_key: conversationKey, engine: 'pi-cli', model_id: MODEL_ID, connection_id: place.account,
  })
}

function saveLogs() {
  const copy = (from, to) => { try { fs.cpSync(from, path.join(out, to), { recursive: true }) } catch (error) { log(`[logs] ${to}: ${firstLine(error)}`) } }
  copy(path.join(userData, 'logs'), 'app-logs')
  for (const name of ['agent', 'workspace', 'vault']) {
    try {
      const text = machine.run(`tail -c 2000000 ~/.local/share/agentworks/logs/${name}.log`)
      fs.mkdirSync(path.join(out, 'machine-logs'), { recursive: true })
      fs.writeFileSync(path.join(out, 'machine-logs', `${name}.log`), text)
    } catch { /* that service has no log */ }
  }
}

function summarize() {
  const mark = { pass: '✅', fail: '❌', skip: '⏭️' }
  const cell = value => value.replaceAll('|', '\\|')
  const failed = results.filter(row => row.state === 'fail')
  const lines = [`## App test: ${failed.length ? `${failed.length} failing` : 'all passing'}`, '', '| Check | Place | Result | Reason |', '|---|---|---|---|',
    ...results.map(row => `| ${cell(row.check)} | ${row.place} | ${mark[row.state]} ${row.state} | ${cell(row.reason)} |`), '']
  fs.writeFileSync(path.join(out, 'summary.md'), lines.join('\n'))
  fs.writeFileSync(path.join(out, 'results.json'), JSON.stringify(results, null, 2))
  console.log(lines.join('\n'))
  return failed.length === 0
}

let app
try {
  app = await start()
  await setUp()
  record('both', 'The app starts and the machine connects', 'pass')
} catch (error) {
  await shot('FAILED-setup')
  log(String(error?.stack || error))
  record('both', 'The app starts and the machine connects', 'fail', firstLine(error))
}
if (results[0].state === 'pass') {
  const context = { page, places, shot, log, projectId: computer.project, machineName: machine.name, useTestAI }
  for (const [index, check] of checks.entries()) {
    for (const place of places) {
      const name = `${String(index + 1).padStart(2, '0')}-${place.id}`
      try {
        await check.run(context, place)
        record(place.label, check.name, 'pass')
        await shot(name)
      } catch (error) {
        if (error instanceof Skip) { record(place.label, check.name, 'skip', error.message); continue }
        await shot(`FAILED-${name}`)
        log(String(error?.stack || error).slice(0, 1500))
        record(place.label, check.name, 'fail', firstLine(error))
        await page.keyboard.press('Escape').catch(() => {})
        await page.keyboard.press('Escape').catch(() => {})
      }
    }
  }
}
saveLogs()
await Promise.race([app?.close().catch(() => {}), new Promise(resolve => setTimeout(resolve, 15_000))])
ai.server.close()
process.exit(summarize() ? 0 : 1)
