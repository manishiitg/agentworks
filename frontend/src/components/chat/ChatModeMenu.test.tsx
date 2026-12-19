// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, it, vi } from 'vitest'
import { ChatModeMenu, composerKeyHint, messageLimitKey, openChatModeMenuEvent, openCrewMacFoldersEvent, openMessageLimitEvent } from './ChatModeMenu'
import { DeveloperModeContext } from '../../products/work/useDeveloperTools'
import { changeChatContext } from '../../products/work/ChatContextItems'
import { workFolderApi } from '../../services/api'
import type { ChatContextView } from '../../services/api-types'

let view: ChatContextView | null = null
vi.mock('../../products/work/useChatContextView', () => ({ useChatContextView: () => view }))
vi.mock('../../products/work/ChatContextItems', () => ({ changeChatContext: vi.fn(async () => null), menuLabelClass: '', menuRowClass: '' }))
vi.mock('../../services/api', async importOriginal => {
  const actual = await importOriginal<typeof import('../../services/api')>()
  return {
    ...actual,
    default: { ...actual.default, get: vi.fn(async () => ({ data: { available: true, home: '/Users/me' } })) },
    workFolderApi: { listWorkFolders: vi.fn(async () => ({ folders: [{ id: '1', alias: 'Downloads', path: '/Users/me/Downloads', access: 'read_write' }] })), addWorkFolder: vi.fn(async () => ({ folder: {} })) },
  }
})
vi.mock('../../stores/useWorkflowStore', () => ({ useWorkflowStore: { getState: () => ({ openWorkspaceView: vi.fn() }) } }))
Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

const codexView = (mode: 'project' | 'auto_review', effective = mode): ChatContextView => ({
  session_id: 's1', can_compact: false, can_new_chat: true,
  access: { mode, effective, options: [
    { mode: 'project', available: true },
    { mode: 'auto_review', available: false, why: 'This coding app has no reviewer that works here yet.' },
  ] },
})

let root: ReturnType<typeof createRoot> | undefined
afterEach(async () => { await act(async () => root?.unmount()); document.body.innerHTML = ''; vi.mocked(changeChatContext).mockClear() })

async function openMenu(element: React.ReactElement) {
  const host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => root!.render(element))
  const trigger = host.querySelector('[data-testid="composer-mode-chip"]') as HTMLElement
  await act(async () => { trigger.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })) })
  return trigger
}

async function openRepliesTab() {
  const tab = document.querySelector('[data-testid="chat-mode-tab-replies"]') as HTMLElement
  expect(tab).not.toBeNull()
  await act(async () => { tab.click() })
}

// #3885, split 26 Nov, two-tab redesign #5766, #7526: offers Auto / Auto-review / Plan in This chat;
// local macOS hides the redundant Can reach / Change / Give access to your whole Mac footer.
it('offers the chat modes, keeps Auto-review off for an app without a reviewer and hides Mac folder reach on macOS', async () => {
  const prevElectron = window.electronAPI
  window.electronAPI = { ...(prevElectron || {}), platform: 'darwin' } as Window['electronAPI']
  vi.mocked(workFolderApi.listWorkFolders).mockClear()
  view = codexView('project')
  try {
    const trigger = await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
    expect(trigger.textContent).toContain('Auto')
    expect(document.querySelector('[data-testid="chat-mode-full_access"]')).toBeNull()
    const auto = document.querySelector('[data-testid="chat-mode-auto_review"]') as HTMLElement
    expect(auto.getAttribute('data-disabled')).not.toBeNull()
    expect(auto.textContent).toContain('no reviewer')
    expect(document.querySelector('[data-testid="chat-mode-plan"]')).toBeNull()
    await act(async () => { await Promise.resolve() })
    expect(document.querySelector('[data-testid="chat-mode-reach"]')).toBeNull()
    expect(document.querySelector('[data-testid="chat-mode-manage-folders"]')).toBeNull()
    expect(document.querySelector('[data-testid="chat-mode-whole-mac"]')).toBeNull()
    expect(workFolderApi.listWorkFolders).not.toHaveBeenCalled()
  } finally {
    window.electronAPI = prevElectron
  }
})

it('says when a saved mode runs as This project, and picking Plan only turns Plan on', async () => {
  view = codexView('auto_review', 'project')
  const toggle = vi.fn()
  await openMenu(<ChatModeMenu sessionId="s1" plan={{ on: false }} onPlanToggle={toggle} />)
  expect(document.querySelector('[data-testid="chat-mode-fallback"]')).not.toBeNull()
  await act(async () => { (document.querySelector('[data-testid="chat-mode-plan"]') as HTMLElement).click() })
  expect(toggle).toHaveBeenCalledTimes(1)
  expect(changeChatContext).not.toHaveBeenCalled()
})

