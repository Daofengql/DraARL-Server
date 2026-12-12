import { MultiChannelAudioMixer } from './radio/opus'
import { PacketType } from '../types/radio'

const DRAARL_VERSION = 'DraA'
const HEADER_SIZE = 90
const VOICE_RELEASE_TIMEOUT_MS = 600
const PING_INTERVAL_MS = 25_000

export interface PublicMonitorBoardGroup {
  id: number
  name: string
  linked_source_group_ids: number[]
}

export interface PublicMonitorBoard {
  id: string
  name: string
  groups: PublicMonitorBoardGroup[]
}

export interface PublicMonitorMeta {
  enabled: boolean
  boards: PublicMonitorBoard[]
}

export type PublicMonitorFetchResult =
  | { status: 'ok'; meta: PublicMonitorMeta }
  | { status: 'disabled'; message: string }
  | { status: 'rate_limited'; message: string }
  | { status: 'error'; message: string }

export type MonitorConnectionStatus =
  | 'idle'
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'disconnected'
  | 'disabled'
  | 'capacity_reached'
  | 'ip_limit_reached'

export interface MonitorChannelActivity {
  groupId: number
  callsign: string
  ssid: number
  devModel: number
  sourceGroupId: number
  startedAt: number
  lastVoiceAt: number
}

export interface DecodedMonitorVoicePacket {
  callsign: string
  ssid: number
  devModel: number
  sourceGroupId: number
  opusData: Uint8Array
}

interface MonitorServerControlFrame {
  type?: string
  error?: string
  message?: string
  data?: {
    board_id?: string
    group_ids?: number[]
  }
}

export interface MonitorServiceCallbacks {
  onStatusChange?: (status: MonitorConnectionStatus, detail?: string) => void
  onActivityChange?: (activities: Record<number, MonitorChannelActivity>) => void
  onBoardConfirmed?: (boardId: string, groupIds: number[]) => void
  onConfigReloadNeeded?: (reconnect: boolean) => void
  onAudioStateChange?: (unlocked: boolean) => void
  onError?: (message: string) => void
}

function decodeFixedCString(bytes: Uint8Array, start: number, length: number): string {
  let end = start + length
  for (let i = start; i < start + length; i++) {
    if (bytes[i] === 0) {
      end = i
      break
    }
  }
  return new TextDecoder().decode(bytes.subarray(start, end)).trim()
}

/**
 * 仅解码公共监听大屏允许处理的 Type 5 (Opus 16K) 实时语音包。
 * 忽略 Type 4 文本与其他控制包，不读取 Username / DevicePassword 字段。
 */
export function decodeMonitorVoicePacket(data: ArrayBuffer): DecodedMonitorVoicePacket | null {
  if (data.byteLength <= HEADER_SIZE) return null

  const bytes = new Uint8Array(data)
  const version = String.fromCharCode(bytes[0], bytes[1], bytes[2], bytes[3])
  if (version !== DRAARL_VERSION) return null

  const view = new DataView(data)
  const declaredLength = view.getUint16(4, false)
  if (declaredLength !== data.byteLength) return null

  const packetType = bytes[48]
  if (packetType !== PacketType.OPUS_16K) return null

  const devModel = bytes[49]
  const ssid = bytes[50]
  const callsign = decodeFixedCString(bytes, 54, 32)
  const sourceGroupId = view.getUint32(86, false)
  if (!Number.isInteger(sourceGroupId) || sourceGroupId <= 0) return null

  const opusData = bytes.slice(HEADER_SIZE)
  if (opusData.length === 0) return null

  return {
    callsign: callsign || 'UNKNOWN',
    ssid,
    devModel,
    sourceGroupId,
    opusData,
  }
}

/**
 * 互联组唯一落位算法（遵循设计文档第 5 节）：
 * 1) 直接命中：若 SourceGroupID 本身在当前看板卡片中，归属该卡片；
 * 2) 跨互联组命中：否则按当前看板展示顺序，归属第一个 linked_source_group_ids 包含 SourceGroupID 的卡片；
 * 3) 未命中：丢弃（例如切组瞬间残留的在途包）。
 */
