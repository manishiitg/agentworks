// What '@agentworks/dashboard' exports besides every catalog component. With the catalog this is the one list: the
// runtime is type-checked against it, and scripts/catalog.mjs writes it for the server, which refuses other imports.
export const platformExports = [
  'components', 'RefreshButton', 'UploadZone', 'MediaGallery', 'MediaPreview', 'useDashboardRefresh',
  'createDashboardStore', 'useDashboardStore', 'useDashboardBinding', 'report', 'mount',
] as const
