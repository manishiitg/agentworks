// @vitest-environment happy-dom
import React, { act } from 'react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { PollingEvent } from '../../services/api-types'
import { useChatStore } from '../../stores/useChatStore'
import { useQueuedMessageControlsStore } from '../../stores/useQueuedMessageControlsStore'
import { TID } from '../../testids'
import {
  STRANDED_IDLE_GRACE_MS,
  StrandedProvisionalActions,
  StrandedProvisionalNotice,
  classifyStrandedProvisional,
  useStrandedProvisionalRecovery,
} from './StrandedProvisionalControls'

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true })

function Harness(props: Parameters<typeof useStrandedProvisionalRecovery>[0]) {
  const recovery = useStrandedProvisionalRecovery(props)
  return (
    <div>
      <StrandedProvisionalActions recovery={recovery} />
      <StrandedProvisionalNotice recovery={recovery} />
    </div>
  )
}

function makeProvisionalEvent(sessionId: string, clientId: string, text: string): PollingEvent {
  return {
    id: `user:${clientId}`,
    type: 'user_message',
    session_id: sessionId,
    timestamp: '2026-12-02T09:10:00.000Z',
    data: {
      type: 'user_message',
      data: {
        content: text,
        metadata: { client_message_id: clientId, provisional: true, confirmation: 'confirmed' },
      },
    },
  } as unknown as PollingEvent
}

describe('classifyStrandedProvisional', () => {
  const nowMs = Date.parse('2026-12-02T09:10:20.000Z')

  it('ignores durable, non-provisional, team_pair, and server-queued rows', () => {
    expect(classifyStrandedProvisional({
      metadata: { provisional: true, confirmation: 'confirmed' },
      hasDurableSequence: true,
      hasActiveQueueControls: false,
      sessionBusy: false,
      nowMs,
    })).toEqual({ kind: 'none' })

    expect(classifyStrandedProvisional({
      metadata: { confirmation: 'confirmed' },
      hasDurableSequence: false,
      hasActiveQueueControls: false,
      sessionBusy: false,
      nowMs,
    })).toEqual({ kind: 'none' })

    expect(classifyStrandedProvisional({
      metadata: { provisional: true, source: 'team_pair', confirmation: 'confirmed' },
      hasDurableSequence: false,
      hasActiveQueueControls: false,
      sessionBusy: false,
      nowMs,
    })).toEqual({ kind: 'none' })

    expect(classifyStrandedProvisional({
      metadata: { provisional: true, delivery_status: 'queued_for_turn' },
      hasDurableSequence: false,
      hasActiveQueueControls: true,
      sessionBusy: false,
      nowMs,
    })).toEqual({ kind: 'none' })
  })

  it('surfaces failed and unflushed provisionals immediately even while busy or fresh', () => {
    for (const metadata of [
      { provisional: true, confirmation: 'failed' },
      { provisional: true, confirmation: 'accepted_but_unflushed' },
      { provisional: true, delivery_status: 'unconfirmed' },
    ]) {
      expect(classifyStrandedProvisional({
        metadata,
        eventTimestamp: '2026-12-02T09:10:19.000Z',
        hasDurableSequence: false,
        hasActiveQueueControls: false,
        sessionBusy: true,
        nowMs,
      })).toEqual({ kind: 'unconfirmed' })
    }
  })

  it('waits while busy and through the 8s idle grace period before showing idle recovery', () => {
    expect(classifyStrandedProvisional({
      metadata: { provisional: true, confirmation: 'confirmed' },
      eventTimestamp: '2026-12-02T09:10:00.000Z',
      hasDurableSequence: false,
      hasActiveQueueControls: false,
      sessionBusy: true,
      nowMs,
    })).toEqual({ kind: 'busy' })

    expect(classifyStrandedProvisional({
      metadata: { provisional: true, confirmation: 'confirmed' },
      eventTimestamp: '2026-12-02T09:10:15.000Z',
      hasDurableSequence: false,
      hasActiveQueueControls: false,
      sessionBusy: false,
      nowMs,
    })).toEqual({ kind: 'grace', waitMs: STRANDED_IDLE_GRACE_MS - 5_000 })

    expect(classifyStrandedProvisional({
      metadata: { provisional: true, confirmation: 'confirmed' },
      eventTimestamp: '2026-12-02T09:10:00.000Z',
      hasDurableSequence: false,
      hasActiveQueueControls: false,
      sessionBusy: false,
      nowMs,
    })).toEqual({ kind: 'idle_stranded' })

    // Forward server clock skew is bounded by observedAtMs so recovery still appears after 8s.
    expect(classifyStrandedProvisional({
      metadata: { provisional: true, confirmation: 'confirmed', confirmed_at: '2026-12-02T09:20:00.000Z' },
      eventTimestamp: '2026-12-02T09:20:00.000Z',
      hasDurableSequence: false,
      hasActiveQueueControls: false,
      sessionBusy: false,
      nowMs,
      observedAtMs: nowMs - STRANDED_IDLE_GRACE_MS,
    })).toEqual({ kind: 'idle_stranded' })
  })
})

