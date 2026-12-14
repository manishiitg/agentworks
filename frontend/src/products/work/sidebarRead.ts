// Both the connection proxy and the active workspace return HTTP failures,
// but only the latter wraps them in an Axios response.
export function sidebarStatus(error: unknown) {
  const cause = error as { response?: { status?: number }; status?: number } | null
  const status = cause?.response?.status ?? cause?.status
  return typeof status === 'number' ? status : undefined
}

export function sidebarRefused(error: unknown) {
  return [401, 403, 404, 410, 422].includes(sidebarStatus(error) ?? 0)
}

export function sidebarTransient(error: unknown) {
  const status = sidebarStatus(error)
  return !status || status === 408 || status === 429 || status >= 500
}
