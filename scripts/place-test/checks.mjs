// What a person does in a chat, checked in every place. Each check runs in each place in turn, so the app also switches
// between the places all the time. Throw Skip with the reason when a check does not apply.
import assert from 'node:assert/strict'
import { REPLY } from './fake-ai.mjs'

export class Skip extends Error {}

const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))
const seen = (page, id) => page.getByTestId(id).filter({ visible: true }).first()

export async function until(what, find, timeout = 30_000) {
  const end = Date.now() + timeout
  for (;;) {
    const found = await find()
    if (found) return found
    if (Date.now() > end) throw new Error(`${what} (waited ${timeout / 1000}s)`)
    await sleep(500)
  }
}

const sidebarChats = ({ page, projectId }) => page.locator(`[data-testid="sidebar-agent"][data-project-id="${projectId}"]`)
// Until it is renamed, every place's chat has the same name, so its row is found by its id.
const sidebarChat = (context, place) => place.chat === NEW ? sidebarChats(context).and(context.page.locator(`[data-id="${place.row}"]`)).first() : sidebarChats(context).filter({ hasText: place.chat }).first()
const NEW = 'New chat'

/** Opens this place's chat from the left menu. */
export async function openChat(context, place) {
  if (!place.chat) throw new Skip('its first check failed, so it has no chat')
  const row = sidebarChat(context, place)
  if (await row.getAttribute('data-selected', { timeout: 15_000 }) !== 'true') await row.click()
  await seen(context.page, 'breadcrumb-agent').filter({ hasText: place.chat }).waitFor()
}

/** A new chat in this place: New agent opens one on this computer, and its empty chat offers the other places. The machine's folder is picked the first time, then remembered. */
async function newChat(context, place) {
  const { page, places } = context
  // Only a chat on this computer has New agent in its header.
  if (!await seen(page, 'agent-new').isVisible()) {
    if (places[0].chat) await openChat(context, places[0])
    else await sidebarChats(context).first().click()
  }
  const before = await seen(page, 'breadcrumb-agent').getAttribute('data-id')
  await seen(page, 'agent-new').click()
  await newChatOpened(page, before)
  if (place === places[0]) return
  // The chat starts where the project lives; other places show after Change (#7277).
  await seen(page, 'agent-places-change').click()
  const card = seen(page, 'agent-places').locator(`[data-testid="agent-place"][data-id${place.ssh ? `="ssh:${place.connection}"` : '^="online:"'}]`)
  await card.waitFor()
  const local = await seen(page, 'breadcrumb-agent').getAttribute('data-id')
  const localRow = await page.locator('[data-testid="sidebar-agent"][data-selected="true"]').first().getAttribute('data-id')
  await seen(page, 'chat-input-textarea').fill(`Typed before choosing ${place.id}`)
  await card.click()
  if (place.ssh && !place.folderChosen) {
    const spot = seen(page, 'agent-places')
    await spot.getByTestId('new-project-folder').click()
    await spot.getByRole('menuitem', { name: /Choose a folder/ }).click()
    const picker = page.getByRole('dialog', { name: /Choose a folder on/ })
    await picker.getByLabel('Remote folder path').fill(place.folder)
    await picker.getByRole('button', { name: 'Go' }).click()
    await picker.getByText('Reading folders').waitFor({ state: 'detached' })
    await picker.getByRole('button', { name: 'Use this folder' }).click()
    place.folderChosen = true
  }
  // The first online chat also makes the online project, which takes one more click.
  if (await card.getAttribute('data-id') === 'online:new') await seen(page, 'agent-places').getByRole('button', { name: 'Start online' }).click()
  await newChatOpened(page, local)
  await until('The empty chat on this computer stayed', async () => await page.locator(`[data-testid="sidebar-agent"][data-id="${localRow}"]`).count() === 0)
  assert.equal(await page.getByRole('dialog').filter({ visible: true }).count(), 0, 'Choosing a place asks something')
  assert.equal(await seen(page, 'chat-input-textarea').inputValue(), `Typed before choosing ${place.id}`, 'What was typed did not move along')
  await seen(page, 'chat-input-textarea').fill('')
}

