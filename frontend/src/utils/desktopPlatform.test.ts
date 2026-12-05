// @vitest-environment happy-dom
import { afterEach, describe, expect, it } from 'vitest'
import { desktopLabels, desktopPlatform } from './desktopPlatform'

describe('desktopPlatform', () => {
  const originalElectron = window.electronAPI

  afterEach(() => {
    window.electronAPI = originalElectron
  })

  it('reads win32, linux, and darwin from window.electronAPI.platform', () => {
    window.electronAPI = { platform: 'win32' }
    expect(desktopPlatform()).toBe('win32')
    expect(desktopLabels().thisComputer).toBe('this PC')
    expect(desktopLabels().ThisComputer).toBe('This PC')
    expect(desktopLabels().yourComputer).toBe('your PC')

    window.electronAPI = { platform: 'linux' }
    expect(desktopPlatform()).toBe('linux')
    expect(desktopLabels().thisComputer).toBe('this computer')
    expect(desktopLabels().ThisComputer).toBe('This computer')
    expect(desktopLabels().yourWholeComputer).toBe('your whole computer')

    window.electronAPI = { platform: 'darwin' }
    expect(desktopPlatform()).toBe('darwin')
    expect(desktopLabels().thisComputer).toBe('this Mac')
    expect(desktopLabels().ThisComputer).toBe('This Mac')
  })

  it('defaults to darwin in Vitest when electronAPI.platform is unset', () => {
    window.electronAPI = undefined
    expect(desktopPlatform()).toBe('darwin')
  })
})