// #3946 & #7526: on local Linux (where Landlock enforces attached folders), Can reach / Change / whole-computer stay available.
it('shows project access, Manage folders, and whole-computer grant on local Linux', async () => {
  const prevElectron = window.electronAPI
  window.electronAPI = { ...(prevElectron || {}), platform: 'linux' } as Window['electronAPI']
  view = codexView('project')
  const seen: unknown[] = []
  const listen = (event: Event) => seen.push((event as CustomEvent).detail)
  window.addEventListener(openCrewMacFoldersEvent, listen)
  try {
    await openMenu(<ChatModeMenu sessionId="s1" projectId="p1" onPlanToggle={() => {}} />)
    await act(async () => { await Promise.resolve() })
    expect(document.querySelector('[data-testid="chat-mode-reach"]')?.textContent).toContain('Can reach: this project · Downloads')
    expect(document.querySelector('[data-testid="chat-mode-manage-folders"]')?.textContent).toContain('Change')
    await act(async () => { (document.querySelector('[data-testid="chat-mode-whole-mac"]') as HTMLElement).click() })
    expect(workFolderApi.addWorkFolder).toHaveBeenCalledWith({ path: '/Users/me', alias: 'mac', access: 'read_write' })
    await act(async () => { (document.querySelector('[data-testid="chat-mode-manage-folders"]') as HTMLElement).click() })
    expect(seen).toEqual([{ projectId: 'p1' }])
  } finally {
    window.removeEventListener(openCrewMacFoldersEvent, listen)
    window.electronAPI = prevElectron
  }
})

it('saves a picked mode', async () => {
  view = { ...codexView('auto_review'), access: { mode: 'auto_review', effective: 'auto_review', options: [{ mode: 'project', available: true }, { mode: 'auto_review', available: true }] } }
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  await act(async () => { (document.querySelector('[data-testid="chat-mode-project"]') as HTMLElement).click() })
  expect(changeChatContext).toHaveBeenCalledWith('s1', { access_mode: 'project' })
})

// #5766, #7519: global Replies settings open first by default when available; This chat is the second tab.
it('opens on the Replies tab first and turns the summary and next-steps card off', async () => {
  view = { ...codexView('project'), replies: { style: 'default', styles: ['default', 'concise', 'explanatory', 'learning', 'proactive'], next_steps: true, unrelated_task: 'ask', unrelated_tasks: ['ask', 'new_tab', 'here'], goal_plan: false, suggest_learning: true, track_steps: false } }
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  const tabs = Array.from(document.querySelectorAll('[role="tab"]')).map(el => el.getAttribute('data-testid'))
  expect(tabs).toEqual(['chat-mode-tab-replies', 'chat-mode-tab-chat'])
  expect(document.querySelector('[data-testid="chat-mode-project"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-reply-style"]')?.textContent).toContain('Default')
  const card = document.querySelector('[data-testid="chat-next-steps"]') as HTMLElement
  expect(card.getAttribute('aria-checked')).toBe('true')
  await act(async () => { card.click() })
  expect(changeChatContext).toHaveBeenCalledWith('s1', { next_steps: false })
  await act(async () => { (document.querySelector('[data-testid="chat-mode-tab-chat"]') as HTMLElement).click() })
  expect(document.querySelector('[data-testid="chat-mode-project"]')).not.toBeNull()
})

// Owner, 29 Nov: the Replies settings are the person's for all their chats, with Suggest Goal or Plan first.
it('says Replies are for all your chats and turns Suggest Goal or Plan first off', async () => {
  view = { ...codexView('project'), replies: { style: 'default', styles: ['default'], next_steps: true, unrelated_task: 'ask', unrelated_tasks: ['ask', 'new_tab', 'here'], goal_plan: true, suggest_learning: true, track_steps: false } }
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  await openRepliesTab()
  expect(document.querySelector('[data-testid="chat-replies-scope"]')?.textContent).toBe('All your chats')
  const goalPlan = document.querySelector('[data-testid="chat-goal-plan"]') as HTMLElement
  expect(goalPlan.getAttribute('aria-checked')).toBe('true')
  await act(async () => { goalPlan.click() })
  expect(changeChatContext).toHaveBeenCalledWith('s1', { goal_plan: false })
  const suggestLearning = document.querySelector('[data-testid="chat-suggest-learning"]') as HTMLElement
  expect(suggestLearning.getAttribute('aria-checked')).toBe('true')
  await act(async () => { suggestLearning.click() })
  expect(changeChatContext).toHaveBeenCalledWith('s1', { suggest_learning: false })
})