async function newChatOpened(page, before) {
  await until('The new chat did not open', async () => {
    const id = await seen(page, 'breadcrumb-agent').getAttribute('data-id', { timeout: 1000 }).catch(() => null)
    return id && id !== before
  })
  await seen(page, 'agent-start-name').waitFor()
}

/** Opens a tab of the code pane: files, terminal or changes. */
async function openPane(page, tab) {
  const button = page.locator(`[data-testid="code-pane-tab"][data-id="${tab}"]`).filter({ visible: true }).first()
  // Switching chats changes the right side by itself, so the menu's Terminal may go away just as it is pressed.
  await until(`The ${tab} tab did not open`, async () => {
    if (await button.isVisible()) return true
    await seen(page, 'context-terminal').click({ timeout: 1000 }).catch(() => {})
    return button.isVisible()
  })
  await button.click()
  await page.locator(`[data-testid="code-pane-tab"][data-id="${tab}"][aria-selected="true"]`).filter({ visible: true }).first().waitFor()
}

const backToMenu = async page => {
  const back = page.getByRole('button', { name: 'Back to the project menu' }).filter({ visible: true }).first()
  if (await back.isVisible()) await back.click()
  await seen(page, 'context-usage').or(seen(page, 'context-terminal')).first().waitFor()
}

const file = (page, name) => page.getByTestId('work-files-panel').filter({ visible: true }).locator(`[data-filepath$="${name}"]`).first()

async function filesAreRight(page, place) {
  await openPane(page, 'files')
  await file(page, `only-on-${place.id}.txt`).waitFor()
  for (const other of place.others) assert.equal(await file(page, `only-on-${other.id}.txt`).count(), 0, `Files lists ${other.label}'s folder`)
}

/** Makes a file on that place's disk, outside the app, and refreshes Files. */
async function newFileShows(page, place, name) {
  place.run(`echo hello > ${place.folder}/${name}`)
  await page.getByRole('button', { name: 'Refresh files' }).filter({ visible: true }).first().click()
  await file(page, name).waitFor()
}

/** Types in Terminal and reads what it did from that place's disk, so the account and folder are the real ones. */
async function terminalIsRight(page, place, proof) {
  await openPane(page, 'terminal')
  const input = page.getByTestId('code-shell-panel').filter({ visible: true }).locator('.xterm-helper-textarea').first()
  await input.waitFor({ state: 'attached' })
  const failure = seen(page, 'code-shell-failure')
  const answer = await until(`Terminal did not run a command in ${place.folder}`, async () => {
    if (await failure.isVisible()) throw new Error(await failure.innerText())
    await input.focus()
    await page.keyboard.type(`(id -un; pwd) > ${proof}\n`)
    await sleep(3000)
    try { return place.run(`cat ${place.folder}/${proof}`).trim() } catch { return '' }
  }, 60_000)
  assert.deepEqual(answer.split('\n'), [place.user, place.folder], 'Terminal runs as another account or in another folder')
}

async function send(page, text) {
  await seen(page, 'chat-input-textarea').fill(text)
  await seen(page, 'composer-send').click()
}

const replies = page => seen(page, 'chat-messages').getByText(REPLY)

