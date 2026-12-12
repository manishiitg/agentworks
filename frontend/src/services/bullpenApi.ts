import api from './api'
import type {
  BullpenAdminAgent,
  BullpenAdminAuditResponse,
  BullpenAdminAuditRow,
  BullpenAdminPage,
  BullpenAdminPerson,
  BullpenAgent,
  BullpenAgentsResponse,
  BullpenAgentUsageResponse,
  BullpenAgentUsageRow,
  BullpenBlock,
  BullpenIncomingShare,
  BullpenNotice,
  BullpenNoticesResponse,
  BullpenShare,
  BullpenShareScope,
  BullpenShareState,
  BullpenSharing,
  BullpenUsage,
  UsageCounters,
  UsageHistory,
  UsageReading,
  UsageSession,
} from '../generated/bullpen'

export type {
  BullpenAdminAgent,
  BullpenAdminAuditResponse,
  BullpenAdminAuditRow,
  BullpenAdminPage,
  BullpenAdminPerson,
  BullpenAgent,
  BullpenAgentsResponse,
  BullpenAgentUsageResponse,
  BullpenAgentUsageRow,
  BullpenBlock,
  BullpenIncomingShare,
  BullpenNotice,
  BullpenNoticesResponse,
  BullpenShare,
  BullpenShareScope,
  BullpenShareState,
  BullpenSharing,
  BullpenUsage,
  UsageCounters,
  UsageHistory,
  UsageReading,
  UsageSession,
}

export const bullpenApi = {
  usage: async (before?: number): Promise<UsageHistory> => (await api.get<UsageHistory>('/api/bullpen/usage', { params: { before } })).data,
  deleteUsage: async (): Promise<void> => { await api.delete('/api/bullpen/usage') },
  agents: async (signal?: AbortSignal): Promise<BullpenAgent[]> =>
    (await api.get<BullpenAgentsResponse>('/api/bullpen/agents', { signal, params: { timezone: Intl.DateTimeFormat().resolvedOptions().timeZone } })).data.agents ?? [],
  agentUsage: async (signal?: AbortSignal): Promise<BullpenAgentUsageRow[]> =>
    (await api.get<BullpenAgentUsageResponse>('/api/bullpen/agents/usage', { signal, params: { timezone: Intl.DateTimeFormat().resolvedOptions().timeZone } })).data.agents ?? [],
  sharing: async (signal?: AbortSignal): Promise<BullpenSharing> =>
    ((data: BullpenSharing) => ({ shares: data.shares ?? [], blocks: data.blocks ?? [], shared_with_me: data.shared_with_me ?? [], incoming: data.incoming ?? [] }))((await api.get<BullpenSharing>('/api/bullpen/shares', { signal })).data),
  notices: async (signal?: AbortSignal): Promise<BullpenNotice[]> =>
    (await api.get<BullpenNoticesResponse>('/api/bullpen/notices', { signal })).data.notices ?? [],
  dismissNotice: async (id: string): Promise<void> => {
    await api.delete('/api/bullpen/notices/' + encodeURIComponent(id))
  },
  adminAgents: async (q: string, cursor: string, signal?: AbortSignal): Promise<BullpenAdminPage> =>
    ((data: BullpenAdminPage) => ({ ...data, people: (data.people ?? []).map(person => ({ ...person, agents: person.agents ?? [] })) }))((await api.get<BullpenAdminPage>('/api/bullpen/admin/agents', { params: { q, cursor }, signal })).data),
  adminAudit: async (signal?: AbortSignal): Promise<BullpenAdminAuditRow[]> =>
    (await api.get<BullpenAdminAuditResponse>('/api/bullpen/admin/audit', { signal })).data.audit ?? [],
}

export function bullpenError(error: unknown): string {
  const status = (error as { response?: { status?: number } })?.response?.status
  if (status === 403) return 'AgentBridge is not enabled for your account on this server.'
  if (status === 401) return 'Sign in again to see your agents.'
  if (status === 404) return 'This server needs an update before it can show the agent directory.'
  return 'Could not load your agents. Try refreshing.'
}
