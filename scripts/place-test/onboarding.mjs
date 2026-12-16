// #8602 new-member onboarding regression test: an existing standalone online project shared to an isolated member
// ("cara", separate from Anna & Ben's Mac-copy Place test Team). Cara signs into a fresh desktop profile with zero
// local projects, zero personal chats and zero prior settings; without opening All projects, pinning, calling API
// joins or starting a new chat, she must find the shared online project directly in the sidebar, open the existing
// Can type paired agent, see its non-empty history and the right panel, and receive her first reply.
import assert from 'node:assert/strict'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { until } from './checks.mjs'
import { REPLY } from './fake-ai.mjs'

const ONBOARDING_PROJECT = 'Onboarding online'
const ONBOARDING_TAB = 'onboarding-agent'
const HISTORY_PROMPT = 'Onboarding history marker from Anna'
const FIRST_MEMBER_MESSAGE = 'Hello from new member Cara in onboarding'

/** Runs the isolated new-member online project onboarding checks in a fresh desktop profile. */
export async function runNewMemberOnboarding({
  company, online, modelId, launch, browserFor, signIn, approveIn, requester, record, log, file, firstLine,
}) {
  const carasData = fs.mkdtempSync(path.join(os.tmpdir(), 'place-test-cara-'))
  let carasApp
  let carasPage
  let caraBrowser

  const shotCara = async name => {
    await carasPage?.screenshot({ path: file(`${name}.png`) }).catch(() => {})
  }

  try {
    // 1. Prepare an isolated standalone online project owned by Anna, shared to isolated member Cara (crewRoleUser),
    // with an existing Can type paired agent and non-empty history. Cara is never added to Place test.
    caraBrowser = await browserFor('cara')
    await caraBrowser.goto(company.server)
    await signIn(caraBrowser)
    await caraBrowser.waitForFunction(() => localStorage.getItem('auth_token'))
    const caraServerApi = requester(() => caraBrowser)

    const directory = await online.api('GET', '/api/users/directory')
    const caraUser = (directory?.users || []).find(u => String(u.username || '').toLowerCase() === 'cara')
    assert.ok(caraUser?.id, 'Isolated test user cara missing from server directory')

    const created = await online.api('POST', '/api/agent-profiles/work/projects', {
      name: ONBOARDING_PROJECT,
      purpose: 'Isolated online project for new-member onboarding regression (#8602).',
      llm_config: {
        schema_version: 2,
        mode: 'explicit',
        builder_llm: { provider: 'pi-cli', connection_id: online.account, model_id: modelId },
      },
    })
    assert.ok(created?.id, 'Failed to create isolated standalone online project')
    const projectId = created.id

    // Add Cara directly as a Member (crewRoleUser, never co-owner).
    const added = await online.api('POST', `/api/crew-teams/${projectId}/people`, {
      person: caraUser.id,
      level: 'works',
      confirm: true,
    })
    assert.equal(added?.changed, true, 'Failed to add Cara as Member of isolated online project')
    const caraRow = (added?.view?.people || []).find(p => p.user_id === caraUser.id)
    assert.equal(caraRow?.role, 'member', `Expected Cara to be a member, got ${caraRow?.role || 'missing'}`)

    const caraSync = await caraServerApi('GET', `/api/crew-sync/${projectId}`)
    assert.equal(caraSync?.role, 'user', `Expected crew-sync role=user for Cara, got ${caraSync?.role || 'missing'}`)
    assert.equal(caraSync?.project_user, true, 'Expected project_user=true for Cara')

    // Create Anna's chat with real non-empty history and pair it Whole Team · Can type.
    const conversationKey = `${projectId}:chat:${ONBOARDING_TAB}`
    await online.api('POST', '/api/agent-profiles/work/query', {
      conversation_key: conversationKey,
      message: HISTORY_PROMPT,
      engine: 'pi-cli',
      model_id: modelId,
      connection_id: online.account,
    })
    const annaChat = await until('Anna\'s onboarding chat did not finish its initial turn', async () => {
      const listed = await online.api('GET', `/api/agent-profiles/work/side-chats?project_id=${projectId}`)
      const row = (Array.isArray(listed) ? listed : []).find(item => item.conversation_key === conversationKey)
      if (!row?.session_id) return undefined
      const events = await online.api('GET', `/api/sessions/${encodeURIComponent(row.session_id)}/events?since=0`).catch(() => null)
      const serialized = JSON.stringify(events || {})
      return serialized.includes(HISTORY_PROMPT) && serialized.includes(REPLY) ? row : undefined
    }, 120_000)
    await online.api('POST', '/api/agent-profiles/work/chat-models', {
      project_id: projectId,
      conversation_key: conversationKey,
      engine: 'pi-cli',
      model_id: modelId,
      connection_id: online.account,
    })

    const annaTab = await until('Anna\'s onboarding agent missing from online project tab', async () => {
      const tab = await online.api('GET', `/api/crew-teams/${projectId}/tab`)
      return (tab?.agents || []).find(a => a.mine && (a.watch_key === conversationKey || a.tab === ONBOARDING_TAB))
    }, 60_000)

    const paired = await online.api('POST', `/api/crew-teams/${projectId}/agent-rule`, {
      agent_key: annaTab.id,
      pair: 'whole_team',
      pair_access: { default: 'type' },
      purpose: 'Shared onboarding agent.',
    })
    assert.equal(paired?.pair, 'whole_team', 'Onboarding agent did not save pair=whole_team')
    // pairAccessForSave normalizes default='type' with no exceptions to omitted pair_access (Can type).
    assert.equal(paired?.pair_access?.default ?? 'type', 'type', 'Onboarding agent did not save Can type default')
    assert.notEqual(paired?.pair_access?.people?.[caraUser.id], 'view', 'Cara was unexpectedly marked view_only')

    // Confirm Cara sees the paired project agent and starts with zero personal chats.
    const projectAgents = await until('Cara cannot see the paired online project agent', async () => {
      const listed = await caraServerApi('GET', `/api/crew-teams/${projectId}/project-agents`).catch(() => null)
      return listed?.agents?.[ONBOARDING_TAB] ? listed : undefined
    }, 60_000)
    const initialSideChats = await caraServerApi('GET', `/api/agent-profiles/work/side-chats?project_id=${projectId}`)
    assert.equal(Array.isArray(initialSideChats) ? initialSideChats.length : -1, 0, 'Cara should start with zero personal chats')
    log(`[onboarding] ready project=${projectId} session=${annaChat.session_id} agent=${projectAgents.agents[ONBOARDING_TAB]}`)

    // 2. Launch Cara's fresh desktop profile (zero local projects, zero personal chats, zero prior settings)
    // and perform normal browser sign-in only — no addAccount, no All projects, no pins, no API join, no new chat.
    const home = path.join(carasData, 'home')
    fs.mkdirSync(home)
    ;[carasApp, carasPage] = await launch('caras-app', carasData, { HOME: home })
    await carasPage.getByLabel('Server address').fill(company.server)
    await approveIn(carasApp, caraBrowser, () => carasPage.getByRole('button', { name: 'Sign in with browser' }).click(), true)
    await caraBrowser.goto(company.server) // approveIn leaves caraBrowser on the temporary loopback callback origin
    await carasPage.getByText('Server connected', { exact: true }).waitFor()
    await carasPage.getByRole('button', { name: 'Continue to Home' }).click()
    const carasLocalApi = requester(() => carasPage)

    // Check A: Shared online project appears directly on first sign-in without All projects, pins, API joins or new chat.
    const checkProject = 'New member first sign-in: shared online project appears without All projects, pins, API joins or new chat'
    let projectOpened = false
    try {
      const starterProjects = carasPage.locator('section[aria-label="Projects"]')
      const projectRow = starterProjects.locator(`[data-testid="sidebar-project"][data-id="${projectId}"]`).filter({ visible: true }).first()
      await projectRow.waitFor({ timeout: 60_000 })
      assert.equal(await carasPage.locator('section[aria-label="Pinned projects"]').count(), 0, 'Fresh desktop profile should not rely on pinned projects')
      const localProjects = await carasLocalApi('GET', '/api/agent-profiles/work/projects').catch(() => [])
      const localList = Array.isArray(localProjects) ? localProjects : (localProjects?.projects || [])
      assert.equal(localList.length, 0, `Fresh desktop profile should have zero local projects, got ${localList.length}`)
      const serverSideChats = await caraServerApi('GET', `/api/agent-profiles/work/side-chats?project_id=${projectId}`)
      assert.equal(Array.isArray(serverSideChats) ? serverSideChats.length : -1, 0, 'Cara should have zero personal chats before opening the project')
      await shotCara('onboarding-cara-home')
      await projectRow.click()
      projectOpened = true
      record('Online', checkProject, 'pass')
    } catch (error) {
      await shotCara('FAILED-onboarding-project')
      log(String(error?.stack || error).slice(0, 1500))
      record('Online', checkProject, 'fail', firstLine(error))
    }

    // Check B: Open existing Can type paired agent with zero personal chats, see history & right panel, receive first reply.
    const checkPaired = 'New member first sign-in: opens existing Can type paired agent with history, right panel and receives first reply'
    if (projectOpened) {
      try {
        const agentRow = carasPage.locator(`[data-testid="sidebar-agent"][data-id="${ONBOARDING_TAB}"]`).filter({ visible: true }).first()
        await agentRow.waitFor({ timeout: 60_000 })
        await agentRow.click()

        // Existing non-empty history is rendered while Cara still has zero personal chats.
        const transcript = carasPage.getByTestId('chat-messages').filter({ visible: true }).first()
        await until('Cara did not see existing paired agent history', async () => {
          const text = await transcript.innerText().catch(() => '')
          return text.includes(HISTORY_PROMPT) && text.includes(REPLY)
        }, 60_000)
        const chatsAfterOpen = await caraServerApi('GET', `/api/agent-profiles/work/side-chats?project_id=${projectId}`)
        assert.equal(Array.isArray(chatsAfterOpen) ? chatsAfterOpen.length : -1, 0, 'Opening the paired agent created a personal chat')

        // Right panel is available and shows the Team panel without widening builder-only setup controls.
        await until('Right panel is not open on first paired chat', async () =>
          await carasPage.evaluate(() => document.documentElement.dataset.rightPanelOpen === 'true'),
        30_000)
        await carasPage.getByTestId('team-panel').filter({ visible: true }).first().waitFor({ timeout: 30_000 })
        assert.equal(await carasPage.getByTestId('context-terminal').filter({ visible: true }).count(), 0, 'Member right panel exposed builder terminal control')
        assert.equal(await carasPage.getByRole('button', { name: 'Initialize Git' }).filter({ visible: true }).count(), 0, 'Member right panel exposed builder Git setup')
        await shotCara('onboarding-cara-paired')

        // Send Cara's first message in the Can type paired agent and receive the first reply cleanly.
        const box = carasPage.getByRole('textbox', { name: /^Message in/ }).filter({ visible: true }).first()
        await box.waitFor({ timeout: 60_000 })
        await box.fill(FIRST_MEMBER_MESSAGE)
        await box.press('Enter')
        await until('Cara did not receive first reply in Can type paired agent', async () => {
          const alert = carasPage.getByRole('alert').filter({ visible: true }).first()
          if (await alert.isVisible().catch(() => false)) {
            throw new Error(`Paired send failed with alert: ${await alert.innerText().catch(() => 'alert visible')}`)
          }
          const text = await transcript.innerText().catch(() => '')
          const sentAt = text.lastIndexOf(FIRST_MEMBER_MESSAGE)
          return sentAt !== -1 && text.slice(sentAt + FIRST_MEMBER_MESSAGE.length).includes(REPLY)
        }, 120_000)

        // Confirm the server persisted both Cara's message and the assistant reply on the paired agent's session.
        const persisted = await online.api('GET', `/api/sessions/${encodeURIComponent(annaChat.session_id)}/events?since=0`)
        const serialized = JSON.stringify(persisted || {})
        const sentIdx = serialized.lastIndexOf(FIRST_MEMBER_MESSAGE)
        assert.ok(sentIdx !== -1, 'Cara\'s message was not persisted on the server paired agent')
        assert.ok(serialized.slice(sentIdx + FIRST_MEMBER_MESSAGE.length).includes(REPLY), 'Assistant reply was not persisted after Cara\'s message')
        await shotCara('onboarding-cara-reply')
        record('Online', checkPaired, 'pass')
      } catch (error) {
        await shotCara('FAILED-onboarding-paired')
        log(String(error?.stack || error).slice(0, 1500))
        record('Online', checkPaired, 'fail', firstLine(error))
      }
    }
  } catch (error) {
    await shotCara('FAILED-onboarding-setup')
    log(String(error?.stack || error).slice(0, 1500))
    record('Online', 'New member first sign-in: isolated online project onboarding setup', 'fail', firstLine(error))
  }

  return { carasApp, carasData }
}
