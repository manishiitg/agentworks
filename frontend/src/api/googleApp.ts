import api, { agentApi } from '../services/api'
import type {
  GoogleAppConnectRequest,
  GoogleAppStatus,
  GoogleServiceGrant,
} from '../generated/google-app'

export type {
  GoogleAppConnectRequest,
  GoogleAppStatus,
  GoogleServiceGrant,
}

// The deployment's own Google app (an admin stores one Google OAuth client for the server).
// People connect their own Google accounts through it, so nobody uploads a client file.

export const googleAppApi = {
  status: async (): Promise<GoogleAppStatus> => (await api.get('/api/human-feedback/gmail/google-app')).data,
  clients: async () => (await agentApi.listGmailOAuthClients()).clients,
  registerClient: async (name: string, json: unknown) => agentApi.createGmailOAuthClient(name, json),
  connectWithClient: async (clientName: string, req: GoogleAppConnectRequest): Promise<{ id: string; auth_url: string }> => {
    const result = (await api.post('/api/integrations/google/accounts', { ...req, action: 'connect', client_name: clientName })).data
    return { id: result.connection_id, auth_url: result.auth_url }
  },
  connect: async (req: GoogleAppConnectRequest): Promise<{ id: string; auth_url: string }> => {
    const result = (await api.post('/api/integrations/google/accounts', { ...req, action: 'connect' })).data
    return { id: result.connection_id, auth_url: result.auth_url }
  },
  reconnect: async (id: string, req: GoogleAppConnectRequest): Promise<{ id: string; auth_url: string }> => {
    const result = (await api.post('/api/integrations/google/accounts', { ...req, action: 'reconnect', connection_id: id })).data
    return { id, auth_url: result.auth_url }
  },
}
