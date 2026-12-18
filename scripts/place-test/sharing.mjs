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
const chip = (page, panel) => page.getByTestId(panel === 'Pairing' ? 'team-box' : 'team-chip').or(page.locator('[data-chip="share"]')).filter({ visible: true }).first()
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
  const button = chip(context.page, panel)
  await button.waitFor()
  const unified = await button.getAttribute('data-chip') === 'share'
  await button.click()
  const dialogName = !unified && panel === 'Pairing' ? /^Pairing$/ : /^(Share|Team)$/
  const menu = context.page.getByRole('dialog', { name: dialogName })
  await menu.waitFor()
  if (await dismissProfileNudge(menu) && !await menu.isVisible()) {
    // Clicking "Keep initials" closes the popover; reopen it for the actual control.
    await chip(context.page, panel).click()
    await menu.waitFor()
  }
  if (unified) await menu.getByRole('button', { name: 'People', exact: true }).click()
  return menu
}

async function teamShareSwitch(menu) {
  const teamDest = menu.locator('button[data-share-dest="team"]').filter({ visible: true }).first()
  if (await teamDest.isVisible().catch(() => false) && await teamDest.getAttribute('aria-pressed') !== 'true') {
    await teamDest.click()
  }
  const sw = menu.getByRole('switch', { name: 'Share with Team' })
    .or(menu.getByRole('button', { name: 'This Team', exact: true }))
  await sw.waitFor()
  await until('Share with Team switch stayed disabled', async () => !await sw.isDisabled())
  return sw
}

async function assertTeamShareSwitch(context, place, expected) {
  const menu = await openMenu(context, place, 'Share')
  try {
    const sw = await teamShareSwitch(menu)
    assert.equal((await sw.getAttribute('aria-checked')) ?? await sw.getAttribute('aria-pressed'), String(expected), `Share with Team switch expected aria-checked=${expected}`)
  } finally {
    if (await menu.isVisible()) await context.page.keyboard.press('Escape')
    await menu.waitFor({ state: 'hidden' })
  }
}

async function save(context, place, panel, control) {
  const menu = await openMenu(context, place, panel)
  const button = await control(menu)
  const [saved] = await Promise.all([
    context.page.waitForResponse(r => r.request().method() === 'POST' && r.url().includes('/agent-rule')),
    button.click(),
  ])
  assert.ok(saved.ok(), panel + ' was not saved: ' + saved.status())
  const payload = saved.request().postDataJSON?.() || {}
  await dismissProfileNudge(menu)
  if (await menu.isVisible()) await context.page.keyboard.press('Escape')
  await menu.waitFor({ state: 'hidden' })
  return payload
}

const toggleShare = (context, place) => save(context, place, 'Share', menu => teamShareSwitch(menu))
const pair = (context, place, label) => save(context, place, 'Pairing', async menu => {
  const option = menu.getByRole('radio', { name: new RegExp('^' + label) })
  await option.waitFor()
  return option
})

async function benUserID(context, place) {
  const person = (await team(context.anna, place)).people?.find(item => item.name?.toLowerCase() === 'ben')
  assert.ok(person?.user_id, 'Ben is missing from the Team people list')
  return person.user_id
}

async function shareCard(context, place) {
  const mine = await agent(context.anna, place)
  assert.ok(mine?.key, 'Owner agent row is missing its key')
  const page = await context.anna.api('GET', `/api/crew-teams/${place.team}/share`)
  const cards = (page?.agents || []).filter(entry => entry.key === mine.key)
  return cards.find(entry => !entry.team || entry.team === place.team) || cards[0]
}

/** #8510: invite Ben under Chosen people directly as View only or Read and reply (no temporary typing grant). */
async function pairChosenPerson(context, place, levelLabel) {
  const benId = await benUserID(context, place)
  return save(context, place, 'Pairing', async menu => {
    const chosen = menu.getByRole('radio', { name: /^Chosen people/ })
    await chosen.waitFor()
    await chosen.click()
    const select = menu.getByRole('combobox', { name: 'Choose a teammate' })
    await select.waitFor()
    await select.selectOption(benId)
    return menu.getByRole('button', { name: levelLabel, exact: true })
  })
}

