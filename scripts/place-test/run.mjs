#!/usr/bin/env node
// Starts the real desktop app, connects a machine the way a person does, then runs every check in checks.mjs on a chat
// in each place. See README.md. Usage: node run.mjs --exe <app> --out <folder>
import { execFileSync } from 'node:child_process'
import crypto from 'node:crypto'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { _electron, chromium } from 'playwright'
import { checks, Skip, until } from './checks.mjs'
import { MODEL, startFakeAI } from './fake-ai.mjs'
import { runCoOwnerVisit } from './co-owner.mjs'
import { runNewMemberOnboarding } from './onboarding.mjs'
import { sharing } from './sharing.mjs'

const arg = name => process.argv[process.argv.indexOf(`--${name}`) + 1]
const exe = path.resolve(arg('exe'))
const out = path.resolve(arg('out'))
fs.mkdirSync(path.join(out, 'screenshots'), { recursive: true })
const log = line => { console.log(line); fs.appendFileSync(path.join(out, 'test.log'), `${new Date().toISOString()} ${line}\n`) }

const userData = fs.mkdtempSync(path.join(os.tmpdir(), 'place-test-'))
const ai = await startFakeAI(log)
const MODEL_ID = `openai-compatible/${MODEL}`
const PROJECT = 'Place test'
// The company server on this runner, and its two made-up people (setup-server.sh).
const company = JSON.parse(fs.readFileSync(path.join(os.homedir(), '.place-test-server.json'), 'utf8'))

// A place a chat can run in. run() runs a command as that place's account, to check what really happened on its disk.
const as = account => script => execFileSync('sudo', ['-u', account, 'bash', '-c', script], { encoding: 'utf8', cwd: '/', maxBuffer: 1 << 24 })
const computer = {
  id: 'this-computer', label: 'This computer', user: os.userInfo().username, folder: path.join(os.homedir(), 'place-folder'),
  run: script => execFileSync('bash', ['-c', script], { encoding: 'utf8' }),
}
const machine = {
  id: 'machine', label: 'SSH machine', user: 'machine', folder: '/home/machine/place-folder', ssh: 'testbox',
  run: as('machine'),
}
const online = { id: 'online', label: 'Online', user: 'company', folder: '', run: as('company') }
const places = [computer, machine, online]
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

/** A request from a window (the app's, or a person's website), with its own sign-in. */
const requester = window_ => (method, route, body) => window_().evaluate(async ({ method, route, body }) => {
  const base = window.electronAPI?.getDesktopApiBaseUrl?.() || ''
  const reply = await fetch(base + route, {
    method, headers: { Authorization: `Bearer ${localStorage.getItem('auth_token') || ''}`, 'Content-Type': 'application/json' },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  })
  const text = await reply.text()
  if (!reply.ok) throw new Error(`${method} ${route}: ${reply.status} ${text.slice(0, 300)}`)
  return text ? JSON.parse(text) : null
}, { method, route, body })
const api = requester(() => page)
machine.api = (method, route, body) => api(method, `/api/connections/${machine.connection}${route}`, body)
computer.api = api
online.api = (method, route, body) => api(method, `/api/connections/${online.server}${route}`, body)

/** Every place's AI account is the fake one; a chat's model is chosen with the model picker's own request. */
async function addAccount(place) {
  const made = await place.api('POST', '/api/provider-connections', {
    provider: 'pi-cli', display_name: 'Test AI', credential: 'not-a-key', underlying_provider: 'openai-compatible',
    base_url: `http://127.0.0.1:${ai.port}/v1`, allowed_models: [MODEL_ID],
  })
  place.account = made.id
}

const tid = id => page.getByTestId(id).filter({ visible: true }).first()

