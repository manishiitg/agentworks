import { useCompanyPageStore } from './company/companyPageStore'

/** Canonical 1-ask multi-Team Catch up prompt copied across all 4 gated UI touch points (#8986). */
export const PERSONAL_MCP_CATCHUP_STARTER_PROMPT =
  'Catch me up across all my AgentWorks Teams since I last caught up. Group by Needs you, Blockers, Decisions, and Quiet Teams.'

export async function copyPersonalMcpStarterPrompt(): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(PERSONAL_MCP_CATCHUP_STARTER_PROMPT)
    return true
  } catch {
    return false
  }
}

export function openPersonalMcpEndpoint(): void {
  useCompanyPageStore.getState().show('endpoint')
}
