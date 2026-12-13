import {
  Alert,
  Box,
  Button,
  Checkbox,
  Chip,
  CircularProgress,
  FormControlLabel,
  Paper,
  Stack,
  Switch,
  Typography,
} from '@mui/material'
import { Link as RouterLink } from 'react-router-dom'
import type { PublicMonitorConfig } from '../../pages/settings/types'
import { GROUP_TYPE_PUBLIC } from './GroupTypeIcon'

interface GroupPublicMonitorFieldsProps {
  groupType: number
  groupStatus?: number
  editingGroupId?: number
  monitorConfig: PublicMonitorConfig | null
  loadingConfig: boolean
  configError?: string | null
  allowed: boolean
  boardIds: string[]
  disabled?: boolean
  onAllowedChange: (allowed: boolean) => void
  onBoardIdsChange: (boardIds: string[]) => void
}

export function GroupPublicMonitorFields({
  groupType,
  groupStatus = 1,
  editingGroupId,
  monitorConfig,
  loadingConfig,
  configError,
  allowed,
  boardIds,
  disabled = false,
  onAllowedChange,
  onBoardIdsChange,
}: GroupPublicMonitorFieldsProps) {
  if (groupType !== GROUP_TYPE_PUBLIC) {
    return (
      <Alert severity="info">
        私有群组不开放公共实时监听大屏接入{editingGroupId ? '（保存为私有后将自动从公开监听中移除）' : ''}。
      </Alert>
    )
  }

  if (loadingConfig) {
    return (
      <Stack direction="row" alignItems="center" spacing={1.5} sx={{ py: 1 }}>
        <CircularProgress size={18} />
        <Typography variant="body2" color="text.secondary">
          正在读取公共监听大屏看板配置...
        </Typography>
      </Stack>
    )
  }

  if (configError) {
    return <Alert severity="warning">{configError}</Alert>
  }

  const boards = monitorConfig?.boards ?? []
  const maxPerBoard = Math.max(1, Math.min(16, monitorConfig?.max_groups_per_board || 12))
  const selectedSet = new Set(boardIds)

  const handleToggleBoard = (boardId: string) => {
    if (selectedSet.has(boardId)) {
      onBoardIdsChange(boardIds.filter((id) => id !== boardId))
    } else {
      onBoardIdsChange([...boardIds, boardId])
    }
  }

  return (
    <Stack spacing={1.5}>
      {groupStatus !== 1 && (
        <Alert severity="warning" sx={{ py: 0.5 }}>
          当前群组处于停用状态，启用后才会在公共监听大屏中实际呈现。
        </Alert>
      )}

      {monitorConfig && !monitorConfig.enabled && (
        <Alert
          severity="info"
          sx={{ py: 0.5 }}
          action={
            <Button component={RouterLink} to="/admin/settings" size="small" color="inherit">
              站点配置
            </Button>
          }
        >
          公共监听大屏总开关当前尚未开启，可先在此预配群组与所属看板。
        </Alert>
      )}

      <FormControlLabel
        control={
          <Switch
            checked={allowed}
            disabled={disabled}
            onChange={(e) => onAllowedChange(e.target.checked)}
          />
        }
        label="允许加入公共实时监听大屏"
      />

      {allowed && (
        <Box>
          <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mb: 1 }}>
            选择该群组展示的大屏看板分页（可多选，留空则仅保留白名单资格）：
          </Typography>
          {boards.length === 0 ? (
            <Alert
              severity="info"
              action={
                <Button component={RouterLink} to="/admin/settings" size="small" color="inherit">
                  去创建看板
                </Button>
              }
            >
              暂未在「站点配置 → 公共大屏」创建展示看板，可先保存白名单状态。
            </Alert>
          ) : (
            <Paper variant="outlined" sx={{ p: 1.5, maxHeight: 220, overflowY: 'auto' }}>
              <Stack spacing={0.75}>
                {boards.map((board) => {
                  const checked = selectedSet.has(board.id)
                  const othersCount = board.group_ids.filter((id) => id !== editingGroupId).length
                  const atLimit = !checked && othersCount >= maxPerBoard
                  const projectedCount = othersCount + (checked ? 1 : 0)

                  return (
                    <Box
                      key={board.id}
                      sx={{
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'space-between',
                        gap: 1,
                      }}
                    >
                      <FormControlLabel
                        sx={{ m: 0, minWidth: 0, flex: 1 }}
                        control={
                          <Checkbox
                            size="small"
                            checked={checked}
                            disabled={disabled || atLimit}
                            onChange={() => handleToggleBoard(board.id)}
                          />
                        }
                        label={
                          <Typography variant="body2" noWrap color={atLimit ? 'text.disabled' : 'text.primary'}>
                            {board.name}
                          </Typography>
                        }
                      />
                      <Chip
                        size="small"
                        variant="outlined"
                        color={atLimit ? 'warning' : checked ? 'primary' : 'default'}
                        label={atLimit ? `已满 ${projectedCount}/${maxPerBoard}` : `${projectedCount}/${maxPerBoard}`}
                      />
                    </Box>
                  )
                })}
              </Stack>
            </Paper>
          )}
        </Box>
      )}
    </Stack>
  )
}