/** Signs a person in to the company server's website, in their own browser. */
let chrome
async function browserFor(person) {
  chrome ||= await chromium.launch({ channel: 'chrome' })
  const tab = await (await chrome.newContext({ viewport: { width: 1400, height: 900 } })).newPage()
  tab.person = person
  tab.on('console', message => fs.appendFileSync(path.join(out, 'screen-console.log'), `${new Date().toISOString()} ${person} ${message.type()} ${message.text()}\n`))
  return tab
}
async function signIn(tab) {
  await tab.locator('#username').fill(tab.person)
  await tab.locator('#password').fill(company.people[tab.person])
  await tab.getByRole('button', { name: 'Sign in', exact: true }).click()
}

/** An app asks for a sign-in in the browser; its person approves it there. */
async function approveIn(app_, tab, click, signedIn) {
  await app_.evaluate(({ shell }) => { globalThis.opened = ''; shell.openExternal = async url => { globalThis.opened = url } })
  await click()
  const url = await until('The app did not open the browser', () => app_.evaluate(() => globalThis.opened))
  await tab.goto(url)
  if (!signedIn) await signIn(tab)
  await tab.getByRole('button', { name: 'Connect this account' }).click()
  await tab.getByText(/^Connected\b/).waitFor()
}
let anna
async function approve(click) {
  const first = !anna
  anna ||= await browserFor('anna')
  await approveIn(app, anna, click, !first)
}

/** Start a Team: sign in to the company server, put the project there, invite Ben. */
async function startTeam() {
  await tid('team-start').click()
  await page.getByRole('button', { name: 'Start a Team' }).filter({ visible: true }).last().click()
  await shot('start-a-team')
  await page.getByLabel('Server address').fill(company.server)
  await approve(() => page.getByRole('button', { name: 'Sign in with browser' }).click())
  // Under company_teams (#8127, StageEveryone), the unbound Mac Team button is "Add a person or Team".
  await page.getByRole('button', { name: /^(Add a person or Team|Start Team)$/ }).click()
  const wizard = page.getByRole('region', { name: 'Set up the Team' })
  await wizard.getByRole('checkbox', { name: /ben/i }).click({ timeout: 60_000 })
  await shot('team-people')
  await wizard.getByRole('button', { name: 'Continue' }).click()
  await wizard.getByRole('button', { name: 'Turn the Team on' }).click()
  await wizard.waitFor({ state: 'detached', timeout: 60_000 })
  const { connections } = await api('GET', '/api/desktop-connections')
  online.server = connections.find(item => item.kind !== 'ssh' && item.server === company.server).id
  const { binding } = await api('GET', `/api/crew-sync/${computer.project}`)
  for (const place of places) place.team = binding.peer_project_id
  await shot('team-on')
  log('[setup] the Team is on')
}

/** Ben signs in on the website. */
let ben
async function joinAsBen() {
  ben = await browserFor('ben')
  await ben.goto(company.server)
  await signIn(ben)
  await ben.waitForFunction(() => localStorage.getItem('auth_token'))
  const check = 'A teammate connects their own app and accepts the invitation'
  try {
    await startBensApp()
    record('all', check, 'pass')
  } catch (error) {
    await bensPage?.screenshot({ path: path.join(out, 'screenshots', 'FAILED-bens-app.png') }).catch(() => {})
    log(String(error?.stack || error).slice(0, 1500))
    record('all', check, 'fail', firstLine(error))
    bensPage = undefined
    await ben.goto(company.server) // it may still show the app's sign-in
    await requester(() => ben)('POST', `/api/crew-teams/${online.team}/invite`, { accept: true }).catch(() => {}) // the other checks need him in it
  }
  await ben.goto(company.server)
  await ben.waitForTimeout(5000)
  await ben.screenshot({ path: path.join(out, 'screenshots', 'ben-joined.png') })
  log('[setup] Ben joined the Team')
}

