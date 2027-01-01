import { useMemo, type Dispatch, type SetStateAction } from 'react'
import { Link as RouterLink } from 'react-router-dom'
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  Divider,
  FormControlLabel,
  IconButton,
  Paper,
  Stack,
  Switch,
  TextField,
  Tooltip,
  Typography,
} from '@mui/material'
import Add from '@mui/icons-material/Add'
import ArrowDownward from '@mui/icons-material/ArrowDownward'
import ArrowUpward from '@mui/icons-material/ArrowUpward'
import DeleteOutline from '@mui/icons-material/DeleteOutline'
import OpenInNew from '@mui/icons-material/OpenInNew'
import Refresh from '@mui/icons-material/Refresh'
import Save from '@mui/icons-material/Save'
import Settings from '@mui/icons-material/Settings'
import { TabPanel } from '../../components/common/TabPanel'
import type { PublicMonitorAdminStats, PublicMonitorConfig, PublicMonitorGroupBoard, PublicMonitorGroupOption } from './types'

const defaultPublicMonitorTabIndex = 6

interface PublicMonitorTabProps {
  value: number
  tabIndex?: number
  config: PublicMonitorConfig
  setConfig: Dispatch<SetStateAction<PublicMonitorConfig>>
  availableGroups: PublicMonitorGroupOption[]
  prunedGroupIds?: number[]
  stats?: PublicMonitorAdminStats
  loading: boolean
  onSave: () => void
  onRefresh?: () => void
}

function createBoardId(existingIds: Set<string>): string {
  const base = `board-${Date.now().toString(36)}`
  if (!existingIds.has(base)) return base
  let seq = 2
  while (existingIds.has(`${base}-${seq}`)) seq++
  return `${base}-${seq}`
}

