import type { PreviewPage } from '../components/files/readPreviewPage'
import { create } from 'zustand'
import type { FileTreeVisibility, PlannerFile } from '../services/api-types'
import { agentApi } from '../services/api'
import { expandedListingPaths, folderListing, mergeFolderListing } from '../utils/lazyWorkspaceTree'
import { getAdjustedPath } from '../utils/workspacePathUtils'
import { extractFolderPaths, processHierarchicalFiles } from '../utils/fileUtils'
import {
  WORKSPACE_SCROLL_TO_FILE_EVENT,
  type WorkspaceScrollToFileDetail,
} from '../utils/plannerFileTree'

/** An unsaved edit of one file: the stored text and its sha256 the edit started from, and the person's draft. */
export type FileDraft = { opened: string; sha256: string; draft: string; saving?: boolean; conflict?: boolean }

const FILE_DRAFTS_KEY = 'agentworks.files.drafts'

// Drafts are kept in this browser until saved or cancelled, so switching files, closing a tab, changing project or
// reloading the page never loses an edit. (A page-close warning would silently block closing the desktop app.)
function readFileDrafts(): Record<string, FileDraft> {
  try {
    const parsed = JSON.parse(globalThis.localStorage?.getItem(FILE_DRAFTS_KEY) || '{}') as Record<string, FileDraft>
    const drafts: Record<string, FileDraft> = {}
    for (const [path, value] of Object.entries(parsed)) {
      if (value && typeof value.opened === 'string' && typeof value.draft === 'string' && typeof value.sha256 === 'string') {
        drafts[path] = { opened: value.opened, sha256: value.sha256, draft: value.draft, conflict: !!value.conflict }
      }
    }
    return drafts
  } catch {
    return {}
  }
}

let fileDraftsTimer: ReturnType<typeof setTimeout> | undefined

// Written shortly after typing stops, not on every key.
function writeFileDrafts(drafts: Record<string, FileDraft>) {
  clearTimeout(fileDraftsTimer)
  fileDraftsTimer = setTimeout(() => storeFileDrafts(drafts), 400)
}

function storeFileDrafts(drafts: Record<string, FileDraft>) {
  try {
    const kept = Object.fromEntries(Object.entries(drafts).filter(([, value]) => value.draft !== value.opened).map(([path, value]) => [path, { opened: value.opened, sha256: value.sha256, draft: value.draft, conflict: !!value.conflict }]))
    if (Object.keys(kept).length) globalThis.localStorage?.setItem(FILE_DRAFTS_KEY, JSON.stringify(kept))
    else globalThis.localStorage?.removeItem(FILE_DRAFTS_KEY)
  } catch { /* storage full or private window: the draft stays in memory */ }
}

interface WorkspaceState {
  // File Management
  files: PlannerFile[]
  fileIndex: Map<string, PlannerFile> // O(1) lookup index for files by filepath/originalFilepath
  setFiles: (files: PlannerFile[]) => void
  loading: boolean
  setLoading: (loading: boolean) => void
  error: string | null
  setError: (error: string | null) => void
  
  // Search/Filter
  searchQuery: string
  setSearchQuery: (query: string) => void
  
  // Selected file and content
  /** line: open the viewer at this line (a "Search in files" result). */
  selectedFile: {name: string, path: string, line?: number, previewPage?: PreviewPage} | null
  setSelectedFile: (file: {name: string, path: string, line?: number, previewPage?: PreviewPage} | null) => void
  // Recently opened files, shown as viewer tabs (most recent last).
  openTabs: {name: string, path: string}[]
  closeTab: (path: string) => void
  /** Unsaved edits by file path; null removes one (saved or cancelled). */
  fileDrafts: Record<string, FileDraft>
  setFileDraft: (path: string, draft: FileDraft | null) => void
  /** Drop tabs (and the open file) that belong to another workspace. */
  /** Closes tabs outside workspacePath; alsoKeep names other roots this Files view shows (a Crew's Workflow/ code). */
  pruneOpenTabs: (workspacePath: string, alsoKeep?: string[]) => void
  fileContent: string
  setFileContent: (content: string) => void
  loadingFileContent: boolean
  setLoadingFileContent: (loading: boolean) => void
  showFileContent: boolean
  setShowFileContent: (show: boolean) => void
  binaryFileData: ArrayBuffer | null
  setBinaryFileData: (data: ArrayBuffer | null) => void
  
  
  // Upload Dialog
  uploadDialog: {
    isOpen: boolean
    isLoading: boolean
    folderPath: string
    commitMessage: string
  }
  setUploadDialog: (dialog: Partial<WorkspaceState['uploadDialog']>) => void
  openUploadDialog: (folderPath?: string) => void
  closeUploadDialog: () => void
  