async function connectMachine() {
  await tid('sidebar-new-project').click()
  await tid('new-project-location').click()
  // New project's "Runs on" menu: the SSH machine is added from its button, not a menu item.
  await page.getByRole('region', { name: 'Choose where this project runs' }).getByRole('button', { name: /^Add SSH machine/ }).click()
  await page.locator('#ssh-target-input').fill(machine.ssh)
  await page.getByRole('button', { name: 'Check machine' }).click()
  const trust = page.getByRole('button', { name: 'Trust this machine' })
  const setUp = page.getByRole('button', { name: /^(Set up & connect|Set up user & connect|Connect now)$/ })
  await trust.or(setUp).waitFor()
  if (await trust.isVisible()) await trust.click()
  await setUp.click()
  const done = page.getByRole('button', { name: /^(Skip for now|Start a chat)$/ })
  const failed = page.getByRole('button', { name: 'Retry setup' })
  await done.or(failed).first().waitFor({ timeout: 240_000 })
  await shot('machine-set-up')
  if (await failed.isVisible()) throw new Error('The machine could not be set up; see screenshots/machine-set-up.png')
  const server = page.getByTestId('ssh-server-step')
  await approve(() => server.getByRole('button', { name: /^(Link|Sign in)$/ }).click())
  await server.getByText(/^Linked to/).waitFor()
  await done.first().click()
  const { connections } = await api('GET', '/api/desktop-connections')
  const found = connections.find(item => item.kind === 'ssh')
  if (!found) throw new Error('The machine is not in the list of connections')
  machine.connection = found.id
  machine.name = found.name
  log(`[setup] machine connected as ${found.name}`)
}

async function launch(name, data, env = {}) {
  fs.mkdirSync(path.join(data, 'workspace-docs'), { recursive: true })
  // Give each simulated desktop app its own minted device-id (desktop_install_id.go), so
  // multiple apps and the SSH machine on the same GitHub runner never share /etc/machine-id
  // and replace each other on the company server relay.
  const stateDir = path.join(data, 'state')
  fs.mkdirSync(stateDir, { recursive: true, mode: 0o700 })
  const deviceIdFile = path.join(stateDir, 'device-id')
  if (!fs.existsSync(deviceIdFile)) {
    fs.writeFileSync(deviceIdFile, `${crypto.randomBytes(8).toString('hex')}\n`, { mode: 0o600 })
  }
  const started = await _electron.launch({
    executablePath: exe, args: ['--no-sandbox', '--disable-gpu', '--disable-dev-shm-usage'], timeout: 120_000,
    env: {
      ...process.env, RUNLOOP_USER_DATA_DIR: data, RUNLOOP_DOCS_DIR: path.join(data, 'workspace-docs'), CLI_UPDATE_ENABLED: 'false',
      ELECTRON_ENABLE_LOGGING: '1', AGENTWORKS_BYOK_ALLOW_PRIVATE_ENDPOINTS: '1', AGENTWORKS_INSTALL_RING: 'test', ...env,
    },
  })
  const window_ = await started.firstWindow()
  window_.setDefaultTimeout(30_000)
  window_.on('console', message => fs.appendFileSync(path.join(out, 'screen-console.log'), `${new Date().toISOString()} ${name} ${message.type()} ${message.text()}\n`))
  await started.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0]?.setSize(1500, 950)).catch(() => {})
  await window_.getByTestId('sidebar-new-project').first().waitFor({ timeout: 180_000 })
  // The first start's two setup steps.
  await window_.getByRole('button', { name: 'Next' }).click()
  return [started, window_]
}

