import { readWorkspaceViewPreference, writeWorkspaceViewPreference } from '../utils/workspaceViewPreference'
import { create } from 'zustand'
import { WORKFLOW_REPORT_REFRESH_EVENT } from '../components/workflow/reportRefreshEvent'
import type { WorkflowPhase, ExecutionOptions, VariablesManifest } from '../services/api-types'
import type { WorkshopMode } from '../commands/types'

// Interactive automation chats always use Workshop. Run remains a backend
// execution mode for bot and scheduled routes, but is not selectable or
// restored by the frontend.
function migrateWorkshopMode(raw: unknown): WorkshopMode {
  void raw
  return 'workshop'
}

function migrateWorkshopModeMap(raw: unknown): Record<string, WorkshopMode> {
  if (!raw || typeof raw !== 'object') return {}
  const out: Record<string, WorkshopMode> = {}
  for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
    out[k] = migrateWorkshopMode(v)
  }
  return out
}
import { ExecutionStrategy } from '../services/api-types'
import { agentApi } from '../services/api'
import { useGlobalPresetStore } from './useGlobalPresetStore'
import { resolveGroupFolderPath } from '../utils/workflowUtils'
import { getRawActiveWorkspaceId, getWorkspaceScopedStorageKey } from './useWorkspaceConnectionStore'
import {
  getWorkspaceView,
  isCanvasView,
  normalizeCanvasViewId,
  normalizeWorkspaceViewId,
  type CanvasViewId,
  type WorkspaceViewId,
} from '../components/workflow/workspaceViews'
import { useAppStore } from './useAppStore'
import { useWorkspaceViewTargetStore } from './useWorkspaceViewTargetStore'

// The set of views lives in one place: components/workflow/workspaceViews.ts.
export type WorkflowWorkspaceView = WorkspaceViewId | null

const SELECTED_GROUP_IDS_KEY = 'workflow_selected_group_ids'
const CURRENT_RUNNING_GROUP_ID_KEY = 'workflow_current_running_group_id'
const SELECTED_RUN_FOLDER_KEY = 'workflow_selected_run_folder'
const WORKSHOP_MODE_BY_PRESET_KEY = 'workflow_workshop_mode_by_preset'
const WORKFLOW_UI_STATE_BY_PRESET_KEY = 'workflow_ui_state_by_preset'
// Legacy keys: read once for migration, never written. `canvasViewMode` and
// the per-preset view map both folded into WORKFLOW_UI_STATE_BY_PRESET_KEY.
const LEGACY_CANVAS_VIEW_MODE_KEY = 'workflow_canvas_view_mode'
const LEGACY_WORKSPACE_VIEW_BY_PRESET_KEY = 'workflow_workspace_view_by_preset'

function workflowStorageKey(key: string): string {
  return getWorkspaceScopedStorageKey(key)
}

function getWorkflowStorageItem(key: string): string | null {
  const scoped = window.localStorage.getItem(workflowStorageKey(key))
  if (scoped !== null) return scoped

  // Preserve existing local users' state after introducing workspace scoping.
  if (getRawActiveWorkspaceId() === 'local') {
    return window.localStorage.getItem(key)
  }
  return null
}

function setWorkflowStorageItem(key: string, value: string): void {
  window.localStorage.setItem(workflowStorageKey(key), value)
}

function removeWorkflowStorageItem(key: string): void {
  window.localStorage.removeItem(workflowStorageKey(key))
}

// Which pane gets ~75% of the split. 'preview' = report/plan/workspace canvas,
// 'chat' = the chat/agents/terminal column. Drives focus-follows-click sizing.
export type FocusedPane = 'chat' | 'preview'

type PersistedWorkflowUIState = {
  showChatArea?: boolean
  showWorkspacePane?: boolean
  workflowWorkspaceView?: WorkflowWorkspaceView
  /** The canvas view (Plan or Report) to fall back to when no explicit view is set. */
  lastCanvasView?: CanvasViewId
  focusedPane?: FocusedPane
}

function normalizeWorkflowWorkspaceView(view: unknown): WorkflowWorkspaceView {
  return normalizeWorkspaceViewId(view)
}