  // Create Folder Dialog
  createFolderDialog: {
    isOpen: boolean
    parentPath?: string
  }
  setCreateFolderDialog: (dialog: Partial<WorkspaceState['createFolderDialog']>) => void
  openCreateFolderDialog: (parentPath?: string) => void
  closeCreateFolderDialog: () => void
  
  // Delete Dialog
  deleteDialog: {
    isOpen: boolean
    item: PlannerFile | null
    isLoading: boolean
  }
  setDeleteDialog: (dialog: Partial<WorkspaceState['deleteDialog']>) => void
  openDeleteDialog: (item: PlannerFile) => void
  closeDeleteDialog: () => void
  
  // Delete All Files Dialog
  deleteAllFilesDialog: {
    isOpen: boolean
    folder: PlannerFile | null
    isLoading: boolean
  }
  setDeleteAllFilesDialog: (dialog: Partial<WorkspaceState['deleteAllFilesDialog']>) => void
  openDeleteAllFilesDialog: (folder: PlannerFile) => void
  closeDeleteAllFilesDialog: () => void
  
  // Actions Dropdown
  showActionsDropdown: boolean
  setShowActionsDropdown: (show: boolean) => void
  
  // File Operations
  addFile: (file: PlannerFile) => void
  removeFile: (filepath: string) => void
  updateFile: (filepath: string, updates: Partial<PlannerFile>) => void
  
  // File fetching — activeFolder remembers the last folder scope (e.g., workflow path)
  // so that unscoped fetchFiles() calls from other components don't replace the scoped tree
  activeFolder: string | null
  setActiveFolder: (folder: string | null) => void
  fetchFiles: (folder?: string, options?: { maxDepth?: number; force?: boolean }) => Promise<void>
  
  fileVisibility: FileTreeVisibility
  setFileVisibility: (visibility: FileTreeVisibility) => void
  folderLoads: Record<string, { loading: boolean; error?: string }>
  loadFolder: (folder: string, force?: boolean) => Promise<void>
  refreshFiles: (folder?: string) => Promise<void>

  // File highlighting
  highlightedFile: string | null
  highlightTimeout: ReturnType<typeof setTimeout> | null
  highlightFile: (filepath: string) => Promise<void>
  clearHighlight: () => void
  
  // Folder expansion
  expandedFolders: Set<string>
  setExpandedFolders: (folders: Set<string>) => void
  expandFoldersForFile: (filepath: string) => void
  toggleFolder: (folderPath: string) => void
  expandFoldersToLevel: (files: PlannerFile[], maxLevel?: number, additionalFolders?: string[], excludeFolders?: string[]) => void
  
  // Auto-scroll functionality
  scrollToFile: (filepath: string) => Promise<void>
  
  // Stale indicator — set when workspace has been modified but not re-fetched
  // (avoids expensive 2-3MB fetchFiles during active execution)
  needsRefresh: boolean
  setNeedsRefresh: (needsRefresh: boolean) => void

  // Reset all state
  resetWorkspaceState: () => void
}

const WORKSPACE_REFRESH_DEBOUNCE_MS = 600
let scheduledRefreshTimeout: ReturnType<typeof setTimeout> | null = null

// Helper function to build file index for O(1) lookups
const buildFileIndex = (files: PlannerFile[]): Map<string, PlannerFile> => {
  const index = new Map<string, PlannerFile>()
  
  const indexFile = (file: PlannerFile) => {
    // Index by filepath (adjusted path in workflow mode)
    index.set(file.filepath, file)
    
    // Also index by originalFilepath if available (original path)
    if ('originalFilepath' in file && file.originalFilepath) {
      index.set(file.originalFilepath, file)
    }
    
    // Index by filename for relative filename lookups
    const filename = file.filepath.split('/').pop() || file.filepath
    if (filename && filename !== file.filepath) {
      // Only add if filename is different from full path (avoid duplicates)
      if (!index.has(filename) || index.get(filename) === file) {
        index.set(filename, file)
      }
    }
    
    // Index children recursively
    if (file.children && file.children.length > 0) {
      file.children.forEach(indexFile)
    }
  }
  
  files.forEach(indexFile)
  return index
}

const normalizeWorkspacePath = (path: string | null | undefined): string | null => {
  if (!path) return null
  const normalized = path.trim().replace(/^\/+|\/+$/g, '')
  return normalized || null
}

const initialState = {
  files: [],
  fileIndex: new Map<string, PlannerFile>(),
  loading: true,
  error: null,
  searchQuery: '',
  selectedFile: null,
  openTabs: [],
  fileDrafts: readFileDrafts(),
  fileContent: '',
  loadingFileContent: false,
  showFileContent: false,
  binaryFileData: null,
  uploadDialog: {
    isOpen: false,
    isLoading: false,
    folderPath: '/',
    commitMessage: ''
  },
  createFolderDialog: {
    isOpen: false,
    parentPath: undefined
  },
  deleteDialog: {
    isOpen: false,
    item: null,
    isLoading: false
  },
  deleteAllFilesDialog: {
    isOpen: false,
    folder: null,
    isLoading: false
  },
  showActionsDropdown: false,
  activeFolder: null,
  fileVisibility: {},
  folderLoads: {},
  highlightedFile: null,
  highlightTimeout: null,
  expandedFolders: new Set<string>(),
  needsRefresh: false
}

