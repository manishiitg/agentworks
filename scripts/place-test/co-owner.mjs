// #8602: the owner's private fork has real history. A fresh co-owner can read it
// without Pair, but the owner remains the only one who can type in it.
import assert from 'node:assert/strict'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { until } from './checks.mjs'
import { REPLY } from './fake-ai.mjs'

export async function runCoOwnerVisit({ company, online, modelId, launch, browserFor, signIn, approveIn, requester, record, log, file, firstLine }) {
  const check = 'Fresh co-owner reads an existing fork without Pair or a personal chat, with no composer'
  const data = fs.mkdtempSync(path.join(os.tmpdir(), 'place-test-builder-'))
  const home = path.join(data, 'home')
  fs.mkdirSync(home)
  let app, page
  try {
    const web = await browserFor('builder')
    await web.goto(company.server)
    await signIn(web)
    await web.waitForFunction(() => localStorage.getItem('auth_token'))
    const peer = requester(() => web)
    const directory = await online.api('GET', '/api/users/directory')
    const user = directory.users.find(item => item.username === 'builder')
    assert.ok(user?.id, 'Missing isolated co-owner')

    const profile = '/api/agent-profiles/work'
    const model = { provider: 'pi-cli', connection_id: online.account, model_id: modelId }
    const { id } = await online.api('POST', profile + '/projects', {
      name: 'Peer history', llm_config: { schema_version: 2, mode: 'explicit', builder_llm: model },
    })
    assert.ok(id)
    const key = id + ':chat:release-review'
    const list = profile + '/side-chats?project_id=' + id
    const history = session => '/api/sessions/' + encodeURIComponent(session) + '/events?since=0'
    async function turn(conversation_key, message) {
      await online.api('POST', profile + '/query', {
        conversation_key, message, engine: model.provider, model_id: modelId, connection_id: online.account,
      })
      return until('Owner turn not persisted', async () => {
        const row = (await online.api('GET', list)).find(chat => chat.conversation_key === conversation_key)
        if (!row?.session_id) return
        const events = JSON.stringify(await online.api('GET', history(row.session_id)))
        const at = events.indexOf(message)
        return at >= 0 && events.includes(REPLY, at + message.length) ? row : undefined
      }, 120_000)
    }
    const source = await turn(key, 'Review the release checklist')
    const fork = await online.api('POST', profile + '/conversation/fork', {
      conversation_key: key, name: 'Release review fork',
    })
    assert.ok(fork.conversation_key && fork.session_id && fork.session_id !== source.session_id)
    const marker = 'Review the fork-specific changes'
    const saved = await turn(fork.conversation_key, marker)

    const people = '/api/crew-teams/' + id + '/people'
    const change = level => online.api('POST', people, { person: user.id, level, confirm: true })
    await change('works')
    const promoted = await change('co_owner')
    assert.equal(promoted.view.people.find(p => p.user_id === user.id)?.role, 'co_owner')
    const rows = await peer('GET', list)
    assert.equal(rows.some(r => r.can_write), false, 'Expected zero own chats before opening the project')
    const shared = rows.find(r => r.conversation_key === fork.conversation_key)
    assert.equal(shared?.session_id, saved.session_id)
    assert.equal(shared.co_owner_read, true)
    assert.equal(shared.can_write, false)

    ;[app, page] = await launch('builder-app', data, { HOME: home })
    await page.getByLabel('Server address').fill(company.server)
    // Consent navigates to the desktop callback. Keep the authenticated server page separate.
    const consent = await web.context().newPage()
    await approveIn(app, consent, () => page.getByRole('button', { name: 'Sign in with browser' }).click(), true)
    await page.getByText('Server connected', { exact: true }).waitFor()
    await page.getByRole('button', { name: 'Continue to Home' }).click()
    const project = page.getByTestId('sidebar-project').and(page.locator('[data-id="' + id + '"]')).filter({ visible: true })
    await project.first().click()
    const row = page.getByTestId('sidebar-agent').filter({ visible: true, has: page.getByText(shared.name, { exact: true }) })
    // The project can open from its heading or on the first chat selection.
    const welcome = page.getByRole('dialog', { name: /You’re a co-owner of/ })
    if (!await welcome.isVisible()) {
      await row.click({ timeout: 5000 }).catch(async error => { if (!await welcome.isVisible()) throw error })
    }
    await welcome.waitFor({ timeout: 30000 })
    await welcome.locator('summary').filter({ hasText: /’s agents/ }).click()
    const forkButton = welcome.getByRole('button').filter({ hasText: shared.name })
    await forkButton.filter({ hasText: 'You can read this chat' }).first().waitFor()
    await welcome.getByRole('button', { name: 'Open project' }).click()
    await page.getByRole('button', { name: 'Co-owner', exact: true }).first().click()
    await welcome.waitFor()
    assert.equal((await peer('GET', list)).some(r => r.can_write), false, 'The welcome must not create a personal chat on read')
    await welcome.locator('summary').filter({ hasText: /’s agents/ }).click()
    await forkButton.first().click()
    const chat = page.getByTestId('chat-messages').filter({ visible: true }).first()
    await until('Co-owner fork is blank or shows the wrong session', async () => {
      const text = await chat.innerText({ timeout: 1000 }).catch(() => '')
      return text.includes(marker) && text.includes(REPLY, text.indexOf(marker) + marker.length)
    }, 60_000)
    await page.locator('[data-testid="teammate-mode-strip"][data-mode="view"]').filter({ visible: true }).first().waitFor()
    assert.equal(await page.getByRole('textbox', { name: /^Message in/ }).filter({ visible: true }).count(), 0)
    await page.screenshot({ path: file('co-owner-first-fork.png') })
    // Exercise the same reader after losing the role. No Pair was set at any point.
    assert.ok(JSON.stringify(await peer('GET', history(saved.session_id))).includes(marker))
    const demoted = await change('member')
    assert.equal(demoted.view.people.find(p => p.user_id === user.id)?.role, 'member')
    // The full router checks chat privacy before the durable history handler.
    await assert.rejects(peer('GET', history(saved.session_id)), /: 403 .*"code":"chat_private"/)
    record('Online', check, 'pass')
  } catch (error) {
    await page?.screenshot({ path: file('FAILED-co-owner-first-fork.png') }).catch(() => {})
    log(String(error.stack || error).slice(0, 1500))
    record('Online', check, 'fail', firstLine(error))
  }
  return { app, data }
}
