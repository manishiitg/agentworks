import api from '../../services/api'
import {
  notifyLinkedProjectsChanged,
  type CrewLinkedProjectItem,
  type CrewLinkedProjectsResponse,
} from '../../products/work/WorkLinkedProjectsPanel'

export interface SectionProjectRef {
  id: string
  name: string
  connectionId: string
  connectionKind?: 'local' | 'server' | 'ssh' | string
  connectionName: string
  ownedByCaller: boolean
  offline: boolean
}

export interface SectionLinkOperation {
  targetId: string
  targetName: string
  sourceProjectId: string
  sourceConnection?: string
  workspacePath: string
  /** Connection-qualified identities used for pair deduplication across machines. */
  sourceKey?: string
  targetKey?: string
  /** Optional reverse unlink on the peer machine (e.g. SSH -> Mac) so neither side keeps access. */
  peerUnlink?: {
    projectId: string
    connection?: string
    workspacePath: string
  }
}

export interface SectionLinkCandidate {
  project: SectionProjectRef
  operation?: SectionLinkOperation
  disabledReason?: string
}

export interface SectionLinkBatchResult {
  succeeded: SectionLinkOperation[]
  failed: Array<{ operation: SectionLinkOperation; message: string }>
  skipped?: Array<{ projectId: string; projectName: string; reason: string }>
}

function projectIdentityKey(ref: Pick<SectionProjectRef, 'connectionId' | 'id'>): string {
  return `${ref.connectionId || 'local'}:${ref.id}`
}

function operationPairKey(op: SectionLinkOperation): string {
  const a = op.sourceKey || `${op.sourceConnection ?? 'active'}:${op.sourceProjectId}`
  const b = op.targetKey || `${op.workspacePath}:${op.targetId}`
  return [a, b].sort().join('\x00')
}

function apiConnectionArg(connectionId: string, activeConnectionId: string): string | undefined {
  if (!connectionId || connectionId === activeConnectionId) return undefined
  if (connectionId === 'local') return ''
  return connectionId
}

function matchLinkedItem(items: CrewLinkedProjectItem[], sibling: SectionProjectRef, subject: SectionProjectRef): CrewLinkedProjectItem | undefined {
  return items.find(item => {
    if (item.id !== sibling.id) return false
    if (subject.connectionId === sibling.connectionId) {
      return !item.connection_id && !item.device_id
    }
    if (subject.connectionId === 'local' && sibling.connectionKind === 'ssh') {
      return item.connection_id === sibling.connectionId
    }
    if (subject.connectionKind === 'ssh' && sibling.connectionId === 'local') {
      return Boolean(item.device_id)
    }
    return false
  })
}

/**
 * Inspect a moved project's current links against the other projects in the target section
 * and return the unlinked siblings that can be linked (or why a sibling cannot be linked).
 */
export async function prepareSectionLinkCandidates(
  subject: SectionProjectRef,
  siblings: SectionProjectRef[],
  activeConnectionId: string,
): Promise<SectionLinkCandidate[]> {
  if (siblings.length === 0 || subject.offline || !subject.ownedByCaller) return []
  const subjectConn = apiConnectionArg(subject.connectionId, activeConnectionId)
  const { data } = await api.get<CrewLinkedProjectsResponse>(
    `/api/crews/${encodeURIComponent(subject.id)}/linked-projects`,
    { skipSessionContext: true, ...(subjectConn !== undefined ? { connection: subjectConn } : {}) },
  )
  if (data.can_edit === false) return []

  const linked = data.linked_projects || []
  const available = data.available_projects || []
  const candidates: SectionLinkCandidate[] = []

  for (const sibling of siblings) {
    if (sibling.id === subject.id && sibling.connectionId === subject.connectionId) continue
    if (matchLinkedItem(linked, sibling, subject)) continue

    if (!sibling.ownedByCaller) {
      candidates.push({
        project: sibling,
        disabledReason: `Not owned by you — ask the owner to link it, or tag #${sibling.name} in chat for one turn.`,
      })
      continue
    }
    if (sibling.offline) {
      candidates.push({
        project: sibling,
        disabledReason: `${sibling.connectionName} is offline — link it once it reconnects.`,
      })
      continue
    }

    // Same connection (Mac<->Mac, same SSH, same Server) or Mac -> SSH machine.
    const avail = matchLinkedItem(available, sibling, subject)
    if (avail?.workspace_path) {
      candidates.push({
        project: sibling,
        operation: {
          targetId: sibling.id,
          targetName: sibling.name,
          sourceProjectId: subject.id,
          sourceConnection: subjectConn,
          workspacePath: avail.workspace_path,
          sourceKey: projectIdentityKey(subject),
          targetKey: projectIdentityKey(sibling),
        },
      })
      continue
    }

    // SSH project moved into a section containing a local Mac project: initiate the
    // bidirectional link from the Mac side (which links back to the SSH project).
    if (subject.connectionKind === 'ssh' && sibling.connectionId === 'local') {
      candidates.push({
        project: sibling,
        operation: {
          targetId: subject.id,
          targetName: sibling.name,
          sourceProjectId: sibling.id,
          sourceConnection: apiConnectionArg('local', activeConnectionId),
          workspacePath: `machine:ssh:${subject.connectionId}:${subject.id}`,
          sourceKey: projectIdentityKey(sibling),
          targetKey: projectIdentityKey(subject),
        },
      })
      continue
    }

    // Mac project moved into a section containing an SSH project not yet in available_projects.
    if (subject.connectionId === 'local' && sibling.connectionKind === 'ssh') {
      candidates.push({
        project: sibling,
        operation: {
          targetId: sibling.id,
          targetName: sibling.name,
          sourceProjectId: subject.id,
          sourceConnection: subjectConn,
          workspacePath: `machine:ssh:${sibling.connectionId}:${sibling.id}`,
          sourceKey: projectIdentityKey(subject),
          targetKey: projectIdentityKey(sibling),
        },
      })
      continue
    }

    candidates.push({
      project: sibling,
      disabledReason: `Runs on ${sibling.connectionName} — tag #${sibling.name} in chat for one turn.`,
    })
  }

  return candidates
}

