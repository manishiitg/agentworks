interface ElectronUpdateProgress {
  status: 'idle' | 'available' | 'downloading' | 'ready' | 'error'
  version?: string
  releaseUrl?: string
  notes?: string
  percent?: number
  transferred?: number
  total?: number
  message?: string
  /** True when a background check started the download on its own. */
  auto?: boolean
  /** False when the app runs from source: it is never nudged to update (#8071). */
  packaged?: boolean
  /** For a ready update, what the growing nudge shows (#8071). */
  stage?: 'card' | 'banner' | 'snoozed'
  /** Installable releases newer than this app. */
  behind?: number
  waitingDays?: number
  /** Epoch ms until which the person asked not to be reminded. */
  snoozedUntil?: number
}

interface ElectronBridge {
  platform?: string
  getDesktopApiBaseUrl?: () => string | null
  getDesktopConnection?: () => string | null
  isNotificationWindowActive?: () => boolean
  onNotificationWindowActiveChanged?: (callback: (focused: boolean) => void) => () => void
  onNotifySound?: (callback: (payload: { event?: string; session?: string; viaOsNotification?: boolean }) => void) => () => void
  setNotifyUseSystemSound?: (useSystem: boolean) => void
  /** The window's own light or dark: 'system' follows the Mac (Match system). */
  setNativeTheme?: (source: 'system' | 'light' | 'dark') => void
  openDesktopConnection?: (id: string, route: string) => Promise<void>
  onOpenProjectInPlace?: (callback: (target: { connection: string; route: string }) => void) => () => void
  isWalkthroughDismissed?: (key: string) => boolean
  dismissWalkthrough?: (key: string) => void
  getApiBaseUrl?: () => string
  getWorkspaceApiBaseUrl?: () => string
  nativeSetupNotice?: () => Promise<boolean>
  nativeSetupNoticeSeen?: () => Promise<void>
  turnOffNativeSetup?: () => Promise<{ ok: boolean }>
  getAppVersion?: () => Promise<string>
  setDockBadge?: (text: string) => void
  setRunningActivity?: (payload: { count: number }) => void
  openExternal?: (url: string) => void
  openEditor?: (payload: { url?: string; jetbrains?: { path: string; line: number }; reveal?: string; requestId: string }) => Promise<{ ok: boolean; error?: string }>
  printToPDF?: (filename: string) => Promise<unknown>
  saveFlowImage?: (payload: Record<string, unknown>) => Promise<unknown>
  captureFlowImage?: (payload: Record<string, unknown>) => Promise<string | null>
  captureRegion?: (payload: Record<string, unknown>) => Promise<string | null>
  pickWorkflowFolder?: () => Promise<string | null>
  pickSSHKeyFile?: () => Promise<string | null>
  logRendererError?: (payload: unknown) => void
  /** Local-dev-only fire-and-forget NDJSON perf flush (#7420); absent in packaged builds. */
  flushFrontendPerf?: (entries: ReadonlyArray<Record<string, unknown>>) => void
  getUpdateState?: () => Promise<ElectronUpdateProgress | null>
  downloadUpdate?: (version?: string) => void
  checkForUpdates?: () => void
  onUpdateProgress?: (callback: (progress: ElectronUpdateProgress) => void) => (() => void)
  restartToInstall?: () => void
  snoozeUpdate?: () => void
}

interface Window {
  electronAPI?: ElectronBridge
  __APP_RUNTIME_CONFIG__?: unknown
  __ZUSTAND_DEVTOOLS__?: Record<string, unknown>
  __longTaskObserver?: PerformanceObserver
  __longTasks?: Array<{ duration: number; time: string }>
  __fpsSamples?: number[]
  getEventListeners?: (target: EventTarget) => Record<string, unknown[]>
  webkitAudioContext?: typeof AudioContext
}

interface Performance {
  readonly memory?: {
    readonly usedJSHeapSize: number
    readonly totalJSHeapSize: number
    readonly jsHeapSizeLimit: number
  }
}
