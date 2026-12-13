import { memo, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link as RouterLink, useSearchParams } from 'react-router-dom'
import {
  Alert,
  Box,
  Button,
  Chip,
  CircularProgress,
  IconButton,
  Paper,
  Slider,
  Stack,
  Tab,
  Tabs,
  Tooltip,
  Typography,
} from '@mui/material'
import { alpha, keyframes, useTheme } from '@mui/material/styles'
import Fullscreen from '@mui/icons-material/Fullscreen'
import FullscreenExit from '@mui/icons-material/FullscreenExit'
import GraphicEq from '@mui/icons-material/GraphicEq'
import Refresh from '@mui/icons-material/Refresh'
import VolumeOff from '@mui/icons-material/VolumeOff'
import VolumeUp from '@mui/icons-material/VolumeUp'
import { PublicPageLayout } from '../../components/layout'
import { blueprintGridSx } from '../../theme/blueprint'
import { getDevModelName } from '../../utils/deviceModel'
import { usePageTitle } from '../../hooks/usePageTitle'
import {
  fetchPublicMonitorConfig,
  MonitorRadioService,
  type MonitorChannelActivity,
  type MonitorConnectionStatus,
  type PublicMonitorBoard,
  type PublicMonitorBoardGroup,
} from '../../services/monitorService'

const METER_BAR_COUNT = 28
const METER_SEGMENT_COUNT = 12

const SPECTRUM_PALETTE_DARK = [
  '#26d9f0', '#26d9f0', '#26d9f0', // 0..2: 青蓝低频底座
  '#00f59b', '#00f59b', '#00f59b', // 3..5: 翠绿语音主带
  '#ffd13b', '#ffd13b', '#ff9f30', // 6..8: 金橙中高能量
  '#ff7b29', '#ff5733',            // 9..10: 炽橙高电平
  '#ff3d71',                       // 11: 玫红峰值
] as const

const SPECTRUM_PALETTE_LIGHT = [
  '#00838f', '#00838f', '#00838f',
  '#00a86b', '#00a86b', '#00a86b',
  '#d98200', '#d98200', '#e66a00',
  '#e64a19', '#d83228',
  '#c2185b',
] as const

const pulseGlow = keyframes`
  0%, 100% {
    opacity: 1;
  }
  50% {
    opacity: 0.72;
  }
`

const STATUS_META: Record<MonitorConnectionStatus, { label: string; color: 'default' | 'success' | 'warning' | 'error' | 'info' }> = {
  idle: { label: '准备中', color: 'default' },
  connecting: { label: '连接中', color: 'info' },
  connected: { label: '实时已连接', color: 'success' },
  reconnecting: { label: '重连中', color: 'warning' },
  disconnected: { label: '已断开', color: 'default' },
  disabled: { label: '未开启', color: 'default' },
  capacity_reached: { label: '通道已满', color: 'error' },
  ip_limit_reached: { label: '同时连接过多', color: 'error' },
}

function formatTxDuration(startedAt: number, nowMs: number): string {
  const totalSeconds = Math.max(0, Math.floor((nowMs - startedAt) / 1000))
  const minutes = Math.floor(totalSeconds / 60)
  const seconds = totalSeconds % 60
  return `${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`
}