// Legacy read only: the per-preset view now lives in the ui-state map. Old
// saves that only have this key still restore through it.
function loadLegacyWorkspaceViewByPreset(): Record<string, WorkflowWorkspaceView> {
  try {
    const saved = getWorkflowStorageItem(LEGACY_WORKSPACE_VIEW_BY_PRESET_KEY)
    if (saved) {
      const parsed = JSON.parse(saved)
      if (parsed && typeof parsed === 'object') {
        const out: Record<string, WorkflowWorkspaceView> = {}
        for (const [presetId, rawView] of Object.entries(parsed as Record<string, unknown>)) {
          out[presetId] = normalizeWorkflowWorkspaceView(rawView)
        }
        return out
      }
    }
  } catch (error) {
    console.error('[WorkflowStore] Failed to load workspaceViewByPreset:', error)
  }
  return {}
}

function loadWorkflowUIStateByPreset(): Record<string, PersistedWorkflowUIState> {
  try {
    const saved = getWorkflowStorageItem(WORKFLOW_UI_STATE_BY_PRESET_KEY)
    if (!saved) return {}
    const parsed = JSON.parse(saved)
    if (!parsed || typeof parsed !== 'object') return {}
    const out: Record<string, PersistedWorkflowUIState> = {}
    for (const [presetId, raw] of Object.entries(parsed as Record<string, unknown>)) {
      if (!raw || typeof raw !== 'object') continue
      const candidate = raw as Record<string, unknown>
      out[presetId] = {
        showChatArea: typeof candidate.showChatArea === 'boolean' ? candidate.showChatArea : undefined,
        showWorkspacePane: typeof candidate.showWorkspacePane === 'boolean' ? candidate.showWorkspacePane : undefined,
        workflowWorkspaceView: normalizeWorkflowWorkspaceView(candidate.workflowWorkspaceView) ?? undefined,
        // Legacy saves stored this as `canvasViewMode` (which also allowed
        // log/soul/plan); read either field, normalized to Plan or Report.
        lastCanvasView: normalizeCanvasViewId(candidate.lastCanvasView ?? candidate.canvasViewMode),
        focusedPane:
          candidate.focusedPane === 'chat' || candidate.focusedPane === 'preview'
            ? candidate.focusedPane as FocusedPane
            : undefined,
      }
    }
    return out
  } catch (error) {
    console.error('[WorkflowStore] Failed to load workflowUIStateByPreset:', error)
    return {}
  }
}

function workflowViewProduct(): 'agentworks' { return 'agentworks' }

function readWorkflowWorkspaceView(presetId: string): WorkflowWorkspaceView {
  return readWorkspaceViewPreference(workflowViewProduct(), presetId, normalizeWorkflowWorkspaceView, () => {
    const saved = loadWorkflowUIStateByPreset()[presetId]
    return saved?.workflowWorkspaceView ?? saved?.lastCanvasView ?? loadLegacyWorkspaceViewByPreset()[presetId] ?? null
  })
}

function persistWorkflowUIStateForPreset(
  presetId: string | null,
  patch: PersistedWorkflowUIState,
) {
  if (!presetId) return
  try {
    const current = loadWorkflowUIStateByPreset()
    const next = {
      ...current[presetId],
      ...patch,
      workflowWorkspaceView:
        patch.workflowWorkspaceView === undefined
          ? current[presetId]?.workflowWorkspaceView
          : normalizeWorkflowWorkspaceView(patch.workflowWorkspaceView),
    }
    if (patch.workflowWorkspaceView !== undefined || patch.lastCanvasView !== undefined) {
      const view = normalizeWorkflowWorkspaceView(next.workflowWorkspaceView) ?? next.lastCanvasView ?? null
      writeWorkspaceViewPreference(workflowViewProduct(), presetId, view)
    }
    current[presetId] = next
    setWorkflowStorageItem(WORKFLOW_UI_STATE_BY_PRESET_KEY, JSON.stringify(current))
  } catch (error) {
    console.error('[WorkflowStore] Failed to save workflowUIStateByPreset:', error)
  }
}
// NOTE: Running workflows logic has been moved to useRunningWorkflowsStore.ts
// This store now focuses on workflow execution state and configuration

