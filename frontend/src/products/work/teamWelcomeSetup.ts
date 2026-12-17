import type { PersonCompanyApps } from '../../api/companyApps'
import type { TeamOnboardingStateResponse } from '../../api/teamOnboarding'
import type { TeamKitView } from './teamApi'
import type { WelcomeSetup } from './TeamWelcomeContent'

/** Summarize the signed-in person's checks. Never infer a connection from a repo,
 * another member's access, or a catalog listing. Shared keys aren't integrations. */
export function welcomeSetup(kit: TeamKitView, unified?: TeamOnboardingStateResponse, apps?: PersonCompanyApps): WelcomeSetup {
  const skills = new Set<string>()
  const connected = new Set<string>()
  const pending = new Map<string, string>()
  const normalize = (name: string) => name.trim().toLowerCase()
  const items = kit.items ?? []
  for (const app of apps?.apps ?? []) {
    if (app.state === 'connected' && !app.hidden) connected.add(normalize(app.name))
  }
  const bundle = unified?.enabled ? unified : undefined
  for (const item of bundle?.items ?? []) {
    if (item.for_me === false) continue
    if (item.state === 'available' || item.state === 'done') {
      if (item.kind === 'skill') skills.add(normalize(item.name))
      if (item.kind === 'app' && item.state === 'available') connected.add(normalize(item.name))
    } else if (['new', 'update', 'conflict', 'removed'].includes(item.state)) {
      const key = item.kind === 'connect_app' ? 'sign_in:' + normalize(item.name) : item.id
      pending.set(key, item.kind === 'connect_app' ? 'Connect ' + item.name : item.kind === 'step' ? item.name : '')
    }
  }
  for (const item of items) {
    if (item.mine === 'have' || item.mine === 'auto') {
      if (item.kind === 'skill') skills.add(normalize(item.name))
      if (item.kind === 'sign_in' || item.kind === 'app') connected.add(normalize(item.name))
    }
    if (item.mine !== 'missing' && item.mine !== 'unknown') continue
    // A checklist is one action even when it declares several requirements.
    if (item.kind === 'step') {
      pending.set(item.id.replace(/^step:/, 'checklist:'), item.name)
    } else if (!item.setup_ids?.some(id => items.some(step => step.id === 'step:' + id && step.mine === 'missing'))) {
      const signIn = item.kind === 'sign_in'
      pending.set(signIn ? 'sign_in:' + normalize(item.name) : item.id, signIn && item.mine === 'missing' ? 'Connect ' + item.name : '')
    }
  }
  const ready: string[] = []
  if (connected.delete('github')) ready.push('GitHub connected')
  if (skills.size) ready.push(skills.size + (skills.size === 1 ? ' skill available' : ' skills available'))
  if (connected.size) ready.push(connected.size + (connected.size === 1 ? ' integration connected' : ' integrations connected'))
  const remaining = Math.max(pending.size, bundle?.pending_count ?? 0)
  return { ready, remaining, next: remaining === 1 ? pending.values().next().value || undefined : undefined }
}