function formatClockHMS(ms: number, useUtc = false): string {
  const d = new Date(ms)
  const h = useUtc ? d.getUTCHours() : d.getHours()
  const m = useUtc ? d.getUTCMinutes() : d.getMinutes()
  const s = useUtc ? d.getUTCSeconds() : d.getSeconds()
  return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

interface ChannelCardProps {
  group: PublicMonitorBoardGroup
  activity?: MonitorChannelActivity
  muted: boolean
  volume: number
  audioUnlocked: boolean
  txElapsedLabel: string | null
  onActivateAudio: () => void | Promise<void>
  onToggleMute: (groupId: number) => void
  onVolumeChange: (groupId: number, volume: number) => void
  registerCanvas: (groupId: number, canvas: HTMLCanvasElement | null) => void
}

const MonitorChannelCard = memo(function MonitorChannelCard({
  group,
  activity,
  muted,
  volume,
  audioUnlocked,
  txElapsedLabel,
  onActivateAudio,
  onToggleMute,
  onVolumeChange,
  registerCanvas,
}: ChannelCardProps) {
  const theme = useTheme()
  const isActive = Boolean(activity)
  const speakerLabel = activity ? `${activity.callsign}-${activity.ssid}` : ''
  const terminalLabel = activity && activity.devModel > 0 ? getDevModelName(activity.devModel) : ''
  const isCrossLinked = Boolean(activity && activity.sourceGroupId > 0 && activity.sourceGroupId !== group.id)
  const linkedCount = group.linked_source_group_ids?.length ?? 0

  const glowShadow = isActive
    ? `0 0 0 1px ${theme.palette.primary.main}, 0 0 22px ${alpha(theme.palette.primary.main, theme.palette.mode === 'dark' ? 0.36 : 0.24)}`
    : 'none'

  return (
    <Paper
      data-testid={`monitor-card-${group.id}`}
      data-active={isActive ? 'true' : 'false'}
      variant="outlined"
      sx={{
        display: 'flex',
        flexDirection: 'column',
        minHeight: 228,
        position: 'relative',
        borderWidth: 1,
        borderColor: isActive ? 'primary.main' : 'divider',
        bgcolor: isActive
          ? alpha(theme.palette.primary.main, theme.palette.mode === 'dark' ? 0.08 : 0.04)
          : 'background.paper',
        boxShadow: glowShadow,
        transition: 'border-color 150ms ease, box-shadow 150ms ease, background-color 150ms ease',
      }}
    >
      {/* 顶部栏：#群组ID · 群组名称 + 频道音量控制 */}
      <Box
        sx={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 1,
          px: 2,
          py: 1.25,
          borderBottom: '1px solid',
          borderColor: isActive ? alpha(theme.palette.primary.main, 0.45) : 'divider',
        }}
      >
        <Typography
          variant="subtitle2"
          noWrap
          title={`#${group.id} · ${group.name}`}
          sx={{
            fontWeight: 700,
            color: isActive ? 'primary.main' : 'text.primary',
            minWidth: 0,
            flex: 1,
          }}
        >
          #{group.id} · {group.name}
        </Typography>

        <Box sx={{ display: 'flex', alignItems: 'center', gap: 0.75, flexShrink: 0 }}>
          <Tooltip title={muted ? '取消此频道静音' : '静音此频道'}>
            <IconButton
              size="small"
              aria-label={muted ? `取消静音 #${group.id}` : `静音 #${group.id}`}
              onClick={() => onToggleMute(group.id)}
              sx={{
                p: 0.5,
                color: muted ? 'text.disabled' : 'text.secondary',
              }}
            >
              {muted ? <VolumeOff fontSize="small" /> : <VolumeUp fontSize="small" />}
            </IconButton>
          </Tooltip>
          <Slider
            size="small"
            aria-label={`频道 #${group.id} 音量`}
            value={Math.round((muted ? 0 : volume) * 100)}
            min={0}
            max={100}
            onChange={(_, val) => onVolumeChange(group.id, (Array.isArray(val) ? val[0] : val) / 100)}
            sx={{
              width: 68,
              py: 0.5,
              color: muted ? 'text.disabled' : 'secondary.main',
              '& .MuiSlider-thumb': { width: 10, height: 10, borderRadius: 0 },
              '& .MuiSlider-rail': { opacity: 0.3 },
            }}
          />
        </Box>
      </Box>

      {/* 非敏感遥测条：接收状态 / 终端型号 / 路由来源 / 实时通联计时 */}
      <Box
        sx={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 1,
          px: 2,
          pt: 1,
          minHeight: 28,
          fontFamily: 'monospace',
          fontSize: '0.68rem',
        }}
      >
        {isActive && activity ? (
          <>
            <Box sx={{ display: 'flex', alignItems: 'center', gap: 0.65, flexWrap: 'wrap', minWidth: 0 }}>
              <Box
                component="span"
                sx={{
                  px: 0.6,
                  py: 0.1,
                  border: '1px solid',
                  borderColor: 'primary.main',
                  bgcolor: alpha(theme.palette.primary.main, 0.14),
                  color: 'primary.main',
                  fontWeight: 700,
                  letterSpacing: '0.06em',
                  lineHeight: 1.3,
                }}
              >
                RX
              </Box>
              {terminalLabel && (
                <Box
                  component="span"
                  sx={{
                    px: 0.6,
                    py: 0.1,
                    border: '1px solid',
                    borderColor: 'divider',
                    color: 'text.secondary',
                    lineHeight: 1.3,
                  }}
                >
                  {terminalLabel}
                </Box>
              )}
              <Box
                component="span"
                sx={{
                  px: 0.6,
                  py: 0.1,
                  border: '1px solid',
                  borderColor: isCrossLinked ? alpha(theme.palette.secondary.main, 0.5) : 'divider',
                  color: isCrossLinked ? 'secondary.main' : 'text.secondary',
                  lineHeight: 1.3,
                }}
              >
                {isCrossLinked ? `来自 #${activity.sourceGroupId} 互联` : '本组直通'}
              </Box>
            </Box>
            {txElapsedLabel && (
              <Typography
                component="span"
                variant="caption"
                sx={{
                  fontFamily: 'monospace',
                  fontVariantNumeric: 'tabular-nums',
                  fontSize: '0.72rem',
                  fontWeight: 700,
                  color: 'primary.main',
                  flexShrink: 0,
                }}
              >
                {txElapsedLabel}
              </Typography>
            )}
          </>
        ) : (
          <>
            <Typography
              component="span"
              variant="caption"
              sx={{
                fontFamily: 'monospace',
                fontSize: '0.68rem',
                letterSpacing: '0.08em',
                color: 'text.disabled',
                userSelect: 'none',
              }}
            >
              STANDBY · 守听
            </Typography>
            {linkedCount > 0 && (
              <Typography
                component="span"
                variant="caption"
                sx={{
                  fontFamily: 'monospace',
                  fontSize: '0.68rem',
                  color: 'text.secondary',
                  userSelect: 'none',
                }}
              >
                已接入 {linkedCount} 路互联
              </Typography>
            )}
          </>
        )}
      </Box>

      {/* 主体：呼号显示 + 正下方多色音量跃动频谱 */}
      <Box
        sx={{
          flex: 1,
          display: 'flex',
          flexDirection: 'column',
          alignItems: 'center',
          justifyContent: 'center',
          gap: 1.25,
          px: 2,
          pt: 0.75,
          pb: 1.75,
          minHeight: 146,
        }}
      >
        <Box
          sx={{
            minHeight: 34,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            maxWidth: '100%',
          }}
        >
          {isActive ? (
            <Box sx={{ display: 'flex', alignItems: 'center', gap: 1.25, maxWidth: '100%' }}>
              <Box
                component="span"
                aria-hidden="true"
                sx={{
                  width: 10,
                  height: 10,
                  flexShrink: 0,
                  bgcolor: 'primary.main',
                  boxShadow: `0 0 10px ${theme.palette.primary.main}`,
                  animation: `${pulseGlow} 1.2s ease-in-out infinite`,
                  '@media (prefers-reduced-motion: reduce)': {
                    animation: 'none',
                  },
                }}
              />
              <Typography
                component="div"
                variant="h5"
                noWrap
                title={speakerLabel}
                sx={{
                  fontWeight: 700,
                  letterSpacing: '0.04em',
                  color: 'text.primary',
                  fontVariantNumeric: 'tabular-nums',
                }}
              >
                {speakerLabel}
              </Typography>
            </Box>
          ) : (
            <Typography
              variant="body2"
              sx={{
                color: 'text.disabled',
                letterSpacing: '0.14em',
                userSelect: 'none',
              }}
            >
              静噪守听 · 等待语音
            </Typography>
          )}
        </Box>

        {/* 呼号正下方：28 通道 × 12 段多色音量跃动实时频谱 */}
        <Box
          sx={{
            width: '100%',
            px: 1.25,
            py: 0.75,
            border: '1px solid',
            borderColor: isActive ? alpha(theme.palette.primary.main, 0.35) : 'divider',
            bgcolor: theme.palette.mode === 'dark' ? '#09131d' : '#f4f7fa',
            transition: 'border-color 150ms ease',
          }}
        >
          <Box
            component="canvas"
            ref={(el: HTMLCanvasElement | null) => registerCanvas(group.id, el)}
            width={560}
            height={116}
            aria-label={`频道 #${group.id} 实时音频频谱`}
            data-testid={`monitor-spectrum-${group.id}`}
            sx={{
              display: 'block',
              width: '100%',
              height: 58,
              opacity: muted ? 0.38 : 1,
              transition: 'opacity 150ms ease',
            }}
          />
        </Box>

        {isActive && !audioUnlocked && (
          <Button
            size="small"
            variant="text"
            color="warning"
            onClick={() => void onActivateAudio()}
            sx={{ mt: -0.75, py: 0.15, px: 1, fontSize: '0.72rem', minWidth: 0 }}
          >
            正在接收语音 · 点击此处或页面任意位置开启声音
          </Button>
        )}
      </Box>
    </Paper>
  )
})

