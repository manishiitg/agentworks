// What a teammate can see and do with a chat Anna shares, in every place. Anna shares it in the app; Ben is someone else,
// signed in on the website, and the company server's own answers to him are what is checked.
import assert from 'node:assert/strict'
import { openChat, until, Skip } from './checks.mjs'
import { REPLY } from './fake-ai.mjs'

const team = async (person, place) => person.api('GET', `/api/crew-teams/${place.team}/tab`)
/** This place's agent as Ben's Team page lists it. */
const bensRow = async (context, place) => (await team(context.ben, place)).reachable?.find(row => row.agent_id === place.agentId)
const messages = (context, args) => context.ben.api('POST', '/api/external/v1/call', { name: 'messages', arguments: args })
const ask = (context, place, message) => messages(context, { action: 'ask', target: place.address, message, submission_id: crypto.randomUUID() })
const read = (context, place) => messages(context, { action: 'history', target: place.address })

/** Every way Ben could read the chat: his own agent's two, and the website's. */
const ways = (context, place) => [
  ['Reading the chat', () => read(context, place)],
  ['Reading the chat\'s copy', () => context.ben.api('GET', `/api/crew-teams/${place.team}/agents/${encodeURIComponent(place.agentId)}/chat-backup`)],
  ...place.session ? [['Opening the chat', () => context.ben.api('GET', `/api/sessions/${encodeURIComponent(place.session)}/events?since=0`)]] : [],
]

async function refused(what, request, reason) {
  const answer = await request().then(() => ({}), error => ({ error }))
  assert.ok(answer.error, `${what} was allowed`)
  assert.match(String(answer.error.message), reason, `${what} was refused for another reason`)
}

// Share lets someone ask; only Pairing gives access to the conversation (#8197).
const agent = async (person, place) => (await team(person, place)).agents.find(row => row.id === place.agentId)
const chip = (page, panel) => page.getByTestId(panel === 'Pairing' ? 'team-box' : 'team-chip').filter({ visible: true }).first()
async function dismissProfileNudge(menu) {
  const keep = menu.getByRole('button', { name: 'Keep initials' })
  if (await keep.isVisible().catch(() => false)) {
    await keep.click()
    await keep.waitFor({ state: 'hidden' }).catch(() => {})
    return true
  }
  return false
}

async function openMenu(context, place, panel) {
  await openChat(context, place)
  await chip(context.page, panel).click()
  const menu = context.page.getByRole('dialog', { name: panel, exact: true })
  await menu.waitFor()
  if (await dismissProfileNudge(menu) && !await menu.isVisible()) {
    // Clicking "Keep initials" closes the popover; reopen it for the actual control.
    await chip(context.page, panel).click()
    await menu.waitFor()
  }
  return menu
}

async function save(context, place, panel, control) {
  const menu = await openMenu(context, place, panel)
  const button = await control(menu)
  const [saved] = await Promise.all([
    context.page.waitForResponse(r => r.request().method() === 'POST' && r.url().includes('/agent-rule')),
    button.click(),
  ])
  assert.ok(saved.ok(), panel + ' was not saved: ' + saved.status())
  await dismissProfileNudge(menu)
  if (await menu.isVisible()) await context.page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden' })
}

const toggleShare = (context, place) => save(context, place, 'Team', menu => menu.getByRole('switch', { name: 'Share with Team' }))
const pair = (context, place, label) => save(context, place, 'Pairing', async menu => {
  const option = menu.getByRole('radio', { name: new RegExp('^' + label) })
  if (label !== 'Chosen people') return option
  await option.click()
  const picker = menu.getByRole('group', { name: 'Choose people' })
  await picker.getByRole('checkbox', { name: /ben/i }).check()
  return picker.getByRole('button', { name: 'Share with 1' })
})

async function checkAccess(context, place, shared, paired) {
  await until('Recipient access did not settle: shared=' + shared + ', paired=' + paired, async () => {
    const row = await agent(context.ben, place)
    if (!row) return !shared && !paired
    return Boolean(row.shared) === shared && Boolean(row.can_pair_write) === paired && Boolean(row.chat_invited) === paired
  })
}

// Only this chat has this in it.
const inChat = place => `from-agent-${place.id}.txt`