/** #8510: switch an already-paired person (or Whole Team default) between View only and Read and reply. */
function setAccessInPairing(context, place, targetLabel, levelLabel) {
  return save(context, place, 'Pairing', async menu => {
    const group = menu.getByRole('group', { name: targetLabel })
    await group.waitFor()
    return group.getByRole('button', { name: levelLabel, exact: true })
  })
}

async function checkAccess(context, place, shared, paired, { canWrite = paired, canMessage = shared || paired } = {}) {
  await until('Recipient access did not settle: shared=' + shared + ', paired=' + paired + ', write=' + canWrite, async () => {
    const row = await agent(context.ben, place)
    if (!row) return !shared && !paired
    return Boolean(row.shared) === shared &&
      Boolean(row.chat_invited) === paired &&
      Boolean(row.can_pair_write) === canWrite &&
      Boolean(row.can_message) === canMessage
  })
}

async function assertViewOnlyUI(page) {
  await page.locator('[data-testid="teammate-mode-strip"][data-mode="view"]').filter({ visible: true }).first().waitFor()
  assert.equal(await page.getByRole('textbox', { name: /^Message in/ }).filter({ visible: true }).count(), 0, 'View-only teammate sees the direct chat composer')
  assert.equal(await page.getByTestId('team-ask-input').filter({ visible: true }).count(), 0, 'View-only teammate sees team-ask-input')
}

async function assertViewOnlySendDenied(context, place, label, body) {
  await refused(label, () => context.ben.api('POST', `/api/crew-teams/${place.team}/pair-send`, {
    agent_id: place.agentId,
    ...body,
  }), /: 403 .*view_only/)
}

// Only this chat has this in it.
const inChat = place => `from-agent-${place.id}.txt`

/** This place's agent in the Team panel of Ben's screen, among Anna's agents. The panel is one list with no tabs (#8102):
 * Catch me up, then people; a person's agents open under their row. */
