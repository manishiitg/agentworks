import { create } from 'zustand'

/** Online 24/7 on an app (#8041, owner 16 Dec): the app's agent (or the project's main agent) moves itself online
 *  with Continue online and carries the app. The app page asks here; the agent's chat header picks it up once that
 *  chat is open and shows the same destination picker. */
export type AppMoveRequest = { project: string; chatKey: string; app: { id: string; title: string } }

export const useAppMoveRequest = create<{ request: AppMoveRequest | null; ask: (request: AppMoveRequest) => void; clear: () => void }>(set => ({
  request: null,
  ask: request => set({ request }),
  clear: () => set({ request: null }),
}))