interface FileTreeCacheEntry {
  files: PlannerFile[]
  fileIndex: Map<string, PlannerFile>
}

const ROOT_FOLDER_CACHE_KEY = '__root__'
const FILE_TREE_CACHE_LIMIT = 2
const fileTreeCache = new Map<string, FileTreeCacheEntry>()
const folderRequests = new Map<string, Promise<void>>()

const ROOT_FILE_TREE_MAX_DEPTH = 0

function getFileTreeCacheKey(folder: string | undefined, maxDepth?: number): string {
  return `${folder ?? ROOT_FOLDER_CACHE_KEY}::${maxDepth ?? 'full'}`
}


function clearFileTreeCache() {
  fileTreeCache.clear()
}

function setFileTreeCacheEntry(key: string, entry: FileTreeCacheEntry) {
  if (fileTreeCache.has(key)) {
    fileTreeCache.delete(key)
  }
  fileTreeCache.set(key, entry)

  while (fileTreeCache.size > FILE_TREE_CACHE_LIMIT) {
    const oldestKey = fileTreeCache.keys().next().value
    if (!oldestKey) break
    fileTreeCache.delete(oldestKey)
  }
}

// Tracks in-flight fetchFiles requests to deduplicate concurrent calls for the same folder/depth
let inflightFetch: { key: string; promise: Promise<void> } | null = null
let fetchAttemptSequence = 0
const MAX_OPEN_TABS = 10
// The tree request whose result is on screen. A refresh of that same tree
// (or a lazy subfolder load inside it) keeps the rows visible instead of
// swapping them for a spinner; only a different tree shows loading.
let shownTreeKey: string | null = null
const latestFetchAttemptByKey = new Map<string, number>()

function describeWorkspaceFetchError(err: unknown): { message: string; details: Record<string, unknown> } {
  if (!err || typeof err !== 'object') {
    return { message: 'Failed to fetch files', details: { error: String(err) } }
  }

  const error = err as {
    message?: string
    code?: string
    config?: { baseURL?: string; url?: string; params?: unknown; method?: string }
    response?: { status?: number; statusText?: string; data?: unknown }
  }

  return {
    message: error.message || 'Failed to fetch files',
    details: {
      message: error.message,
      code: error.code,
      method: error.config?.method,
      baseURL: error.config?.baseURL,
      url: error.config?.url,
      params: error.config?.params,
      status: error.response?.status,
      statusText: error.response?.statusText,
      responseData: error.response?.data,
    }
  }
}

// Merge a fetched subfolder node into an existing file tree (replaces the matching stub node)
function mergeSubfolderIntoTree(tree: PlannerFile[], targetPath: string, replacement: PlannerFile): PlannerFile[] {
  return tree.map(node => {
    if (node.filepath === targetPath) {
      return mergeFolderListing([node], [replacement])[0]
    }
    if (node.children && node.children.length > 0 && targetPath.startsWith(node.filepath + '/')) {
      return { ...node, children: mergeSubfolderIntoTree(node.children, targetPath, replacement) }
    }
    return node
  })
}