export function resolveMonitorTargetGroupId(
  boardGroups: ReadonlyArray<PublicMonitorBoardGroup>,
  sourceGroupId: number,
): number | null {
  if (!Number.isInteger(sourceGroupId) || sourceGroupId <= 0 || boardGroups.length === 0) {
    return null
  }
  for (const group of boardGroups) {
    if (group.id === sourceGroupId) {
      return group.id
    }
  }
  for (const group of boardGroups) {
    if (Array.isArray(group.linked_source_group_ids) && group.linked_source_group_ids.includes(sourceGroupId)) {
      return group.id
    }
  }
  return null
}

function resolveApiUrl(path: string): string {
  const baseUrl = (import.meta.env.VITE_API_URL || '').trim()
  if (!baseUrl) return path
  try {
    return new URL(path, baseUrl).toString()
  } catch {
    return `${baseUrl.replace(/\/+$/, '')}${path}`
  }
}

export function buildMonitorWebSocketURL(boardId?: string): string {
  const envWs = (import.meta.env.VITE_WS_URL || '').trim()
  let url: URL
  if (envWs) {
    url = new URL(envWs, window.location.origin)
    if (url.protocol === 'http:') url.protocol = 'ws:'
    if (url.protocol === 'https:') url.protocol = 'wss:'
    const normalizedPath = url.pathname.replace(/\/+$/, '')
    if (normalizedPath.endsWith('/ws/monitor')) {
      url.pathname = normalizedPath
    } else if (normalizedPath.endsWith('/ws')) {
      url.pathname = `${normalizedPath}/monitor`
    } else {
      url.pathname = `${normalizedPath}/ws/monitor`
    }
  } else {
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
    url = new URL(`${protocol}//${window.location.host}/ws/monitor`)
  }
  if (boardId && boardId.trim()) {
    url.searchParams.set('board_id', boardId.trim())
  }
  return url.toString()
}

export async function fetchPublicMonitorConfig(): Promise<PublicMonitorFetchResult> {
  try {
    const response = await fetch(resolveApiUrl('/api/public/monitor/config'), {
      method: 'GET',
      cache: 'no-store',
      credentials: 'omit',
      headers: { Accept: 'application/json' },
    })

    let payload: { code?: number; error?: string; message?: string; data?: PublicMonitorMeta } | null = null
    try {
      payload = await response.json()
    } catch {
      payload = null
    }

    if (response.status === 403 || response.status === 404 || payload?.error === 'monitor_disabled') {
      return {
        status: 'disabled',
        message: payload?.message || '公共实时监听大屏当前未开启',
      }
    }
    if (response.status === 429) {
      return {
        status: 'rate_limited',
        message: payload?.message || '请求过于频繁，请稍后重试',
      }
    }
    if (!response.ok || !payload || payload.code !== 200 || !payload.data) {
      return {
        status: 'error',
        message: payload?.message || '加载监听大屏配置失败',
      }
    }

    const boards: PublicMonitorBoard[] = Array.isArray(payload.data.boards)
      ? payload.data.boards.map((board) => ({
          id: board.id,
          name: board.name,
          groups: Array.isArray(board.groups)
            ? board.groups.map((g) => ({
                id: g.id,
                name: g.name,
                linked_source_group_ids: Array.isArray(g.linked_source_group_ids) ? g.linked_source_group_ids : [],
              }))
            : [],
        }))
      : []

    return {
      status: 'ok',
      meta: {
        enabled: Boolean(payload.data.enabled),
        boards,
      },
    }
  } catch {
    return {
      status: 'error',
      message: '网络连接异常，无法获取监听大屏配置',
    }
  }
}

/**
 * 轻量化公共实时监听大屏服务：
 * 仅包含匿名只读 WebSocket 客户端与独立 MultiChannelAudioMixer；
 * 不包含麦克风采集、WAV 录音缓存、历史消息同步或单标签互斥逻辑。
 */
export class MonitorRadioService {
  private ws: WebSocket | null = null
  private readonly mixer: MultiChannelAudioMixer
  private callbacks: MonitorServiceCallbacks = {}

