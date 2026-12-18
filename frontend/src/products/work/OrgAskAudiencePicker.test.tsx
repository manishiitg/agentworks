// @vitest-environment happy-dom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { OrgAskAudiencePicker, type OrgAskAudiencePatch } from './OrgAskAudiencePicker'

;(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true

describe('OrgAskAudiencePicker (#8903)', () => {
  let container: HTMLDivElement
  let root: Root

  beforeEach(() => {
    container = document.createElement('div')
    document.body.appendChild(container)
    root = createRoot(container)
  })

  afterEach(() => {
    act(() => root.unmount())
    container.remove()
    vi.restoreAllMocks()
  })

  const clickButton = (text: string) => {
    const btn = Array.from(container.querySelectorAll('button')).find(el => el.textContent?.includes(text))
    expect(btn, `button containing ${text}`).toBeTruthy()
    act(() => {
      btn!.click()
    })
  }

  it('shows the quiet Online 24/7 note and disables Org controls on Mac-local chats', () => {
    const onSave = vi.fn()
    act(() => {
      root.render(
        <OrgAskAudiencePicker
          online={false}
          teamOn={true}
          canChangeTeam={true}
          canOrgShare={false}
          teamShared={false}
          orgShared={false}
          onSave={onSave}
        />,
      )
    })
    expect(container.textContent).toContain('Run online 24/7 to share with other Teams or the whole company.')
    const orgBtn = Array.from(container.querySelectorAll('button')).find(el =>
      el.textContent?.includes('Everyone in Organization'),
    ) as HTMLButtonElement
    expect(orgBtn.disabled).toBe(true)

    clickButton('This Team')
    expect(onSave).toHaveBeenCalledWith({ share: true })
  })

  it('preserves preexisting Team Share when selecting scoped Org Teams & People or Everyone in Organization', async () => {
    const calls: OrgAskAudiencePatch[] = []
    const loadTargets = vi.fn().mockResolvedValue({
      teams: [{ team_id: 'team-eng', name: 'Engineering', members_count: 4 }],
      people: [{ user_id: 'alice', name: 'Alice', username: 'alice' }],
    })

    act(() => {
      root.render(
        <OrgAskAudiencePicker
          online={true}
          teamOn={true}
          canChangeTeam={true}
          canOrgShare={true}
          teamShared={true}
          orgShared={true}
          loadTargets={loadTargets}
          onSave={patch => {
            calls.push(patch)
          }}
        />,
      )
    })

    // Opening scoped picker loads Org Teams & People.
    await act(async () => {
      clickButton('Org Teams & People')
      await Promise.resolve()
    })
    expect(loadTargets).toHaveBeenCalledTimes(1)

    clickButton('Engineering')
    clickButton('Alice')
    clickButton('Save audience')

    // Narrowing from Everyone -> Scoped clears org_shared and sets scoped IDs WITHOUT clobbering `share`.
    expect(calls).toEqual([
      {
        org_shared: false,
        org_ask_teams: ['team-eng'],
        org_ask_people: ['alice'],
      },
    ])
  })

  it('clears all active Ask audiences cleanly when clicking Off (private)', () => {
    const onSave = vi.fn()
    act(() => {
      root.render(
        <OrgAskAudiencePicker
          online={true}
          teamOn={true}
          canChangeTeam={true}
          canOrgShare={true}
          teamShared={true}
          orgShared={false}
          orgAskTeams={[{ team_id: 'team-eng', name: 'Engineering' }]}
          orgAskPeople={[{ user_id: 'alice', name: 'Alice' }]}
          onSave={onSave}
        />,
      )
    })

    clickButton('Off (private)')
    expect(onSave).toHaveBeenCalledWith({
      share: false,
      org_ask_teams: [],
      org_ask_people: [],
    })
  })

  it('preserves unsaved scoped edits across parent rerenders with empty or refreshed arrays', async () => {
    const calls: OrgAskAudiencePatch[] = []
    const loadTargets = vi.fn().mockResolvedValue({
      teams: [{ team_id: 'team-eng', name: 'Engineering', members_count: 4 }],
      people: [{ user_id: 'alice', name: 'Alice', username: 'alice' }],
    })
    const renderPicker = (teams?: { team_id: string; name: string }[], people?: { user_id: string; name: string }[]) => {
      act(() => {
        root.render(
          <OrgAskAudiencePicker
            online={true}
            teamOn={true}
            canChangeTeam={true}
            canOrgShare={true}
            teamShared={false}
            orgShared={false}
            orgAskTeams={teams}
            orgAskPeople={people}
            loadTargets={loadTargets}
            onSave={patch => {
              calls.push(patch)
            }}
          />,
        )
      })
    }

    renderPicker(undefined, undefined)
    await act(async () => {
      clickButton('Org Teams & People')
      await Promise.resolve()
    })
    clickButton('Engineering')

    // Simulate a live poll rerendering the parent with fresh empty array references.
    renderPicker([], [])
    renderPicker(undefined, undefined)

    clickButton('Alice')
    clickButton('Save audience')
    expect(calls).toEqual([
      {
        org_ask_teams: ['team-eng'],
        org_ask_people: ['alice'],
      },
    ])
  })
})
