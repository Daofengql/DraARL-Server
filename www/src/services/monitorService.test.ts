import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PacketType } from '../types/radio'
import {
  decodeMonitorVoicePacket,
  MonitorRadioService,
  resolveMonitorTargetGroupId,
  type MonitorChannelActivity,
  type MonitorConnectionStatus,
  type PublicMonitorBoard,
} from './monitorService'
import type { MultiChannelAudioMixer } from './radio/opus'

function buildPacket(options: {
  type: number
  callsign?: string
  ssid?: number
  devModel?: number
  sourceGroupId?: number
  payload?: number[]
  username?: string
}): ArrayBuffer {
  const payload = options.payload ?? [0x80, 0x01, 0x02]
  const totalLen = 90 + payload.length
  const buf = new ArrayBuffer(totalLen)
  const bytes = new Uint8Array(buf)
  const view = new DataView(buf)
  bytes.set(new TextEncoder().encode('DraA'), 0)
  view.setUint16(4, totalLen, false)
  if (options.username) {
    bytes.set(new TextEncoder().encode(options.username).slice(0, 32), 6)
  }
  bytes[48] = options.type
  bytes[49] = options.devModel ?? 1
  bytes[50] = options.ssid ?? 7
  if (options.callsign) {
    bytes.set(new TextEncoder().encode(options.callsign).slice(0, 32), 54)
  }
  view.setUint32(86, options.sourceGroupId ?? 999, false)
  bytes.set(payload, 90)
  return buf
}

class MockWebSocket {
  static OPEN = 1
  static CLOSED = 3
  static instances: MockWebSocket[] = []

  url: string
  binaryType = ''
  readyState = MockWebSocket.OPEN
  sent: string[] = []
  onopen: (() => void) | null = null
  onmessage: ((ev: { data: unknown }) => void) | null = null
  onerror: ((ev: unknown) => void) | null = null
  onclose: ((ev: { code: number; reason: string }) => void) | null = null

  constructor(url: string) {
    this.url = url
    MockWebSocket.instances.push(this)
  }

  send(data: string) {
    this.sent.push(data)
  }

  close(code = 1000, reason = '') {
    this.readyState = MockWebSocket.CLOSED
    this.onclose?.({ code, reason })
  }

  emitOpen() {
    this.readyState = MockWebSocket.OPEN
    this.onopen?.()
  }

  emitMessage(data: unknown) {
    this.onmessage?.({ data })
  }

  emitServerClose(code: number, reason: string) {
    this.readyState = MockWebSocket.CLOSED
    this.onclose?.({ code, reason })
  }
}

describe('monitorService protocol & routing helpers', () => {
  it('decodes Type 5 Opus voice packets and rejects Type 4 text or invalid packets', () => {
    const voice = buildPacket({ type: PacketType.OPUS_16K, callsign: 'BG7XXX', ssid: 7, devModel: 105, sourceGroupId: 999, payload: [0x80, 0xaa] })
    const decoded = decodeMonitorVoicePacket(voice)
    expect(decoded).not.toBeNull()
    expect(decoded!.callsign).toBe('BG7XXX')
    expect(decoded!.ssid).toBe(7)
    expect(decoded!.devModel).toBe(105)
    expect(decoded!.sourceGroupId).toBe(999)
    expect(Array.from(decoded!.opusData)).toEqual([0x80, 0xaa])

    const text = buildPacket({ type: PacketType.TEXT_MESSAGE, callsign: 'BG7TXT', sourceGroupId: 999, payload: [0x41, 0x42] })
    expect(decodeMonitorVoicePacket(text)).toBeNull()

    const heartbeat = buildPacket({ type: PacketType.HEARTBEAT, callsign: 'BG7HB', sourceGroupId: 999, payload: [] })
    expect(decodeMonitorVoicePacket(heartbeat)).toBeNull()
  })

  it('resolves linked source groups uniquely: direct match first, then first linked card, else drop', () => {
    const boardGroups = [
      { id: 999, name: '全网互联', linked_source_group_ids: [1001, 1002] },
      { id: 1001, name: '华东应急', linked_source_group_ids: [999, 1002] },
      { id: 1005, name: '独立频道', linked_source_group_ids: [] },
    ]

    // Direct match takes precedence even when 999 also lists 1001 in linked_source_group_ids
    expect(resolveMonitorTargetGroupId(boardGroups, 1001)).toBe(1001)
    expect(resolveMonitorTargetGroupId(boardGroups, 999)).toBe(999)
    // Cross-linked group 1002 not directly on board -> uniquely lands on first linked card (999)
    expect(resolveMonitorTargetGroupId(boardGroups, 1002)).toBe(999)
    // Unrelated / stale in-flight group -> dropped
    expect(resolveMonitorTargetGroupId(boardGroups, 8888)).toBeNull()
  })
})