/** This place's agent in the Team panel of Ben's screen, among Anna's agents. The panel is one list with no tabs (#8102):
 * Catch me up, then people; a person's agents open under their row. */
async function bensPanelRow(page, place) {
  const row = page.locator(`[data-testid="team-agent"][data-id="${place.agentId}"]`).filter({ visible: true })
  // People is one list (#7981): a person's row (or the always-on row) opens their agents beneath it.
  const people = page.locator('[data-testid="team-member"]').filter({ visible: true, hasText: place.id === 'online' ? /Always-on agents/ : /Anna/i }).first()
  await row.or(people).first().waitFor()
  if (!await row.first().isVisible() && await people.getAttribute('aria-expanded') !== 'true') await people.click()
  await row.first().waitFor()
  assert.equal(await row.count(), 1, 'Duplicate agent in the Team panel')
  return row
}

/** Matches Ben's read-only side-chat row for Anna's exact paired agent (same key rule as openTeammateAgent). */
function matchesPairedSideChat(row, teamRow, projectId) {
  if (!row || row.can_write === true || !row.session_id) return false
  const key = teamRow?.watch_key || teamRow?.key
  if (!key) return false
  if (row.conversation_key === key || row.conversation_key?.endsWith(`:team:${key}`)) return true
  return teamRow.tab === 'main' && row.conversation_key === `${projectId}:chat:mac-main`
}

/** Resolves the exact session ID Ben's side-chats expose for this paired agent, never an unrelated chat's session. */
async function pairedSessionForBen(ben, place) {
  return until('Recipient side-chats did not expose the exact paired session', async () => {
    const teamRow = await agent(ben, place)
    if (!teamRow) return undefined
    const listed = await ben.api('GET', `/api/agent-profiles/work/side-chats?project_id=${place.team}`)
    if (!Array.isArray(listed)) return undefined
    const matches = listed.filter(row => matchesPairedSideChat(row, teamRow, place.team))
    assert.ok(matches.length <= 1, `Expected at most one side-chat for ${place.agentId}, got ${matches.length}`)
    return matches[0]?.session_id
  })
}

/** Ben opens the chat on the website, from Anna's agents in the Team panel, and reads it. */
async function openAsBen({ ben, file, log }, place) {
  const { page, api } = ben
  const seenSessions = new Set()
  const recordSession = request => {
    const match = request.url().match(/\/api\/sessions\/([^/?]+)\/events(?:\/|\?|$)/)
    if (match?.[1]) seenSessions.add(decodeURIComponent(match[1]))
  }
  const expectedSession = await pairedSessionForBen(ben, place)
  // Attach before reload: when this is Ben's first/active paired chat, reload restores and fetches its events
  // before the Team panel click runs (which then keeps the already-open tab active without re-fetching).
  page.on('request', recordSession)
  try {
    await page.reload()
    const row = await bensPanelRow(page, place)
    await row.click()
    await page.getByText(inChat(place)).filter({ visible: true }).first().waitFor()
    assert.ok(
      seenSessions.has(expectedSession),
      `Expected session ${expectedSession} to be opened (saw: ${[...seenSessions].join(', ') || 'none'})`,
    )
    place.session = expectedSession
  } catch (error) {
    const listed = await api('GET', `/api/agent-profiles/work/side-chats?project_id=${place.team}`).catch(failed => failed.message)
    log('Recipient chat count: ' + (Array.isArray(listed) ? listed.length : 'unavailable') + '; seen sessions: ' + ([...seenSessions].join(', ') || 'none'))
    throw error
  } finally {
    page.off('request', recordSession)
    await page.screenshot({ path: file(`ben-${place.id}.png`) })
  }
}

// Check the recipient's *visible* list, not just a successful save on the owner.
async function joinAsBen(page, place) {
  // Match the paired chat's exact name so Ben's own "${place.chat} (fork)" copy isn't counted as a duplicate.
  const rows = page.getByTestId('sidebar-agent').filter({ visible: true, has: page.getByText(place.chat, { exact: true }) })
  await rows.first().waitFor()
  assert.equal(await rows.count(), 1, 'A paired chat appears more than once')
  await rows.click()
  await page.getByText(inChat(place)).filter({ visible: true }).first().waitFor()
  assert.equal(await rows.count(), 1, 'Opening a paired chat duplicated it')
}