/** Ben's own app, as on another computer: he connects the company server at its first start and joins Anna's Team. */
const bensData = fs.mkdtempSync(path.join(os.tmpdir(), 'place-test-ben-'))
let bensApp, bensPage
async function startBensApp() {
  const home = path.join(bensData, 'home')
  fs.mkdirSync(home)
  ;[bensApp, bensPage] = await launch('bens-app', bensData, { HOME: home })
  await bensPage.getByLabel('Server address').fill(company.server)
  await approveIn(bensApp, ben, () => bensPage.getByRole('button', { name: 'Sign in with browser' }).click(), true)
  await bensPage.getByText('Server connected', { exact: true }).waitFor()
  await bensPage.getByRole('button', { name: 'Continue to Home' }).click()
  const bensApi = requester(() => bensPage)
  await addAccount({ api: bensApi })
  const invite = bensPage.getByRole('group', { name: /^Team invite/ })
  const { connections } = await bensApi('GET', '/api/desktop-connections')
  const bensServer = connections.find(item => item.kind !== 'ssh' && item.server === company.server)?.id
  if (!bensServer) throw new Error('Ben\'s app has no connection to the company server')
  // Under company_teams (StageEveryone), adding Ben joins him at once with no Team invite banner;
  // check the server list to handle either an open invite or direct membership.
  const membership = await until('Ben is not listed in the Team on the company server', async () => {
    const listed = await bensApi('GET', `/api/connections/${bensServer}/api/crew-teams`).catch(() => ({}))
    if (listed.invites?.some(item => item.project_id === online.team)) return 'invited'
    if (listed.teams?.some(item => item.project_id === online.team)) return 'member'
    return ''
  }, 60_000)
  let localProjectId = ''
  if (membership === 'invited') {
    // The invite's Join makes the Team its own new project (the old "New folder" choice).
    await invite.getByRole('button', { name: 'Join', exact: true }).click({ timeout: 90_000 })
    await invite.waitFor({ state: 'detached', timeout: 90_000 })
    const welcome = bensPage.getByRole('dialog', { name: /^Welcome to / })
    await welcome.getByRole('heading', { name: 'Your team' }).waitFor({ timeout: 30_000 })
    await welcome.getByRole('button', { name: /^(Continue setup|Open project)$/ }).waitFor()
    await welcome.getByRole('button', { name: 'Close welcome' }).click()
    await welcome.waitFor({ state: 'hidden' })
  } else {
    const joined = await bensApi('POST', `/api/desktop-connections/${bensServer}/crew-teams/${online.team}/join`, { new: true })
    localProjectId = joined?.project_id || ''
    await bensPage.reload()
  }
  const projectRow = localProjectId
    ? bensPage.locator(`[data-testid="sidebar-project"][data-id="${localProjectId}"]`).first()
    : bensPage.locator('[data-testid="sidebar-project"]').filter({ hasText: PROJECT }).first()
  await projectRow.click()
  await bensPage.waitForTimeout(3000)
  await bensPage.screenshot({ path: path.join(out, 'screenshots', 'bens-app-joined.png') })
}

let app
async function start() {
  [app, page] = await launch('app', userData)
  await page.getByRole('button', { name: 'Continue to Home' }).click()
  await shot('app-started')
}

async function setUp() {
  await addAccount(computer)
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
  await startTeam()
  await joinAsBen()
  await connectMachine()
  await addAccount(machine)
  await addAccount(online)
  await tid('sidebar-agent').click()
  const left = await tid('agent-new').waitFor({ timeout: 10_000 }).then(() => true, () => false)
  record(computer.label, 'Opening the chat from the left menu leaves New project', left ? 'pass' : 'fail', left ? '' : 'New project stays open')
  if (!left) await page.getByRole('button', { name: 'Cancel', exact: true }).click()
}

/** The online project's folder is the server's choice, so its file is made when its first chat is. */
function prepareOnline() {
  if (online.folder) return
  online.folder = online.run('find ~/app/docs -type d -name "place-test-online-*" | head -1').trim()
  if (!online.folder) throw new Error('The online project has no folder on the server')
  online.run(`echo "This file is only here." > ${online.folder}/only-on-online.txt`)
}

