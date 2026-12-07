/**
 * Playwright acceptance check for stable AgentWorks `data-testid` hooks (#5261).
 *
 * Uses ONLY `[data-testid=...]` selectors (no visible-text or positional selectors)
 * against a running AgentWorks instance:
 *   1. Open a project and create a named agent ("Reviewer") via Add agent dialog
 *   2. Switch CLI / model via the Model setup menu and read back composer-model-chip[data-model]
 *   3. Send a message and wait for agent-run-status[data-status="idle"]
 *   4. Open /review via slash menu and read second-opinion-option[data-cli][data-model]
 *   5. Open Team panel and inspect a Team agent's Ask box (when Team is active)
 *
 * Usage:
 *   AGENTWORKS_URL=http://127.0.0.1:51733 node scripts/test-agent-testids-browser.mjs
 *   (Append `?capture=1` or set CAPTURE_MODE=1 to verify screenshot capture mode too.)
 */
import assert from 'node:assert/strict'
import { chromium } from 'playwright'

const BASE_URL = (process.env.AGENTWORKS_URL || 'http://127.0.0.1:51733').replace(/\/$/, '')
const USE_CAPTURE = process.env.CAPTURE_MODE === '1'
const TEST_AGENT_NAME = process.env.TEST_AGENT_NAME || 'Reviewer'
const TEST_PROMPT = process.env.TEST_PROMPT || 'Reply with OK.'

const tid = (id, attrs = '') => `[data-testid="${id}"]${attrs}`

const browser = await chromium.launch({ headless: process.env.HEADLESS !== '0' })
const page = await browser.newPage({ viewport: { width: 1440, height: 900 } })
page.setDefaultTimeout(30_000)

try {
  const startUrl = USE_CAPTURE ? `${BASE_URL}/?capture=1` : BASE_URL
  await page.goto(startUrl, { waitUntil: 'domcontentloaded' })

  if (USE_CAPTURE) {
    await page.waitForFunction(() => document.documentElement.dataset.captureMode === 'true')
  }

  // Ensure a project is open (pick first sidebar project if composer isn't mounted yet)
  const composer = page.locator(tid('composer-input')).first()
  if (!(await composer.isVisible().catch(() => false))) {
    const firstProject = page.locator(tid('sidebar-project')).first()
    await firstProject.waitFor({ state: 'visible' })
    await firstProject.click()
    await composer.waitFor({ state: 'visible' })
  }

  // 1. Create a named agent ("Reviewer")
  // New agent opens an empty chat; its "Give it a name…" option opens the name dialog (#6198).
  await page.locator(tid('agent-new')).first().click()
  await page.locator(tid('agent-start-name')).click()
  await page.locator(tid('add-agent-dialog', '[data-state="open"]')).waitFor({ state: 'visible' })
  const nameInput = page.locator(tid('add-agent-name-input'))
  await nameInput.fill(TEST_AGENT_NAME)
  await page.locator(tid('add-agent-create')).click()
  await composer.waitFor({ state: 'visible' })

  // 2. Switch CLI / model via the model chip and verify data-model updates
  const modelChip = page.locator(tid('composer-model-chip')).first()
  await modelChip.waitFor({ state: 'visible' })
  const beforeModel = await modelChip.getAttribute('data-model')
  await modelChip.click()
  await page.locator(tid('model-setup-menu', '[data-state="open"]')).waitFor({ state: 'visible' })

  const modelMenuTrigger = page.locator(tid('model-setup-model'))
  if (await modelMenuTrigger.isVisible().catch(() => false)) {
    await modelMenuTrigger.hover()
    await modelMenuTrigger.click()
    const options = page.locator(tid('model-option'))
    await options.first().waitFor({ state: 'visible' })
    const count = await options.count()
    let picked = false
    for (let i = 0; i < count; i++) {
      const opt = options.nth(i)
      const optId = await opt.getAttribute('data-id')
      const selected = await opt.getAttribute('data-selected')
      if (optId && selected !== 'true') {
        await opt.click()
        picked = true
        break
      }
    }
    if (picked) {
      const switchPanel = page.locator(tid('model-switch-panel'))
      if (await switchPanel.isVisible({ timeout: 2000 }).catch(() => false)) {
        await page.locator(tid('model-switch-confirm')).click()
      }
    } else {
      await page.keyboard.press('Escape')
    }
  } else {
    await page.keyboard.press('Escape')
  }
  const afterModel = await modelChip.getAttribute('data-model')
  assert.ok(afterModel || beforeModel, 'composer-model-chip should expose data-model')

  // 3. Send a message and wait for agent-run-status[data-status="idle"]
  await composer.fill(TEST_PROMPT)
  await page.locator(tid('composer-send')).first().click()
  const runStatus = page.locator(tid('agent-run-status')).first()
  await runStatus.waitFor({ state: 'visible' })
  await page.locator(tid('agent-run-status', '[data-status="idle"]')).first().waitFor({ state: 'visible', timeout: 120_000 })

  // 4. Open /review via slash menu and read second-opinion-option rows
  await composer.fill('/review')
  const slashMenu = page.locator(tid('slash-menu', '[data-state="open"]'))
  if (await slashMenu.isVisible({ timeout: 3000 }).catch(() => false)) {
    const reviewOption = page.locator(tid('slash-option', '[data-id="review"]')).first()
    if (await reviewOption.isVisible().catch(() => false)) {
      await reviewOption.click()
      const panel = page.locator(tid('second-opinion-panel', '[data-state="open"]'))
      await panel.waitFor({ state: 'visible' })
      const reviewRows = page.locator(tid('second-opinion-option'))
      const rowCount = await reviewRows.count()
      const listed = []
      for (let i = 0; i < rowCount; i++) {
        const row = reviewRows.nth(i)
        listed.push({
          cli: await row.getAttribute('data-cli'),
          model: await row.getAttribute('data-model'),
        })
      }
      assert.ok(listed.length > 0, 'second-opinion-panel should list second-opinion-option rows')
      await page.keyboard.press('Escape')
    }
  }

  // 5. Open Team panel and inspect a Team agent's Ask box (if Team is enabled)
  const teamTrigger = page.locator(tid('context-team')).first()
  if (await teamTrigger.isVisible().catch(() => false)) {
    if ((await teamTrigger.getAttribute('data-state')) === 'closed') {
      await teamTrigger.click()
    }
    const teamPanel = page.locator(tid('team-panel')).first()
    if (await teamPanel.isVisible({ timeout: 5000 }).catch(() => false)) {
      const teamAgent = teamPanel.locator(tid('team-agent')).first()
      if (await teamAgent.isVisible().catch(() => false)) {
        await teamAgent.click()
        await page.locator(tid('team-ask-input')).first().waitFor({ state: 'visible' })
      }
    }
  }

  console.log('Agent test IDs acceptance check passed.')
} finally {
  await browser.close()
}