describe('MonitorRadioService runtime behavior', () => {
  let mixerMock: {
    getAudioContextState: ReturnType<typeof vi.fn>
    init: ReturnType<typeof vi.fn>
    play: ReturnType<typeof vi.fn>
    previewSpectrum: ReturnType<typeof vi.fn>
    setVolume: ReturnType<typeof vi.fn>
    setPlaybackBuffer: ReturnType<typeof vi.fn>
    mute: ReturnType<typeof vi.fn>
    unmute: ReturnType<typeof vi.fn>
    setChannelVolume: ReturnType<typeof vi.fn>
    getChannelSpectrum: ReturnType<typeof vi.fn>
    getChannelLevel: ReturnType<typeof vi.fn>
    removeChannel: ReturnType<typeof vi.fn>
    destroy: ReturnType<typeof vi.fn>
  }

  beforeEach(() => {
    vi.useFakeTimers()
    MockWebSocket.instances = []
    vi.stubGlobal('WebSocket', MockWebSocket)
    mixerMock = {
      getAudioContextState: vi.fn(() => 'running'),
      init: vi.fn(async () => {}),
      play: vi.fn(async () => {}),
      previewSpectrum: vi.fn(async () => {}),
      setVolume: vi.fn(),
      setPlaybackBuffer: vi.fn(),
      mute: vi.fn(),
      unmute: vi.fn(),
      setChannelVolume: vi.fn(),
      getChannelSpectrum: vi.fn(() => []),
      getChannelLevel: vi.fn(() => 0),
      removeChannel: vi.fn(),
      destroy: vi.fn(),
    }
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('lights up active card on Type 5 voice, clears after 600ms timeout, ignores Type 4, and handles mute/board switch', async () => {
    const board1: PublicMonitorBoard = {
      id: 'board-1',
      name: '主屏',
      groups: [
        { id: 999, name: '全网互联', linked_source_group_ids: [1002] },
        { id: 1005, name: '应急频道', linked_source_group_ids: [] },
      ],
    }
    const board2: PublicMonitorBoard = {
      id: 'board-2',
      name: '副屏',
      groups: [{ id: 1010, name: '华北频道', linked_source_group_ids: [] }],
    }

    const service = new MonitorRadioService(mixerMock as unknown as MultiChannelAudioMixer)
    let latestActivities: Record<number, MonitorChannelActivity> = {}
    let latestStatus: MonitorConnectionStatus = 'idle'
    service.setCallbacks({
      onActivityChange: (a) => { latestActivities = a },
      onStatusChange: (s) => { latestStatus = s },
    })

    service.connect(board1)
    const ws = MockWebSocket.instances[0]
    expect(ws.url).toContain('/ws/monitor?board_id=board-1')
    ws.emitOpen()
    expect(latestStatus).toBe('connected')

    // Local channel mute / unmute restores prior volume purely on GainNode
    service.setChannelVolume(999, 0.6)
    service.setChannelMuted(999, true)
    expect(mixerMock.setChannelVolume).toHaveBeenLastCalledWith(999, 0)
    service.setChannelMuted(999, false)
    expect(mixerMock.setChannelVolume).toHaveBeenLastCalledWith(999, 0.6)

    // Type 4 text is ignored
    ws.emitMessage(buildPacket({ type: PacketType.TEXT_MESSAGE, callsign: 'BG7TXT', sourceGroupId: 999 }))
    expect(Object.keys(latestActivities)).toHaveLength(0)
    expect(mixerMock.play).not.toHaveBeenCalled()

    // Cross-linked Type 5 voice from group 1002 lands uniquely on card 999 and preserves startedAt for ongoing TX
    ws.emitMessage(buildPacket({ type: PacketType.OPUS_16K, callsign: 'BG7XXX', ssid: 7, devModel: 3, sourceGroupId: 1002 }))
    const firstStartedAt = latestActivities[999]?.startedAt
    expect(latestActivities[999]).toMatchObject({ groupId: 999, callsign: 'BG7XXX', ssid: 7, devModel: 3, sourceGroupId: 1002 })
    expect(typeof firstStartedAt).toBe('number')
    vi.advanceTimersByTime(200)
    ws.emitMessage(buildPacket({ type: PacketType.OPUS_16K, callsign: 'BG7XXX', ssid: 7, devModel: 3, sourceGroupId: 1002 }))
    expect(latestActivities[999]?.startedAt).toBe(firstStartedAt)
    expect(latestActivities[1005]).toBeUndefined()
    expect(mixerMock.play).toHaveBeenCalledWith('999:BG7XXX-7', 999, expect.any(Uint8Array))

    // After 600ms without packets, glow/activity clears with zero history left behind
    vi.advanceTimersByTime(600)
    expect(Object.keys(latestActivities)).toHaveLength(0)

    // Switching boards sends select_board over WS and removes old channels
    service.selectBoard(board2)
    expect(ws.sent).toContain(JSON.stringify({ type: 'select_board', board_id: 'board-2' }))
    expect(mixerMock.removeChannel).toHaveBeenCalledWith(999)
    expect(mixerMock.removeChannel).toHaveBeenCalledWith(1005)

    // Server closing with 1008 monitor_disabled stops reconnecting cleanly
    ws.emitServerClose(1008, 'monitor_disabled')
    expect(latestStatus).toBe('disabled')
    vi.advanceTimersByTime(10_000)
    expect(MockWebSocket.instances).toHaveLength(1)

    service.destroy()
    expect(mixerMock.destroy).toHaveBeenCalledTimes(1)
  })

  it('refreshes board metadata in-place on config_changed without dropping WS or surviving active channel', () => {
    const initialBoard: PublicMonitorBoard = {
      id: 'board-1',
      name: '主屏',
      groups: [
        { id: 999, name: '全网互联', linked_source_group_ids: [] },
        { id: 1005, name: '将被移除', linked_source_group_ids: [] },
      ],
    }
    const updatedBoard: PublicMonitorBoard = {
      id: 'board-1',
      name: '主屏',
      groups: [
        { id: 999, name: '全网互联改名', linked_source_group_ids: [1008] },
      ],
    }

    const service = new MonitorRadioService(mixerMock as unknown as MultiChannelAudioMixer)
    const reloadCalls: boolean[] = []
    let latestActivities: Record<number, MonitorChannelActivity> = {}
    service.setCallbacks({
      onConfigReloadNeeded: (reconnect) => { reloadCalls.push(reconnect) },
      onActivityChange: (a) => { latestActivities = a },
    })

    service.connect(initialBoard)
    const ws = MockWebSocket.instances[0]
    ws.emitOpen()
    expect(service.isConnected()).toBe(true)

    // Both channels active
    ws.emitMessage(buildPacket({ type: PacketType.OPUS_16K, callsign: 'BG7AAA', ssid: 1, sourceGroupId: 999 }))
    ws.emitMessage(buildPacket({ type: PacketType.OPUS_16K, callsign: 'BG7BBB', ssid: 2, sourceGroupId: 1005 }))
    expect(Object.keys(latestActivities).map(Number).sort((a, b) => a - b)).toEqual([999, 1005])

    // Server sends config_changed -> requests non-reconnecting sync
    ws.emitMessage(JSON.stringify({ type: 'config_changed' }))
    expect(reloadCalls).toEqual([false])

    // In-place update preserves 999 and only removes 1005; no second WS created
    service.updateBoardMetadata(updatedBoard)
    expect(MockWebSocket.instances).toHaveLength(1)
    expect(mixerMock.removeChannel).toHaveBeenCalledWith(1005)
    expect(mixerMock.removeChannel).not.toHaveBeenCalledWith(999)
    expect(latestActivities[999]?.callsign).toBe('BG7AAA')
    expect(latestActivities[1005]).toBeUndefined()

    // Newly linked source group 1008 now routes to card 999
    ws.emitMessage(buildPacket({ type: PacketType.OPUS_16K, callsign: 'BG7LNK', ssid: 3, sourceGroupId: 1008 }))
    expect(latestActivities[999]?.callsign).toBe('BG7LNK')

    // When AudioContext is not unlocked yet, pre-unlock spectrum analysis is invoked without AudioContext init
    mixerMock.getAudioContextState.mockReturnValue('uninitialized')
    ws.emitMessage(buildPacket({ type: PacketType.OPUS_16K, callsign: 'BG7PRE', ssid: 5, sourceGroupId: 999 }))
    expect(mixerMock.previewSpectrum).toHaveBeenCalledWith('999:BG7PRE-5', 999, expect.any(Uint8Array))

    service.destroy()
  })
})
