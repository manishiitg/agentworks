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
  ...place.session ? [['Opening the chat', () => context.ben.api('GET', `/api/sessions/${place.session}/events?since=0`)]] : [],
]

async function refused(what, request, reason) {
  const answer = await request().then(value => ({ value }), error => ({ error }))
  assert.ok(answer.error, `${what} was allowed: ${JSON.stringify(answer.value)?.slice(0, 150)}`)
  assert.match(String(answer.error.message), reason, `${what} was refused for another reason`)
}

// In a project with a Team, the Team box in the chat header holds the chat's sharing: Shared or Private. Where the server
// has company Teams on, the shared choice reads "Shared"; elsewhere it still reads "Team" (#8127). The keys stay team / only_me.
const shareIcon = page => page.getByTestId('team-box').filter({ visible: true }).first()
const choice = (menu, option) => menu.getByRole('radiogroup', { name: 'Who sees this chat' }).getByRole('radio', { name: option === 'team' ? /^(Shared|Team)$/ : 'Private', exact: option !== 'team' })
/** The word the server's screens use for a chat teammates read. */
const shareWord = async context => (await context.anna.api('GET', '/api/company-teams').catch(() => ({})))?.on ? 'Shared' : 'Team'

async function openMenu(context, place) {
  await openChat(context, place)
  await shareIcon(context.page).click()
  const menu = context.page.getByRole('dialog', { name: 'Team', exact: true })
  await menu.waitFor()
  return menu
}

/** Anna chooses how the chat is shared (Private or Team), in the menu of its name. An online agent in a Team project
 * has no choice: it is always Team (#7878). */
async function share(context, place, ...options) {
  const { page } = context
  const menu = await openMenu(context, place)
  if (place.id === 'online') {
    const offersPrivate = await choice(menu, 'only_me').isVisible()
    await page.keyboard.press('Escape')
    assert.ok(!offersPrivate, 'An online agent in a Team project offers Private')
    if (options.some(option => option !== 'team')) throw new Skip('An online agent in a Team project is always Team')
    return
  }
  for (const option of options) {
    const button = choice(menu, option)
    if (await button.getAttribute('aria-checked') === 'true') continue
    const saved = page.waitForResponse(response => response.url().endsWith('/agent-rule'))
    await button.click()
    assert.ok((await saved).ok(), `Choosing "${option}" was not saved`)
  }
  await page.keyboard.press('Escape')
}

// Only this chat has this in it.
const inChat = place => `from-agent-${place.id}.txt`

/** This place's agent in the Team panel of Ben's screen, among Anna's agents. The panel is one list with no tabs (#8102):
 * Catch me up, then people; a person's agents open under their row. */
async function bensPanelRow(page, place) {
  const row = page.locator(`[data-testid="team-agent"][data-id="${place.agentId}"]`).first()
  // People is one list (#7981): a person's row (or the always-on row) opens their agents beneath it.
  const people = page.locator('[data-testid="team-member"]').filter({ visible: true, hasText: place.id === 'online' ? /Always-on agents/ : /Anna/i }).first()
  await row.or(people).first().waitFor()
  if (!await row.isVisible()) await people.click()
  return row
}

/** Ben opens the chat on the website, from Anna's agents in the Team panel, and reads it. */
async function openAsBen({ ben: { page, api }, file, log }, place) {
  let session
  const sessions = request => { session = request.url().match(/\/api\/sessions\/([^/]+)\/events/)?.[1] || session }
  await page.reload()
  const row = await bensPanelRow(page, place)
  page.on('request', sessions)
  try {
    await row.click()
    await page.getByText(inChat(place)).filter({ visible: true }).first().waitFor()
    place.session = session
  } catch (error) {
    const listed = await api('GET', `/api/agent-profiles/work/side-chats?project_id=${place.team}`).catch(failed => failed.message)
    log(`Ben at ${page.url()} is listed: ${JSON.stringify(listed).slice(0, 4000)}`)
    throw error
  } finally {
    page.off('request', sessions)
    await page.screenshot({ path: file(`ben-${place.id}.png`) })
  }
}

