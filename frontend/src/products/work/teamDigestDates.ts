/** A daily summary's date as people read it: Today, Yesterday, or the date itself. */
export function formatDigestDateLabel(isoDate: string): string {
  const now = new Date()
  const today = now.toISOString().slice(0, 10)
  const yesterday = new Date(now.getTime() - 86400000).toISOString().slice(0, 10)
  if (isoDate === today) return 'Today'
  if (isoDate === yesterday) return 'Yesterday'
  return isoDate
}
