import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { ThemeProvider } from '@mui/material/styles'
import { createBlueprintTheme } from '../../theme/blueprint'
import { PublicMonitorPage } from './PublicMonitorPage'
import { PublicHeader } from '../../components/layout/PublicHeader'
import { PacketType } from '../../types/radio'

const mockConfigState = {
  config: {
    icp: { icp: '' },
    systemInfo: { name: 'DraARL', nameshorthand: 'DRA', logo_url: '', language: 'zh' },
    registration: { require_email_verification: true },
    sso_enabled: false,
    sso_name: 'SSO',
    monitor_enabled: true,
  },
  loading: false,
  refresh: vi.fn(async () => {}),
}

vi.mock('../../contexts/ConfigContext', () => ({
  useConfig: () => mockConfigState,
}))

vi.mock('../../contexts/ThemeContext', () => ({
  useColorMode: () => ({ mode: 'dark', toggleMode: vi.fn() }),
}))

vi.mock('../../hooks/usePageTitle', () => ({
  usePageTitle: () => {},
}))

function buildVoicePacket(callsign: string, ssid: number, sourceGroupId: number, devModel = 1): ArrayBuffer {
  const payload = [0x80, 0x01, 0x02]
  const totalLen = 90 + payload.length
  const buf = new ArrayBuffer(totalLen)
  const bytes = new Uint8Array(buf)
  const view = new DataView(buf)
  bytes.set(new TextEncoder().encode('DraA'), 0)
  view.setUint16(4, totalLen, false)
  bytes[48] = PacketType.OPUS_16K
  bytes[49] = devModel
  bytes[50] = ssid
  bytes.set(new TextEncoder().encode(callsign).slice(0, 32), 54)
  view.setUint32(86, sourceGroupId, false)
  bytes.set(payload, 90)
  return buf
}

class PageMockWebSocket {
  static OPEN = 1
  static CLOSED = 3
  static instances: PageMockWebSocket[] = []

  url: string
  binaryType = ''
  readyState = PageMockWebSocket.OPEN
  sent: string[] = []
  onopen: (() => void) | null = null
  onmessage: ((ev: { data: unknown }) => void) | null = null
  onerror: ((ev: unknown) => void) | null = null
  onclose: ((ev: { code: number; reason: string }) => void) | null = null

  constructor(url: string) {
    this.url = url
    PageMockWebSocket.instances.push(this)
  }

  send(data: string) {
    this.sent.push(data)
  }

  close() {
    this.readyState = PageMockWebSocket.CLOSED
  }
}

describe('PublicHeader monitor entry linkage', () => {
  it('shows 实时大屏 link only when monitor_enabled is true', () => {
    const theme = createBlueprintTheme('dark')
    mockConfigState.config.monitor_enabled = false
    const { rerender } = render(
      <ThemeProvider theme={theme}>
        <MemoryRouter>
          <PublicHeader />
        </MemoryRouter>
      </ThemeProvider>,
    )
    expect(screen.queryByText('实时大屏')).not.toBeInTheDocument()

    mockConfigState.config.monitor_enabled = true
    rerender(
      <ThemeProvider theme={theme}>
        <MemoryRouter>
          <PublicHeader />
        </MemoryRouter>
      </ThemeProvider>,
    )
    expect(screen.getAllByText('实时大屏').length).toBeGreaterThan(0)
  })
})