  private status: MonitorConnectionStatus = 'idle'
  private currentBoard: PublicMonitorBoard | null = null
  private explicitlyClosed = false
  private retryBlocked = false
  private reconnectAttempts = 0
  private consecutiveHandshakeFailures = 0
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null
  private pingTimer: ReturnType<typeof setInterval> | null = null
  private connectionGeneration = 0

  private activities = new Map<number, MonitorChannelActivity>()
  private releaseTimers = new Map<number, ReturnType<typeof setTimeout>>()

  private channelMuted = new Map<number, boolean>()
  private channelSavedVolume = new Map<number, number>()
  private masterVolume = 0.85
  private masterMuted = false

  private readonly handleWindowOnline = () => {
    if (this.explicitlyClosed || this.retryBlocked || !this.currentBoard) return
    if (this.status === 'reconnecting' || this.status === 'disconnected') {
      this.clearReconnectTimer()
      this.openSocket(this.currentBoard)
    }
  }

  constructor(mixer?: MultiChannelAudioMixer) {
    this.mixer = mixer ?? new MultiChannelAudioMixer({ enableChannelAnalysers: true, analyserFftSize: 256 })
    this.mixer.setVolume(this.masterVolume)
    this.mixer.setPlaybackBuffer(160)
    if (typeof this.mixer.setAudioStateChangeHandler === 'function') {
      this.mixer.setAudioStateChangeHandler((state) => {
        this.callbacks.onAudioStateChange?.(state === 'running')
      })
    }
  }

  setCallbacks(callbacks: MonitorServiceCallbacks): void {
    this.callbacks = callbacks
    callbacks.onAudioStateChange?.(this.isAudioUnlocked())
  }

  getStatus(): MonitorConnectionStatus {
    return this.status
  }

  isConnected(): boolean {
    return Boolean(this.ws && this.ws.readyState === WebSocket.OPEN && this.status === 'connected')
  }

  isAudioUnlocked(): boolean {
    return this.mixer.getAudioContextState() === 'running'
  }

  async activateAudio(): Promise<boolean> {
    try {
      await this.mixer.init()
      const unlocked = this.mixer.getAudioContextState() === 'running'
      this.callbacks.onAudioStateChange?.(unlocked)
      return unlocked
    } catch {
      this.callbacks.onAudioStateChange?.(false)
      return false
    }
  }

  getMasterVolume(): number {
    return this.masterVolume
  }

  setMasterVolume(volume: number): void {
    const normalized = Math.max(0, Math.min(1, volume))
    this.masterVolume = normalized
    this.mixer.setVolume(normalized)
    if (normalized > 0 && this.masterMuted) {
      this.masterMuted = false
      this.mixer.unmute()
    }
  }

  isMasterMuted(): boolean {
    return this.masterMuted
  }

  setMasterMuted(muted: boolean): void {
    this.masterMuted = muted
    if (muted) {
      this.mixer.mute()
    } else {
      this.mixer.unmute()
    }
  }

  getChannelVolume(groupId: number): number {
    if (this.channelMuted.get(groupId)) return 0
    return this.channelSavedVolume.get(groupId) ?? 1
  }

  isChannelMuted(groupId: number): boolean {
    return Boolean(this.channelMuted.get(groupId))
  }

  setChannelVolume(groupId: number, volume: number): void {
    const normalized = Math.max(0, Math.min(1, volume))
    if (normalized <= 0) {
      this.channelMuted.set(groupId, true)
      this.mixer.setChannelVolume(groupId, 0)
      return
    }
    this.channelMuted.set(groupId, false)
    this.channelSavedVolume.set(groupId, normalized)
    this.mixer.setChannelVolume(groupId, normalized)
  }

  setChannelMuted(groupId: number, muted: boolean): void {
    this.channelMuted.set(groupId, muted)
    if (muted) {
      this.mixer.setChannelVolume(groupId, 0)
    } else {
      const restored = this.channelSavedVolume.get(groupId) ?? 1
      this.mixer.setChannelVolume(groupId, restored > 0 ? restored : 1)
    }
  }