export function PublicMonitorTab({
  value,
  tabIndex = defaultPublicMonitorTabIndex,
  config,
  setConfig,
  availableGroups,
  prunedGroupIds = [],
  stats,
  loading,
  onSave,
  onRefresh,
}: PublicMonitorTabProps) {
  const groupMap = useMemo(() => {
    const map = new Map<number, PublicMonitorGroupOption>()
    for (const group of availableGroups) map.set(group.id, group)
    return map
  }, [availableGroups])

  const updateNumberField = (
    field: 'max_connections' | 'max_connections_per_ip' | 'max_groups_per_board',
    raw: string,
  ) => {
    const parsed = Number.parseInt(raw, 10)
    setConfig((prev) => ({
      ...prev,
      [field]: Number.isNaN(parsed) ? 0 : parsed,
    }))
  }

  const handleAddBoard = () => {
    setConfig((prev) => {
      const existingIds = new Set(prev.boards.map((b) => b.id))
      const nextBoard: PublicMonitorGroupBoard = {
        id: createBoardId(existingIds),
        name: prev.boards.length === 0 ? '重点值守频道' : `监听看板 ${prev.boards.length + 1}`,
        group_ids: [],
      }
      return {
        ...prev,
        boards: [...prev.boards, nextBoard],
      }
    })
  }

  const handleBoardNameChange = (boardIndex: number, name: string) => {
    setConfig((prev) => ({
      ...prev,
      boards: prev.boards.map((board, idx) => (idx === boardIndex ? { ...board, name } : board)),
    }))
  }

  const handleRemoveBoardGroup = (boardIndex: number, groupId: number) => {
    setConfig((prev) => ({
      ...prev,
      boards: prev.boards.map((board, idx) =>
        idx === boardIndex
          ? { ...board, group_ids: board.group_ids.filter((id) => id !== groupId) }
          : board,
      ),
    }))
  }

  const handleMoveBoard = (boardIndex: number, direction: -1 | 1) => {
    setConfig((prev) => {
      const targetIndex = boardIndex + direction
      if (targetIndex < 0 || targetIndex >= prev.boards.length) return prev
      const nextBoards = [...prev.boards]
      const [moved] = nextBoards.splice(boardIndex, 1)
      nextBoards.splice(targetIndex, 0, moved)
      return { ...prev, boards: nextBoards }
    })
  }

  const handleRemoveBoard = (boardIndex: number) => {
    setConfig((prev) => ({
      ...prev,
      boards: prev.boards.filter((_, idx) => idx !== boardIndex),
    }))
  }

  const effectiveBoardLimit = Math.max(1, Math.min(16, config.max_groups_per_board || 12))

  return (
    <TabPanel value={value} index={tabIndex}>
      <Box sx={{ px: 2, maxWidth: 960 }}>
        <Stack spacing={3}>
          {/* 1. 全局开关与并发配额 */}
          <Card>
            <CardContent>
              <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 1, mb: 1 }}>
                <Typography component="h2" variant="h6">公共实时监听大屏</Typography>
                <Stack direction="row" spacing={1}>
                  <Button
                    size="small"
                    variant="outlined"
                    startIcon={<Settings fontSize="small" />}
                    component={RouterLink}
                    to="/admin/groups"
                  >
                    前往群组管理分配频道
                  </Button>
                  {config.enabled && (
                    <Button
                      size="small"
                      variant="outlined"
                      endIcon={<OpenInNew fontSize="small" />}
                      component="a"
                      href="/monitor"
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      打开监听大屏
                    </Button>
                  )}
                </Stack>
              </Box>
              <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                开启后向免登录访客提供实时语音监听看板，并自动联动公共顶栏与移动端菜单入口。
              </Typography>

              <FormControlLabel
                control={
                  <Switch
                    checked={config.enabled}
                    onChange={(event) => setConfig((prev) => ({ ...prev, enabled: event.target.checked }))}
                  />
                }
                label="开启公共实时监听大屏"
                sx={{ mb: 2 }}
              />

              <Alert severity="info" sx={{ mb: 3 }}>
                职责划分说明：此处统一管理全局开关、匿名并发配额与大屏看板目录；具体公开群组是否允许接入以及归属哪些看板，请在「群组管理」对应群组的弹窗设置中勾选配置。
              </Alert>

              {prunedGroupIds.length > 0 && (
                <Alert severity="warning" sx={{ mb: 3 }}>
                  检测到历史配置中的群组 {prunedGroupIds.map((id) => `#${id}`).join('、')} 已改为私有、停用或删除，系统已在当前表单中自动移除这些无效群组，请核对后点击「保存公共大屏配置」。
                </Alert>
              )}

              <Box
                sx={{
                  display: 'grid',
                  gridTemplateColumns: { xs: '1fr', sm: 'repeat(3, minmax(0, 1fr))' },
                  gap: 2,
                }}
              >
                <TextField
                  label="全局最大匿名连接数"
                  type="number"
                  value={config.max_connections || ''}
                  onChange={(e) => updateNumberField('max_connections', e.target.value)}
                  helperText="范围 1 ~ 5000（默认 100）"
                  slotProps={{ htmlInput: { min: 1, max: 5000 } }}
                  fullWidth
                />
                <TextField
                  label="单 IP 最大并发连接数"
                  type="number"
                  value={config.max_connections_per_ip || ''}
                  onChange={(e) => updateNumberField('max_connections_per_ip', e.target.value)}
                  helperText="范围 1 ~ 20（默认 3）"
                  slotProps={{ htmlInput: { min: 1, max: 20 } }}
                  fullWidth
                />
                <TextField
                  label="单看板频道上限"
                  type="number"
                  value={config.max_groups_per_board || ''}
                  onChange={(e) => updateNumberField('max_groups_per_board', e.target.value)}
                  helperText="范围 1 ~ 16（默认 12，硬上限 16）"
                  slotProps={{ htmlInput: { min: 1, max: 16 } }}
                  fullWidth
                />
              </Box>

              <Stack direction="row" spacing={1} alignItems="center" flexWrap="wrap" sx={{ mt: 2 }}>
                <Chip
                  size="small"
                  variant="outlined"
                  color={(stats?.active_connections ?? 0) > 0 ? 'success' : 'default'}
                  label={`当前在线监听 ${stats?.active_connections ?? 0} / ${config.max_connections}`}
                  data-testid="admin-monitor-active-connections"
                />
                {(stats?.uplink_rejected_total ?? 0) > 0 && (
                  <Chip
                    size="small"
                    variant="outlined"
                    color="warning"
                    label={`异常上行拦截 ${stats?.uplink_rejected_total}`}
                  />
                )}
                <Chip
                  size="small"
                  variant="outlined"
                  color={config.allowed_group_ids.length > 0 ? 'primary' : 'default'}
                  label={`已开放公共监听群组 ${config.allowed_group_ids.length} / ${availableGroups.length}`}
                />
                <Chip
                  size="small"
                  variant="outlined"
                  color={config.boards.length > 0 ? 'secondary' : 'default'}
                  label={`已配置看板 ${config.boards.length} / 32`}
                />
                {onRefresh && (
                  <Tooltip title="刷新公共大屏运行状态">
                    <IconButton size="small" aria-label="刷新公共大屏状态" onClick={onRefresh}>
                      <Refresh fontSize="small" />
                    </IconButton>
                  </Tooltip>
                )}
              </Stack>
            </CardContent>
          </Card>

          {/* 2. 监听看板目录管理 */}
          <Card>
            <CardContent>
              <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 1, mb: 1 }}>
                <Typography component="h3" variant="h6">监听看板目录</Typography>
                <Button
                  variant="outlined"
                  size="small"
                  startIcon={<Add />}
                  onClick={handleAddBoard}
                  disabled={config.boards.length >= 32}
                >
                  新建看板
                </Button>
              </Box>
              <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                创建或排序大屏顶部的看板分页，访客每次仅订阅当前所在看板内的频道；新建空看板保存后，即可在「群组管理」的群组设置中直接勾选接入。
              </Typography>

              {config.boards.length === 0 ? (
                <Alert
                  severity="warning"
                  action={
                    <Button color="inherit" size="small" onClick={handleAddBoard}>
                      快速新建看板
                    </Button>
                  }
                >
                  尚未创建任何监听看板。请先新建至少一个看板并保存，再前往「群组管理」勾选公开群组接入。
                </Alert>
              ) : (
                <Stack spacing={2}>
                  {config.boards.map((board, boardIndex) => {
                    const selectedCount = board.group_ids.length
                    const overLimit = selectedCount > effectiveBoardLimit
                    const atLimit = selectedCount >= effectiveBoardLimit

                    return (
                      <Paper key={board.id || boardIndex} variant="outlined" sx={{ p: 2 }}>
                        <Box sx={{ display: 'flex', alignItems: 'center', gap: 1.5, flexWrap: 'wrap', mb: 1.5 }}>
                          <TextField
                            label={`看板 ${boardIndex + 1} 名称`}
                            value={board.name}
                            onChange={(e) => handleBoardNameChange(boardIndex, e.target.value)}
                            sx={{ flex: 1, minWidth: 200 }}
                          />
                          <Chip
                            size="small"
                            variant="outlined"
                            color={overLimit ? 'error' : atLimit ? 'warning' : selectedCount > 0 ? 'primary' : 'default'}
                            label={`已接入 ${selectedCount} / 上限 ${effectiveBoardLimit}`}
                          />
                          <Box sx={{ display: 'flex', alignItems: 'center' }}>
                            <Tooltip title="上移">
                              <span>
                                <IconButton
                                  size="small"
                                  aria-label="上移看板"
                                  disabled={boardIndex === 0}
                                  onClick={() => handleMoveBoard(boardIndex, -1)}
                                >
                                  <ArrowUpward fontSize="small" />
                                </IconButton>
                              </span>
                            </Tooltip>
                            <Tooltip title="下移">
                              <span>
                                <IconButton
                                  size="small"
                                  aria-label="下移看板"
                                  disabled={boardIndex === config.boards.length - 1}
                                  onClick={() => handleMoveBoard(boardIndex, 1)}
                                >
                                  <ArrowDownward fontSize="small" />
                                </IconButton>
                              </span>
                            </Tooltip>
                            <Tooltip title="删除看板">
                              <IconButton
                                size="small"
                                color="error"
                                aria-label="删除看板"
                                onClick={() => handleRemoveBoard(boardIndex)}
                              >
                                <DeleteOutline fontSize="small" />
                              </IconButton>
                            </Tooltip>
                          </Box>
                        </Box>

                        {board.group_ids.length === 0 ? (
                          <Typography variant="body2" color="text.secondary">
                            暂未分配频道。保存看板后，请在「群组管理」对应公开群组的弹窗设置中勾选此看板。
                          </Typography>
                        ) : (
                          <Stack direction="row" flexWrap="wrap" gap={1}>
                            {board.group_ids.map((gid) => {
                              const group = groupMap.get(gid)
                              return (
                                <Chip
                                  key={gid}
                                  size="small"
                                  variant="outlined"
                                  label={group ? `#${gid} · ${group.name}` : `#${gid}`}
                                  onDelete={() => handleRemoveBoardGroup(boardIndex, gid)}
                                />
                              )
                            })}
                          </Stack>
                        )}
                      </Paper>
                    )
                  })}
                </Stack>
              )}

              <Divider sx={{ my: 3 }} />
              <Box sx={{ display: 'flex', justifyContent: 'flex-end' }}>
                <Button variant="contained" startIcon={<Save />} onClick={onSave} disabled={loading}>
                  保存公共大屏配置
                </Button>
              </Box>
            </CardContent>
          </Card>
        </Stack>
      </Box>
    </TabPanel>
  )
}
