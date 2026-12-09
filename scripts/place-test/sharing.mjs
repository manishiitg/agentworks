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

const shareIcon = page => page.locator('[data-agent-header] button[title$="click to edit"]').filter({ visible: true }).first()
const choice = (menu, option) => menu.locator(`[data-testid="agent-sharing-option"][data-id="${option}"]`)

async function openMenu(context, place) {
  await openChat(context, place)
  await shareIcon(context.page).click()
  const menu = context.page.getByRole('dialog', { name: /^Sharing for/ })
  await menu.waitFor()
  return menu
}

/** Anna chooses how the chat is shared, in the menu of the icon next to its name. */
async function share(context, place, ...options) {
  const { page } = context
  const menu = await openMenu(context, place)
  for (const option of options) {
    const button = choice(menu, option)
    if (await button.getAttribute('data-selected') === 'true') continue
    const saved = page.waitForResponse(response => response.url().endsWith('/agent-rule'))
    await button.click()
    assert.ok((await saved).ok(), `Choosing "${option}" was not saved`)
  }
  await page.keyboard.press('Escape')
}

// Only this chat has this in it.
const inChat = place => `from-agent-${place.id}.txt`

/** Ben opens the chat on the website, from Anna's agents in the Team panel, and reads it. */
async function openAsBen({ ben: { page, api }, file, log }, place) {
  const row = page.locator(`[data-testid="team-agent"][data-id="${place.agentId}"]`).first()
  let session
  const sessions = request => { session = request.url().match(/\/api\/sessions\/([^/]+)\/events/)?.[1] || session }
  await page.reload()
  const people = page.getByRole('button', { name: place.id === 'online' ? /^Show always-on agents in/ : /^Show Anna's agents/i }).first()
  await row.or(people).first().waitFor()
  if (!await row.isVisible()) await people.click()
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
    name: 'Whole chat: a teammate sees it and can read it',
    async run(context, place) {
      // An agent says what it is for before it is shared; its own chat does that for a person.
      const mine = await until('Anna\'s Team page does not list this agent', async () => (await team(context.anna, place)).agents.find(row => row.mine && row.name.startsWith(place.chat)), 60_000)
      await context.anna.api('POST', `/api/crew-teams/${place.team}/agent-rule`, { agent_key: mine.key, purpose: 'Helps with the test project.', when_others_ask: 'Anything it can do.' })
      place.agentId = mine.id
      await share(context, place, 'team', 'whole')
      const row = await until('Ben does not see the shared agent', () => bensRow(context, place), 60_000)
      place.address = row.address
      await openAsBen(context, place)
      await context.ben.api('GET', `/api/sessions/${place.session}/events?since=0`)
    },
  },
  {
    name: 'Whole chat: a teammate\'s agent can read it',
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
    name: 'A teammate\'s question to it gets a reply',
    async run(context, place) {
      needsAddress(place)
      const { inbox_id: inbox } = await ask(context, place, `Hello from Ben to ${place.id}`)
      assert.ok(inbox, 'The question got no receipt')
      await until('No reply to Ben\'s question', async () => JSON.stringify((await messages(context, { action: 'read', inbox_id: inbox, after: 0, limit: 30 })).messages || []).includes(REPLY), 180_000)
    },
  },
  {
    name: 'Summaries only: a teammate sees it, but cannot read it',
    async run(context, place) {
      needsAddress(place)
      await share(context, place, 'summaries')
      assert.ok(await bensRow(context, place), 'Ben does not see the agent')
      for (const [what, request] of ways(context, place)) await refused(what, request, /summaries only|summaries_only/)
    },
  },
  {
    name: 'Only me: a teammate does not see it, and is refused',
    async run(context, place) {
      needsAddress(place)
      await share(context, place, 'only_me')
      await until('Ben still sees the agent', async () => !await bensRow(context, place))
      for (const [what, request] of ways(context, place)) await refused(what, request, /: 40[0-9] /)
      await refused('Asking it', () => ask(context, place, 'Are you there?'), /: 40[0-9] /)
    },
  },
  {
    name: 'The sharing menu shows what was chosen',
    async run(context, place) {
      needsAddress(place)
      const menu = await openMenu(context, place)
      await choice(menu, 'only_me').and(context.page.locator('[data-selected="true"]')).waitFor()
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