  getChannelSpectrum(groupId: number, barCount: number, out?: number[]): number[] {
    return this.mixer.getChannelSpectrum(groupId, barCount, out)
  }

  getChannelLevel(groupId: number): number {
    return this.mixer.getChannelLevel(groupId)
  }

  connect(board: PublicMonitorBoard): void {
    this.explicitlyClosed = false
    this.retryBlocked = false
    this.reconnectAttempts = 0
    this.consecutiveHandshakeFailures = 0
    this.currentBoard = board
    this.clearReconnectTimer()
    this.clearActivitiesAndChannels()
    window.addEventListener('online', this.handleWindowOnline)
    this.openSocket(board)
  }

  /**
   * 收到 config_changed 或 board_updated 裁剪后，在不中断现有 WebSocket 与音频播放的前提下
   * 原地更新当前看板的群组名称与 linked_source_group_ids，仅清理被移除频道的音频通道。
   */
  updateBoardMetadata(board: PublicMonitorBoard): void {
    const previousGroupIds = this.currentBoard?.groups.map((g) => g.id) ?? []
    const nextGroupSet = new Set(board.groups.map((g) => g.id))
    const removedGroupIds = previousGroupIds.filter((id) => !nextGroupSet.has(id))

    this.currentBoard = board
    this.syncChannelVolumesForBoard(board)

    if (removedGroupIds.length > 0) {
      let activityChanged = false
      for (const gid of removedGroupIds) {
        const timer = this.releaseTimers.get(gid)
        if (timer) {
          clearTimeout(timer)
          this.releaseTimers.delete(gid)
        }
        if (this.activities.delete(gid)) {
          activityChanged = true
        }
        this.mixer.removeChannel(gid)
      }
      if (activityChanged) {
        this.emitActivities()
      }
    }
  }

  selectBoard(board: PublicMonitorBoard): void {
    const previousGroups = this.currentBoard?.groups.map((g) => g.id) ?? []
    this.currentBoard = board
    this.clearActivitiesAndChannels(previousGroups)
    this.syncChannelVolumesForBoard(board)

    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      try {
        this.ws.send(JSON.stringify({ type: 'select_board', board_id: board.id }))
        return
      } catch {
        // Fallback to clean reconnect below
      }
    }