it('greys out Suggest Goal or Plan first and Suggest learning while the card is off', async () => {
  view = { ...codexView('project'), replies: { style: 'default', styles: ['default'], next_steps: false, unrelated_task: 'ask', unrelated_tasks: ['ask', 'new_tab', 'here'], goal_plan: true, suggest_learning: true, track_steps: false } }
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  await openRepliesTab()
  expect(document.querySelector('[data-testid="chat-goal-plan"]')?.hasAttribute('data-disabled')).toBe(true)
  expect(document.querySelector('[data-testid="chat-suggest-learning"]')?.hasAttribute('data-disabled')).toBe(true)
})

// Owner, 26 Nov: what the chat does when the person asks for unrelated work.
it('shows what the chat does with an unrelated task', async () => {
  view = { ...codexView('project'), replies: { style: 'default', styles: ['default', 'concise', 'explanatory', 'learning', 'proactive'], next_steps: true, unrelated_task: 'new_tab', unrelated_tasks: ['ask', 'new_tab', 'here'], goal_plan: false, suggest_learning: true, track_steps: false } }
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  await openRepliesTab()
  expect(document.querySelector('[data-testid="chat-unrelated-task"]')?.textContent).toContain('New tab')
})

// #5592 & #5766: only a chat with a parent has the Worker card, with expandable "What happens?" details and toggle.
it('offers Worker only on a chat with a parent, expands details and saves turning it off', async () => {
  view = codexView('project')
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  expect(document.querySelector('[data-testid="chat-worker"]')).toBeNull()
  await act(async () => root?.unmount()); document.body.innerHTML = ''
  view = { ...codexView('project'), worker: { on: true, parent: 'Lead', forward_minutes: 15 } }
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  const row = document.querySelector('[data-testid="chat-worker"]') as HTMLElement
  expect(row.textContent).toContain('Lead')
  expect(document.querySelector('[data-testid="chat-worker-details"]')).toBeNull()
  await act(async () => { (document.querySelector('[data-testid="chat-worker-details-toggle"]') as HTMLElement).click() })
  expect(document.querySelector('[data-testid="chat-worker-details"]')?.textContent).toContain('Tasks from Lead')
  await act(async () => row.click())
  expect(changeChatContext).toHaveBeenCalledWith('s1', { worker: false })
})

it('hides the unrelated-task row on a server that does not offer it', async () => {
  view = { ...codexView('project'), replies: { style: 'default', styles: ['default'], next_steps: true } as ChatContextView['replies'] }
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  await openRepliesTab()
  expect(document.querySelector('[data-testid="chat-unrelated-task"]')).toBeNull()
})

// #5766: Limit per message drills in place inside This chat (no nested hover flyout) and opens on openMessageLimitEvent.
it('drills into Limit per message inline and saves a picked spend limit', async () => {
  view = { ...codexView('project'), message_limit: { usd: 0, steps: 0, steps_only: false } }
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  await act(async () => { (document.querySelector('[data-testid="chat-message-limit"]') as HTMLElement).click() })
  expect(document.querySelector('[data-testid="chat-message-limit-menu"]')).not.toBeNull()
  await act(async () => { (document.querySelector('[data-testid="chat-message-limit-usd-5"]') as HTMLElement).click() })
  expect(changeChatContext).toHaveBeenCalledWith('s1', { message_limit: { usd: 5, steps: 0 } })
  await act(async () => { (document.querySelector('[data-testid="chat-message-limit-back"]') as HTMLElement).click() })
  expect(document.querySelector('[data-testid="chat-message-limit-menu"]')).toBeNull()
})

it('opens directly to Limit per message on openMessageLimitEvent', async () => {
  view = { ...codexView('project'), message_limit: { usd: 0, steps: 50, steps_only: true } }
  const host = document.createElement('div')
  document.body.appendChild(host)
  root = createRoot(host)
  await act(async () => root!.render(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />))
  await act(async () => { window.dispatchEvent(new CustomEvent(openMessageLimitEvent, { detail: { sessionId: 's1' } })) })
  expect(document.querySelector('[data-testid="chat-message-limit-menu"]')).not.toBeNull()
  expect(document.querySelector('[data-testid="chat-message-limit-usd-5"]')).toBeNull()
})