/**
 * Inspect which remaining siblings in a section are currently linked to the moved project.
 */
export async function prepareSectionUnlinkCandidates(
  subject: SectionProjectRef,
  siblings: SectionProjectRef[],
  activeConnectionId: string,
): Promise<SectionLinkCandidate[]> {
  if (siblings.length === 0 || subject.offline || !subject.ownedByCaller) return []
  const subjectConn = apiConnectionArg(subject.connectionId, activeConnectionId)
  const { data } = await api.get<CrewLinkedProjectsResponse>(
    `/api/crews/${encodeURIComponent(subject.id)}/linked-projects`,
    {
      skipSessionContext: true,
      params: { saved_only: '1' },
      ...(subjectConn !== undefined ? { connection: subjectConn } : {}),
    },
  )
  if (data.can_edit === false) return []

  const linked = data.linked_projects || []
  const candidates: SectionLinkCandidate[] = []

  for (const sibling of siblings) {
    if (sibling.id === subject.id && sibling.connectionId === subject.connectionId) continue
    const match = matchLinkedItem(linked, sibling, subject)
    if (!match?.workspace_path) continue
    const peerUnlink = subject.connectionKind === 'ssh' && sibling.connectionId === 'local'
      ? {
          projectId: sibling.id,
          connection: apiConnectionArg('local', activeConnectionId),
          workspacePath: `machine:ssh:${subject.connectionId}:${subject.id}`,
        }
      : undefined
    candidates.push({
      project: sibling,
      operation: {
        targetId: sibling.id,
        targetName: sibling.name,
        sourceProjectId: subject.id,
        sourceConnection: subjectConn,
        workspacePath: match.workspace_path,
        sourceKey: projectIdentityKey(subject),
        targetKey: projectIdentityKey(sibling),
        ...(peerUnlink ? { peerUnlink } : {}),
      },
    })
  }

  return candidates
}

function errorMessage(cause: unknown, fallback: string): string {
  const err = cause as { response?: { data?: { message?: string; error?: string } }; message?: string }
  return err?.response?.data?.message || err?.response?.data?.error || err?.message || fallback
}

export async function executeSectionLinkOperations(
  kind: 'link' | 'unlink',
  operations: SectionLinkOperation[],
): Promise<SectionLinkBatchResult> {
  const succeeded: SectionLinkOperation[] = []
  const failed: Array<{ operation: SectionLinkOperation; message: string }> = []

  for (const op of operations) {
    try {
      const connCfg = op.sourceConnection !== undefined ? { connection: op.sourceConnection } : {}
      if (kind === 'link') {
        const { data } = await api.post<CrewLinkedProjectsResponse>(
          `/api/crews/${encodeURIComponent(op.sourceProjectId)}/linked-projects`,
          { workspace_path: op.workspacePath },
          { skipSessionContext: true, ...connCfg },
        )
        notifyLinkedProjectsChanged(op.sourceProjectId, data)
      } else {
        const { data } = await api.delete<CrewLinkedProjectsResponse>(
          `/api/crews/${encodeURIComponent(op.sourceProjectId)}/linked-projects`,
          { skipSessionContext: true, params: { workspace_path: op.workspacePath }, ...connCfg },
        )
        if (op.peerUnlink) {
          const peerConnCfg = op.peerUnlink.connection !== undefined ? { connection: op.peerUnlink.connection } : {}
          await api.delete<CrewLinkedProjectsResponse>(
            `/api/crews/${encodeURIComponent(op.peerUnlink.projectId)}/linked-projects`,
            {
              skipSessionContext: true,
              params: { workspace_path: op.peerUnlink.workspacePath, skip_link_back: '1' },
              ...peerConnCfg,
            },
          )
        }
        notifyLinkedProjectsChanged(op.sourceProjectId, data)
      }
      notifyLinkedProjectsChanged(op.targetId)
      succeeded.push(op)
    } catch (cause) {
      failed.push({
        operation: op,
        message: errorMessage(cause, `Could not ${kind} ${op.targetName}.`),
      })
    }
  }

  return { succeeded, failed }
}