/** Ben opens a chat Anna pairs with him in, from the left menu: it can be private, so the Team panel does not list it. */
async function joinAsBen({ ben: { page }, file }, place) {
  await page.reload()
  try {
    await page.locator('[data-testid="sidebar-agent"]').filter({ hasText: place.chat }).filter({ hasText: 'Join' }).first().click()
    await page.getByText(inChat(place)).filter({ visible: true }).first().waitFor()
  } finally {
    await page.screenshot({ path: file(`ben-joins-${place.id}.png`) })
  }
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

/** Anna stops pairing, in the chat's Team box. */
async function stopPairing(context, place) {
  const menu = await openMenu(context, place)
  await menu.getByRole('button', { name: 'Stop pairing' }).click()
  await menu.waitFor({ state: 'detached' })
  await refused('Writing in it', () => context.ben.api('POST', `/api/crew-teams/${place.team}/pair-send`, { agent_id: place.agentId, message: 'Still here?' }), /pair_ended/)
}

const needsAddress = place => { if (!place.address) throw new Skip('Ben never got to see this agent') }

export const sharing = [
  {
    name: 'The share icon is next to its name',
    async run(context, place) {
      await openChat(context, place)
      await shareIcon(context.page).waitFor()
    },
  },
  {
    // A chat a person starts in a Team project starts Shared (owner, 10 Dec), and the choice reads Shared / Private (#8127).
    name: 'A new chat in a Team project starts Shared',
    async run(context, place) {
      const mine = await until('Anna\'s Team page does not list this agent', async () => (await team(context.anna, place)).agents.find(row => row.mine && row.name.startsWith(place.chat)), 60_000)
      assert.ok(mine.in_team, 'A new chat in a Team project starts Private')
      if (place.id === 'online') return // An online agent has no switch: its project decides (#7878).
      const word = await shareWord(context)
      const menu = await openMenu(context, place)
      const shared = choice(menu, 'team')
      assert.equal((await shared.innerText()).trim(), word, `The shared choice does not read "${word}"`)
      assert.equal(await shared.getAttribute('aria-checked'), 'true', `A new chat is not ${word}`)
      await context.page.keyboard.press('Escape')
    },
  },
  {
    name: 'Team: a teammate sees it and can read it',
    async run(context, place) {
      // An agent says what it is for before it is shared; its own chat does that for a person.
      const mine = await until('Anna\'s Team page does not list this agent', async () => (await team(context.anna, place)).agents.find(row => row.mine && row.name.startsWith(place.chat)), 60_000)
      await context.anna.api('POST', `/api/crew-teams/${place.team}/agent-rule`, { agent_key: mine.key, purpose: 'Helps with the test project.', when_others_ask: 'Anything it can do.' })
      place.agentId = mine.id
      await share(context, place, 'team')
      const row = await until('Ben does not see the shared agent', () => bensRow(context, place), 60_000)
      place.address = row.address
      await openAsBen(context, place)
      await context.ben.api('GET', `/api/sessions/${place.session}/events?since=0`)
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
    name: 'A teammate forks it in their own app, except an online one',
    async run(context, place) {
      needsAddress(place)
      const { app: page } = context.ben
      if (!page) throw new Skip('Ben\'s app did not join the Team')
      const row = await bensPanelRow(page, place)
      await row.click()
      await page.getByText(inChat(place)).filter({ visible: true }).first().waitFor()
      const fork = page.getByTestId('team-fork-to-mac').filter({ visible: true }).first()
      if (place.id === 'online') return assert.ok(!await fork.isVisible(), 'It offers to fork an online agent')
      await fork.click()
      const dialog = page.getByRole('dialog', { name: /^Fork / })
      await dialog.getByRole('button', { name: 'Fork to my Mac' }).click()
      await dialog.getByText(/^Copied from the version saved/).or(dialog.getByRole('alert')).first().waitFor({ timeout: 120_000 })
      const problem = dialog.getByRole('alert')
      if (await problem.isVisible()) throw new Error(`The copy failed: ${await problem.innerText()}`)
      await dialog.getByRole('button', { name: 'Done' }).click()
      await page.locator('[data-testid="sidebar-agent"]').filter({ hasText: place.chat }).first().click()
      await page.getByTestId('chat-input-textarea').filter({ visible: true }).first().waitFor() // it is his own chat now
      const copied = page.getByTestId('chat-messages').filter({ visible: true }).first()
      await copied.getByText(inChat(place)).first().waitFor()
      // "Hello there" and the file each got a reply, with the same words.
      await until('The copy lacks a reply', async () => await copied.getByText(REPLY).count() >= 2)
      await page.screenshot({ path: context.file(`bens-app-fork-${place.id}.png`) })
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
    // A Team agent takes every teammate's messages with no Pair to ask for (#7998); Pairing stays for Private chats (below).
    name: 'Team: a teammate types in it directly, with no Pair to ask for',
    async run(context, place) {
      needsAddress(place)
      await openAsBen(context, place)
      await writeAsBen(context, place, `Hello from Ben in ${place.id}`)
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
      const copies = page.locator('[data-testid="sidebar-agent"]').filter({ hasText: place.chat })
      const before = await copies.count()
      const menu = await openMenu(context, place)
      await menu.getByRole('button', { name: /^Fork this chat to a teammate/ }).click()
      const dialog = context.page.getByRole('dialog', { name: /^Fork .* to a teammate$/ })
      await dialog.waitFor()
      for (const old of ['combobox', 'checkbox', 'textbox']) assert.equal(await dialog.getByRole(old).count(), 0, `The fork dialog still has a ${old}`)
      await dialog.getByRole('button', { name: /^ben/i }).click()
      await context.page.getByRole('dialog', { name: 'Fork sent' }).waitFor({ timeout: 60_000 })
      await context.page.getByRole('dialog', { name: 'Fork sent' }).getByRole('button', { name: 'Done' }).click()
      const row = (await team(context.anna, place)).agents.find(item => item.id === place.agentId)
      assert.ok(!row?.pair?.active, 'Forking started a Pair')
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
    name: 'Private: a teammate does not see it, and is refused',
    async run(context, place) {
      needsAddress(place)
      await share(context, place, 'only_me')
      await until('Ben still sees the agent', async () => !await bensRow(context, place))
      await allRefused(context, place)
    },
  },
  {
    name: 'Private: Anna can still pair with a teammate in it',
    async run(context, place) {
      needsAddress(place)
      if (place.id === 'online') throw new Skip('An online agent in a Team project is always Team')
      // Anna invites Ben to pair, in the chat's Team box.
      const menu = await openMenu(context, place)
      await menu.getByRole('button', { name: 'Invite', exact: true }).click()
      await menu.getByRole('button', { name: /^ben$/i }).click()
      await menu.getByRole('group', { name: 'Chat permission' }).getByRole('button', { name: 'Pair', exact: true }).click()
      await menu.getByRole('button', { name: 'Send invite' }).click()
      await menu.waitFor({ state: 'detached' })
      await joinAsBen(context, place)
      await writeAsBen(context, place, `Hello, pairing in private in ${place.id}`)
      await stopPairing(context, place)
      await until('Ben still sees the agent', async () => !await bensRow(context, place))
      await allRefused(context, place)
    },
  },
  {
    name: 'The sharing menu shows what was chosen',
    async run(context, place) {
      needsAddress(place)
      if (place.id === 'online') throw new Skip('An online agent in a Team project is always Team')
      const menu = await openMenu(context, place)
      await choice(menu, 'only_me').and(context.page.locator('[aria-checked="true"]')).waitFor()
      await context.page.keyboard.press('Escape')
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