export function PublicMonitorPage() {
  usePageTitle()
  const theme = useTheme()
  const [searchParams, setSearchParams] = useSearchParams()

  const serviceRef = useRef<MonitorRadioService | null>(null)
  const loadGenRef = useRef(0)
  const searchParamsRef = useRef(searchParams)
  useEffect(() => {
    searchParamsRef.current = searchParams
  }, [searchParams])

  const [loading, setLoading] = useState(true)
  const [disabledMessage, setDisabledMessage] = useState<string | null>(null)
  const [errorMessage, setErrorMessage] = useState<string | null>(null)
  const [boards, setBoards] = useState<PublicMonitorBoard[]>([])
  const [selectedBoardId, setSelectedBoardId] = useState<string>('')
  const [connectionStatus, setConnectionStatus] = useState<MonitorConnectionStatus>('idle')
  const [statusDetail, setStatusDetail] = useState<string>('')
  const [activities, setActivities] = useState<Record<number, MonitorChannelActivity>>({})
  const [audioUnlocked, setAudioUnlocked] = useState(false)
  const [masterMuted, setMasterMuted] = useState(false)
  const [masterVolume, setMasterVolume] = useState(0.85)
  const [channelVolumes, setChannelVolumes] = useState<Record<number, { volume: number; muted: boolean }>>({})
  const [isFullscreen, setIsFullscreen] = useState(false)
  const [nowMs, setNowMs] = useState(() => Date.now())

  const selectedBoardIdRef = useRef(selectedBoardId)
  useEffect(() => {
    selectedBoardIdRef.current = selectedBoardId
  }, [selectedBoardId])

  const canvasMapRef = useRef(new Map<number, HTMLCanvasElement>())
  const spectrumScratchRef = useRef(new Array<number>(METER_BAR_COUNT).fill(0))
  const smoothedBarsRef = useRef(new Map<number, number[]>())
  const peakHoldRef = useRef(new Map<number, { peaks: number[]; holds: number[] }>())

  const selectedBoard = useMemo(
    () => boards.find((board) => board.id === selectedBoardId) ?? boards[0] ?? null,
    [boards, selectedBoardId],
  )

  const activeChannelCount = useMemo(() => {
    if (!selectedBoard) return 0
    return selectedBoard.groups.reduce((count, group) => (activities[group.id] ? count + 1 : count), 0)
  }, [activities, selectedBoard])

  useEffect(() => {
    if (loading || disabledMessage || !selectedBoard) return
    const timer = setInterval(() => {
      setNowMs(Date.now())
    }, 1000)
    return () => clearInterval(timer)
  }, [disabledMessage, loading, selectedBoard])

  const registerCanvas = useCallback((groupId: number, canvas: HTMLCanvasElement | null) => {
    if (canvas) {
      canvasMapRef.current.set(groupId, canvas)
    } else {
      canvasMapRef.current.delete(groupId)
      smoothedBarsRef.current.delete(groupId)
      peakHoldRef.current.delete(groupId)
    }
  }, [])

  const drawChannelBars = useCallback(
    (canvas: HTMLCanvasElement, bars: number[], peaks: number[] | null, active: boolean) => {
      const ctx = canvas.getContext('2d')
      if (!ctx) return
      const { width, height } = canvas
      ctx.clearRect(0, 0, width, height)

      const isDark = theme.palette.mode === 'dark'
      const palette = isDark ? SPECTRUM_PALETTE_DARK : SPECTRUM_PALETTE_LIGHT
      const slotColor = isDark ? 'rgba(139, 155, 180, 0.11)' : 'rgba(23, 44, 64, 0.08)'
      const baselineColor = isDark ? 'rgba(114, 200, 223, 0.28)' : 'rgba(0, 107, 130, 0.24)'
      const peakCapColor = isDark ? '#ffffff' : '#172c40'

      const colGap = 5
      const barWidth = Math.max(4, Math.floor((width - colGap * (METER_BAR_COUNT - 1)) / METER_BAR_COUNT))
      const totalUsedWidth = barWidth * METER_BAR_COUNT + colGap * (METER_BAR_COUNT - 1)
      const originX = Math.floor((width - totalUsedWidth) / 2)

      const segGap = 3
      const segHeight = Math.max(3, Math.floor((height - segGap * (METER_SEGMENT_COUNT - 1)) / METER_SEGMENT_COUNT))

      for (let i = 0; i < METER_BAR_COUNT; i++) {
        const level = Math.max(0, Math.min(1, bars[i] ?? 0))
        const peak = peaks ? Math.max(0, Math.min(1, peaks[i] ?? 0)) : 0
        const x = originX + i * (barWidth + colGap)

        const litSegments = active && level > 0.015
          ? Math.min(METER_SEGMENT_COUNT, Math.max(1, Math.round(level * METER_SEGMENT_COUNT)))
          : 0
        const peakSeg = active && peak > 0.03
          ? Math.min(METER_SEGMENT_COUNT - 1, Math.max(0, Math.round(peak * METER_SEGMENT_COUNT) - 1))
          : -1

        for (let seg = 0; seg < METER_SEGMENT_COUNT; seg++) {
          const y = height - (seg + 1) * segHeight - seg * segGap
          if (seg < litSegments) {
            ctx.fillStyle = palette[Math.min(palette.length - 1, seg)]
          } else if (seg === peakSeg) {
            ctx.fillStyle = peakCapColor
          } else if (seg === 0) {
            ctx.fillStyle = baselineColor
          } else {
            ctx.fillStyle = slotColor
          }
          ctx.fillRect(x, y, barWidth, segHeight)
        }
      }
    },
    [theme],
  )

  const syncBoardQueryParam = useCallback(
    (boardId: string) => {
      if (!boardId) return
      setSearchParams(
        (prev) => {
          if (prev.get('board') === boardId) return prev
          const next = new URLSearchParams(prev)
          next.set('board', boardId)
          return next
        },
        { replace: true },
      )
    },
    [setSearchParams],
  )
  const syncBoardQueryParamRef = useRef(syncBoardQueryParam)
  useEffect(() => {
    syncBoardQueryParamRef.current = syncBoardQueryParam
  }, [syncBoardQueryParam])

  const urlBoardId = searchParams.get('board') || ''
  useEffect(() => {
    if (!urlBoardId || boards.length === 0 || urlBoardId === selectedBoardIdRef.current) return
    const target = boards.find((b) => b.id === urlBoardId)
    if (!target) return
    selectedBoardIdRef.current = target.id
    setSelectedBoardId(target.id)
    serviceRef.current?.selectBoard(target)
  }, [boards, urlBoardId])

  const loadConfig = useCallback(async (reconnectAfterLoad: boolean) => {
    const gen = ++loadGenRef.current
    if (reconnectAfterLoad) {
      setLoading(true)
    }
    setErrorMessage(null)
    const result = await fetchPublicMonitorConfig()
    if (gen !== loadGenRef.current || !serviceRef.current) return
    setLoading(false)

    if (result.status === 'disabled') {
      serviceRef.current?.disconnect()
      setDisabledMessage(result.message)
      setBoards([])
      setSelectedBoardId('')
      setConnectionStatus('disabled')
      return
    }
    if (result.status !== 'ok') {
      setErrorMessage(result.message)
      return
    }

    setDisabledMessage(null)
    const nextBoards = result.meta.boards
    setBoards(nextBoards)
    if (nextBoards.length === 0) {
      serviceRef.current?.disconnect()
      setSelectedBoardId('')
      return
    }

    const currentId = selectedBoardIdRef.current
    const requestedId = searchParamsRef.current.get('board') || ''
    const matchedBoard =
      nextBoards.find((b) => b.id === currentId) ??
      nextBoards.find((b) => b.id === requestedId)
    const targetBoard = matchedBoard ?? nextBoards[0]
    selectedBoardIdRef.current = targetBoard.id
    setSelectedBoardId(targetBoard.id)
    syncBoardQueryParamRef.current(targetBoard.id)
    if (!reconnectAfterLoad && matchedBoard && serviceRef.current.isConnected()) {
      serviceRef.current.updateBoardMetadata(targetBoard)
    } else if (!reconnectAfterLoad && !matchedBoard && serviceRef.current.isConnected()) {
      serviceRef.current.selectBoard(targetBoard)
    } else if (reconnectAfterLoad || !serviceRef.current.isConnected()) {
      serviceRef.current.connect(targetBoard)
    }
    // 尝试自动开启实时监听音频（若由站内点击进入或浏览器允许自动播放将直接进入收听状态；
    // 若浏览器策略拦截，则在全局手势监听器与兜底按钮中于首次交互时无缝解锁）。
    if (!serviceRef.current.isAudioUnlocked()) {
      void serviceRef.current.activateAudio()
    }
  }, [])

  // Wire service callbacks and clean up on unmount (StrictMode safe)
  useEffect(() => {
    const service = new MonitorRadioService()
    serviceRef.current = service
    service.setCallbacks({
      onStatusChange: (status, detail) => {
        if (serviceRef.current !== service) return
        setConnectionStatus(status)
        setStatusDetail(detail || '')
        if (status === 'disabled') {
          setDisabledMessage(detail || '公共实时监听大屏已关闭')
          setBoards([])
          setSelectedBoardId('')
          setActivities({})
          window.dispatchEvent(new CustomEvent('config-updated'))
        }
      },
      onActivityChange: (next) => {
        if (serviceRef.current !== service) return
        setActivities(next)
      },
      onBoardConfirmed: (boardId) => {
        if (serviceRef.current !== service) return
        selectedBoardIdRef.current = boardId
        setSelectedBoardId((prev) => (prev === boardId ? prev : boardId))
        syncBoardQueryParamRef.current(boardId)
      },
      onConfigReloadNeeded: (reconnect) => {
        if (serviceRef.current !== service) return
        void loadConfig(reconnect)
      },
      onAudioStateChange: (unlocked) => {
        if (serviceRef.current !== service) return
        setAudioUnlocked(unlocked)
      },
      onError: (msg) => {
        if (serviceRef.current !== service) return
        setErrorMessage(msg)
      },
    })

    void loadConfig(true)

    return () => {
      service.destroy()
      if (serviceRef.current === service) {
        serviceRef.current = null
      }
    }
  }, [loadConfig])

  // Track browser fullscreen exit (e.g. pressing Esc)
  useEffect(() => {
    const handleFsChange = () => {
      if (!document.fullscreenElement) {
        setIsFullscreen(false)
      }
    }
    document.addEventListener('fullscreenchange', handleFsChange)
    return () => document.removeEventListener('fullscreenchange', handleFsChange)
  }, [])

  // 全屏大屏值守期间请求屏幕常亮（Wake Lock），退出全屏或页面隐藏/卸载时释放。
  useEffect(() => {
    if (!isFullscreen || disabledMessage || !selectedBoard) return
    const wakeLockApi = (navigator as Navigator & {
      wakeLock?: { request: (type: 'screen') => Promise<{ release: () => Promise<void> }> }
    }).wakeLock
    if (!wakeLockApi || typeof wakeLockApi.request !== 'function') return

    let cancelled = false
    let sentinel: { release: () => Promise<void> } | null = null

    const acquire = async () => {
      if (cancelled || document.visibilityState === 'hidden') return
      try {
        const next = await wakeLockApi.request('screen')
        if (cancelled) {
          await next.release()
          return
        }
        sentinel = next
      } catch {
        // Ignore Wake Lock permission/battery errors silently.
      }
    }

    const handleVisibility = () => {
      if (document.visibilityState === 'visible') {
        void acquire()
      }
    }

    void acquire()
    document.addEventListener('visibilitychange', handleVisibility)
    return () => {
      cancelled = true
      document.removeEventListener('visibilitychange', handleVisibility)
      if (sentinel) {
        void sentinel.release().catch(() => {})
        sentinel = null
      }
    }
  }, [disabledMessage, isFullscreen, selectedBoard])

  // Paint idle baseline bars whenever board groups or theme change
  useEffect(() => {
    if (!selectedBoard) return
    const empty = new Array<number>(METER_BAR_COUNT).fill(0)
    for (const group of selectedBoard.groups) {
      const canvas = canvasMapRef.current.get(group.id)
      if (canvas && !activities[group.id]) {
        drawChannelBars(canvas, empty, null, false)
      }
    }
  }, [activities, drawChannelBars, selectedBoard])

  // Single shared requestAnimationFrame loop: runs ONLY while active speakers exist.
  const activeGroupIds = useMemo(
    () => Object.keys(activities).map(Number).filter((id) => Number.isInteger(id) && id > 0),
    [activities],
  )

  useEffect(() => {
    const service = serviceRef.current
    if (!service || !selectedBoard) return

    if (activeGroupIds.length === 0) {
      // Clear any residual bar heights & peaks once when idle and stop rAF completely.
      const zeroBars = new Array<number>(METER_BAR_COUNT).fill(0)
      for (const group of selectedBoard.groups) {
        smoothedBarsRef.current.delete(group.id)
        peakHoldRef.current.delete(group.id)
        const canvas = canvasMapRef.current.get(group.id)
        if (canvas) drawChannelBars(canvas, zeroBars, null, false)
      }
      return
    }

    let rafId = 0
    const activeSet = new Set(activeGroupIds)

    const tick = () => {
      for (const group of selectedBoard.groups) {
        const canvas = canvasMapRef.current.get(group.id)
        if (!canvas) continue
        const isGroupActive = activeSet.has(group.id)
        if (!isGroupActive) {
          const prev = smoothedBarsRef.current.get(group.id)
          if (prev) {
            smoothedBarsRef.current.delete(group.id)
            peakHoldRef.current.delete(group.id)
            drawChannelBars(canvas, new Array<number>(METER_BAR_COUNT).fill(0), null, false)
          }
          continue
        }

        const raw = service.getChannelSpectrum(group.id, METER_BAR_COUNT, spectrumScratchRef.current)
        let smoothed = smoothedBarsRef.current.get(group.id)
        if (!smoothed) {
          smoothed = new Array<number>(METER_BAR_COUNT).fill(0)
          smoothedBarsRef.current.set(group.id, smoothed)
        }
        let peakState = peakHoldRef.current.get(group.id)
        if (!peakState) {
          peakState = {
            peaks: new Array<number>(METER_BAR_COUNT).fill(0),
            holds: new Array<number>(METER_BAR_COUNT).fill(0),
          }
          peakHoldRef.current.set(group.id, peakState)
        }
        for (let i = 0; i < METER_BAR_COUNT; i++) {
          const target = raw[i]
          smoothed[i] = target > smoothed[i] ? smoothed[i] * 0.25 + target * 0.75 : smoothed[i] * 0.78 + target * 0.22
          if (smoothed[i] >= peakState.peaks[i]) {
            peakState.peaks[i] = smoothed[i]
            peakState.holds[i] = 10
          } else if (peakState.holds[i] > 0) {
            peakState.holds[i]--
          } else {
            peakState.peaks[i] = Math.max(smoothed[i], peakState.peaks[i] - 0.016)
          }
        }
        drawChannelBars(canvas, smoothed, peakState.peaks, true)
      }
      rafId = window.requestAnimationFrame(tick)
    }

    rafId = window.requestAnimationFrame(tick)
    return () => {
      if (rafId) window.cancelAnimationFrame(rafId)
    }
  }, [activeGroupIds, drawChannelBars, selectedBoard])

  const handleActivateAudio = useCallback(async () => {
    const ok = await serviceRef.current?.activateAudio()
    if (ok) {
      setAudioUnlocked(true)
    }
  }, [])

  // 若浏览器禁止页面加载时自动播放音频，在任意首次交互（点击看板/频道/滑块/空白处或按键）时自动解锁。
  useEffect(() => {
    if (audioUnlocked || disabledMessage || boards.length === 0) return
    const unlockOnGesture = () => {
      void handleActivateAudio()
    }
    window.addEventListener('pointerdown', unlockOnGesture, { capture: true, passive: true })
    window.addEventListener('touchstart', unlockOnGesture, { capture: true, passive: true })
    window.addEventListener('keydown', unlockOnGesture, { capture: true })
    return () => {
      window.removeEventListener('pointerdown', unlockOnGesture, { capture: true })
      window.removeEventListener('touchstart', unlockOnGesture, { capture: true })
      window.removeEventListener('keydown', unlockOnGesture, { capture: true })
    }
  }, [audioUnlocked, boards.length, disabledMessage, handleActivateAudio])

  const handleSelectBoard = (_: React.SyntheticEvent, nextBoardId: string) => {
    const target = boards.find((b) => b.id === nextBoardId)
    if (!target) return
    selectedBoardIdRef.current = target.id
    setSelectedBoardId(target.id)
    syncBoardQueryParam(target.id)
    serviceRef.current?.selectBoard(target)
  }

  const handleToggleMasterMute = () => {
    const next = !masterMuted
    setMasterMuted(next)
    serviceRef.current?.setMasterMuted(next)
  }

  const handleMasterVolumeChange = (_: Event, value: number | number[]) => {
    const vol = (Array.isArray(value) ? value[0] : value) / 100
    setMasterVolume(vol)
    if (vol > 0 && masterMuted) setMasterMuted(false)
    serviceRef.current?.setMasterVolume(vol)
  }

  const handleToggleChannelMute = useCallback((groupId: number) => {
    const service = serviceRef.current
    if (!service) return
    const nextMuted = !service.isChannelMuted(groupId)
    service.setChannelMuted(groupId, nextMuted)
    setChannelVolumes((prev) => ({
      ...prev,
      [groupId]: {
        volume: service.getChannelVolume(groupId),
        muted: nextMuted,
      },
    }))
  }, [])

  const handleChannelVolumeChange = useCallback((groupId: number, vol: number) => {
    const service = serviceRef.current
    if (!service) return
    service.setChannelVolume(groupId, vol)
    setChannelVolumes((prev) => ({
      ...prev,
      [groupId]: {
        volume: vol,
        muted: vol <= 0,
      },
    }))
  }, [])

  const handleToggleFullscreen = async () => {
    if (!isFullscreen) {
      setIsFullscreen(true)
      try {
        if (document.documentElement.requestFullscreen && !document.fullscreenElement) {
          await document.documentElement.requestFullscreen()
        }
      } catch {
        // CSS fullscreen layout still applies even if browser Fullscreen API rejects.
      }
    } else {
      setIsFullscreen(false)
      try {
        if (document.fullscreenElement && document.exitFullscreen) {
          await document.exitFullscreen()
        }
      } catch {
        // Ignore exit errors.
      }
    }
  }

  const statusMeta = STATUS_META[connectionStatus]
  const canReconnect =
    connectionStatus === 'disconnected' ||
    connectionStatus === 'capacity_reached' ||
    connectionStatus === 'ip_limit_reached'

  const content = (
    <Box sx={{ width: '100%', minWidth: 0 }}>
      {/* 顶部监控控制台与实时遥测信息栏 */}
      <Paper
        variant="outlined"
        sx={{
          mb: 2.5,
          overflow: 'hidden',
        }}
      >
        <Box
          sx={{
            p: { xs: 1.5, sm: 2 },
            display: 'flex',
            flexDirection: { xs: 'column', lg: 'row' },
            alignItems: { xs: 'stretch', lg: 'center' },
            justifyContent: 'space-between',
            gap: 2,
          }}
        >
          {/* 左侧：台站标题与分组切换栏 */}
          <Box sx={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 2, minWidth: 0 }}>
            <Box sx={{ display: 'flex', alignItems: 'center', gap: 1, flexShrink: 0 }}>
              <Box
                sx={{
                  width: 34,
                  height: 34,
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  border: '1px solid',
                  borderColor: 'primary.main',
                  color: 'primary.main',
                }}
              >
                <GraphicEq fontSize="small" />
              </Box>
              <Box>
                <Typography component="h1" variant="h6" sx={{ lineHeight: 1.2, fontWeight: 700 }}>
                  实时监听大屏
                </Typography>
                <Typography variant="caption" color="text.secondary" sx={{ display: 'block', lineHeight: 1.2, letterSpacing: '0.04em' }}>
                  LIVE RADIO MONITOR · 业余无线电实时语音守听
                </Typography>
              </Box>
            </Box>

            {!disabledMessage && boards.length === 1 && (
              <Chip
                size="small"
                variant="outlined"
                color="secondary"
                label={boards[0].name}
                sx={{ fontWeight: 600 }}
              />
            )}

            {!disabledMessage && boards.length > 1 && selectedBoard && (
              <Tabs
                value={selectedBoard.id}
                onChange={handleSelectBoard}
                variant="scrollable"
                scrollButtons="auto"
                aria-label="选择监听分组看板"
                sx={{
                  minHeight: 38,
                  '& .MuiTab-root': { minHeight: 38, py: 0.75, px: 1.75 },
                }}
              >
                {boards.map((board) => (
                  <Tab key={board.id} value={board.id} label={board.name} />
                ))}
              </Tabs>
            )}
          </Box>

          {/* 右侧：连接状态、音频控制、手动开启声音与全屏 */}
          <Box sx={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: 1.25, justifyContent: { xs: 'space-between', lg: 'flex-end' } }}>
            <Box sx={{ display: 'flex', alignItems: 'center', gap: 0.75 }}>
              <Chip
                size="small"
                variant="outlined"
                color={statusMeta.color}
                label={statusMeta.label}
                data-testid="monitor-status-chip"
              />
              {canReconnect && (
                <Tooltip title="重新连接">
                  <IconButton
                    size="small"
                    aria-label="重新连接监听大屏"
                    onClick={() => serviceRef.current?.reconnect()}
                  >
                    <Refresh fontSize="small" />
                  </IconButton>
                </Tooltip>
              )}
            </Box>

            {!disabledMessage && boards.length > 0 && (
              audioUnlocked ? (
                <Box
                  sx={{
                    display: 'flex',
                    alignItems: 'center',
                    gap: 1,
                    px: 1.25,
                    py: 0.5,
                    border: '1px solid',
                    borderColor: 'divider',
                  }}
                >
                  <Tooltip title={masterMuted ? '恢复监听音频' : '全局静音'}>
                    <IconButton
                      size="small"
                      aria-label={masterMuted ? '恢复全局音频' : '全局静音'}
                      onClick={handleToggleMasterMute}
                      sx={{ p: 0.5, color: masterMuted ? 'error.main' : 'primary.main' }}
                    >
                      {masterMuted ? <VolumeOff fontSize="small" /> : <VolumeUp fontSize="small" />}
                    </IconButton>
                  </Tooltip>
                  <Slider
                    size="small"
                    aria-label="总监听音量"
                    value={Math.round((masterMuted ? 0 : masterVolume) * 100)}
                    min={0}
                    max={100}
                    onChange={handleMasterVolumeChange}
                    sx={{
                      width: { xs: 84, sm: 108 },
                      py: 0.5,
                      color: masterMuted ? 'text.disabled' : 'primary.main',
                      '& .MuiSlider-thumb': { width: 12, height: 12, borderRadius: 0 },
                    }}
                  />
                  <Typography
                    variant="caption"
                    color="text.secondary"
                    sx={{ minWidth: 34, textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}
                  >
                    {Math.round((masterMuted ? 0 : masterVolume) * 100)}%
                  </Typography>
                </Box>
              ) : (
                <Button
                  variant="contained"
                  color="warning"
                  size="small"
                  startIcon={<VolumeUp />}
                  onClick={() => void handleActivateAudio()}
                  data-testid="monitor-activate-audio"
                >
                  点击开启声音
                </Button>
              )
            )}

            {!disabledMessage && boards.length > 0 && (
              <Tooltip title={isFullscreen ? '退出全屏大屏模式' : '全屏大屏模式'}>
                <IconButton
                  size="small"
                  aria-label={isFullscreen ? '退出全屏大屏模式' : '进入全屏大屏模式'}
                  onClick={() => void handleToggleFullscreen()}
                  sx={{ border: '1px solid', borderColor: 'divider' }}
                >
                  {isFullscreen ? <FullscreenExit fontSize="small" /> : <Fullscreen fontSize="small" />}
                </IconButton>
              </Tooltip>
            )}
          </Box>
        </Box>

        {/* 非敏感台站遥测与实时时间栏 */}
        {!loading && !disabledMessage && selectedBoard && (
          <Box
            data-testid="monitor-telemetry-bar"
            sx={{
              px: { xs: 1.5, sm: 2 },
              py: 0.9,
              borderTop: '1px solid',
              borderColor: 'divider',
              bgcolor: theme.palette.mode === 'dark' ? 'rgba(9, 19, 29, 0.58)' : 'rgba(244, 247, 250, 0.85)',
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: { xs: 1, sm: 2 },
              fontFamily: 'monospace',
              fontSize: '0.74rem',
              color: 'text.secondary',
            }}
          >
            <Box sx={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: { xs: 1.5, sm: 2.5 } }}>
              <Box component="span" sx={{ fontVariantNumeric: 'tabular-nums' }}>
                守听频道{' '}
                <Box component="strong" sx={{ color: 'text.primary' }}>
                  {selectedBoard.groups.length}
                </Box>{' '}
                路
              </Box>
              <Box component="span" sx={{ fontVariantNumeric: 'tabular-nums' }}>
                当前通联{' '}
                <Box
                  component="strong"
                  sx={{ color: activeChannelCount > 0 ? 'primary.main' : 'text.primary' }}
                >
                  {activeChannelCount}
                </Box>{' '}
                路
              </Box>
              <Box component="span" sx={{ display: { xs: 'none', sm: 'inline' } }}>
                音频格式 OPUS 16kHz
              </Box>
              {!audioUnlocked && (
                <Box
                  component="button"
                  type="button"
                  onClick={() => void handleActivateAudio()}
                  sx={{
                    p: 0,
                    border: 0,
                    background: 'none',
                    cursor: 'pointer',
                    font: 'inherit',
                    color: 'warning.main',
                    display: 'inline-flex',
                    alignItems: 'center',
                    gap: 0.5,
                    '&:hover': { textDecoration: 'underline' },
                  }}
                >
                  ● 静音守听中 · 点击页面任意位置或上方按钮开启声音
                </Box>
              )}
            </Box>

            <Box
              component="span"
              sx={{
                fontVariantNumeric: 'tabular-nums',
                color: 'text.secondary',
                letterSpacing: '0.03em',
              }}
            >
              本地 {formatClockHMS(nowMs, false)} · UTC {formatClockHMS(nowMs, true)}
            </Box>
          </Box>
        )}
      </Paper>

      {/* 告警提示（通道已满 / 连接异常） */}
      {(connectionStatus === 'capacity_reached' || connectionStatus === 'ip_limit_reached') && (
        <Alert
          severity="warning"
          sx={{ mb: 2.5 }}
          action={
            <Button color="inherit" size="small" onClick={() => serviceRef.current?.reconnect()}>
              重试连接
            </Button>
          }
        >
          {statusDetail || statusMeta.label}，请关闭多余标签页或稍后再试。
        </Alert>
      )}

      {connectionStatus === 'reconnecting' && statusDetail && (
        <Alert severity="info" sx={{ mb: 2.5 }}>
          {statusDetail}
        </Alert>
      )}

      {errorMessage && (
        <Alert
          severity="error"
          sx={{ mb: 2.5 }}
          onClose={() => setErrorMessage(null)}
          action={
            <Button color="inherit" size="small" onClick={() => void loadConfig(true)}>
              刷新
            </Button>
          }
        >
          {errorMessage}
        </Alert>
      )}

      {/* 主体状态分流 */}
      {loading ? (
        <Paper variant="outlined" sx={{ p: 6, textAlign: 'center' }}>
          <CircularProgress size={28} sx={{ mb: 2 }} />
          <Typography variant="body2" color="text.secondary">
            正在接入实时监听频道...
          </Typography>
        </Paper>
      ) : disabledMessage ? (
        <Paper variant="outlined" sx={{ p: { xs: 4, sm: 6 }, textAlign: 'center' }}>
          <GraphicEq sx={{ fontSize: 44, color: 'text.disabled', mb: 1.5 }} />
          <Typography variant="h6" gutterBottom>
            {disabledMessage}
          </Typography>
          <Typography variant="body2" color="text.secondary" sx={{ mb: 3 }}>
            当前站点暂未开放公共语音监听服务，请稍后再来查看。
          </Typography>
          <Button component={RouterLink} to="/" variant="outlined">
            返回首页
          </Button>
        </Paper>
      ) : !selectedBoard || selectedBoard.groups.length === 0 ? (
        <Paper variant="outlined" sx={{ p: 6, textAlign: 'center' }}>
          <Typography variant="h6" gutterBottom>
            当前暂无可收听的频道
          </Typography>
          <Typography variant="body2" color="text.secondary">
            当前监测分组暂未配置可守听频道，请切换其他分组或稍后再试。
          </Typography>
        </Paper>
      ) : (
        <Box
          data-testid="monitor-card-grid"
          sx={{
            display: 'grid',
            gridTemplateColumns: {
              xs: '1fr',
              sm: 'repeat(2, minmax(0, 1fr))',
              lg: 'repeat(3, minmax(0, 1fr))',
              xl: 'repeat(4, minmax(0, 1fr))',
            },
            gap: 2,
          }}
        >
          {selectedBoard.groups.map((group) => {
            const volState = channelVolumes[group.id]
            const activity = activities[group.id]
            return (
              <MonitorChannelCard
                key={group.id}
                group={group}
                activity={activity}
                muted={volState?.muted ?? false}
                volume={volState?.volume ?? 1}
                audioUnlocked={audioUnlocked}
                txElapsedLabel={activity ? formatTxDuration(activity.startedAt, nowMs) : null}
                onActivateAudio={handleActivateAudio}
                onToggleMute={handleToggleChannelMute}
                onVolumeChange={handleChannelVolumeChange}
                registerCanvas={registerCanvas}
              />
            )
          })}
        </Box>
      )}
    </Box>
  )

  if (isFullscreen) {
    return (
      <Box
        sx={[
          blueprintGridSx,
          {
            minHeight: '100dvh',
            p: { xs: 1.5, sm: 2.5 },
            display: 'flex',
            flexDirection: 'column',
          },
        ]}
      >
        <Stack sx={{ flex: 1, width: '100%' }}>{content}</Stack>
      </Box>
    )
  }

  return (
    <PublicPageLayout maxWidth="xl" centered={false}>
      {content}
    </PublicPageLayout>
  )
}