/**
 * Link all unlinked owned pairs inside an existing section (for users who created sections
 * before section linking prompts existed).
 */
export async function linkAllProjectsInSection(
  projects: SectionProjectRef[],
  activeConnectionId: string,
): Promise<SectionLinkBatchResult> {
  const succeeded: SectionLinkOperation[] = []
  const failed: Array<{ operation: SectionLinkOperation; message: string }> = []
  const skipped: Array<{ projectId: string; projectName: string; reason: string }> = []
  const seenPairs = new Set<string>()

  for (let i = 0; i < projects.length; i++) {
    const subject = projects[i]
    const rest = projects.slice(i + 1)
    if (rest.length === 0) continue
    if (!subject.ownedByCaller) {
      skipped.push({ projectId: subject.id, projectName: subject.name, reason: 'Not owned by you' })
      continue
    }
    if (subject.offline) {
      skipped.push({ projectId: subject.id, projectName: subject.name, reason: `${subject.connectionName} is offline` })
      continue
    }
    try {
      const candidates = await prepareSectionLinkCandidates(subject, rest, activeConnectionId)
      const ops: SectionLinkOperation[] = []
      for (const c of candidates) {
        if (c.disabledReason) {
          skipped.push({ projectId: c.project.id, projectName: c.project.name, reason: c.disabledReason })
          continue
        }
        if (!c.operation) continue
        const pairKey = operationPairKey(c.operation)
        if (seenPairs.has(pairKey)) continue
        seenPairs.add(pairKey)
        ops.push(c.operation)
      }
      if (ops.length === 0) continue
      const res = await executeSectionLinkOperations('link', ops)
      succeeded.push(...res.succeeded)
      failed.push(...res.failed)
    } catch (cause) {
      skipped.push({
        projectId: subject.id,
        projectName: subject.name,
        reason: errorMessage(cause, `Could not inspect links for ${subject.name}.`),
      })
    }
  }

  return { succeeded, failed, skipped }
}

/**
 * Unlink all linked pairs among projects that were in a deleted section.
 */
export async function unlinkAllProjectsInSection(
  projects: SectionProjectRef[],
  activeConnectionId: string,
): Promise<SectionLinkBatchResult> {
  const succeeded: SectionLinkOperation[] = []
  const failed: Array<{ operation: SectionLinkOperation; message: string }> = []
  const skipped: Array<{ projectId: string; projectName: string; reason: string }> = []
  const seenPairs = new Set<string>()

  for (let i = 0; i < projects.length; i++) {
    const subject = projects[i]
    const rest = projects.slice(i + 1)
    if (rest.length === 0) continue
    if (!subject.ownedByCaller) {
      skipped.push({ projectId: subject.id, projectName: subject.name, reason: 'Not owned by you' })
      continue
    }
    if (subject.offline) {
      skipped.push({ projectId: subject.id, projectName: subject.name, reason: `${subject.connectionName} is offline` })
      continue
    }
    try {
      const candidates = await prepareSectionUnlinkCandidates(subject, rest, activeConnectionId)
      const ops = candidates
        .map(c => c.operation)
        .filter((op): op is SectionLinkOperation => {
          if (!op) return false
          const pairKey = operationPairKey(op)
          if (seenPairs.has(pairKey)) return false
          seenPairs.add(pairKey)
          return true
        })
      if (ops.length === 0) continue
      const res = await executeSectionLinkOperations('unlink', ops)
      succeeded.push(...res.succeeded)
      failed.push(...res.failed)
    } catch (cause) {
      skipped.push({
        projectId: subject.id,
        projectName: subject.name,
        reason: errorMessage(cause, `Could not inspect links for ${subject.name}.`),
      })
    }
  }

  return { succeeded, failed, skipped }
}
