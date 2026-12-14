import { reportClientEvent } from '../../services/clientEvents'

// Stable diagnostic codes for groups (keyed by name), app paths and ordered
// sets. Never put the label, path or serialized list in a client event.
export function sidebarCode(value: string) {
  let hash = 2166136261
  for (let i = 0; i < value.length; i++) hash = Math.imul(hash ^ value.charCodeAt(i), 16777619)
  return (hash >>> 0).toString(36)
}

function eventId(id?: string) {
  return id && !/^[A-Za-z0-9._:=-]{1,160}$/.test(id) ? sidebarCode(id) : id
}

// Client-event detail accepts only short lowercase codes. Use its ID fields
// for the source project, connection (submission) and target (conversation).
export function sidebarEvent(detail: string, project?: string, connection?: string, target?: string) {
  reportClientEvent('project_menu_listed', {
    project: eventId(project), submission: eventId(connection), conversation: eventId(target), detail,
  })
}
