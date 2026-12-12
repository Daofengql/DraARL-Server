import { useMemo, useState, type Dispatch, type SetStateAction } from 'react'
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  Checkbox,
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
import Save from '@mui/icons-material/Save'
import { TabPanel } from '../../components/common/TabPanel'
import type { PublicMonitorConfig, PublicMonitorGroupBoard, PublicMonitorGroupOption } from './types'

const publicMonitorTabIndex = 6

interface PublicMonitorTabProps {
  value: number
  config: PublicMonitorConfig
  setConfig: Dispatch<SetStateAction<PublicMonitorConfig>>
  availableGroups: PublicMonitorGroupOption[]
  prunedGroupIds?: number[]
  loading: boolean
  onSave: () => void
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
  config,
  setConfig,
  availableGroups,
  prunedGroupIds = [],
  loading,
  onSave,
}: PublicMonitorTabProps) {
  const [groupKeyword, setGroupKeyword] = useState('')

  const groupMap = useMemo(() => {
    const map = new Map<number, PublicMonitorGroupOption>()
    for (const group of availableGroups) map.set(group.id, group)
    return map
  }, [availableGroups])

  const allowedSet = useMemo(() => new Set(config.allowed_group_ids), [config.allowed_group_ids])

  const filteredAvailableGroups = useMemo(() => {
    const kw = groupKeyword.trim().toLowerCase()
    if (!kw) return availableGroups
    return availableGroups.filter(
      (g) => String(g.id).includes(kw) || g.name.toLowerCase().includes(kw),
    )
  }, [availableGroups, groupKeyword])

  const allowedGroupOptions = useMemo(() => {
    return config.allowed_group_ids
      .map((id) => groupMap.get(id))
      .filter((g): g is PublicMonitorGroupOption => Boolean(g))
  }, [config.allowed_group_ids, groupMap])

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

  const toggleAllowedGroup = (groupId: number) => {
    setConfig((prev) => {
      const exists = prev.allowed_group_ids.includes(groupId)
      if (exists) {
        return {
          ...prev,
          allowed_group_ids: prev.allowed_group_ids.filter((id) => id !== groupId),
          boards: prev.boards.map((board) => ({
            ...board,
            group_ids: board.group_ids.filter((id) => id !== groupId),
          })),
        }
      }
      return {
        ...prev,
        allowed_group_ids: [...prev.allowed_group_ids, groupId],
      }
    })
  }

  const handleSelectAllAllowed = () => {
    setConfig((prev) => ({
      ...prev,
      allowed_group_ids: availableGroups.map((g) => g.id),
    }))
  }

  const handleClearAllAllowed = () => {
    setConfig((prev) => ({
      ...prev,
      allowed_group_ids: [],
      boards: prev.boards.map((board) => ({ ...board, group_ids: [] })),
    }))
  }

  const handleAddBoard = (prefillFromAllowed = false) => {
    setConfig((prev) => {
      const existingIds = new Set(prev.boards.map((b) => b.id))
      const limit = Math.max(1, Math.min(16, prev.max_groups_per_board || 12))
      const initialGroups = prefillFromAllowed
        ? prev.allowed_group_ids.slice(0, limit)
        : prev.allowed_group_ids.slice(0, Math.min(1, limit))
      const nextBoard: PublicMonitorGroupBoard = {
        id: createBoardId(existingIds),
        name: prev.boards.length === 0 ? '重点值守频道' : `监听分组 ${prev.boards.length + 1}`,
        group_ids: initialGroups,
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

  const handleToggleBoardGroup = (boardIndex: number, groupId: number) => {
    setConfig((prev) => ({
      ...prev,
      boards: prev.boards.map((board, idx) => {
        if (idx !== boardIndex) return board
        const exists = board.group_ids.includes(groupId)
        if (exists) {
          return { ...board, group_ids: board.group_ids.filter((id) => id !== groupId) }
        }
        if (board.group_ids.length >= prev.max_groups_per_board) {
          return board
        }
        return { ...board, group_ids: [...board.group_ids, groupId] }
      }),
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
    <TabPanel value={value} index={publicMonitorTabIndex}>
      <Box sx={{ px: 2, maxWidth: 960 }}>
        <Stack spacing={3}>
          {/* 1. 基础与并发设置 */}
          <Card>
            <CardContent>
              <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 1, mb: 1 }}>
                <Typography component="h2" variant="h6">公共实时监听大屏</Typography>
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
              </Box>
              <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                开启后将向免登录访客提供纯实时只读语音监听看板，并自动联动公共顶栏与移动端菜单入口。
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
                安全与脱敏边界：匿名监听仅下发 Type 5 实时语音，不拉取也不留存历史记录和录音，禁止上行发射；页面仅展示「#群组ID · 群组名称」与当前发言的「呼号-SSID」，隐藏在线设备数、旁听人数与用户名。
              </Alert>

              {prunedGroupIds.length > 0 && (
                <Alert severity="warning" sx={{ mb: 3 }}>
                  检测到历史白名单中的群组 {prunedGroupIds.map((id) => `#${id}`).join('、')} 已改为私有、停用或删除，系统已在编辑表单中自动移除这些无效群组，请核对下方二次分组后点击「保存公共大屏配置」。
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
                  label="单分组频道上限"
                  type="number"
                  value={config.max_groups_per_board || ''}
                  onChange={(e) => updateNumberField('max_groups_per_board', e.target.value)}
                  helperText="范围 1 ~ 16（默认 12，硬上限 16）"
                  slotProps={{ htmlInput: { min: 1, max: 16 } }}
                  fullWidth
                />
              </Box>
            </CardContent>
          </Card>

          {/* 2. 第一层：总的可监听公开群组池 */}
          <Card>
            <CardContent>
              <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 1, mb: 1 }}>
                <Typography component="h3" variant="h6">第一层：总的可监听公开群组白名单</Typography>
                <Chip
                  size="small"
                  color={config.allowed_group_ids.length > 0 ? 'primary' : 'default'}
                  variant="outlined"
                  label={`已选 ${config.allowed_group_ids.length} / ${availableGroups.length}`}
                />
              </Box>
              <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                仅展示已启用的公开实体群组（type=1, status=1），私有群组与虚拟互联组不可选。取消勾选时会自动从下方二次分组中同步移除。
              </Typography>

              <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 1.5, mb: 2, alignItems: 'center' }}>
                <TextField
                  placeholder="按群组 ID 或名称筛选..."
                  value={groupKeyword}
                  onChange={(e) => setGroupKeyword(e.target.value)}
                  sx={{ minWidth: { xs: '100%', sm: 260 }, flex: { sm: 1 } }}
                />
                <Button size="small" variant="outlined" onClick={handleSelectAllAllowed} disabled={availableGroups.length === 0}>
                  全选公开组
                </Button>
                <Button size="small" variant="outlined" color="inherit" onClick={handleClearAllAllowed} disabled={config.allowed_group_ids.length === 0}>
                  清空已选
                </Button>
              </Box>

              {availableGroups.length === 0 ? (
                <Alert severity="warning">当前没有已启用的公开实体群组可供选择。</Alert>
              ) : (
                <Paper
                  variant="outlined"
                  sx={{
                    p: 1.5,
                    maxHeight: 240,
                    overflowY: 'auto',
                    display: 'grid',
                    gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))', md: 'repeat(3, minmax(0, 1fr))' },
                    gap: 0.5,
                  }}
                >
                  {filteredAvailableGroups.map((group) => (
                    <FormControlLabel
                      key={group.id}
                      sx={{ m: 0, pr: 1 }}
                      control={
                        <Checkbox
                          size="small"
                          checked={allowedSet.has(group.id)}
                          onChange={() => toggleAllowedGroup(group.id)}
                        />
                      }
                      label={
                        <Typography variant="body2" noWrap title={`#${group.id} · ${group.name}`}>
                          #{group.id} · {group.name}
                        </Typography>
                      }
                    />
                  ))}
                  {filteredAvailableGroups.length === 0 && (
                    <Typography variant="body2" color="text.secondary" sx={{ p: 1 }}>
                      没有匹配的公开群组
                    </Typography>
                  )}
                </Paper>
              )}
            </CardContent>
          </Card>

          {/* 3. 第二层：二次分组看板编排 */}
          <Card>
            <CardContent>
              <Box sx={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: 1, mb: 1 }}>
                <Typography component="h3" variant="h6">第二层：二次分组看板编排</Typography>
                <Button
                  variant="outlined"
                  size="small"
                  startIcon={<Add />}
                  onClick={() => handleAddBoard(false)}
                  disabled={allowedGroupOptions.length === 0 || config.boards.length >= 32}
                >
                  新建二次分组
                </Button>
              </Box>
              <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
                将白名单内的公开群组按场景拆分到多个看板标签页中；访客每次只订阅当前选中的二次分组，确保转发与浏览器多路解码性能稳定。
              </Typography>

              {allowedGroupOptions.length === 0 && config.boards.length === 0 ? (
                <Alert severity="info">
                  请先在上方「第一层」勾选允许监听的公开群组，然后再创建并编排二次分组看板。
                </Alert>
              ) : config.boards.length === 0 ? (
                <Alert
                  severity="warning"
                  action={
                    <Button color="inherit" size="small" onClick={() => handleAddBoard(true)}>
                      快速创建默认分组
                    </Button>
                  }
                >
                  尚未创建任何二次分组看板。开启公共大屏前请至少创建一个分组并分配频道。
                </Alert>
              ) : (
                <Stack spacing={2}>
                  {config.boards.map((board, boardIndex) => {
                    const selectedCount = board.group_ids.length
                    const overLimit = selectedCount > effectiveBoardLimit
                    const atLimit = selectedCount >= effectiveBoardLimit
                    const boardGroupSet = new Set(board.group_ids)

                    return (
                      <Paper key={board.id || boardIndex} variant="outlined" sx={{ p: 2 }}>
                        <Box sx={{ display: 'flex', alignItems: 'center', gap: 1.5, flexWrap: 'wrap', mb: 1.5 }}>
                          <TextField
                            label={`分组 ${boardIndex + 1} 名称`}
                            value={board.name}
                            onChange={(e) => handleBoardNameChange(boardIndex, e.target.value)}
                            sx={{ flex: 1, minWidth: 200 }}
                          />
                          <Chip
                            size="small"
                            variant="outlined"
                            color={overLimit || selectedCount === 0 ? 'error' : atLimit ? 'warning' : 'primary'}
                            label={`已选 ${selectedCount} / 上限 ${effectiveBoardLimit}`}
                          />
                          <Box sx={{ display: 'flex', alignItems: 'center' }}>
                            <Tooltip title="上移">
                              <span>
                                <IconButton
                                  size="small"
                                  aria-label="上移分组"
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
                                  aria-label="下移分组"
                                  disabled={boardIndex === config.boards.length - 1}
                                  onClick={() => handleMoveBoard(boardIndex, 1)}
                                >
                                  <ArrowDownward fontSize="small" />
                                </IconButton>
                              </span>
                            </Tooltip>
                            <Tooltip title="删除分组">
                              <IconButton
                                size="small"
                                color="error"
                                aria-label="删除分组"
                                onClick={() => handleRemoveBoard(boardIndex)}
                              >
                                <DeleteOutline fontSize="small" />
                              </IconButton>
                            </Tooltip>
                          </Box>
                        </Box>

                        {allowedGroupOptions.length === 0 ? (
                          <Typography variant="body2" color="text.secondary">
                            当前白名单为空，请先在上方勾选公开群组或删除此空分组。
                          </Typography>
                        ) : (
                          <Box
                            sx={{
                              display: 'grid',
                              gridTemplateColumns: { xs: '1fr', sm: 'repeat(2, minmax(0, 1fr))', md: 'repeat(3, minmax(0, 1fr))' },
                              gap: 0.5,
                            }}
                          >
                            {allowedGroupOptions.map((group) => {
                              const checked = boardGroupSet.has(group.id)
                              const disabled = !checked && atLimit
                              return (
                                <FormControlLabel
                                  key={group.id}
                                  sx={{ m: 0, pr: 1 }}
                                  control={
                                    <Checkbox
                                      size="small"
                                      checked={checked}
                                      disabled={disabled}
                                      onChange={() => handleToggleBoardGroup(boardIndex, group.id)}
                                    />
                                  }
                                  label={
                                    <Typography
                                      variant="body2"
                                      noWrap
                                      color={disabled ? 'text.disabled' : 'text.primary'}
                                      title={`#${group.id} · ${group.name}`}
                                    >
                                      #{group.id} · {group.name}
                                    </Typography>
                                  }
                                />
                              )
                            })}
                          </Box>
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