describe('StrandedProvisionalControls UI', () => {
  const sessionId = 'session-stranded-test'

  beforeEach(() => {
    useChatStore.getState().setTabEvents(sessionId, [
      makeProvisionalEvent(sessionId, 'sub-1', 'How should we structure the run record?'),
    ])
  })

  afterEach(() => {
    useQueuedMessageControlsStore.getState().set(sessionId, undefined)
    useChatStore.getState().clearTabEvents(sessionId)
    vi.useRealTimers()
  })

  it('shows Send again · Edit · Remove after the idle grace window and supports Send again', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-02T09:10:01.000Z'))
    const onResend = vi.fn()
    const restoreDraft = vi.fn()
    useQueuedMessageControlsStore.getState().set(sessionId, {
      messages: {},
      busy: false,
      busyMessageId: null,
      canEdit: true,
      editable: true,
      act: vi.fn(),
      restoreDraft,
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <Harness
            sessionId={sessionId}
            eventId="user:sub-1"
            eventTimestamp="2026-12-02T09:10:00.000Z"
            metadata={{ client_message_id: 'sub-1', provisional: true, confirmation: 'confirmed' }}
            content="How should we structure the run record?"
            onResend={onResend}
          />,
        )
      })
      // Hidden during initial 8s grace period.
      expect(host.querySelector(`[data-testid="${TID.STRANDED_MESSAGE_CONTROLS}"]`)).toBeNull()

      await act(async () => { vi.advanceTimersByTime(STRANDED_IDLE_GRACE_MS) })

      expect(host.querySelector(`[data-testid="${TID.STRANDED_MESSAGE_RESEND}"]`)?.textContent).toBe('Send again')
      expect(host.querySelector(`[data-testid="${TID.STRANDED_MESSAGE_EDIT}"]`)?.textContent).toBe('Edit')
      expect(host.querySelector(`[data-testid="${TID.STRANDED_MESSAGE_REMOVE}"]`)?.textContent).toBe('Remove')
      expect(host.textContent).toContain('No reply started. You can send it again or remove it.')

      await act(async () => {
        (host.querySelector(`[data-testid="${TID.STRANDED_MESSAGE_RESEND}"]`) as HTMLButtonElement).click()
      })
      expect(onResend).toHaveBeenCalledWith('How should we structure the run record?')
      expect(useChatStore.getState().getTabEvents(sessionId)).toEqual([])
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('refuses Edit gently when a composer draft exists, and moves text + attachments when empty', async () => {
    const restoreDraft = vi.fn()
    useQueuedMessageControlsStore.getState().set(sessionId, {
      messages: {},
      busy: false,
      busyMessageId: null,
      canEdit: false,
      editable: true,
      act: vi.fn(),
      restoreDraft,
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <Harness
            sessionId={sessionId}
            eventId="user:sub-1"
            eventTimestamp="2026-01-01T09:00:00.000Z"
            metadata={{ client_message_id: 'sub-1', provisional: true, confirmation: 'confirmed' }}
            content="Check the run record"
            attachments={['notes/spec.md']}
            onResend={vi.fn()}
          />,
        )
      })
      await act(async () => {
        (host.querySelector(`[data-testid="${TID.STRANDED_MESSAGE_EDIT}"]`) as HTMLButtonElement).click()
      })
      expect(restoreDraft).not.toHaveBeenCalled()
      expect(host.textContent).toContain('Your message box already has a draft.')
      expect(useChatStore.getState().getTabEvents(sessionId)).toHaveLength(1)

      // Once composer is cleared (canEdit=true), Edit succeeds and removes the stranded bubble.
      await act(async () => {
        useQueuedMessageControlsStore.getState().set(sessionId, {
          messages: {},
          busy: false,
          busyMessageId: null,
          canEdit: true,
          editable: true,
          act: vi.fn(),
          restoreDraft,
        })
      })
      expect(host.textContent).not.toContain('Your message box already has a draft.')

      await act(async () => {
        (host.querySelector(`[data-testid="${TID.STRANDED_MESSAGE_EDIT}"]`) as HTMLButtonElement).click()
      })
      expect(restoreDraft).toHaveBeenCalledWith('Check the run record', ['notes/spec.md'])
      expect(useChatStore.getState().getTabEvents(sessionId)).toEqual([])
    } finally {
      await act(async () => root.unmount())
    }
  })

  it('surfaces a server error with Try again when removing an orphaned queue item fails, and treats 404 as removed', async () => {
    const removeOrphanedQueueMessage = vi.fn()
      .mockRejectedValueOnce({ response: { status: 500 } })
      .mockRejectedValueOnce({ response: { status: 404 } })

    useQueuedMessageControlsStore.getState().set(sessionId, {
      messages: {},
      startedQueueIds: { 'sub-1': 'queue-row-1' },
      busy: false,
      busyMessageId: null,
      canEdit: true,
      editable: true,
      act: vi.fn(),
      restoreDraft: vi.fn(),
      removeOrphanedQueueMessage,
    })

    const host = document.createElement('div')
    const root = createRoot(host)
    try {
      await act(async () => {
        root.render(
          <Harness
            sessionId={sessionId}
            eventId="user:sub-1"
            eventTimestamp="2026-01-01T09:00:00.000Z"
            metadata={{ client_message_id: 'sub-1', provisional: true, confirmation: 'failed' }}
            content="Check nightly job"
            onResend={vi.fn()}
          />,
        )
      })
      expect(host.textContent).toContain('Delivery unconfirmed. It will not be sent again automatically.')

      await act(async () => {
        (host.querySelector(`[data-testid="${TID.STRANDED_MESSAGE_REMOVE}"]`) as HTMLButtonElement).click()
      })
      expect(removeOrphanedQueueMessage).toHaveBeenCalledWith('queue-row-1')
      expect(host.textContent).toContain("Couldn't reach the server to remove this message.")
      expect(useChatStore.getState().getTabEvents(sessionId)).toHaveLength(1)

      const tryAgain = Array.from(host.querySelectorAll('button')).find(button => button.textContent === 'Try again')
      expect(tryAgain).toBeDefined()
      await act(async () => { tryAgain!.click() })
      expect(removeOrphanedQueueMessage).toHaveBeenCalledTimes(2)
      expect(useChatStore.getState().getTabEvents(sessionId)).toEqual([])
    } finally {
      await act(async () => root.unmount())
    }
  })
})