// #4604: Goal shows only for an app with its own goal command; picking it turns Plan off and arms the goal.
it('offers Goal only when the app has a goal command, and picking it leaves Plan', async () => {
  view = codexView('project')
  const planToggle = vi.fn()
  const goalToggle = vi.fn()
  await openMenu(<ChatModeMenu sessionId="s1" plan={{ on: true }} onPlanToggle={planToggle} goal={{ on: false }} onGoalToggle={goalToggle} />)
  const goal = document.querySelector('[data-testid="chat-mode-goal"]') as HTMLElement
  expect(goal).not.toBeNull()
  await act(async () => { goal.click() })
  expect(planToggle).toHaveBeenCalledTimes(1)
  expect(goalToggle).toHaveBeenCalledTimes(1)
  expect(changeChatContext).not.toHaveBeenCalled()
})

it('has no Goal row when the app has no goal command', async () => {
  view = codexView('project')
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  expect(document.querySelector('[data-testid="chat-mode-goal"]')).toBeNull()
})

// #4623 (approved mockup): while a goal works, the chip says so and the menu shows it with the bar's actions.
it('shows a running goal with Pause and Clear goal, sending the same /goal commands as the goal bar', async () => {
  view = codexView('project')
  const command = vi.fn()
  const trigger = await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} goal={{ on: false, running: { objective: 'Every workspace test passes' } }} onGoalToggle={() => {}} onGoalCommand={command} />)
  expect(trigger.textContent).toContain('Goal running')
  expect(document.querySelector('[data-testid="chat-mode-goal"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-mode-goal-running"]')?.textContent).toContain('Running: Every workspace test passes')
  await act(async () => { (document.querySelector('[data-testid="chat-mode-goal-pause"]') as HTMLElement).click() })
  expect(command).toHaveBeenCalledWith('/goal pause')
})

// #4920: Review with… lives inside the Auto (Mode) menu so the composer footer stays compact.
it('offers Review with… inside the Mode menu when enabled and triggers the picker', async () => {
  view = codexView('project')
  const reviewWith = vi.fn()
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} onReviewWith={reviewWith} />)
  const item = document.querySelector('[data-testid="chat-mode-review-with"]') as HTMLElement
  expect(item).not.toBeNull()
  expect(item.textContent).toContain('Review with…')
  expect(item.textContent).toContain('/review')
  await act(async () => { item.click() })
  expect(reviewWith).toHaveBeenCalledTimes(1)
})

it('omits Review with… when onReviewWith is not provided', async () => {
  view = codexView('project')
  await openMenu(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />)
  expect(document.querySelector('[data-testid="chat-mode-review-with"]')).toBeNull()
})

// #4955: Plan ready never hijacks the Mode menu; the menu stays openable and offers a one-click exit (×).
it('keeps the Mode menu openable and shows a quick Exit button when Plan is active or ready', async () => {
  view = codexView('project')
  const toggle = vi.fn()
  const trigger = await openMenu(<ChatModeMenu sessionId="s1" plan={{ on: true }} planReady onPlanToggle={toggle} />)
  expect(trigger.textContent).toContain('Plan ready')
  expect(document.querySelector('[data-testid="chat-mode-menu"]')).not.toBeNull()
  const exit = document.querySelector('[data-testid="plan-mode-exit"]') as HTMLButtonElement
  expect(exit).not.toBeNull()
  await act(async () => { exit.click() })
  expect(toggle).toHaveBeenCalledTimes(1)
})

it('renders inside a full-width bottom sheet dialog on phone viewports', async () => {
  const originalMatchMedia = window.matchMedia
  window.matchMedia = vi.fn().mockImplementation((query: string) => ({
    matches: query === '(max-width: 767px)',
    media: query,
    onchange: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }))
  try {
    view = codexView('project')
    const host = document.createElement('div')
    document.body.appendChild(host)
    root = createRoot(host)
    await act(async () => root!.render(<ChatModeMenu sessionId="s1" onPlanToggle={() => {}} />))
    // Auto has no button of its own on a phone: the + menu opens this (#6909).
    expect(host.querySelector('[data-testid="composer-mode-chip"]')).toBeNull()
    await act(async () => { window.dispatchEvent(new CustomEvent(openChatModeMenuEvent, { detail: { sessionId: 's1' } })) })
    const dialog = document.querySelector('[role="dialog"][aria-modal="true"]')
    expect(dialog).not.toBeNull()
    expect(dialog?.querySelector('[data-testid="chat-mode-menu"]')).not.toBeNull()
    const closeBtn = dialog?.querySelector('button[aria-label="Close"]') as HTMLButtonElement
    await act(async () => { closeBtn.click() })
    expect(document.querySelector('[data-testid="chat-mode-menu"]')).toBeNull()
  } finally {
    window.matchMedia = originalMatchMedia
  }
})