    if (!this.explicitlyClosed) {
      this.retryBlocked = false
      this.reconnectAttempts = 0
      this.clearReconnectTimer()
      this.openSocket(board)
    }
  }

  reconnect(): void {
    if (!this.currentBoard) return
    this.explicitlyClosed = false
    this.retryBlocked = false
    this.reconnectAttempts = 0
    this.consecutiveHandshakeFailures = 0
    this.clearReconnectTimer()
    this.openSocket(this.currentBoard)
  }

  disconnect(): void {
    this.explicitlyClosed = true
    this.consecutiveHandshakeFailures = 0
    this.connectionGeneration++
    window.removeEventListener('online', this.handleWindowOnline)
    this.clearReconnectTimer()
    this.stopPing()
    this.closeSocket()
    this.clearActivitiesAndChannels()
    this.setStatus('disconnected')
  }

  destroy(): void {
    this.disconnect()
    this.mixer.destroy()
  }

  private openSocket(board: PublicMonitorBoard): void {
    this.closeSocket()
    this.stopPing()
    this.syncChannelVolumesForBoard(board)

    const generation = ++this.connectionGeneration
    let opened = false
    this.setStatus(this.reconnectAttempts > 0 ? 'reconnecting' : 'connecting')

    let ws: WebSocket
    try {
      ws = new WebSocket(buildMonitorWebSocketURL(board.id))
    } catch {
      this.setStatus('disconnected', '无法建立监听连接')
      this.scheduleReconnect()
      return
    }

    ws.binaryType = 'arraybuffer'
    this.ws = ws

    ws.onopen = () => {
      if (this.ws !== ws || generation !== this.connectionGeneration) return
      opened = true
      this.reconnectAttempts = 0
      this.consecutiveHandshakeFailures = 0
      this.setStatus('connected')
      this.startPing()
    }

    ws.onmessage = (event) => {
      if (this.ws !== ws || generation !== this.connectionGeneration) return
      if (event.data instanceof ArrayBuffer) {
        this.handleBinaryVoiceFrame(event.data)
      } else if (typeof event.data === 'string') {
        this.handleControlFrame(event.data)
      }
    }

    ws.onerror = () => {
      // Detailed status transition happens in onclose.
    }

    ws.onclose = (event) => {
      if (this.ws === ws) {
        this.ws = null
      }
      if (generation !== this.connectionGeneration || this.explicitlyClosed) return
      this.stopPing()

      if (event.code === 1008) {
        if (event.reason === 'monitor_disabled') {
          this.retryBlocked = true
          this.setStatus('disabled', '公共实时监听大屏已关闭')
          return
        }
        if (event.reason === 'board_unavailable') {
          this.setStatus('reconnecting', '分组配置已更新，正在刷新看板')
          this.callbacks.onConfigReloadNeeded?.(true)
          return
        }
        if (event.reason === 'monitor_capacity_reached') {
          this.retryBlocked = true
          this.setStatus('capacity_reached', '当前匿名监听人数已达上限')
          return
        }
        if (event.reason === 'monitor_ip_limit_reached') {
          this.retryBlocked = true
          this.setStatus('ip_limit_reached', '当前 IP 并发监听连接数已达上限')
          return
        }
      }

      if (!opened) {
        this.consecutiveHandshakeFailures++
        void this.probeHandshakeRejection(generation)
        return
      }

      this.scheduleReconnect()
    }
  }

  private async probeHandshakeRejection(generation: number): Promise<void> {
    const check = await fetchPublicMonitorConfig()
    if (generation !== this.connectionGeneration || this.explicitlyClosed) return
    if (check.status === 'disabled') {
      this.retryBlocked = true
      this.setStatus('disabled', check.message)
      return
    }
    if (check.status === 'ok' && check.meta.boards.length === 0) {
      this.callbacks.onConfigReloadNeeded?.(true)
      return
    }
    const detail =
      this.consecutiveHandshakeFailures >= 2
        ? '连接建立失败（可能是网络异常或并发连接数已达上限），正在重试...'
        : undefined
    this.scheduleReconnect(detail)
  }

  private handleControlFrame(raw: string): void {
    try {
      const frame = JSON.parse(raw) as MonitorServerControlFrame
      if (frame.type === 'pong') return
      if (frame.type === 'config_changed') {
        this.callbacks.onConfigReloadNeeded?.(false)
        return
      }
      if (frame.type === 'board_updated' && frame.data?.board_id) {
        const groupIds = Array.isArray(frame.data.group_ids) ? frame.data.group_ids : []
        this.callbacks.onBoardConfirmed?.(frame.data.board_id, groupIds)
        if (this.currentBoard && this.currentBoard.id === frame.data.board_id) {
          const currentIds = this.currentBoard.groups.map((g) => g.id)
          const sameLength = currentIds.length === groupIds.length
          const sameItems = sameLength && currentIds.every((id, idx) => id === groupIds[idx])
          if (!sameItems) {
            this.callbacks.onConfigReloadNeeded?.(false)
          }
        }
        return
      }
      if (frame.type === 'error') {
        if (frame.error === 'board_not_found') {
          this.callbacks.onConfigReloadNeeded?.(true)
        } else if (frame.message) {
          this.callbacks.onError?.(frame.message)
        }
      }
    } catch {
      // Ignore malformed control frames safely.
    }
  }

  private handleBinaryVoiceFrame(data: ArrayBuffer): void {
    if (!this.currentBoard) return
    const packet = decodeMonitorVoicePacket(data)
    if (!packet) return

    const targetGroupId = resolveMonitorTargetGroupId(this.currentBoard.groups, packet.sourceGroupId)
    if (targetGroupId === null) return

    const now = Date.now()
    const existing = this.activities.get(targetGroupId)
    const sameSpeaker =
      existing !== undefined &&
      existing.callsign === packet.callsign &&
      existing.ssid === packet.ssid &&
      existing.devModel === packet.devModel &&
      existing.sourceGroupId === packet.sourceGroupId
    const startedAt = sameSpeaker ? existing.startedAt : now
    const changed = !sameSpeaker

    this.activities.set(targetGroupId, {
      groupId: targetGroupId,
      callsign: packet.callsign,
      ssid: packet.ssid,
      devModel: packet.devModel,
      sourceGroupId: packet.sourceGroupId,
      startedAt,
      lastVoiceAt: now,
    })

    const prevTimer = this.releaseTimers.get(targetGroupId)
    if (prevTimer) clearTimeout(prevTimer)
    this.releaseTimers.set(
      targetGroupId,
      setTimeout(() => {
        this.releaseTimers.delete(targetGroupId)
        if (this.activities.delete(targetGroupId)) {
          this.emitActivities()
        }
      }, VOICE_RELEASE_TIMEOUT_MS),
    )

    if (changed) {
      this.emitActivities()
    }

    // 仅在音频已解锁时进入 Web Audio 播放（零历史、零 WAV 累积）；
    // 未解锁前仅对瞬时帧计算实时语音能量频谱供看板跃动展示。
    const streamKey = `${targetGroupId}:${packet.callsign}-${packet.ssid}`
    if (this.isAudioUnlocked()) {
      void this.mixer.play(streamKey, targetGroupId, packet.opusData)
    } else if (typeof this.mixer.previewSpectrum === 'function') {
      void this.mixer.previewSpectrum(streamKey, targetGroupId, packet.opusData)
    }
  }

  private syncChannelVolumesForBoard(board: PublicMonitorBoard): void {
    for (const group of board.groups) {
      const volume = this.channelMuted.get(group.id)
        ? 0
        : (this.channelSavedVolume.get(group.id) ?? 1)
      this.mixer.setChannelVolume(group.id, volume)
    }
  }

  private clearActivitiesAndChannels(previousGroupIds?: number[]): void {
    for (const timer of this.releaseTimers.values()) {
      clearTimeout(timer)
    }
    this.releaseTimers.clear()
    const hadActivities = this.activities.size > 0
    const groupsToRemove = new Set<number>(previousGroupIds ?? [])
    for (const gid of this.activities.keys()) groupsToRemove.add(gid)
    this.activities.clear()
    for (const gid of groupsToRemove) {
      this.mixer.removeChannel(gid)
    }
    if (hadActivities) {
      this.emitActivities()
    }
  }

  private emitActivities(): void {
    const snapshot: Record<number, MonitorChannelActivity> = {}
    for (const [groupId, activity] of this.activities.entries()) {
      snapshot[groupId] = { ...activity }
    }
    this.callbacks.onActivityChange?.(snapshot)
  }

  private setStatus(status: MonitorConnectionStatus, detail?: string): void {
    this.status = status
    this.callbacks.onStatusChange?.(status, detail)
  }

  private startPing(): void {
    this.stopPing()
    this.pingTimer = setInterval(() => {
      if (this.ws && this.ws.readyState === WebSocket.OPEN) {
        try {
          this.ws.send(JSON.stringify({ type: 'ping' }))
        } catch {
          // Ignore; onclose handles recovery.
        }
      }
    }, PING_INTERVAL_MS)
  }

  private stopPing(): void {
    if (this.pingTimer) {
      clearInterval(this.pingTimer)
      this.pingTimer = null
    }
  }

  private closeSocket(): void {
    if (this.ws) {
      const socket = this.ws
      this.ws = null
      try {
        socket.close(1000, 'client_disconnect')
      } catch {
        // Ignore close errors.
      }
    }
  }

  private scheduleReconnect(detail?: string): void {
    if (this.explicitlyClosed || this.retryBlocked || !this.currentBoard || this.reconnectTimer) {
      return
    }
    const delay = Math.min(20_000, Math.round(2_000 * Math.pow(1.5, Math.min(this.reconnectAttempts, 6))))
    this.reconnectAttempts++
    this.setStatus('reconnecting', detail)
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null
      if (this.currentBoard && !this.explicitlyClosed && !this.retryBlocked) {
        this.openSocket(this.currentBoard)
      }
    }, delay)
  }

  private clearReconnectTimer(): void {
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = null
    }
  }
}
