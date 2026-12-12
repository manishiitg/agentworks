import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import api from '../../services/api'
import {
  clearSiblingSshMachineCache,
  extractCompanyServerHosts,
  fetchSiblingSshMachines,
  sharedCompanyServerHost,
} from './siblingSshMachines'

describe('siblingSshMachines', () => {
  beforeEach(() => {
    clearSiblingSshMachineCache()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('extracts and matches non-SSH company server hosts', () => {
    const hostsA = extractCompanyServerHosts([
      { kind: 'ssh', server: 'ssh://box-a' },
      { kind: '', server: 'https://Company.Example.com:8443/app' },
    ])
    const hostsB = extractCompanyServerHosts([
      { kind: '', server: 'https://company.example.com:8443' },
    ])
    expect(hostsA).toEqual(['company.example.com:8443'])
    expect(sharedCompanyServerHost(hostsA, hostsB)).toBe('company.example.com:8443')
    expect(sharedCompanyServerHost(hostsA, ['other.example.com'])).toBe('')
  })

  it('returns only sibling SSH machines signed in to the same company server', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url: string, config?: { connection?: string }) => {
      if (url !== '/api/desktop-connections') return { data: {} } as never
      switch (config?.connection) {
        case 'ssh-a':
          return {
            data: {
              device_id: 'dev-a',
              machine_name: 'Box A',
              connections: [{ kind: '', server: 'https://acme.example.com' }],
            },
          } as never
        case 'ssh-b':
          return {
            data: {
              device_id: 'dev-b',
              machine_name: 'Box B',
              connections: [{ kind: '', server: 'https://acme.example.com' }],
            },
          } as never
        case 'ssh-other':
          return {
            data: {
              device_id: 'dev-other',
              machine_name: 'Other Co Box',
              connections: [{ kind: '', server: 'https://other.example.com' }],
            },
          } as never
        case 'ssh-none':
          return {
            data: {
              device_id: 'dev-none',
              machine_name: 'Standalone Box',
              connections: [],
            },
          } as never
        default:
          return { data: {} } as never
      }
    })

    const result = await fetchSiblingSshMachines('ssh-a', [
      { id: 'ssh-a', name: 'Box A', kind: 'ssh' },
      { id: 'ssh-b', name: 'Box B', kind: 'ssh' },
      { id: 'ssh-other', name: 'Other Co Box', kind: 'ssh' },
      { id: 'ssh-none', name: 'Standalone Box', kind: 'ssh' },
      { id: 'srv-1', name: 'Company Server', kind: '' },
    ])

    expect(result.current?.deviceId).toBe('dev-a')
    expect(result.siblings).toEqual([
      {
        connectionId: 'ssh-b',
        deviceId: 'dev-b',
        machineName: 'Box B',
        companyServer: 'acme.example.com',
      },
    ])
  })
})
