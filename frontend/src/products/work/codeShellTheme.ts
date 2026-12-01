import type { ITheme } from '@xterm/xterm'
import { APPLE_MONO_FONT } from '../../stores/useAppearanceStore'

export const RAW_XTERM_FONT_FAMILY = APPLE_MONO_FONT
export const RAW_XTERM_FONT_SIZE = 12

// Default retains the original raw-terminal palette. Apple font choice is independent.
export const DARK_XTERM_THEME: ITheme = {
  background: '#0b0e14',
  overviewRulerBorder: '#00000000',
  scrollbarSliderBackground: '#94a3b838',
  scrollbarSliderHoverBackground: '#94a3b866',
  scrollbarSliderActiveBackground: '#94a3b88c',
}

// Light ANSI colors from the exported Tahoe Clear Light profile; neutral app base.
export const LIGHT_XTERM_THEME: ITheme = {
  background: '#fcfcfc', foreground: '#262626', cursor: '#666666',
  selectionBackground: '#dbeafe', overviewRulerBorder: '#00000000',
  black: '#2d3840', red: '#b45648', green: '#6caa71', yellow: '#c4ac62',
  blue: '#5685a8', magenta: '#ad64be', cyan: '#69c6c9', white: '#c1c8cc',
  brightBlack: '#506573', brightRed: '#df6c5a', brightGreen: '#79be7e', brightYellow: '#e5c872',
  brightBlue: '#49a2e1', brightMagenta: '#d389e5', brightCyan: '#77e1e5', brightWhite: '#d8e1e7',
  scrollbarSliderBackground: '#50657338', scrollbarSliderHoverBackground: '#50657366',
}

export const RAW_XTERM_THEMES: Record<'dark' | 'light', ITheme> = { dark: DARK_XTERM_THEME, light: LIGHT_XTERM_THEME }

// Colour schemes of Code's terminal. "homebrew" is the classic macOS Terminal profile of that name: black, bright green text, a green
// block cursor. Its blues are lightened a little: the original dark blue (#0000b2) is unreadable on black, and `ls` prints directories in it.
export type ShellThemeName = 'homebrew' | 'classic'

export const SHELL_THEME_KEY = 'code_terminal_theme'
export const SHELL_THEME_NAMES: ShellThemeName[] = ['homebrew', 'classic']
export const SHELL_THEME_LABELS: Record<ShellThemeName, string> = { homebrew: 'Homebrew', classic: 'Classic' }

export const HOMEBREW_THEME: ITheme = {
  background: '#000000',
  foreground: '#28fe14',
  cursor: '#23ff18',
  cursorAccent: '#000000',
  selectionBackground: '#0a5c05',
  selectionInactiveBackground: '#083905',
  black: '#000000',
  red: '#cc2222',
  green: '#00a600',
  yellow: '#999900',
  blue: '#4a4aff',
  magenta: '#b200b2',
  cyan: '#00a6b2',
  white: '#bfbfbf',
  brightBlack: '#666666',
  brightRed: '#ff3b3b',
  brightGreen: '#28fe14',
  brightYellow: '#e5e500',
  brightBlue: '#7a7aff',
  brightMagenta: '#e500e5',
  brightCyan: '#00e5e5',
  brightWhite: '#ffffff',
  overviewRulerBorder: '#00000000',
  scrollbarSliderBackground: '#28fe1433',
  scrollbarSliderHoverBackground: '#28fe1466',
  scrollbarSliderActiveBackground: '#28fe148c',
}

/** The colours for a scheme. "classic" is the app's own terminal look (the coding-tool terminals), passed in so this file stays light. */
export function shellTheme(name: ShellThemeName, classic: ITheme): ITheme {
  return name === 'homebrew' ? HOMEBREW_THEME : classic
}

export function readShellTheme(storage: Pick<Storage, 'getItem'> | undefined): ShellThemeName {
  try {
    const raw = storage?.getItem(SHELL_THEME_KEY)
    return SHELL_THEME_NAMES.includes(raw as ShellThemeName) ? (raw as ShellThemeName) : 'homebrew'
  } catch {
    return 'homebrew'
  }
}

export function nextShellTheme(current: ShellThemeName): ShellThemeName {
  return SHELL_THEME_NAMES[(SHELL_THEME_NAMES.indexOf(current) + 1) % SHELL_THEME_NAMES.length]
}
