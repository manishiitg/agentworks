export type DesktopPlatform = 'darwin' | 'win32' | 'linux'

export interface DesktopLabels {
  platform: DesktopPlatform
  /** e.g. "this Mac", "this PC", "this computer" */
  thisComputer: string
  /** e.g. "This Mac", "This PC", "This computer" */
  ThisComputer: string
  /** e.g. "your Mac", "your PC", "your computer" */
  yourComputer: string
  /** e.g. "your whole Mac", "your whole PC", "your whole computer" */
  yourWholeComputer: string
  /** e.g. "Mac", "PC", "Computer" */
  shortName: string
}

const LABELS: Record<DesktopPlatform, DesktopLabels> = {
  darwin: {
    platform: 'darwin',
    thisComputer: 'this Mac',
    ThisComputer: 'This Mac',
    yourComputer: 'your Mac',
    yourWholeComputer: 'your whole Mac',
    shortName: 'Mac',
  },
  win32: {
    platform: 'win32',
    thisComputer: 'this PC',
    ThisComputer: 'This PC',
    yourComputer: 'your PC',
    yourWholeComputer: 'your whole PC',
    shortName: 'PC',
  },
  linux: {
    platform: 'linux',
    thisComputer: 'this computer',
    ThisComputer: 'This computer',
    yourComputer: 'your computer',
    yourWholeComputer: 'your whole computer',
    shortName: 'Computer',
  },
}

export function desktopPlatform(): DesktopPlatform {
  if (typeof window !== 'undefined') {
    const raw = window.electronAPI?.platform
    if (raw === 'win32' || raw === 'linux' || raw === 'darwin') return raw
  }
  if (typeof navigator !== 'undefined') {
    const ua = navigator.userAgent || ''
    // Vitest (jsdom / happy-dom) on Linux runners can report a Linux UA; keep 'darwin' default unless electronAPI.platform is set.
    if (!/jsdom|happy-dom/i.test(ua)) {
      if (/Windows/i.test(ua)) return 'win32'
      if (/Linux/i.test(ua) && !/Android/i.test(ua)) return 'linux'
    }
  }
  return 'darwin'
}

export function desktopLabels(platform: DesktopPlatform = desktopPlatform()): DesktopLabels {
  return LABELS[platform]
}