describe('PublicMonitorPage', () => {
  beforeEach(() => {
    PageMockWebSocket.instances = []
    vi.stubGlobal('WebSocket', PageMockWebSocket)
    // jsdom canvas 2d context stub
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({
      clearRect: vi.fn(),
      fillRect: vi.fn(),
      fillStyle: '',
    } as unknown as CanvasRenderingContext2D)
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('shows disabled message when public monitor API returns 403', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: false,
      status: 403,
      json: async () => ({ code: 403, error: 'monitor_disabled', message: '公共实时监听大屏未开启' }),
    })))

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <PublicMonitorPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    expect(await screen.findByText('公共实时监听大屏未开启')).toBeInTheDocument()
    expect(PageMockWebSocket.instances).toHaveLength(0)
  })

  it('renders board cards, switches boards, and highlights only the active speaking card', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({
        code: 200,
        data: {
          enabled: true,
          boards: [
            {
              id: 'board-1',
              name: '重点值守',
              groups: [
                { id: 999, name: '全网互联', linked_source_group_ids: [1002] },
                { id: 1005, name: '应急频道', linked_source_group_ids: [] },
              ],
            },
            {
              id: 'board-2',
              name: '华东区',
              groups: [
                { id: 1010, name: '华东互联', linked_source_group_ids: [] },
              ],
            },
          ],
        },
      }),
    })))

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <PublicMonitorPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    expect(await screen.findByText('#999 · 全网互联')).toBeInTheDocument()
    expect(screen.getByText('#1005 · 应急频道')).toBeInTheDocument()
    expect(screen.getByTestId('monitor-activate-audio')).toBeInTheDocument()
    expect(PageMockWebSocket.instances).toHaveLength(1)

    const ws = PageMockWebSocket.instances[0]
    act(() => {
      ws.onopen?.()
    })
    expect(screen.getByTestId('monitor-status-chip')).toHaveTextContent('实时已连接')

    // Emit Type 5 voice from linked source group 1002 -> must light up ONLY card #999
    act(() => {
      ws.onmessage?.({ data: buildVoicePacket('BG7XXX', 7, 1002) })
    })

    expect(screen.getByTestId('monitor-card-999')).toHaveAttribute('data-active', 'true')
    expect(screen.getByTestId('monitor-card-1005')).toHaveAttribute('data-active', 'false')
    expect(screen.getByTestId('monitor-spectrum-999')).toBeInTheDocument()
    expect(screen.getByText('BG7XXX-7')).toBeInTheDocument()

    // Switch to second board tab -> sends select_board and renders board-2 cards
    fireEvent.click(screen.getByRole('tab', { name: '华东区' }))
    await waitFor(() => {
      expect(screen.getByText('#1010 · 华东互联')).toBeInTheDocument()
    })
    expect(ws.sent).toContain(JSON.stringify({ type: 'select_board', board_id: 'board-2' }))
  })

  it('refreshes renamed channel titles in-place on config_changed without reconnecting WebSocket', async () => {
    let fetchCount = 0
    vi.stubGlobal('fetch', vi.fn(async () => {
      fetchCount++
      const groupName = fetchCount === 1 ? '全网互联' : '全网互联（已更名）'
      return {
        ok: true,
        status: 200,
        json: async () => ({
          code: 200,
          data: {
            enabled: true,
            boards: [
              {
                id: 'board-1',
                name: '重点值守',
                groups: [{ id: 999, name: groupName, linked_source_group_ids: [] }],
              },
            ],
          },
        }),
      }
    }))

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <PublicMonitorPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    expect(await screen.findByText('#999 · 全网互联')).toBeInTheDocument()
    expect(PageMockWebSocket.instances).toHaveLength(1)

    const ws = PageMockWebSocket.instances[0]
    act(() => {
      ws.onopen?.()
    })
    act(() => {
      ws.onmessage?.({ data: JSON.stringify({ type: 'config_changed' }) })
    })

    expect(await screen.findByText('#999 · 全网互联（已更名）')).toBeInTheDocument()
    // Must stay on the same single live WebSocket without dropping audio!
    expect(PageMockWebSocket.instances).toHaveLength(1)
  })

  it('auto-unlocks audio on mount when browser permits AudioContext playback without user click', async () => {
    class RunningAudioContextMock {
      state = 'running'
      sampleRate = 16000
      destination = {}
      createGain = () => ({ gain: { value: 1 }, connect() {}, disconnect() {} })
      createDynamicsCompressor = () => ({ connect() {}, disconnect() {} })
      addEventListener() {}
      removeEventListener() {}
      close = vi.fn(async () => {})
    }
    vi.stubGlobal('AudioContext', RunningAudioContextMock)
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({
        code: 200,
        data: {
          enabled: true,
          boards: [
            {
              id: 'board-1',
              name: '重点值守',
              groups: [{ id: 999, name: '全网互联', linked_source_group_ids: [] }],
            },
          ],
        },
      }),
    })))

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <PublicMonitorPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    expect(await screen.findByRole('slider', { name: '总监听音量' })).toBeInTheDocument()
    expect(screen.queryByTestId('monitor-activate-audio')).not.toBeInTheDocument()
  })

  it('shows manual audio unlock fallback and non-sensitive radio telemetry when autoplay stays suspended', async () => {
    let resumeAttempt = 0
    class SuspendedAudioContextMock {
      state: AudioContextState = 'suspended'
      sampleRate = 16000
      destination = {}
      createGain = () => ({ gain: { value: 1 }, connect() {}, disconnect() {} })
      createDynamicsCompressor = () => ({ connect() {}, disconnect() {} })
      addEventListener() {}
      removeEventListener() {}
      resume = vi.fn(async () => {
        resumeAttempt += 1
        if (resumeAttempt > 1) {
          this.state = 'running'
        }
      })
      close = vi.fn(async () => {})
    }
    vi.stubGlobal('AudioContext', SuspendedAudioContextMock)
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({
        code: 200,
        data: {
          enabled: true,
          boards: [
            {
              id: 'board-1',
              name: '华东专网',
              groups: [
                { id: 999, name: '全网互联', linked_source_group_ids: [1002] },
                { id: 1005, name: '应急频道', linked_source_group_ids: [] },
              ],
            },
          ],
        },
      }),
    })))

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <PublicMonitorPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    const activateBtn = await screen.findByTestId('monitor-activate-audio')
    expect(activateBtn).toHaveTextContent('点击开启声音')
    expect(screen.queryByText(/自动播放受限/)).not.toBeInTheDocument()
    expect(screen.queryByText(/只读实时语音/)).not.toBeInTheDocument()
    expect(screen.getByTestId('monitor-telemetry-bar')).toHaveTextContent('守听频道 2 路')
    expect(screen.getByTestId('monitor-telemetry-bar')).toHaveTextContent('当前通联 0 路')
    expect(screen.getByText('已接入 1 路互联')).toBeInTheDocument()

    const ws = PageMockWebSocket.instances[0]
    act(() => {
      ws.onopen?.()
    })
    act(() => {
      ws.onmessage?.({ data: buildVoicePacket('BH4TEST', 9, 1002, 3) })
    })

    expect(screen.getByText('BH4TEST-9')).toBeInTheDocument()
    expect(screen.getByText('Box32-ANA')).toBeInTheDocument()
    expect(screen.getByText('来自 #1002 互联')).toBeInTheDocument()
    expect(screen.getByTestId('monitor-telemetry-bar')).toHaveTextContent('当前通联 1 路')

    fireEvent.click(activateBtn)

    await waitFor(() => {
      expect(screen.getByRole('slider', { name: '总监听音量' })).toBeInTheDocument()
    })
    expect(screen.queryByTestId('monitor-activate-audio')).not.toBeInTheDocument()
  })

  it('opens requested ?board= from URL query and manages screen wake lock during fullscreen', async () => {
    const releaseMock = vi.fn(async () => {})
    const requestWakeLockMock = vi.fn(async () => ({ release: releaseMock }))
    const originalDesc = Object.getOwnPropertyDescriptor(navigator, 'wakeLock')
    Object.defineProperty(navigator, 'wakeLock', {
      configurable: true,
      value: { request: requestWakeLockMock },
    })

    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({
        code: 200,
        data: {
          enabled: true,
          boards: [
            { id: 'board-1', name: '重点值守', groups: [{ id: 999, name: '全网互联', linked_source_group_ids: [] }] },
            { id: 'board-2', name: '华东专网', groups: [{ id: 1010, name: '华东中继', linked_source_group_ids: [] }] },
          ],
        },
      }),
    })))

    try {
      render(
        <ThemeProvider theme={createBlueprintTheme('dark')}>
          <MemoryRouter initialEntries={['/monitor?board=board-2']}>
            <PublicMonitorPage />
          </MemoryRouter>
        </ThemeProvider>,
      )

      expect(await screen.findByText('#1010 · 华东中继')).toBeInTheDocument()
      expect(PageMockWebSocket.instances[0].url).toContain('board_id=board-2')

      // Enter fullscreen -> acquires wake lock; exit fullscreen -> releases wake lock
      fireEvent.click(screen.getByRole('button', { name: '进入全屏大屏模式' }))
      await waitFor(() => {
        expect(requestWakeLockMock).toHaveBeenCalledWith('screen')
      })

      fireEvent.click(screen.getByRole('button', { name: '退出全屏大屏模式' }))
      await waitFor(() => {
        expect(releaseMock).toHaveBeenCalled()
      })
    } finally {
      if (originalDesc) {
        Object.defineProperty(navigator, 'wakeLock', originalDesc)
      } else {
        delete (navigator as unknown as Record<string, unknown>).wakeLock
      }
    }
  })
})
