import { create } from 'zustand'
import type { WorkspaceViewId } from '../components/workflow/workspaceViews'

export type WorkspaceViewTarget = {
  view: WorkspaceViewId | 'memory'
  target: string
  token: number
}

interface WorkspaceViewTargetStore {
  workspaceViewTarget: WorkspaceViewTarget | null
  setWorkspaceViewTarget: (view: WorkspaceViewId | 'memory', target: string) => void
}

export const useWorkspaceViewTargetStore = create<WorkspaceViewTargetStore>((set) => ({
  workspaceViewTarget: null,
  setWorkspaceViewTarget: (view, target) =>
    set((state) => ({
      workspaceViewTarget: {
        view,
        target,
        token: (state.workspaceViewTarget?.token ?? 0) + 1,
      },
    })),
}))