async function bensPanelRow(page, place) {
  const row = page.locator(`[data-testid="team-agent"][data-id="${place.agentId}"]`).filter({ visible: true })
  // People is one list (#7981): a person's row (or the always-on row) opens their agents beneath it.
  if (place.id !== 'online') {
    const roster = page.getByRole('button', { name: /^People \(\d+\)$/ }).filter({ visible: true }).first()
    await roster.waitFor()
    if (await roster.getAttribute('aria-expanded') !== 'true') await roster.click()
  }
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

/** Ben opens the chat on the website, from the Team panel (or left sidebar for pair-only Mac/SSH chats, #8329), and reads it. */
async function openAsBen({ ben, file, log }, place, { via = 'panel', expectedText = inChat(place) } = {}) {
  const { page, api } = ben
  const seenSessions = new Set()
  const recordSession = request => {
    const match = request.url().match(/\/api\/sessions\/([^/?]+)\/events(?:\/|\?|$)/)
    if (match?.[1]) seenSessions.add(decodeURIComponent(match[1]))
  }
  const expectedSession = await pairedSessionForBen(ben, place)
  // Attach before reload: when this is Ben's first/active paired chat, reload restores and fetches its events
  // before the Team panel or sidebar click runs (which then keeps the already-open tab active without re-fetching).
  page.on('request', recordSession)
  try {
    await page.reload()
    if (via === 'sidebar') {
      await joinAsBen(page, place, expectedText)
    } else {
      const row = await bensPanelRow(page, place)
      await row.click()
      await page.getByText(expectedText).filter({ visible: true }).first().waitFor()
    }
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
async function joinAsBen(page, place, expectedText = inChat(place)) {
  // Match the paired chat's exact name so Ben's own "${place.chat} (fork)" copy isn't counted as a duplicate.
  const rows = page.getByTestId('sidebar-agent').filter({ visible: true, has: page.getByText(place.chat, { exact: true }) })
  await rows.first().waitFor()
  assert.equal(await rows.count(), 1, 'A paired chat appears more than once')
  await rows.click()
  await page.getByText(expectedText).filter({ visible: true }).first().waitFor()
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
  const transcript = page.getByTestId('chat-messages').filter({ visible: true }).first()
  const box = page.getByRole('textbox', { name: /^Message in/ }).filter({ visible: true }).first()
  await box.waitFor({ timeout: 60_000 })
  await box.fill(message)
  await box.press('Enter')
  // Wait for REPLY rendered after Ben's exact message rather than counting visible REPLY nodes:
  // TerminalEventTranscript is virtualized (Virtuoso), so appending a new turn can unmount an
  // older REPLY above the viewport and leave the visible count unchanged.
  await until('Ben sees no reply to his message', async () => {
    const text = await transcript.innerText().catch(() => '')
    const sentAt = text.lastIndexOf(message)
    return sentAt !== -1 && text.slice(sentAt + message.length).includes(REPLY)
  }, 120_000)
    .finally(() => page.screenshot({ path: context.file(`ben-pairing-${place.id}.png`) }))
  place.latestMessage = message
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
      await chip(context.page, 'Pairing').and(context.page.locator('[aria-label="Pairing · Off"], [data-chip="share"][data-full-chat="only_me"]')).waitFor()
      await assertTeamShareSwitch(context, place, false)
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
      const card = await shareCard(context, place)
      assert.equal(card?.ask?.pair_access_enabled, true, 'Share card did not advertise pair_access_enabled under test ring')
      // Check the writable default before explicitly exercising read-only access.
      const payload = await pair(context, place, 'Whole Team')
      assert.equal(payload.pair, 'whole_team', 'Whole Team did not save pair=whole_team')
      assert.equal(payload.pair_access?.default, 'type', 'New Whole Team invitation did not start at Read and reply')
      await checkAccess(context, place, true, true, { canWrite: true, canMessage: true })
      await setAccessInPairing(context, place, 'Access for Whole Team', 'View only')
      await checkAccess(context, place, true, true, { canWrite: false, canMessage: true })
      await openAsBen(context, place)
      assert.ok(place.session, 'No session was opened')
      const events = await context.ben.api('GET', `/api/sessions/${encodeURIComponent(place.session)}/events?since=0`)
      assert.ok(JSON.stringify(events).includes(inChat(place)), 'The opened session events did not contain this chat\'s history')
      await joinAsBen(context.ben.page, place)
      await assertViewOnlyUI(context.ben.page)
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
      await setAccessInPairing(context, place, 'Access for Whole Team', 'Read and reply')
      await toggleShare(context, place)
      await checkAccess(context, place, false, true, { canWrite: true, canMessage: true })
      await context.ben.page.reload()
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
    // #8510 / #8541: invite a chosen person directly into View only (no temporary typing grant), read history via
    // chat_invited, verify no composer and direct/queued pair-send refusal (403 view_only), while allowed agent ask
    // runs on the separate agent_message/inbox path (collapsed card, never a direct paired user bubble).
    name: 'Pairing View only: chosen person reads history and asks via agent without composer or direct send',
    async run(context, place) {
      needsAddress(place)
      const benId = await benUserID(context, place)
      const payload = await pairChosenPerson(context, place, 'View only')
      assert.equal(payload.pair, 'chosen', 'Chosen View only did not save pair=chosen')
      assert.ok(payload.people?.includes(benId), 'Chosen View only omitted Ben from people')
      assert.equal(payload.pair_access?.people?.[benId] ?? payload.pair_access?.default, 'view', 'Chosen View only did not save view access for Ben')
      await checkAccess(context, place, false, true, { canWrite: false, canMessage: true })
      const row = await until('Ben cannot see View-only paired agent', () => bensRow(context, place), 60_000)
      place.address = row.address
      // #8329: pair-only Mac/SSH chats (Share off) live in Ben's left sidebar (joinAsBen), not the Team panel.
      const expectedVisible = place.latestMessage || inChat(place)
      await openAsBen(context, place, { via: place.id === 'online' ? 'panel' : 'sidebar', expectedText: expectedVisible })
      assert.ok(place.session, 'No session was opened for View-only teammate')
      const events = await context.ben.api('GET', `/api/sessions/${encodeURIComponent(place.session)}/events?since=0`)
      assert.ok(JSON.stringify(events).includes(inChat(place)), 'View-only session events did not contain this chat\'s history')
      if (place.id === 'online') await joinAsBen(context.ben.page, place, expectedVisible)
      await assertViewOnlyUI(context.ben.page)
      let lastReadError
      await until('View-only teammate\'s agent cannot read history', async () => {
        const answer = await read(context, place).catch(error => { lastReadError = error.message; return undefined })
        return answer && JSON.stringify(answer).includes(inChat(place))
      }).catch(error => { throw new Error(`${error.message}; the server said: ${lastReadError}`) })
      const deniedDirect = `Denied view-only direct send in ${place.id}`
      const deniedQueued = `Denied view-only queue in ${place.id}`
      await assertViewOnlySendDenied(context, place, 'View-only direct pair-send', { message: deniedDirect })
      await assertViewOnlySendDenied(context, place, 'View-only queued pair-send', { message: deniedQueued, delivery_mode: 'queue' })
      const beforeEvents = await context.ben.api('GET', `/api/sessions/${encodeURIComponent(place.session)}/events?since=0`)
      const beforeList = beforeEvents.events || []
      const beforeIds = new Set(beforeList.map(event => event.id).filter(Boolean))
      const beforeSeq = Math.max(0, ...beforeList.map(event => Number(event.sequence || 0)))
      const beforeLen = beforeList.length
      const questionTitle = `View-only agent question in ${place.id}`
      const questionBody = `View-only collapsed detail in ${place.id}`
      const question = `${questionTitle}\n\n${questionBody}`
      const { inbox_id: inbox, message_id: messageId } = await ask(context, place, question)
      assert.ok(inbox, 'View-only agent question got no receipt')
      assert.ok(messageId, 'View-only agent question receipt missing message_id')
      let inboxReply
      await until('No reply to View-only teammate\'s agent question', async () => {
        const page = await messages(context, { action: 'read', inbox_id: inbox, after: 0, limit: 30 })
        inboxReply = (page.messages || []).find(item => typeof item?.message === 'string' && item.message.includes(REPLY))
        return Boolean(inboxReply)
      }, 180_000)
      assert.equal(inboxReply.inbox_id || inboxReply.reply_address, inbox, 'View-only agent reply was not in the asker inbox')
      await openChat(context, place)
      const ownerChat = context.page.getByTestId('chat-messages').filter({ visible: true }).first()
      // #3469 / #8541: teammate agent asks land in the agent's chat as a collapsed, server-attributed
      // agent-inbox-message card (never a direct paired user bubble); body stays hidden until opened and denied sends never land.
      const askCard = ownerChat.getByTestId('agent-inbox-message').filter({ hasText: questionTitle }).first()
      await askCard.waitFor({ timeout: 30_000 })
      assert.equal(await askCard.getByRole('button', { name: 'Show message' }).getAttribute('aria-expanded'), 'false', 'View-only agent ask card was expanded by default')
      assert.equal(await askCard.getByTestId('agent-inbox-body').count(), 0, 'View-only agent ask body rendered while collapsed')
      const ownerMessages = await ownerChat.innerText()
      assert.ok(!ownerMessages.includes(deniedDirect), 'Denied View-only direct send appeared in owner chat')
      assert.ok(!ownerMessages.includes(deniedQueued), 'Denied View-only queued send appeared in owner chat')
      assert.ok(!ownerMessages.includes(questionBody), 'View-only agent ask body was visible as ordinary text by default')
      assert.equal(await ownerChat.getByTestId('transcript-user-bubble').filter({ hasText: questionTitle }).count(), 0, 'View-only agent question appeared as a direct user bubble in owner chat')
      assert.equal(await ownerChat.getByTestId('transcript-user-bubble').filter({ hasText: questionBody }).count(), 0, 'View-only agent question body appeared as a direct user bubble in owner chat')
      const eventMeta = event => (event.data?.data ?? event.data)?.metadata
      let afterEvents
      let newEvents = []
      let questionEvents = []
      let newCompletionEvents = []
      await until('Expected attributed agent_message and reply_to_agent_message_id events did not appear in session events', async () => {
        afterEvents = await context.ben.api('GET', `/api/sessions/${encodeURIComponent(place.session)}/events?since=0`)
        const all = afterEvents.events || []
        newEvents = all.filter((event, index) => (beforeSeq > 0 && Number(event.sequence || 0) > 0 ? Number(event.sequence) > beforeSeq : event.id ? !beforeIds.has(event.id) : index >= beforeLen))
        questionEvents = newEvents.filter(event => event.type === 'user_message' && JSON.stringify(event).includes(questionTitle))
        newCompletionEvents = newEvents.filter(event => event.type === 'unified_completion' && JSON.stringify(event).includes(REPLY))
        const hasLinkedQuestion = questionEvents.some(event => {
          const meta = eventMeta(event)
          const linked = place.id === 'online' ? meta?.agent_message_inbox === inbox : meta?.shared_message_id === messageId
          return meta?.source === 'agent_message' && meta?.message_id === messageId && linked
        })
        const hasLinkedReply = newCompletionEvents.some(event => event.reply_to_agent_message_id === messageId)
        return hasLinkedQuestion && hasLinkedReply
      }, 30_000)
      const afterJSON = JSON.stringify(afterEvents)
      assert.ok(!afterJSON.includes(deniedDirect), 'Denied View-only direct send appeared in session events')
      assert.ok(!afterJSON.includes(deniedQueued), 'Denied View-only queued send appeared in session events')
      assert.ok(questionEvents.length >= 1, 'Expected at least one server-attributed agent_message event for View-only ask')
      assert.ok(questionEvents.every(event => {
        const meta = eventMeta(event)
        return meta?.source === 'agent_message' || meta?.system_notice_kind === 'agent_task'
      }), 'View-only agent question was recorded as a direct user message instead of an agent_message')
      assert.ok(newCompletionEvents.length >= 1, 'Expected at least one server-attributed reply completion event for View-only ask')
      assert.ok(newCompletionEvents.every(event => event.reply_to_agent_message_id === messageId), 'View-only agent ask produced an unattributed completion event instead of reply_to_agent_message_id')
    },
  },
  {
    // #8510: upgrade existing View-only pair to Read and reply, downgrade back to View only (keeping chat_invited reads +
    // joinAsBen without composer and refusing direct sends), then revoke to Off.
    name: 'Pairing View only: upgrade to Read and reply, downgrade back to View only, and revoke',
    async run(context, place) {
      needsAddress(place)
      const benId = await benUserID(context, place)
      const upgraded = await setAccessInPairing(context, place, /Access for ben/i, 'Read and reply')
      assert.equal(upgraded.pair, 'chosen', 'Upgrade did not keep pair=chosen')
      assert.equal(upgraded.pair_access?.people?.[benId] ?? upgraded.pair_access?.default, 'type', 'Upgrade did not save type access for Ben')
      await checkAccess(context, place, false, true, { canWrite: true, canMessage: true })
      await context.ben.page.reload()
      await joinAsBen(context.ben.page, place, place.latestMessage || inChat(place))
      const upgradedMessage = `Hello after upgrade to Read and reply in ${place.id}`
      await writeAsBen(context, place, upgradedMessage)

      const downgraded = await setAccessInPairing(context, place, /Access for ben/i, 'View only')
      assert.equal(downgraded.pair, 'chosen', 'Downgrade did not keep pair=chosen')
      assert.equal(downgraded.pair_access?.people?.[benId] ?? downgraded.pair_access?.default, 'view', 'Downgrade did not save view access for Ben')
      await checkAccess(context, place, false, true, { canWrite: false, canMessage: true })
      await context.ben.page.reload()
      await joinAsBen(context.ben.page, place, upgradedMessage)
      await context.ben.page.getByText(upgradedMessage).filter({ visible: true }).first().waitFor()
      await assertViewOnlyUI(context.ben.page)
      const deniedAfterDowngrade = `Denied after downgrade in ${place.id}`
      await assertViewOnlySendDenied(context, place, 'Direct send after downgrade to View only', { message: deniedAfterDowngrade })
      await openChat(context, place)
      const ownerMessages = await context.page.getByTestId('chat-messages').filter({ visible: true }).first().innerText()
      assert.ok(!ownerMessages.includes(deniedAfterDowngrade), 'Denied post-downgrade send appeared in owner chat')

      await stopPairing(context, place)
    },
  },
  {
    name: 'Private: pair with a chosen person, then revoke again',
    async run(context, place) {
      needsAddress(place)
      await pairChosenPerson(context, place, 'Read and reply')
      await checkAccess(context, place, false, true, { canWrite: true, canMessage: true })
      await context.ben.page.reload()
      await joinAsBen(context.ben.page, place, place.latestMessage || inChat(place))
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
      await chip(context.page, 'Pairing').and(context.page.locator('[aria-label="Pairing · Off"], [data-chip="share"][data-full-chat="only_me"]')).waitFor()
      await assertTeamShareSwitch(context, place, false)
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