export const useWorkspaceStore = create<WorkspaceState>()(
    (set, get) => ({
      ...initialState,

      // File Management
      setFiles: (files) => {
        clearFileTreeCache()
        const index = buildFileIndex(files)
        set({ files, fileIndex: index })
      },
      setLoading: (loading) => set({ loading }),
      setError: (error) => set({ error }),
      
      // Search/Filter
      setSearchQuery: (searchQuery) => set({ searchQuery }),
      
      // Selected file and content
      setSelectedFile: (file) => set(state => {
        if (!file) return { selectedFile: null }
        if (state.openTabs.some(tab => tab.path === file.path)) return { selectedFile: file }
        return { selectedFile: file, openTabs: [...state.openTabs, file].slice(-MAX_OPEN_TABS) }
      }),
      closeTab: (path) => set(state => ({ openTabs: state.openTabs.filter(tab => tab.path !== path) })),
      setFileDraft: (path, draft) => set(state => {
        const fileDrafts = { ...state.fileDrafts }
        if (draft) fileDrafts[path] = draft
        else delete fileDrafts[path]
        writeFileDrafts(fileDrafts)
        return { fileDrafts }
      }),
      pruneOpenTabs: (workspacePath, alsoKeep = []) => set(state => {
        const roots = [workspacePath, ...alsoKeep].map(root => root.replace(/^\/+|\/+$/g, '')).filter(Boolean)
        const inside = (path: string) => { const clean = path.replace(/^\/+/, ''); return roots.some(root => clean === root || clean.startsWith(`${root}/`)) }
        const openTabs = state.openTabs.filter(tab => inside(tab.path))
        const keepsFile = !state.selectedFile || inside(state.selectedFile.path)
        if (openTabs.length === state.openTabs.length && keepsFile) return {}
        return keepsFile
          ? { openTabs }
          : { openTabs, selectedFile: null, showFileContent: false, fileContent: '', binaryFileData: null }
      }),
      setFileContent: (content) => set({ fileContent: content }),
      setLoadingFileContent: (loading) => set({ loadingFileContent: loading }),
      setShowFileContent: (show) => set({ showFileContent: show }),
      setBinaryFileData: (data) => set({ binaryFileData: data }),
      
      
      // Upload Dialog
      setUploadDialog: (dialog) => set((state) => ({
        uploadDialog: { ...state.uploadDialog, ...dialog }
      })),
      openUploadDialog: (folderPath = '/') => set({
        uploadDialog: {
          isOpen: true,
          isLoading: false,
          folderPath,
          commitMessage: ''
        }
      }),
      closeUploadDialog: () => set({
        uploadDialog: {
          isOpen: false,
          isLoading: false,
          folderPath: '/',
          commitMessage: ''
        }
      }),
      
      // Create Folder Dialog
      setCreateFolderDialog: (dialog) => set((state) => ({
        createFolderDialog: { ...state.createFolderDialog, ...dialog }
      })),
      openCreateFolderDialog: (parentPath) => set({
        createFolderDialog: {
          isOpen: true,
          parentPath
        }
      }),
      closeCreateFolderDialog: () => set({
        createFolderDialog: {
          isOpen: false,
          parentPath: undefined
        }
      }),
      
      // Delete Dialog
      setDeleteDialog: (dialog) => set((state) => ({
        deleteDialog: { ...state.deleteDialog, ...dialog }
      })),
      openDeleteDialog: (item) => set({
        deleteDialog: {
          isOpen: true,
          item,
          isLoading: false
        }
      }),
      closeDeleteDialog: () => set({
        deleteDialog: {
          isOpen: false,
          item: null,
          isLoading: false
        }
      }),
      
      // Delete All Files Dialog
      setDeleteAllFilesDialog: (dialog) => set((state) => ({
        deleteAllFilesDialog: { ...state.deleteAllFilesDialog, ...dialog }
      })),
      openDeleteAllFilesDialog: (folder) => set({
        deleteAllFilesDialog: {
          isOpen: true,
          folder,
          isLoading: false
        }
      }),
      closeDeleteAllFilesDialog: () => set({
        deleteAllFilesDialog: {
          isOpen: false,
          folder: null,
          isLoading: false
        }
      }),
      
      // Actions Dropdown
      setShowActionsDropdown: (showActionsDropdown) => set({ showActionsDropdown }),

      // Stale indicator. Setting it also schedules one debounced full fetch,
      // so bursts of completion/progress events reconcile automatically.
      setNeedsRefresh: (needsRefresh: boolean) => {
        if (needsRefresh) {
          if (!get().needsRefresh) {
            set({ needsRefresh: true })
          }
          if (scheduledRefreshTimeout) {
            clearTimeout(scheduledRefreshTimeout)
          }
          scheduledRefreshTimeout = setTimeout(() => {
            scheduledRefreshTimeout = null
            const activeFolder = get().activeFolder
            get().fetchFiles(
              activeFolder ?? undefined,
              activeFolder ? { force: true } : { force: true, maxDepth: 2 }
            ).catch(() => {
              // The banner stays up; fetchFiles surfaces the error itself.
            })
          }, WORKSPACE_REFRESH_DEBOUNCE_MS)
          return
        }

        if (get().needsRefresh === needsRefresh) return
        set({ needsRefresh })
      },

      // File Operations
      addFile: (file) => set((state) => {
        clearFileTreeCache()
        const updatedFiles = [...state.files, file]
        const index = buildFileIndex(updatedFiles)
        return { files: updatedFiles, fileIndex: index }
      }),
      removeFile: (filepath) => set((state) => {
        clearFileTreeCache()
        // IMPORTANT: In workflow mode, state.files is already filtered to only contain files
        // within the workflow folder (this filtering happens in Workspace component).
        // This means we can only remove files that are within the workflow folder scope,
        // which respects the global workflow mode restriction.
        //
        // The filepath parameter is the original path from the tool result (e.g., "Workflow/Some Task/file.txt").
        // In workflow mode, files in the store have:
        //   - filepath: adjusted path (workflow folder prefix removed, e.g., "file.txt")
        //   - originalFilepath: original path (e.g., "Workflow/Some Task/file.txt")
        // We match against both to handle either format.
        
        const removeItem = (files: PlannerFile[]): PlannerFile[] => {
          return files
            .filter(file => {
              // Match by filepath (adjusted in workflow mode) or originalFilepath (original path)
              // This ensures we can remove files whether they have adjusted or original paths
              const matchesFilepath = file.filepath === filepath
              const matchesOriginal = 'originalFilepath' in file && file.originalFilepath === filepath
              
              // If this file matches, don't include it (filter it out)
              if (matchesFilepath || matchesOriginal) {
                return false
              }
              
              // File doesn't match - keep it
              return true
            })
            .map(file => {
              // Recursively process children if they exist
              if (file.children && file.children.length > 0) {
                return {
                  ...file,
                  children: removeItem(file.children)
                }
              }
              return file
            })
        }
        
        const updatedFiles = removeItem(state.files)
        
        // Check if any file was actually removed (files count decreased)
        // This helps ensure we're only removing files that exist in the store
        // (which should already be filtered to workflow folder in workflow mode)
        const fileWasRemoved = updatedFiles.length < state.files.length || 
          JSON.stringify(updatedFiles) !== JSON.stringify(state.files)
        
        // Remove the deleted file/folder from expandedFolders if it was expanded
        // Also remove any child folders that were expanded
        const updatedExpanded = new Set(state.expandedFolders)
        
        if (fileWasRemoved) {
          const removeFromExpanded = (path: string) => {
            // Remove the exact path
            updatedExpanded.delete(path)
            // Also remove any paths that start with the deleted path (child folders)
            // This handles both adjusted and original paths
            Array.from(updatedExpanded).forEach(expandedPath => {
              if (expandedPath.startsWith(path + '/') || expandedPath === path) {
                updatedExpanded.delete(expandedPath)
              }
            })
          }
          
          // Remove from expanded folders using the filepath parameter
          // This could be either adjusted or original path, but we remove both possibilities
          removeFromExpanded(filepath)
        }
        
        // Rebuild index after removal
        const index = buildFileIndex(updatedFiles)
        
        return { 
          files: updatedFiles,
          fileIndex: index,
          expandedFolders: updatedExpanded // Preserve other expanded folders
        }
      }),
      updateFile: (filepath, updates) => set((state) => {
        clearFileTreeCache()
        const updateItem = (files: PlannerFile[]): PlannerFile[] => {
          return files.map(file => {
            if (file.filepath === filepath) {
              return { ...file, ...updates }
            }
            if (file.children) {
              return {
                ...file,
                children: updateItem(file.children)
              }
            }
            return file
          })
        }
        const updatedFiles = updateItem(state.files)
        const index = buildFileIndex(updatedFiles)
        return { files: updatedFiles, fileIndex: index }
      }),
      
      // Active folder — remembers the current workspace scope (e.g., "Workflow/MyProject").
      // When components call fetchFiles() without a folder, this prevents them from
      // accidentally fetching the entire root tree and replacing the workflow-scoped tree.
      setActiveFolder: (folder: string | null) => {
        set({
          activeFolder: folder,
          error: null,
          needsRefresh: false
        })
      },

      // File fetching — uses activeFolder as fallback when no folder is explicitly passed,
      // so that unscoped fetchFiles() calls from StepNode, WorkflowCanvas, etc. stay scoped.
      fetchFiles: async (folder?: string, options?: { maxDepth?: number; force?: boolean }) => {
        // Use activeFolder as fallback so unscoped calls stay scoped to the workflow folder.
        // When an explicit folder IS passed (including undefined from Workspace.tsx chat mode),
        // callers who want to update the scope should call setActiveFolder() separately.
        const effectiveFolder = folder ?? get().activeFolder ?? undefined
        if (options?.force && options.maxDepth === undefined) return get().refreshFiles(effectiveFolder)
        options = { ...options, maxDepth: options?.maxDepth ?? ROOT_FILE_TREE_MAX_DEPTH }
        const visibility = get().fileVisibility
        const visibilityKey = JSON.stringify(visibility)
        const requestKey = getFileTreeCacheKey(effectiveFolder, options?.maxDepth) + visibilityKey

        const applyProcessedFiles = (processedFiles: PlannerFile[]) => {
          const currentActiveFolder = get().activeFolder
          if (visibilityKey !== JSON.stringify(get().fileVisibility)) return
          if (currentActiveFolder && effectiveFolder !== currentActiveFolder && !effectiveFolder?.startsWith(currentActiveFolder + '/')) return

          if (!effectiveFolder && currentActiveFolder) {
            return
          }

          if (
            effectiveFolder &&
            (currentActiveFolder
              ? effectiveFolder !== currentActiveFolder && effectiveFolder.startsWith(currentActiveFolder + '/')
              : shownTreeKey !== requestKey && get().fileIndex.has(effectiveFolder))
          ) {
            const rootNode = processedFiles.length === 1
              ? processedFiles[0]
              : processedFiles.find(file => file.filepath === effectiveFolder)

            if (rootNode) {
              const mergedFiles = mergeSubfolderIntoTree(get().files, effectiveFolder, rootNode)
              const index = buildFileIndex(mergedFiles)
              set({ files: mergedFiles, fileIndex: index, needsRefresh: false, error: null })
            }
            return
          }

          const merged = shownTreeKey === requestKey || effectiveFolder && get().fileIndex.has(effectiveFolder) ? mergeFolderListing(get().files, processedFiles) : processedFiles
          const index = buildFileIndex(merged)
          shownTreeKey = requestKey
          set({ files: merged, fileIndex: index, needsRefresh: false, error: null })
        }

        if (!options?.force) {
          const cachedEntry = fileTreeCache.get(requestKey)
          if (cachedEntry) {
            applyProcessedFiles(cachedEntry.files)
            return
          }
        }

        // Deduplicate: if a fetch for the same folder/depth is already in flight, reuse it
        if (inflightFetch && inflightFetch.key === requestKey) {
          return inflightFetch.promise
        }

        const requestId = ++fetchAttemptSequence
        latestFetchAttemptByKey.set(requestKey, requestId)
        const isLatestFetchAttempt = () => latestFetchAttemptByKey.get(requestKey) === requestId
        const shouldApplyFetchError = () => {
          if (visibilityKey !== JSON.stringify(get().fileVisibility)) return false
          const attemptedFolder = normalizeWorkspacePath(effectiveFolder)
          const currentActiveFolder = normalizeWorkspacePath(get().activeFolder)
          const isVisibleScope = attemptedFolder === currentActiveFolder || (!attemptedFolder && !currentActiveFolder)
          return isLatestFetchAttempt() && (isVisibleScope || get().files.length === 0)
        }

        const promise = (async () => {
          if (effectiveFolder) set(state => ({ folderLoads: { ...state.folderLoads, [effectiveFolder]: { loading: true } } }))
          try {
            const activeNow = get().activeFolder
            const isSubfolderLoad = !!(effectiveFolder && activeNow && effectiveFolder !== activeNow && effectiveFolder.startsWith(activeNow + '/'))
            const quiet = get().files.length > 0 && (shownTreeKey === requestKey || isSubfolderLoad)
            set(quiet ? { error: null } : { loading: true, error: null })
            const response = await agentApi.getPlannerFiles(effectiveFolder, -1, options?.maxDepth, visibility)
            if (!isLatestFetchAttempt() || visibilityKey !== JSON.stringify(get().fileVisibility)) return
            if (response.success && response.data && !response.error) {
              const allFiles = response.data
              const processedFiles = folderListing(processHierarchicalFiles(allFiles), effectiveFolder)
              setFileTreeCacheEntry(requestKey, {
                files: processedFiles,
                fileIndex: buildFileIndex(processedFiles)
              })
              applyProcessedFiles(processedFiles)

              if (options?.force) {
                set({ needsRefresh: false })
              }
            } else {
              const currentActiveFolder = get().activeFolder
              const isScopedSubfolderFetch = !!(
                effectiveFolder &&
                currentActiveFolder &&
                effectiveFolder !== currentActiveFolder &&
                effectiveFolder.startsWith(currentActiveFolder + '/')
              )
              const message = response.message || 'Failed to load files'
              if (effectiveFolder && visibilityKey === JSON.stringify(get().fileVisibility)) set(state => ({ folderLoads: { ...state.folderLoads, [effectiveFolder]: { loading: false, error: message } } }))

              if (isScopedSubfolderFetch && /folder does not exist/i.test(message)) {
                console.warn('[WorkspaceStore] Ignoring missing scoped subfolder during lazy-load:', effectiveFolder)
                if (options?.force) {
                  set({ needsRefresh: false })
                }
                return
              }

              if (shouldApplyFetchError()) {
                set({ error: message })
              } else {
                console.warn('[WorkspaceStore] Ignoring stale/background file fetch response error:', {
                  folder: effectiveFolder,
                  message
                })
              }
            }
          } catch (err) {
            const describedError = describeWorkspaceFetchError(err)
            console.error('Failed to fetch Planner files:', JSON.stringify(describedError.details))
            const currentActiveFolder = get().activeFolder
            const isScopedSubfolderFetch = !!(
              effectiveFolder &&
              currentActiveFolder &&
              effectiveFolder !== currentActiveFolder &&
              effectiveFolder.startsWith(currentActiveFolder + '/')
            )
            const message = describedError.message
            if (effectiveFolder && visibilityKey === JSON.stringify(get().fileVisibility)) set(state => ({ folderLoads: { ...state.folderLoads, [effectiveFolder]: { loading: false, error: message } } }))

            if (isScopedSubfolderFetch && /folder does not exist/i.test(message)) {
              console.warn('[WorkspaceStore] Ignoring missing scoped subfolder error during lazy-load:', effectiveFolder)
              if (options?.force) {
                set({ needsRefresh: false })
              }
              return
            }

            if (shouldApplyFetchError()) {
              set({ error: message })
            } else {
              console.warn('[WorkspaceStore] Ignoring stale/background file fetch error:', {
                folder: effectiveFolder,
                message
              })
            }
          } finally {
            if (effectiveFolder && visibilityKey === JSON.stringify(get().fileVisibility)) set(state => ({ folderLoads: { ...state.folderLoads, [effectiveFolder]: { ...state.folderLoads[effectiveFolder], loading: false } } }))
            set({ loading: false })
            if (inflightFetch?.key === requestKey) {
              inflightFetch = null
            }
            if (latestFetchAttemptByKey.get(requestKey) === requestId) {
              latestFetchAttemptByKey.delete(requestKey)
            }
          }
        })()

        inflightFetch = { key: requestKey, promise }
        return promise
      },
      
      setFileVisibility: (visibility) => {
        if (JSON.stringify(visibility) === JSON.stringify(get().fileVisibility)) return
        clearFileTreeCache()
        set({ fileVisibility: visibility, folderLoads: {} })
      },
      loadFolder: async (folder, force = false) => {
        const scope = get().activeFolder
        if (scope && folder !== scope && !folder.startsWith(scope + '/')) return
        const parts = folder.split('/')
        const first = scope ? scope.split('/').length : 1
        for (let length = first; length <= parts.length; length++) {
          const path = parts.slice(0, length).join('/')
          const node = get().fileIndex.get(path)
          if (!node && path !== scope && get().files.length) return
          if (node?.has_children === false && !force) continue
          if (node?.children === undefined || force && path === folder) {
            const key = JSON.stringify([scope, path, get().fileVisibility])
            let request = folderRequests.get(key)
            if (!request) {
              request = get().fetchFiles(path, { force, maxDepth: 0 })
              folderRequests.set(key, request)
            }
            try { await request } finally { if (folderRequests.get(key) === request) folderRequests.delete(key) }
            if (get().folderLoads[path]?.error) return
          }
        }
      },
      refreshFiles: async (folder) => {
        const paths = expandedListingPaths(get().files, folder, get().expandedFolders)
        clearFileTreeCache()
        await get().fetchFiles(folder, { force: true, maxDepth: 0 })
        for (const path of paths) {
          if (path !== folder && get().fileIndex.has(path)) await get().loadFolder(path, true)
        }
      },

      // File highlighting
      highlightFile: async (filepath: string) => {
        const state = get()

        // Clear existing timeout
        if (state.highlightTimeout) {
          clearTimeout(state.highlightTimeout)
        }

        // Defensive: skip if already highlighting this file (prevents scroll/rerender loop)
        if (state.highlightedFile === filepath) {
          // Just extend the timeout — single set() instead of two
          const timeout = setTimeout(() => {
            set({ highlightedFile: null, highlightTimeout: null })
          }, 5000)
          set({ highlightTimeout: timeout })
          return
        }

        // PERF FIX: Single set() call instead of two separate ones.
        // Previously: set({ highlightedFile }) + set({ highlightTimeout }) = 2 re-renders.
        // Now: set({ highlightedFile, highlightTimeout }) = 1 re-render.
        const timeout = setTimeout(() => {
          set({ highlightedFile: null, highlightTimeout: null })
        }, 5000)
        set({ highlightedFile: filepath, highlightTimeout: timeout })
      },
      
      clearHighlight: () => {
        const state = get()
        if (state.highlightTimeout) {
          clearTimeout(state.highlightTimeout)
        }
        set({ highlightedFile: null, highlightTimeout: null })
      },
      
      // Auto-scroll to file without highlighting
      scrollToFile: async (filepath: string) => {
        try {
          const scope = get().activeFolder
          const fullPath = scope && !filepath.startsWith(scope + '/') && filepath !== scope ? `${scope}/${filepath}` : filepath
          const parent = fullPath.slice(0, fullPath.lastIndexOf('/'))
          if (parent && (!scope || parent === scope || parent.startsWith(scope + '/'))) await get().loadFolder(parent)
          
          // Virtual rows do not exist in the DOM until their parent list scrolls
          // them into view. Expand ancestors first, then ask the list to reveal it.
          get().expandFoldersForFile(filepath)
          setTimeout(() => {
            window.dispatchEvent(new CustomEvent<WorkspaceScrollToFileDetail>(
              WORKSPACE_SCROLL_TO_FILE_EVENT,
              { detail: { filepath } },
            ))
          }, 50)

          // Small non-virtual lists still use the native DOM scroll path.
          setTimeout(() => {
            // Find the file element and scroll to it
            const fileElement = document.querySelector(`[data-filepath="${filepath}"]`)
            if (fileElement) {
              fileElement.scrollIntoView({
                behavior: 'smooth',
                block: 'center',
                inline: 'nearest'
              })
            }
          }, 100)
        } catch (error) {
          console.error('[WorkspaceStore] Error scrolling to file:', error)
        }
      },
      
      // Folder expansion methods
      setExpandedFolders: (folders: Set<string>) => {
        set({ expandedFolders: folders })
      },
      
      expandFoldersForFile: (filepath: string) => {
        const foldersToExpand = extractFolderPaths(filepath)
        
        set(state => ({
          expandedFolders: new Set([...state.expandedFolders, ...foldersToExpand])
        }))
      },
      
      toggleFolder: (folderPath: string) => {
        set(state => {
          const newExpanded = new Set(state.expandedFolders)
          if (newExpanded.has(folderPath)) {
            newExpanded.delete(folderPath)
          } else {
            newExpanded.add(folderPath)
          }
          return { expandedFolders: newExpanded }
        })
      },
      
      expandFoldersToLevel: (files: PlannerFile[], maxLevel: number = 2, additionalFolders?: string[], excludeFolders?: string[]) => {
        // Start with existing expanded folders to merge with them instead of replacing
        const currentExpanded = get().expandedFolders
        const foldersToExpand = new Set<string>(currentExpanded)
        
        // Add any additional folders that should be included (e.g., workflow folder)
        if (additionalFolders) {
          additionalFolders.forEach(folder => foldersToExpand.add(folder))
        }
        
        // Helper function to check if a folder path should be excluded
        const shouldExcludeFolder = (folderPath: string): boolean => {
          if (!excludeFolders || excludeFolders.length === 0) return false
          const lowerPath = folderPath.toLowerCase()
          return excludeFolders.some(excludeFolder => {
            const lowerExclude = excludeFolder.toLowerCase()
            // For "logs", exclude if it's nested under iteration/group pattern
            // Paths can be adjusted in workflow mode, so check for patterns like:
            // - runs/iteration-x/group-x/logs (original)
            // - iteration-x/group-x/logs (adjusted, if runs is workflow folder)
            // - Any path ending with /logs that's under an iteration/group structure
            if (lowerExclude === 'logs') {
              // Check if path ends with /logs
              const endsWithLogs = lowerPath.endsWith(`/${lowerExclude}`) || lowerPath === lowerExclude
              if (!endsWithLogs) return false
              
              // Check if it's in an iteration/group structure
              // Match patterns like: .../iteration-X/.../logs or .../group-X/.../logs
              const hasIterationPattern = /iteration-\d+/.test(lowerPath)
              // Also check for runs/ pattern (in case paths aren't adjusted)
              const hasRunsPattern = lowerPath.includes('/runs/') || lowerPath.startsWith('runs/')
              
              // Exclude if it's in runs structure OR has iteration pattern
              return hasIterationPattern || hasRunsPattern
            }
            // For other folders, check if path contains the folder name at any level
            return lowerPath.includes(`/${lowerExclude}`) || 
                   lowerPath.startsWith(lowerExclude) ||
                   lowerPath.endsWith(`/${lowerExclude}`)
          })
        }
        
        const collectFoldersAtLevel = (fileList: PlannerFile[], currentLevel: number) => {
          fileList.forEach(file => {
            if (file.type === 'folder') {
              // Expand folders up to and including maxLevel (0-indexed, so maxLevel=4 means levels 0,1,2,3,4)
              // But skip excluded folders
              // Check both filepath (adjusted) and originalFilepath (original) to catch logs folders
              const filePathToCheck = file.filepath
              const originalPathToCheck = ('originalFilepath' in file && file.originalFilepath) ? file.originalFilepath : null
              const isExcluded = shouldExcludeFolder(filePathToCheck) || (originalPathToCheck && shouldExcludeFolder(originalPathToCheck))
              
              if (currentLevel <= maxLevel && !isExcluded) {
                // Use filepath (which is adjusted in workflow mode) to match rendering
                foldersToExpand.add(file.filepath)
              }
              // Always recurse into children to check deeper levels, even if we don't expand this folder
              // This ensures we can expand nested folders even if their parent isn't expanded
              if (file.children && file.children.length > 0) {
                collectFoldersAtLevel(file.children, currentLevel + 1)
              }
            }
          })
        }
        
        collectFoldersAtLevel(files, 0)
        
        set({ expandedFolders: foldersToExpand })
      },
      
      // Reset all state
      resetWorkspaceState: () => {
        shownTreeKey = null
        latestFetchAttemptByKey.clear()
        inflightFetch = null
        folderRequests.clear()
        clearFileTreeCache()
        if (scheduledRefreshTimeout) {
          clearTimeout(scheduledRefreshTimeout)
          scheduledRefreshTimeout = null
        }
        set({
          ...initialState,
          fileIndex: new Map<string, PlannerFile>(),
          expandedFolders: new Set<string>(),
          highlightTimeout: null,
          needsRefresh: false
        })
      }
    })
)