export interface RunFolder {
  name: string
}

// Per-preset workflow state — isolated so switching presets doesn't cross-contaminate
export interface PresetWorkflowState {
  selectedRunFolder: string | null
  showChatArea: boolean
  showWorkspacePane: boolean
  workflowWorkspaceView: WorkflowWorkspaceView
  focusedPane: FocusedPane
  selectedGroupIds: string[]
  currentRunningGroupId: string | null
}

function createDefaultPresetState(): PresetWorkflowState {
  return {
    selectedRunFolder: null,
    showChatArea: true,
    showWorkspacePane: true,
    workflowWorkspaceView: null,
    focusedPane: 'preview',
    selectedGroupIds: [],
    currentRunningGroupId: null,
  }
}

// Snapshot current flat fields into a PresetWorkflowState object
function snapshotPresetState(state: WorkflowStore): PresetWorkflowState {
  return {
    selectedRunFolder: state.selectedRunFolder,
    showChatArea: state.showChatArea,
    showWorkspacePane: state.showWorkspacePane,
    workflowWorkspaceView: state.workflowWorkspaceView,
    focusedPane: state.focusedPane,
    selectedGroupIds: state.selectedGroupIds,
    currentRunningGroupId: state.currentRunningGroupId,
  }
}

interface WorkflowStore {
  // === CONSTANTS (loaded once from API) ===
  phases: WorkflowPhase[]
  isLoadingPhases: boolean
  phasesError: string | null
  phasesInitialized: boolean
  // Promise to prevent duplicate API calls during concurrent access
  _loadPhasesPromise: Promise<void> | null

  // === EXECUTION STATE (per workflow session) ===
  // Run folder management
  runFolders: RunFolder[]
  selectedRunFolder: string | null // Folder name or null

  // Variables manifest (for batch execution with multiple groups)
  variablesManifest: VariablesManifest | null

  // Track current preset ID to detect page reload vs preset switch
  _currentPresetId: string | null
  _currentViewProduct: 'agentworks' | null
  // Per-preset state map — saves/restores state when switching between workflows
  _presetStates: Record<string, PresetWorkflowState>

  // Selected group IDs for execution (multi-select)
  selectedGroupIds: string[] // Array of group IDs to execute

  // Current running group (for batch execution)
  currentRunningGroupId: string | null

  // UI state
  showChatArea: boolean
  showWorkspacePane: boolean
  workflowWorkspaceView: WorkflowWorkspaceView
  /** What to focus inside the open view — a report tab, a plan step, a file path.
   * The token lets the same target fire twice. Views that cannot focus ignore it. */
  workspaceViewTarget: { view: WorkspaceViewId | 'memory'; target: string; token: number } | null
  focusedPane: FocusedPane // Which pane gets ~75% — 'preview' (canvas) or 'chat'
  // The canvas view (Plan or Report) the pane shows when workflowWorkspaceView
  // is null, and returns to when leaving Files. Recorded by openWorkspaceView.
  lastCanvasView: CanvasViewId

  // === WORKFLOW MODE STATE ===
  workflowMode: 'plan'
  workshopMode: WorkshopMode
  workshopModeByPreset: Record<string, WorkshopMode>
  setWorkshopMode: (mode: WorkshopMode) => void

  // === ACTIONS ===
  // Constants
  loadPhases: () => Promise<void>
  setPhases: (phases: WorkflowPhase[]) => void
  getDefaultPhase: () => string

  // Run folders
  setRunFolders: (folders: RunFolder[]) => void

  // Execution options
  buildExecutionOptions: () => ExecutionOptions

  // Variables manifest
  setVariablesManifest: (manifest: VariablesManifest | null) => void

  // Restore selection state from localStorage (called after API load completes)
  restoreSelectionFromLocalStorage: () => void