export const checks = [
  {
    name: 'A new chat starts in that place',
    async run(context, place) {
      const { page } = context
      await newChat(context, place)
      const pill = page.locator('[data-chat-place]').filter({ visible: true })
      if (place !== context.places[0]) {
        await pill.first().waitFor()
        if (place.ssh) {
          const text = await pill.first().innerText()
          assert.ok(text.includes(place.name) && text.includes('place-folder'), `The header says "${text}"`)
        } else {
          const online = pill.first()
          assert.equal(await online.getAttribute('data-chat-place'), 'online')
          assert.match(await online.getAttribute('aria-label') || '', /^Online 24\/7 · .+ · Runs with your Mac closed$/)
          assert.equal(await online.innerText(), '', 'The online location should take one icon, not a full label')
          await online.hover()
          await page.getByRole('tooltip').filter({ hasText: 'Online 24/7' }).waitFor()
        }
        assert.equal(await page.getByRole('button', { name: /^Continue on this/ }).filter({ visible: true }).count(), 0, 'It offers Continue on this computer')
      } else {
        await sleep(1000)
        assert.equal(await pill.count(), 0, 'A local chat has no place in its header')
      }
      const { conversation_key: key, session_id: session } = await until('The new chat is not in its place\'s list', () => lastChat(context, place))
      place.chat = NEW
      place.row = await page.locator('[data-testid="sidebar-agent"][data-selected="true"]').first().getAttribute('data-id')
      if (place.id === 'online') {
        context.prepareOnline()
        place.session = session // the chat is on the server, so a teammate would read this one
      }
      await context.useTestAI(place, key)
    },
  },
  {
    name: 'Give it a name renames that same chat',
    async run(context, place) {
      const { page } = context
      await openChat(context, place)
      const before = { id: await seen(page, 'breadcrumb-agent').getAttribute('data-id'), count: await sidebarChats(context).count() }
      await seen(page, 'agent-start-name').click()
      const dialog = page.locator('[data-testid="add-agent-dialog"]')
      await dialog.waitFor()
      assert.equal(await dialog.locator('input[name="new-agent-place"]').count(), 0, 'It asks where the chat runs')
      const name = `First name ${place.id}`
      await dialog.getByTestId('add-agent-name-input').fill(name)
      await dialog.getByTestId('add-agent-create').click()
      await seen(page, 'breadcrumb-agent').filter({ hasText: name }).waitFor()
      place.chat = name
      await sidebarChat(context, place).waitFor()
      assert.deepEqual({ id: await seen(page, 'breadcrumb-agent').getAttribute('data-id'), count: await sidebarChats(context).count() }, before, 'A second chat was made')
    },
  },
  {
    name: 'Renaming it in the header lasts',
    async run(context, place) {
      const { page } = context
      await openChat(context, place)
      const name = `Renamed ${place.id}`
      await seen(page, 'breadcrumb-agent').click()
      await seen(page, 'agent-rename-input').fill(name)
      const saved = page.waitForResponse(response => response.request().method() === 'PATCH' && response.url().includes('/chat-history/sessions/'))
      await page.keyboard.press('Enter')
      await saved // the reload below must not cut the save off
      await seen(page, 'breadcrumb-agent').filter({ hasText: name }).waitFor()
      place.chat = name
      await sidebarChat(context, place).waitFor()
      await page.reload()
      await sidebarChat(context, place).waitFor({ timeout: 60_000 })
      await openChat(context, place)
    },
  },
  {
    name: 'Files shows that place\'s folder and a new file in it',
    async run(context, place) {
      const { page } = context
      await openChat(context, place)
      await filesAreRight(page, place)
      await newFileShows(page, place, `made-outside-${place.id}.txt`)
    },
  },
  {
    name: 'Terminal runs as that account, in that folder',
    async run(context, place) {
      await openChat(context, place)
      await terminalIsRight(context.page, place, 'terminal-proof.txt')
    },
  },
  {
    name: 'Files and Terminal are still right after switching chats',
    async run(context, place) {
      const { page } = context
      for (const other of place.others) if (other.chat) await openChat(context, other)
      await sleep(1500)
      await openChat(context, place)
      await filesAreRight(page, place)
      await terminalIsRight(page, place, 'terminal-proof-2.txt')
    },
  },
  {
    name: 'Files and Terminal are still right after a while in the chat',
    async run(context, place) {
      const { page } = context
      await openChat(context, place)
      await openPane(page, 'files')
      // The app reads the list of chats again every 15 seconds; once, that made a machine chat's Files ask this computer.
      await sleep(35_000)
      await newFileShows(page, place, `made-later-${place.id}.txt`)
      await filesAreRight(page, place)
      await terminalIsRight(page, place, 'terminal-proof-3.txt')
    },
  },
  {
    name: 'A message gets a reply',
    async run(context, place) {
      const { page } = context
      await openChat(context, place)
      await send(page, 'Hello there')
      await replies(page).first().waitFor({ timeout: 180_000 })
      place.replied = true
      assert.equal(await page.getByTestId('use-mine-card').filter({ visible: true }).count(), 0, 'A chat whose account works asks for one')
    },
  },
  {
    name: 'A file the agent writes shows in Files by itself',
    async run(context, place) {
      const { page } = context
      if (!place.replied) throw new Skip('it got no reply to the first message')
      await openChat(context, place)
      await openPane(page, 'files')
      const name = `from-agent-${place.id}.txt`
      await send(page, `Please write the file ${place.folder}/${name}`)
      await until('The agent did not write the file', () => { try { return place.run(`cat ${place.folder}/${name}`) } catch { return '' } }, 60_000)
      await file(page, name).waitFor({ timeout: 60_000 })
    },
  },
  {
    name: 'Import and fork list only that place\'s chats',
    async run(context, place) {
      const { page } = context
      const named = place.chat
      await newChat(context, place)
      if (place.id === 'online') {
        assert.equal(await seen(page, 'agent-start-setup').count(), 0, 'An online chat offers to bring in this computer\'s folder')
      } else {
        await seen(page, 'agent-start-setup').click()
        const picker = page.getByTestId('folder-sheet')
        // Chats are the sheet's first row; its chats are under Details (#7280).
        await picker.getByTestId('folder-sheet-row').first().getByRole('button', { name: 'Details' }).click()
        await picker.getByTestId('folder-chat-row').first().waitFor()
        const titles = await picker.getByTestId('folder-chat-row').allInnerTexts()
        await picker.getByRole('button', { name: 'Skip' }).click()
        assert.ok(titles.some(title => title.includes(`Old chat on ${place.id}`)), `Import lists: ${titles.join(' / ')}`)
        for (const other of place.others) assert.ok(!titles.some(title => title.includes(`Old chat on ${other.id}`)), `Import lists ${other.label}'s chat`)
      }
      if (!place.replied) throw new Skip('import is right; fork needs a chat that got a reply')
      await seen(page, 'agent-start-fork').click()
      const dialog = page.locator('[data-testid="add-agent-dialog"]')
      await dialog.getByTestId('fork-agent-option').first().waitFor()
      const forks = await dialog.getByTestId('fork-agent-option').allInnerTexts()
      await dialog.getByRole('button', { name: 'Close' }).click()
      assert.ok(forks.some(text => text.includes(named)), `Fork lists: ${forks.join(' / ')}`)
      for (const other of place.others) if (place !== context.places[0]) assert.ok(!forks.some(text => text.includes(other.chat)), `Fork lists ${other.label}'s chat`)
    },
  },
  {
    name: 'The right menu shows how the machine is doing',
    async run(context, place) {
      const { page } = context
      await openChat(context, place)
      await backToMenu(page)
      const row = seen(page, 'machine-state-section')
      if (!place.ssh) {
        await sleep(2000)
        assert.equal(await row.count(), 0, 'A chat that is not on a machine shows one')
        return
      }
      await row.filter({ hasText: /\d+%/ }).waitFor()
      await row.locator('summary').click()
      const details = seen(page, 'ssh-machine-health-metrics')
      await details.waitFor()
      const text = await details.innerText()
      for (const word of [/CPU|load/i, /memory|RAM/i, /disk/i]) assert.match(text, word)
    },
  },
  {
    name: 'Changes opens without an error',
    async run(context, place) {
      const { page } = context
      await openChat(context, place)
      await openPane(page, 'changes')
      await sleep(5000)
      const alerts = await page.getByRole('alert').filter({ visible: true }).allInnerTexts()
      assert.deepEqual(alerts.filter(Boolean), [], 'Changes shows an error')
    },
  },
]

/** The newest chat this place's own backend lists for the project, once it is saved there. */
async function lastChat(context, place) {
  const [computer] = context.places
  const project = place.ssh
    ? (await computer.api('GET', `/api/crews/${context.projectId}/linked-projects`)).linked_projects?.find(item => item.connection_id === place.connection)?.id
    : place.id === 'online'
      ? (await place.api('GET', `/api/crew-teams/${place.team}/tab`)).online_projects?.[0]?.project_id
      : context.projectId
  if (!project) return undefined
  const rows = await place.api('GET', `/api/agent-profiles/work/side-chats?project_id=${project}`)
  return rows?.find(row => row.conversation_key?.includes(':chat:'))
}