/** The chat's model on the machine, whose folder became a project there when its first chat started. */
async function useTestAI(place, conversationKey) {
  await place.api('POST', '/api/agent-profiles/work/chat-models', {
    project_id: conversationKey.split(':chat:')[0], conversation_key: conversationKey, engine: 'pi-cli', model_id: MODEL_ID, connection_id: place.account,
  })
}

function saveLogs(carasData, builderData) {
  const copy = (from, to) => { try { fs.cpSync(from, path.join(out, to), { recursive: true }) } catch (error) { log(`[logs] ${to}: ${firstLine(error)}`) } }
  copy(path.join(userData, 'logs'), 'app-logs')
  copy(path.join(bensData, 'logs'), 'bens-app-logs')
  if (builderData) copy(path.join(builderData, 'logs'), 'builder-app-logs')
  if (carasData) copy(path.join(carasData, 'logs'), 'caras-app-logs')
  for (const name of ['agent', 'workspace', 'vault']) {
    try {
      const text = machine.run(`tail -c 2000000 ~/.local/share/agentworks/logs/${name}.log`)
      fs.mkdirSync(path.join(out, 'machine-logs'), { recursive: true })
      fs.writeFileSync(path.join(out, 'machine-logs', `${name}.log`), text)
    } catch { /* that service has no log */ }
    try {
      fs.mkdirSync(path.join(out, 'server-logs'), { recursive: true })
      fs.writeFileSync(path.join(out, 'server-logs', `${name}.log`), online.run(`tail -c 2000000 ~/app/logs/${name}.log`))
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

let ready = false
try {
  await start()
  await setUp()
  ready = true
  record('all', 'The app starts, the Team starts and the machine connects', 'pass')
} catch (error) {
  await shot('FAILED-setup')
  for (const tab of [anna, ben]) await tab?.screenshot({ path: path.join(out, 'screenshots', `FAILED-setup-${tab.person}.png`) }).catch(() => {})
  log(String(error?.stack || error))
  record('all', 'The app starts, the Team starts and the machine connects', 'fail', firstLine(error))
}
let member, builder
if (ready) {
  const context = { page, places, shot, log, file: name => path.join(out, 'screenshots', name), projectId: computer.project, useTestAI, prepareOnline, anna: { api: online.api }, ben: { api: requester(() => ben), page: ben, app: bensPage } }
  for (const [index, check] of [...checks, ...sharing].entries()) {
    for (const place of places) {
      if (check.only && check.only !== place.id) continue
      const name = `${String(index + 1).padStart(2, '0')}-${place.id}`
      try {
        await check.run(context, place)
        record(place.label, check.name, 'pass')
        await shot(name)
      } catch (error) {
        if (error instanceof Skip) { record(place.label, check.name, 'skip', error.message); continue }
        await shot(`FAILED-${name}`)
        await bensPage?.screenshot({ path: path.join(out, 'screenshots', `FAILED-${name}-bens-app.png`) }).catch(() => {})
        await ben?.screenshot({ path: path.join(out, 'screenshots', `FAILED-${name}-ben.png`) }).catch(() => {})
        log(String(error?.stack || error).slice(0, 1500))
        record(place.label, check.name, 'fail', firstLine(error))
        await page.keyboard.press('Escape').catch(() => {})
        await page.keyboard.press('Escape').catch(() => {})
      }
    }
  }
  const visit = {
    company, online, modelId: MODEL_ID, launch, browserFor, signIn, approveIn, requester, record, log,
    file: name => path.join(out, 'screenshots', name), firstLine,
  }
  member = await runNewMemberOnboarding(visit)
  builder = await runCoOwnerVisit(visit)
}
saveLogs(member?.carasData, builder?.data)
await chrome?.close().catch(() => {})
await Promise.race([Promise.all([app, bensApp, member?.carasApp, builder?.app].map(item => item?.close().catch(() => {}))), new Promise(resolve => setTimeout(resolve, 15_000))])
ai.server.close()
process.exit(summarize() ? 0 : 1)
