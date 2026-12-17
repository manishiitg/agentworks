import axios from 'axios';
import { getApiBaseUrl, getAuthToken } from '../services/api';
import type {
  CompanyKeyItem,
  CompanyKeyNotice,
  CompanyKeyNoticesRequest,
  CompanyKeyNoticesResponse,
  CompanyKeyTarget,
  CompanyKeys,
  CompanyKeysMoveRequest,
  CompanyKeysMoveResponse,
  GlobalSecretEntry,
  SaveCompanyKeyRequest,
  SaveGlobalSecretRequest,
  SecretDecryptRequest,
  SecretEncryptRequest,
  SecretEncryptResponse,
  SecretSources,
  SecretValueResponse,
  SecretsSuccessResponse,
  StoreProjectSecretRequest,
  UpdateCompanyKeyAccessRequest,
} from '../generated/secrets';

// Wire types are generated from agent_go/pkg/apicontract/secrets.go.
export type {
  CompanyKeyItem,
  CompanyKeyNotice,
  CompanyKeyNoticesRequest,
  CompanyKeyNoticesResponse,
  CompanyKeyTarget,
  CompanyKeys,
  GlobalSecretEntry,
  SecretSourceRow,
  SecretSources,
} from '../generated/secrets';

const API_BASE_URL = getApiBaseUrl();

const api = axios.create({
  baseURL: API_BASE_URL,
  headers: {
    'Content-Type': 'application/json',
  },
});

// Add auth token interceptor
api.interceptors.request.use((config) => {
  const authToken = getAuthToken()
  if (authToken && config.headers) {
    config.headers['Authorization'] = `Bearer ${authToken}`
  }
  return config
})

export const secretsApi = {
  getSecretSources: async (workspacePath: string): Promise<SecretSources> => {
    const response = await api.get('/api/secrets/workflow/sources', { params: { workspace_path: workspacePath } });
    return response.data;
  },
  /** Company keys: one list for everyone on the server (administrators also get what the one-time move would change). */
  getCompanyKeys: async (): Promise<CompanyKeys> => {
    const response = await api.get('/api/vault/company-keys');
    return response.data;
  },
  /** The one-time move: today's group keys become company keys, except leaveOut (into the admin's own vault). */
  moveCompanyKeys: async (leaveOut: string[]): Promise<CompanyKeysMoveResponse> => {
    const body: CompanyKeysMoveRequest = { leave_out: leaveOut };
    const response = await api.post('/api/vault/company-keys', body);
    return response.data;
  },
  /** Save or rotate an Organization Vault key with optional Org / Team / User access scope (#8697). */
  saveCompanyKey: async (
    name: string,
    value: string,
    scope?: { access?: 'organization' | 'scoped'; allowed_teams?: string[]; allowed_users?: string[] },
  ): Promise<CompanyKeyItem> => {
    const { encrypted } = await secretsApi.encrypt(value);
    const body: SaveCompanyKeyRequest = {
      encrypted_value: encrypted,
      access: scope?.access,
      allowed_teams: scope?.allowed_teams,
      allowed_users: scope?.allowed_users,
    };
    const response = await api.put(`/api/vault/company-keys/${encodeURIComponent(name)}`, body);
    return response.data;
  },
  /** Update who can use an Organization Vault key without modifying its value (#8697). */
  updateCompanyKeyAccess: async (
    name: string,
    access: 'organization' | 'scoped',
    allowedTeams: string[] = [],
    allowedUsers: string[] = [],
  ): Promise<CompanyKeyItem> => {
    const body: UpdateCompanyKeyAccessRequest = {
      access,
      allowed_teams: allowedTeams,
      allowed_users: allowedUsers,
    };
    const response = await api.put(`/api/vault/company-keys/${encodeURIComponent(name)}/access`, body);
    return response.data;
  },
  /** Delete an Organization Vault key (#8697). */
  deleteCompanyKey: async (name: string): Promise<void> => {
    await api.delete(`/api/vault/company-keys/${encodeURIComponent(name)}`);
  },
  /** Read or dismiss/apply pending chat-area notices for Organization Vault keys (#8697). */
  companyKeyNotices: async (req: CompanyKeyNoticesRequest): Promise<CompanyKeyNoticesResponse> => {
    const response = await api.post('/api/vault/company-keys/notices', req);
    return response.data;
  },
  saveGlobalSecret: async (name: string, value: string): Promise<void> => {
    const { encrypted } = await secretsApi.encrypt(value);
    const body: SaveGlobalSecretRequest = { name, encrypted_value: encrypted };
    await api.put('/api/secrets/global', body);
  },
  deleteGlobalSecret: async (name: string): Promise<void> => {
    await api.delete('/api/secrets/global', { params: { name } });
  },
  revealGlobalSecret: async (name: string): Promise<SecretValueResponse> => {
    const response = await api.get('/api/secrets/global/reveal', { params: { name } });
    return response.data;
  },
  // A project key must be encrypted by the server that stores it: the ciphertext only opens there (#7990). Naming the
  // project's workspace_path sends this request to the same server as storeWorkflowSecret; the server ignores it.
  encrypt: async (value: string, workspacePath?: string): Promise<SecretEncryptResponse> => {
    const body: SecretEncryptRequest = workspacePath ? { value, workspace_path: workspacePath } : { value };
    const response = await api.post('/api/secrets/encrypt', body);
    return response.data;
  },

  decrypt: async (encrypted: string): Promise<SecretValueResponse> => {
    const body: SecretDecryptRequest = { encrypted };
    const response = await api.post('/api/secrets/decrypt', body);
    return response.data;
  },

  getGlobalSecrets: async (manage = false): Promise<GlobalSecretEntry[]> => {
    const response = await api.get('/api/secrets/global', { params: manage ? { manage: true } : {} });
    return response.data;
  },

  // Saves a project's secret in its owner's Vault (My accounts) and uses it in the project.
  storeWorkflowSecret: async (workspacePath: string, name: string, encryptedValue: string): Promise<SecretsSuccessResponse> => {
    const body: StoreProjectSecretRequest = { workspace_path: workspacePath, name, encrypted_value: encryptedValue };
    const response = await api.put('/api/secrets/workflow/store', body);
    return response.data;
  },

  // Stops a project using a secret; its value stays in the owner's Vault.
  deleteWorkflowSecret: async (workspacePath: string, name: string): Promise<SecretsSuccessResponse> => {
    const response = await api.delete(`/api/secrets/workflow/store/${encodeURIComponent(name)}`, {
      params: { workspace_path: workspacePath },
    });
    return response.data;
  },
};

export default secretsApi;