it('composerKeyHint leads with Enter to send/steer and queue hints when project placeholder is empty (#6985, #6989)', () => {
  const originalMatchMedia = window.matchMedia
  try {
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
    const noneLimit = { usd: 0, steps: 0, steps_only: false }
    expect(composerKeyHint('', false, noneLimit)).toBe(`↵ to send   ·   ${messageLimitKey} to send with a limit`)
    expect(composerKeyHint('', true, noneLimit)).toMatch(/^↵ to steer {3}· {3}.*to queue {3}· {3}.*to send with a limit$/)
    expect(composerKeyHint('', false, { usd: 5, steps: 0, steps_only: false })).toBe(`↵ to send   ·   limit $5.00 each message   ·   ${messageLimitKey} to send with a limit`)
    expect(composerKeyHint('', false)).toBe('↵ to send')
    expect(composerKeyHint('Describe what to plan…', false, noneLimit)).toBe(`Describe what to plan…   ·   ${messageLimitKey} to send with a limit`)

    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query === '(max-width: 767px)',
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
    expect(composerKeyHint('', true, noneLimit)).toBe('Message…')
    expect(composerKeyHint('Describe what to plan…', true, noneLimit)).toBe('Describe what to plan…')
  } finally {
    window.matchMedia = originalMatchMedia
  }
})

// #7236: Linux SSH machine chats never claim "your whole Mac" or offer Mac Folders Change.
it('shows the remote Linux machine name and hides Mac folder controls for SSH machine chats (#7236)', async () => {
  vi.mocked(workFolderApi.listWorkFolders).mockClear()
  view = {
    session_id: 'ssh-s1',
    can_compact: false,
    can_new_chat: true,
    access: {
      mode: 'project',
      effective: 'project',
      on_server: true,
      machine_kind: 'linux',
      machine_name: 'devbox',
      options: [
        { mode: 'project', available: true },
        { mode: 'auto_review', available: false, why: 'Only on a personal Mac.' },
      ],
    },
  }
  await openMenu(<ChatModeMenu sessionId="ssh-s1" projectId="ssh-proj-1" onPlanToggle={() => {}} />)
  await act(async () => { await Promise.resolve() })
  expect(document.querySelector('[data-testid="chat-mode-reach"]')?.textContent).toContain('Can reach: this project on devbox')
  expect(document.querySelector('[data-testid="chat-mode-manage-folders"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-mode-whole-mac"]')).toBeNull()
  expect(workFolderApi.listWorkFolders).not.toHaveBeenCalled()
})

it('#6607: Standard mode shows Just do it / Plan first and hides developer-only controls', async () => {
  view = {
    ...codexView('project'),
    worker: { parent: 'Ops', on: true, forward_minutes: 10 },
    message_limit: { usd: 5, steps: 200 },
    replies: {
      style: 'concise',
      styles: ['default', 'concise', 'explanatory', 'learning', 'proactive'],
      next_steps: true,
      goal_plan: true,
      suggest_learning: true,
      track_steps: true,
      unrelated_task: 'ask',
      unrelated_tasks: ['ask', 'new_tab', 'here'],
    },
  }
  const trigger = await openMenu(
    <DeveloperModeContext.Provider value={false}>
      <ChatModeMenu
        sessionId="s1"
        plan={{ on: false }}
        goal={{ on: false }}
        onPlanToggle={() => {}}
        onGoalToggle={() => {}}
        onReviewWith={() => {}}
      />
    </DeveloperModeContext.Provider>,
  )
  expect(trigger.textContent).toContain('Just do it')
  // Opens on Replies first (#7519), hiding developer-only reply options.
  expect(document.querySelector('[data-testid="chat-reply-style-concise"]')).not.toBeNull()
  expect(document.querySelector('[data-testid="chat-reply-style-explanatory"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-reply-style-learning"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-goal-plan"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-suggest-learning"]')).not.toBeNull()
  expect(document.querySelector('[data-testid="chat-track-steps"]')).toBeNull()

  await act(async () => { (document.querySelector('[data-testid="chat-mode-tab-chat"]') as HTMLElement).click() })
  expect(document.querySelector('[data-testid="chat-mode-project"]')?.textContent).toContain('Just do it')
  expect(document.querySelector('[data-testid="chat-mode-plan"]')?.textContent).toContain('Plan first')
  expect(document.querySelector('[data-testid="chat-mode-auto_review"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-mode-goal"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-worker"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-mode-review-with"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-message-limit"]')).toBeNull()
  expect(document.querySelector('[data-testid="chat-mode-whole-mac"]')).toBeNull()
})