  // UI
  setShowChatArea: (show: boolean) => void
  setShowWorkspacePane: (show: boolean) => void
  setFocusedPane: (pane: FocusedPane) => void
  /** Show the workspace pane on `view` -- the one way to navigate the pane
   * (toolbar buttons, chat file links, jump-to-plan). Records Plan/Report as
   * `lastCanvasView` and un-minimizes the workspace for Files. */
  openWorkspaceView: (view: WorkspaceViewId, target?: string) => void
  /** Reload whatever the workspace pane is showing: the report re-reads its
   * HTML, every other view remounts and refetches. Used when the agent opens
   * a view that is already on screen after changing what it shows. */
  refreshWorkspaceView: (target?: string) => void

  // Workflow Mode Actions
  setWorkflowMode: (mode: 'plan') => void

  // Persistence (localStorage)
  saveSettings: () => void
  // Switch to a new preset - resets context and loads settings in one update
  switchToPreset: (presetId: string) => void
}

export const useWorkflowStore = create<WorkflowStore>()(
    (set, get) => ({
      // === Initial State ===
      workspaceViewTarget: null,
      // Constants
      phases: [],
      isLoadingPhases: false,
      phasesError: null,
      phasesInitialized: false,
      _loadPhasesPromise: null,

      // Run folders
      runFolders: [],
      // Selected run folder (persists across page refreshes via localStorage)
      // Can be stored in combined format: { groupIds: [...], runFolder: "..." } or separate key
      selectedRunFolder: (() => {
        try {
          // First try combined format
          const groupData = getWorkflowStorageItem(SELECTED_GROUP_IDS_KEY)
          if (groupData) {
            const parsed = JSON.parse(groupData)
            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed) && parsed.runFolder) {
              return parsed.runFolder
            }
          }
          // Fallback to separate key
          const saved = getWorkflowStorageItem(SELECTED_RUN_FOLDER_KEY)
          if (saved) {
            return saved
          }
        } catch (error) {
          console.error('[WorkflowStore] Failed to load selectedRunFolder:', error)
        }
        return null
      })(),

      // Variables manifest
      variablesManifest: null,

      // Track current preset ID to detect page reload vs preset switch
      _currentPresetId: null as string | null,
      _currentViewProduct: null,
      _presetStates: {} as Record<string, PresetWorkflowState>,

      // Selected group IDs (persists across page refreshes via localStorage)
      // Now stored in combined format: { groupIds: [...], runFolder: "..." }
      selectedGroupIds: (() => {
        try {
          const saved = getWorkflowStorageItem(SELECTED_GROUP_IDS_KEY)
          if (saved) {
            const parsed = JSON.parse(saved)
            // Handle new format: { groupIds: [...], runFolder: "..." }
            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
              if (Array.isArray(parsed.groupIds)) {
                return parsed.groupIds
              }
            }
            // Handle old format: just array of groupIds
            else if (Array.isArray(parsed)) {
              return parsed
            }
          }
        } catch (error) {
          console.error('[WorkflowStore] Failed to load selectedGroupIds:', error)
        }
        return []
      })(),

      // Current running group (persists across page refreshes via localStorage)
      currentRunningGroupId: (() => {
        try {
          const saved = getWorkflowStorageItem(CURRENT_RUNNING_GROUP_ID_KEY)
          if (saved) {
            return saved
          }
        } catch (error) {
          console.error('[WorkflowStore] Failed to load currentRunningGroupId from localStorage:', error)
        }
        return null
      })(),

      // UI state
      showChatArea: false,
      showWorkspacePane: false,
      workflowWorkspaceView: null,
      focusedPane: 'preview',
      // Seeded once from the legacy global canvas-view key; per-preset restore
      // (switchToPreset) overrides it from the ui-state map.
      lastCanvasView: (() => {
        try {
          return normalizeCanvasViewId(getWorkflowStorageItem(LEGACY_CANVAS_VIEW_MODE_KEY)) ?? 'report'
        } catch {
          return 'report'
        }
      })(),

      // === Workflow Mode State ===
      workflowMode: 'plan',
      workshopMode: 'workshop' as const,
      workshopModeByPreset: (() => {
        try {
          const saved = getWorkflowStorageItem(WORKSHOP_MODE_BY_PRESET_KEY)
          if (saved) {
            // Migrate any persisted legacy mode values from the older persona set.
            return migrateWorkshopModeMap(JSON.parse(saved))
          }
        } catch (error) {
          console.error('[WorkflowStore] Failed to load workshopModeByPreset:', error)
        }
        return {}
      })(),
      setWorkshopMode: (mode: WorkshopMode) => {
        const normalizedMode = migrateWorkshopMode(mode)
        const presetId = useGlobalPresetStore.getState().activePresetIds.workflow
        set((state) => {
          const updated = presetId
            ? { ...state.workshopModeByPreset, [presetId]: normalizedMode }
            : state.workshopModeByPreset
          if (presetId) {
            try {
              setWorkflowStorageItem(WORKSHOP_MODE_BY_PRESET_KEY, JSON.stringify(updated))
            } catch (error) {
              console.error('[WorkflowStore] Failed to save workshopModeByPreset:', error)
            }
          }
          // Workflow workshop personas all live under workflowMode='plan'.
          // Eval/output editing happens inside Builder mode now.
          return {
            workshopMode: normalizedMode,
            workflowMode: 'plan' as const,
            workshopModeByPreset: updated,
          }
        })
      },

      // Global step override

      // === Actions ===

      // Load phases from backend (with deduplication)
      loadPhases: async () => {
        const state = get()

        // If already initialized, return immediately
        if (state.phasesInitialized) {
          return
        }

        // If a load is already in progress, wait for it
        if (state._loadPhasesPromise) {
          return state._loadPhasesPromise
        }

        // Create and store the promise to prevent duplicate calls
        const loadPromise = (async () => {
          set({ isLoadingPhases: true, phasesError: null })

          try {
            const response = await agentApi.getWorkflowConstants()
            if (response.success) {
              const phases = response.constants?.phases || []
              set({
                phases: phases,
                isLoadingPhases: false,
                phasesInitialized: true,
                _loadPhasesPromise: null
              })
            } else {
              throw new Error(response.message || 'Failed to load workflow constants')
            }
          } catch (error) {
            console.error('[WorkflowStore] Failed to load phases:', error)
            set({
              phasesError: error instanceof Error ? error.message : 'Failed to load phases',
              isLoadingPhases: false,
              _loadPhasesPromise: null
            })
          }
        })()

        set({ _loadPhasesPromise: loadPromise })
        return loadPromise
      },

      setPhases: (phases: WorkflowPhase[]) => {
        set({
          phases: phases,
          phasesInitialized: true
        })
      },

      getDefaultPhase: () => {
        const phases = get().phases
        return phases.length > 0 ? phases[0].id : 'planning'
      },

      setRunFolders: (folders: RunFolder[]) => {
        set({ runFolders: folders })
      },

      // Build execution options from current state
      buildExecutionOptions: () => {
        const state = get()

        // Runs always start from the beginning — resume-from-step logic has been removed.
        const executionStrategy: string = ExecutionStrategy.START_FROM_BEGINNING_NO_HUMAN
        // Resolve the specific group folder path for phases that need context
        // Uses utility function to consolidate logic
        const activePreset = useGlobalPresetStore.getState().getActivePreset('workflow')
        const resolvedRunFolder = resolveGroupFolderPath({
          currentRunningGroupId: state.currentRunningGroupId,
          selectedRunFolder: state.selectedRunFolder,
          selectedGroupIds: state.selectedGroupIds,
          manifest: state.variablesManifest
        })

        const options: ExecutionOptions = {
          selected_run_folder: resolvedRunFolder,
          execution_strategy: executionStrategy,
          workshop_mode: (() => {
            const presetId = useGlobalPresetStore.getState().activePresetIds.workflow
            return (presetId && state.workshopModeByPreset[presetId]) || state.workshopMode
          })(),
          save_validation_responses: true,
        }

        // A saved set fills inputs for one invocation. Omission uses defaults.
        if (state.selectedGroupIds.length === 1) {
          options.input_preset = state.selectedGroupIds[0]
        }

        // Read feature toggles from preset and include when disabled (backend defaults to enabled)
        const presetLLMConfig = activePreset?.llmConfig

        if (presetLLMConfig?.use_knowledgebase === false) {
          options.enable_knowledgebase = false
        }

        return options
      },

      setVariablesManifest: (manifest: VariablesManifest | null) => {
        set({ variablesManifest: manifest })
      },

      // Restore selection state from localStorage (called after API load completes)
      // Load per-preset settings from localStorage (selectedRunFolder, selectedGroupIds, currentRunningGroupId)
      restoreSelectionFromLocalStorage: () => {
        try {
          let hasChanges = false
          const updates: Partial<WorkflowStore> = {}
          const currentPresetId = get()._currentPresetId
          let canRestoreLegacyKeys = true

          // Restore selectedGroupIds and selectedRunFolder from combined storage
          const savedGroupData = getWorkflowStorageItem(SELECTED_GROUP_IDS_KEY)
          if (savedGroupData) {
            const parsed = JSON.parse(savedGroupData)
            // Handle new format: { groupIds: [...], runFolder: "..." }
            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
              const storedPresetId = typeof parsed.presetId === 'string' ? parsed.presetId : null
              const presetMatches = !currentPresetId || !storedPresetId || storedPresetId === currentPresetId
              canRestoreLegacyKeys = !storedPresetId

              if (presetMatches) {
                if (Array.isArray(parsed.groupIds) && parsed.groupIds.length > 0) {
                  updates.selectedGroupIds = parsed.groupIds
                  hasChanges = true
                }
                if (parsed.runFolder) {
                  updates.selectedRunFolder = parsed.runFolder
                  hasChanges = true
                }
              }
              // Note: startPoint is intentionally NOT restored - calculated from progress
            }
            // Handle old format: just array of groupIds (backward compatibility)
            else if (Array.isArray(parsed) && parsed.length > 0 && !currentPresetId) {
              updates.selectedGroupIds = parsed
              hasChanges = true
            }
          }

          // Also check separate runFolder key (backward compatibility)
          if (!updates.selectedRunFolder && canRestoreLegacyKeys && !currentPresetId) {
            const savedRunFolder = getWorkflowStorageItem(SELECTED_RUN_FOLDER_KEY)
            if (savedRunFolder) {
              updates.selectedRunFolder = savedRunFolder
              hasChanges = true
            }
          }

          // Restore currentRunningGroupId
          const savedCurrentGroup = canRestoreLegacyKeys && !currentPresetId
            ? getWorkflowStorageItem(CURRENT_RUNNING_GROUP_ID_KEY)
            : null
          if (savedCurrentGroup) {
            updates.currentRunningGroupId = savedCurrentGroup
            hasChanges = true
          }

          if (hasChanges) {
            set(updates)
          }
        } catch (error) {
          console.error('[WorkflowStore] Failed to restore selection from localStorage:', error)
        }
      },

      setShowChatArea: (show: boolean) => {
        if (get().showChatArea === show) return
        const presetId = useGlobalPresetStore.getState().activePresetIds.workflow ?? get()._currentPresetId
        const currentWorkspacePane = get().showWorkspacePane
        persistWorkflowUIStateForPreset(presetId ?? null, {
          showChatArea: show,
          showWorkspacePane: currentWorkspacePane,
        })
        set(state => ({
          showChatArea: show,
          showWorkspacePane: state.showWorkspacePane,
        }))
      },

      setShowWorkspacePane: (show: boolean) => {
        const effectiveShow = get().showChatArea ? show : true
        const presetId = useGlobalPresetStore.getState().activePresetIds.workflow ?? get()._currentPresetId
        persistWorkflowUIStateForPreset(presetId ?? null, { showWorkspacePane: effectiveShow })
        set(state => ({
          showWorkspacePane: state.showChatArea ? show : true
        }))
      },

      setFocusedPane: (pane: FocusedPane) => {
        if (get().focusedPane === pane) return
        // Transient — intentionally NOT persisted; every workflow open defaults
        // back to 'preview' (report-large) regardless of last session's focus.
        set({ focusedPane: pane })
      },

      openWorkspaceView: (view: WorkspaceViewId, target?: string) => {
        const automationTarget = view === 'schedules'
          ? 'schedules'
          : view === 'webhooks'
            ? 'triggers'
            : undefined
        const resolvedView: WorkspaceViewId = automationTarget ? 'workshop' : view
        const resolvedTarget = target?.trim() || automationTarget
        const kind = getWorkspaceView(resolvedView).kind
        if (resolvedTarget) {
          useWorkspaceViewTargetStore.getState().setWorkspaceViewTarget(resolvedView, resolvedTarget)
          set({ workspaceViewTarget: useWorkspaceViewTargetStore.getState().workspaceViewTarget })
        }
        const presetId = useGlobalPresetStore.getState().activePresetIds.workflow ?? get()._currentPresetId
        if (kind === 'preview' && isCanvasView(resolvedView)) {
          persistWorkflowUIStateForPreset(presetId ?? null, { lastCanvasView: resolvedView })
          set({ lastCanvasView: resolvedView })
        }
        const normalizedView = normalizeWorkflowWorkspaceView(resolvedView)
        persistWorkflowUIStateForPreset(presetId ?? null, { workflowWorkspaceView: normalizedView })
        set({ workflowWorkspaceView: normalizedView })
        get().setShowWorkspacePane(true)
        // Narrow workflow layouts show one content pane at a time. Selecting
        // any workspace destination should reveal that pane; md+ ignores this
        // focus for visibility and continues to show the split layout.
        get().setFocusedPane('preview')
        useAppStore.getState().setWorkspaceMinimized(resolvedView !== 'files')
      },

      refreshWorkspaceView: (target?: string) => {
        const view = get().workflowWorkspaceView ?? get().lastCanvasView
        if (target && target.trim()) {
          useWorkspaceViewTargetStore.getState().setWorkspaceViewTarget(view, target.trim())
          set({ workspaceViewTarget: useWorkspaceViewTargetStore.getState().workspaceViewTarget })
        }
        // The report view keeps its HTML in its own state and listens for this.
        window.dispatchEvent(new Event(WORKFLOW_REPORT_REFRESH_EVENT))
      },

      // Workflow Mode Actions
      // workflowMode='plan' is the only value; all workshop modes live under it.
      setWorkflowMode: (_mode: 'plan') => {
        const presetId = useGlobalPresetStore.getState().activePresetIds.workflow
        set(state => {
          const normalizedMode = 'plan' as const
          const rememberedForPreset = presetId ? state.workshopModeByPreset[presetId] : undefined
          const resolvedWorkshopMode: WorkshopMode =
            migrateWorkshopMode(rememberedForPreset ?? state.workshopMode)
          const updated = presetId
            ? {
                ...state.workshopModeByPreset,
                [presetId]: resolvedWorkshopMode,
              }
            : state.workshopModeByPreset
          if (presetId) {
            try {
              setWorkflowStorageItem(WORKSHOP_MODE_BY_PRESET_KEY, JSON.stringify(updated))
            } catch (error) {
              console.error('[WorkflowStore] Failed to save workshopModeByPreset:', error)
            }
          }
          return {
            workflowMode: normalizedMode,
            workshopMode: resolvedWorkshopMode,
            workshopModeByPreset: updated,
          }
        })
      },

      // Save current settings to localStorage for a preset
      // NOTE: No longer saves settings to localStorage - removed all persistence
      saveSettings: () => {
        // No-op: Settings are no longer persisted
      },

      // Switch to a new preset - combines reset and load into a single set() call
      // This avoids multiple re-renders that would occur with separate reset + load calls
      switchToPreset: (presetId: string) => {
        if (!presetId) return

        // Check if localStorage has data for the same preset (page reload scenario)
        let storedPresetId: string | null = null
        try {
          const groupDataStr = getWorkflowStorageItem(SELECTED_GROUP_IDS_KEY)
          if (groupDataStr) {
            const parsed = JSON.parse(groupDataStr)
            if (parsed && typeof parsed === 'object' && parsed.presetId) {
              storedPresetId = parsed.presetId
            }
          }
        } catch {
          // Ignore parse errors
        }

        const viewProduct = workflowViewProduct()
        const isSamePreset = storedPresetId === presetId
        const persistedUIState = loadWorkflowUIStateByPreset()[presetId] ?? {}

        try {
          const currentState = get()
          const oldPresetId = currentState._currentPresetId

          // If already on this preset, skip
          if (oldPresetId === presetId) {
            if (currentState._currentViewProduct !== viewProduct) {
              const view = readWorkflowWorkspaceView(presetId) ?? 'report'
              set({ workflowWorkspaceView: view, _currentViewProduct: viewProduct,
                ...(isCanvasView(view) ? { lastCanvasView: view } : {}) })
            }
            return
          }

          console.log(`%c[WorkflowStore] switchToPreset: ${oldPresetId?.slice(0,8)} → ${presetId?.slice(0,8)}`, 'color: #2196F3; font-weight: bold')
          console.time(`[WorkflowStore] switchToPreset-${presetId?.slice(0,8)}`)
          const restoredWorkshopMode = migrateWorkshopMode(
            currentState.workshopModeByPreset[presetId] ?? currentState.workshopMode
          )

          // Save current flat state into the old preset's slot before switching
          if (oldPresetId && oldPresetId !== presetId) {
            const snapshot = snapshotPresetState(currentState)
            set((state) => ({
              _presetStates: { ...state._presetStates, [oldPresetId]: snapshot }
            }))
          }

          // If switching to the SAME preset (page reload), preserve localStorage
          if (isSamePreset) {
            set({
              runFolders: [],
              variablesManifest: null,
              showChatArea: true,
              showWorkspacePane: true,
              workflowWorkspaceView:
                readWorkflowWorkspaceView(presetId) ?? 'report',
              focusedPane: 'preview',
              ...(persistedUIState.lastCanvasView ? { lastCanvasView: persistedUIState.lastCanvasView } : {}),
              workshopMode: restoredWorkshopMode,
              workflowMode: 'plan',
              _currentPresetId: presetId,
              _currentViewProduct: viewProduct
            } as Partial<WorkflowStore>)
            return
          }

          // Restore saved state for the new preset, or use defaults
          const savedState = currentState._presetStates[presetId]
          const restored = savedState ?? createDefaultPresetState()

          const persistedWorkspaceView =
            readWorkflowWorkspaceView(presetId) ?? restored.workflowWorkspaceView ?? 'report'
          const persistedShowChatArea = true
          const persistedShowWorkspacePane = true
          const persistedFocusedPane: FocusedPane = 'preview'
          const restoredLastCanvasView: CanvasViewId | undefined =
            isCanvasView(persistedWorkspaceView)
              ? persistedWorkspaceView
              : persistedUIState.lastCanvasView
          set({
            // Reset workflow context (loaded from API, not per-preset)
            runFolders: [],
            variablesManifest: null,
            // Restore per-preset state
            selectedRunFolder: restored.selectedRunFolder,
            showChatArea: persistedShowChatArea,
            showWorkspacePane: persistedShowWorkspacePane,
            workflowWorkspaceView: persistedWorkspaceView,
            focusedPane: persistedFocusedPane,
            ...(restoredLastCanvasView ? { lastCanvasView: restoredLastCanvasView } : {}),
            selectedGroupIds: restored.selectedGroupIds,
            currentRunningGroupId: restored.currentRunningGroupId,
            workshopMode: restoredWorkshopMode,
            workflowMode: 'plan',
            _currentPresetId: presetId,
            _currentViewProduct: viewProduct
          } as Partial<WorkflowStore>)

          // Only clear localStorage when there's no saved state (first time visiting this preset)
          if (!savedState) {
            try {
              removeWorkflowStorageItem(SELECTED_GROUP_IDS_KEY)
              removeWorkflowStorageItem(CURRENT_RUNNING_GROUP_ID_KEY)
              removeWorkflowStorageItem(SELECTED_RUN_FOLDER_KEY)
            } catch (error) {
              console.error('[WorkflowStore] Failed to clear group localStorage on preset switch:', error)
            }
          }
          console.timeEnd(`[WorkflowStore] switchToPreset-${presetId?.slice(0,8)}`)
        } catch (error) {
          console.error('[WorkflowStore] Failed to switch preset:', error)
        }
      },

    })
)