/** Every way to the chat is refused: reading it, and asking it when it is not shared at all. */
async function allRefused(context, place) {
  for (const [what, request] of ways(context, place)) await refused(what, request, /: 40[0-9] /)
  await refused('Asking it', () => ask(context, place, 'Are you there?'), /: 40[0-9] /)
}


/** Ben, pairing, writes in the chat itself: it answers on his screen, and Anna sees his message in hers. */
async function writeAsBen(context, place, message) {
  const { page } = context.ben
  const replies = page.getByText(REPLY).filter({ visible: true })
  const box = page.getByRole('textbox', { name: /^Message in/ }).filter({ visible: true }).first()
  await box.waitFor({ timeout: 60_000 })
  const before = await replies.count()
  await box.fill(message)
  await box.press('Enter')
  await until('Ben sees no reply to his message', async () => await replies.count() > before, 120_000)
    .finally(() => page.screenshot({ path: context.file(`ben-pairing-${place.id}.png`) }))
  await openChat(context, place)
  await context.page.getByTestId('chat-messages').filter({ visible: true }).first().getByText(message).first().waitFor()
}

async function stopPairing(context, place) {
  await pair(context, place, 'Off')
  await checkAccess(context, place, false, false)
  await until('Ben still sees the agent', async () => !await bensRow(context, place))
  await refused('Writing in it', () => context.ben.api('POST', `/api/crew-teams/${place.team}/pair-send`, { agent_id: place.agentId, message: 'Still here?' }), /: 403 .*not_shared/)
  await allRefused(context, place)
}

const needsAddress = place => { if (!place.address) throw new Skip('Ben never got to see this agent') }

export const sharing = [
  {
    name: 'Drag an online chat across a local chat and keep the new order on reload',
    only: 'online',
    async run(context, place) {
      const { page, places } = context
      const local = places[0]
      await openChat(context, local)
      const row = item => page.getByTestId('sidebar-agent').filter({ hasText: item.chat, visible: true })
      const before = async () => {
        const onlineBox = await row(place).boundingBox()
        const localBox = await row(local).boundingBox()
        return onlineBox.y < localBox.y
      }
      await row(place).waitFor()
      const wasBefore = await before()
      const target = await row(local).boundingBox()
      await row(place).dragTo(row(local), { targetPosition: { x: 12, y: wasBefore ? target.height - 2 : 2 } })
      await until('The linked chat did not move', async () => (await before()) !== wasBefore)
      await page.reload()
      await row(local).waitFor()
      await row(place).waitFor()
      await until('The sidebar lost its order on reload', async () => (await before()) !== wasBefore)
    },
  },
  {
    name: 'New chat: Pairing and Share are separate and both start off',
    async run(context, place) {
      await openChat(context, place)
      const mine = await until('Missing owner row', async () => (await team(context.anna, place)).agents.find(row => row.mine && row.name.startsWith(place.chat)), 60_000)
      place.agentId = mine.id
      assert.ok(!mine.shared && mine.audience === 'only_me', 'A new chat was shared or paired')
      for (const panel of ['Pairing', 'Team']) {
        await chip(context.page, panel).and(context.page.locator('[aria-label$="· Off"]')).waitFor()
      }
    },
  },
  {
    name: 'Share only: the teammate sees Ask but cannot read the conversation',
    async run(context, place) {
      assert.ok(place.agentId, 'Missing owner agent')
      await context.anna.api('POST', `/api/crew-teams/${place.team}/agent-rule`, { agent_key: place.agentId, purpose: 'Helps with the test project.', when_others_ask: 'Anything it can do.' })
      await toggleShare(context, place)
      await checkAccess(context, place, true, false)
      const row = await until('Ben cannot ask the shared agent', () => bensRow(context, place), 60_000)
      place.address = row.address
      await refused('Reading an ask-only chat', () => read(context, place), /: 40[034] /)
      // An unsynced chat can return an empty banner instead of a refusal, never history.
      const backup = await context.ben.api('GET', `/api/crew-teams/${place.team}/agents/${encodeURIComponent(place.agentId)}/chat-backup`)
        .catch(error => { assert.match(error.message, /: 403 /); return { lines: [] } })
      assert.equal(backup.lines?.length, 0, 'Ask-only access returned chat history')
      await context.ben.page.reload()
      const button = await bensPanelRow(context.ben.page, place)
      await button.waitFor()
      assert.match(await button.getAttribute('aria-label'), /^Ask /)
    },
  },
  {
    name: 'A teammate\'s question to it gets a reply',
    async run(context, place) {
      needsAddress(place)
      const { inbox_id: inbox } = await ask(context, place, `Hello from Ben to ${place.id}`)
      assert.ok(inbox, 'The question got no receipt')
      await until('No reply to Ben\'s question', async () => JSON.stringify((await messages(context, { action: 'read', inbox_id: inbox, after: 0, limit: 30 })).messages || []).includes(REPLY), 180_000)
    },
  },
  {
    name: 'Whole Team pairing: exactly one chat in the sidebar and its history opens',
    async run(context, place) {
      needsAddress(place)
      await pair(context, place, 'Whole Team')
      await checkAccess(context, place, true, true)
      await openAsBen(context, place)
      assert.ok(place.session, 'No session was opened')
      const events = await context.ben.api('GET', `/api/sessions/${encodeURIComponent(place.session)}/events?since=0`)
      assert.ok(JSON.stringify(events).includes(inChat(place)), 'The opened session events did not contain this chat\'s history')
      await joinAsBen(context.ben.page, place)
    },
  },
  {
    name: 'Team: a teammate\'s agent can read it',
    async run(context, place) {
      needsAddress(place)
      let last
      await until('Ben\'s agent cannot read the chat', async () => {
        const answer = await read(context, place).catch(error => { last = error.message; return undefined })
        return answer && JSON.stringify(answer).includes(inChat(place))
      }).catch(error => { throw new Error(`${error.message}; the server said: ${last}`) })
    },
  },
  {
    name: 'Pairing without Share: the teammate types and both people see the message',
    async run(context, place) {
      needsAddress(place)
      await toggleShare(context, place)
      await checkAccess(context, place, false, true)
      await joinAsBen(context.ben.page, place)
      await writeAsBen(context, place, `Hello from Ben in ${place.id}`)
    },
  },
  {
    name: 'A teammate forks it in their own app, except an online one',
    async run(context, place) {
      needsAddress(place)
      const { app: page } = context.ben
      if (!page) throw new Skip('Ben\'s app did not join the Team')
      await joinAsBen(page, place)
      const fork = page.getByTestId('team-fork-to-mac').filter({ visible: true }).first()
      if (place.id === 'online') return assert.ok(!await fork.isVisible(), 'It offers to fork an online agent')
      await fork.click()
      const dialog = page.getByRole('dialog', { name: /^Fork / })
      await dialog.getByRole('button', { name: 'Fork to my Mac' }).click()
      await dialog.getByText(/^Copied from the version saved/).or(dialog.getByRole('alert')).first().waitFor({ timeout: 120_000 })
      const problem = dialog.getByRole('alert')
      if (await problem.isVisible()) throw new Error(`The copy failed: ${await problem.innerText()}`)
      await dialog.getByRole('button', { name: 'Done' }).click()
      const forked = page.getByTestId('sidebar-agent').filter({ visible: true, has: page.getByText(`${place.chat} (fork)`, { exact: true }) }).first()
      await forked.waitFor({ timeout: 30_000 })
      await forked.click()
      await page.getByTestId('chat-input-textarea').filter({ visible: true }).first().waitFor() // it is his own chat now
      const copied = page.getByTestId('chat-messages').filter({ visible: true }).first()
      await copied.getByText(inChat(place)).first().waitFor()
      // "Hello there" and the file each got a reply, with the same words.
      await until('The copy lacks a reply', async () => await copied.getByText(REPLY).count() >= 2)
      await page.screenshot({ path: context.file(`bens-app-fork-${place.id}.png`) })
    },
  },
  {
    name: 'Turning pairing off revokes reading, asking and writing',
    async run(context, place) {
      needsAddress(place)
      await stopPairing(context, place)
    },
  },
  {
    name: 'Private: pair with a chosen person, then revoke again',
    async run(context, place) {
      needsAddress(place)
      await pair(context, place, 'Chosen people')
      await checkAccess(context, place, false, true)
      await context.ben.page.reload()
      await joinAsBen(context.ben.page, place)
      await writeAsBen(context, place, `Hello, pairing in private in ${place.id}`)
      await stopPairing(context, place)
    },
  },
  {
    // Fork to a teammate is one click on their name (no picker, note or history switch) and starts no Pair (#8145). Ben gets
    // the copy as a pop-up from the Team monitor wherever he is (#8148), and Open it gives him the chat with its history.
    name: 'Anna forks it to a teammate in one click; Ben opens it from the pop-up',
    async run(context, place) {
      needsAddress(place)
      if (place.id === 'online') throw new Skip('An online agent is not forked')
      const { app: page } = context.ben
      if (!page) throw new Skip('Ben\'s app did not join the Team')
      const copies = page.locator('[data-testid="sidebar-agent"]').filter({ hasText: `${place.chat} (fork)` })
      const before = await copies.count()
      const menu = await openMenu(context, place, 'Pairing')
      await menu.getByRole('button', { name: /^Hand off to a teammate/ }).click()
      const dialog = context.page.getByRole('dialog', { name: /^Hand off / })
      await dialog.waitFor()
      for (const old of ['combobox', 'checkbox']) assert.equal(await dialog.getByRole(old).count(), 0, `The fork dialog still has a ${old}`)
      await dialog.getByRole('button', { name: /^ben/i }).click()
      await context.page.getByRole('dialog', { name: /^Sent to ben/i }).waitFor({ timeout: 60_000 })
      await context.page.getByRole('dialog', { name: /^Sent to ben/i }).getByRole('button', { name: 'Done' }).click()
      const row = await agent(context.anna, place)
      assert.equal(row?.audience, 'only_me', 'Handing off changed pairing')
      const popup = page.getByRole('status', { name: 'Chat copy' })
      await popup.waitFor({ timeout: 120_000 })
      await page.screenshot({ path: context.file(`bens-fork-popup-${place.id}.png`) })
      assert.match(await popup.innerText(), /sent you/, 'The pop-up does not say who sent it')
      await popup.getByRole('button', { name: 'Open it' }).click()
      await until('The copy is not in Ben\'s agent list', async () => await copies.count() > before, 180_000)
      await copies.last().click()
      const copied = page.getByTestId('chat-messages').filter({ visible: true }).first()
      await copied.getByText(inChat(place)).first().waitFor({ timeout: 60_000 })
      await page.screenshot({ path: context.file(`bens-fork-copy-${place.id}.png`) })
    },
  },
  {
    name: 'After reload both sharing controls still show Off',
    async run(context, place) {
      needsAddress(place)
      await context.page.reload()
      await openChat(context, place)
      for (const panel of ['Pairing', 'Team']) {
        await chip(context.page, panel).and(context.page.locator('[aria-label$="· Off"]')).waitFor()
      }
      await allRefused(context, place)
    },
  },
  {
    name: 'Archive: the online chat leaves Always-on agents but is still recoverable',
    only: 'online',
    async run(context, place) {
      const { page } = context
      assert.ok(place.agentId && await agent(context.anna, place), 'Missing active online agent before archiving')
      await openChat(context, context.places[0])
      const more = page.getByRole('button', { name: 'More for ' + place.chat })
      await page.getByTestId('sidebar-agent').filter({ hasText: place.chat, visible: true }).hover()
      await more.click()
      await page.getByRole('menuitem', { name: 'Archive', exact: true }).click()
      await until('Archived chat still listed among active agents', async () => !await agent(context.anna, place))
      await page.reload()
      const archived = page.getByRole('button', { name: /^Archived ·/ })
      await archived.waitFor()
      if (await archived.getAttribute('aria-expanded') !== 'true') await archived.click()
      await page.getByRole('group', { name: 'Archived agents' }).getByText(place.chat).waitFor()
      assert.ok(!await agent(context.anna, place), 'Reload restored an archived chat to Always-on')
    },
  },
  {
    name: 'The Team has only Anna and Ben in it',
    async run(context, place) {
      const { people } = await team(context.ben, place)
      assert.deepEqual(people.map(person => person.name.toLowerCase()).sort(), ['anna', 'ben'])
    },
  },
]
