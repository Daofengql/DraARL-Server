import { useState, useEffect, useRef } from 'react'
import {
  Box,
  Paper,
  Table,
  TableBody,
  TableCell,
  TableContainer,
  TableHead,
  TableRow,
  IconButton,
  Dialog,
  DialogTitle,
  DialogContent,
  DialogActions,
  Button,
  TextField,
  Stack,
  Alert,
  Tooltip,
  FormControl,
  InputLabel,
  Select,
  MenuItem,
  Typography,
  Switch,
  Chip,
  Divider,
} from '@mui/material'
import Add from '@mui/icons-material/Add'
import Edit from '@mui/icons-material/Edit'
import Delete from '@mui/icons-material/Delete'
import GraphicEq from '@mui/icons-material/GraphicEq'
import Person from '@mui/icons-material/Person'
import SettingsInputAntenna from '@mui/icons-material/SettingsInputAntenna'
import ManageAccounts from '@mui/icons-material/ManageAccounts'
import Campaign from '@mui/icons-material/Campaign'
import { groupService } from '../../services/group'
import { userService } from '../../services'
import { getPublicMonitorAdminConfig } from '../settings/api'
import type { PublicMonitorConfig } from '../settings/types'
import type { Group, User } from '../../types'
import { getErrorMessage } from '../../utils/errorMessage'
import { UserDetailPopover } from '../../components/UserDetailPopover'
import { ConfirmDialog } from '../../components/common/ConfirmDialog'
import { PageHeader } from '../../components/common/PageHeader'
import { SearchBar } from '../../components/common/SearchBar'
import {
  BroadcastManagementDialog,
  GroupDeviceManagementDialog,
  GroupMemberManagementDialog,
  GroupPublicMonitorDialog,
  GroupPublicMonitorFields,
  GroupTypeIcon,
  GROUP_TYPE_PUBLIC,
  GROUP_TYPE_PRIVATE,
} from '../../components/groups'

export function AdminGroupPage() {
  const [groups, setGroups] = useState<Group[]>([])
  const [users, setUsers] = useState<User[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [searchKeyword, setSearchKeyword] = useState('')

  // 对话框状态
  const [dialogOpen, setDialogOpen] = useState(false)
  const [deleteDialogOpen, setDeleteDialogOpen] = useState(false)
  const [editingGroup, setEditingGroup] = useState<Group | null>(null)
  const [deletingGroup, setDeletingGroup] = useState<Group | null>(null)
  const [managedGroup, setManagedGroup] = useState<Group | null>(null)
  const [managedMembersGroup, setManagedMembersGroup] = useState<Group | null>(null)
  const [broadcastGroup, setBroadcastGroup] = useState<Group | null>(null)
  const [monitorDialogGroup, setMonitorDialogGroup] = useState<Group | null>(null)

  // 添加/编辑弹窗内嵌公共大屏配置状态
  const [dialogError, setDialogError] = useState<string | null>(null)
  const [savingGroup, setSavingGroup] = useState(false)
  const [monitorConfig, setMonitorConfig] = useState<PublicMonitorConfig | null>(null)
  const [monitorLoading, setMonitorLoading] = useState(false)
  const [monitorConfigError, setMonitorConfigError] = useState<string | null>(null)
  const [monitorAllowed, setMonitorAllowed] = useState(false)
  const [monitorBoardIds, setMonitorBoardIds] = useState<string[]>([])
  const [initialMonitorAllowed, setInitialMonitorAllowed] = useState(false)
  const [initialMonitorBoardIds, setInitialMonitorBoardIds] = useState<string[]>([])

  // 用户详情弹窗状态
  const [userDetailAnchorEl, setUserDetailAnchorEl] = useState<HTMLElement | null>(null)
  const [selectedUser, setSelectedUser] = useState<User | null>(null)

  // 确认对话框状态
  const [confirmDialog, setConfirmDialog] = useState<{
    open: boolean
    title: string
    message: string
    type: 'danger' | 'warning' | 'info'
    onConfirm: () => void
  }>({ open: false, title: '', message: '', type: 'info', onConfirm: () => {} })

  // 表单状态
  const [formData, setFormData] = useState({
    name: '',
    type: 1,
    password: '',
    note: '',
    status: 1,
  })

  const fetchGroups = async () => {
    setLoading(true)
    try {
      const items = await groupService.listAll({
        admin: true,
        keyword: searchKeyword || undefined,
      })
      setGroups(items)
    } catch {
      setError('获取群组列表失败')
    } finally {
      setLoading(false)
    }
  }

  // 获取用户信息（用于显示群组创建者详情）
  const getUserInfo = (userId?: number) => {
    if (!userId) return null
    return users.find((u) => u.id === userId)
  }

  // 打开用户详情
  const handleOpenUserDetail = async (event: React.MouseEvent<HTMLElement>, userIdOrUser: number | User) => {
    // 如果传入的是 User 对象，直接使用
    if (typeof userIdOrUser === 'object') {
      setSelectedUser(userIdOrUser)
      setUserDetailAnchorEl(event.currentTarget)
      return
    }

    // 如果传入的是 userId，先在本地列表中查找，找不到则调用 API
    const localUser = getUserInfo(userIdOrUser)
    if (localUser) {
      setSelectedUser(localUser)
      setUserDetailAnchorEl(event.currentTarget)
    } else {
      // 调用公开接口获取用户信息
      try {
        const user = await userService.getPublicInfo(userIdOrUser)
        setSelectedUser(user)
        setUserDetailAnchorEl(event.currentTarget)
      } catch (error) {
        console.error('Failed to load user info:', error)
      }
    }
  }

  // 关闭用户详情
  const handleCloseUserDetail = () => {
    setUserDetailAnchorEl(null)
    setSelectedUser(null)
  }

  const prevSearchKeywordRef = useRef(searchKeyword)
  const searchTimerRef = useRef<number | null>(null)

  // Reference data is loaded once; group keyword changes are handled by the debounced effect below.
  useEffect(() => {
    fetchGroups()
    loadUsers()
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const loadUsers = async () => {
    try {
      const data = await userService.listAll()
      setUsers(data)
    } catch (error) {
      console.error('Failed to load users:', error)
    }
  }

  useEffect(() => {
    if (prevSearchKeywordRef.current === searchKeyword) {
      return
    }
    searchTimerRef.current = window.setTimeout(() => {
      searchTimerRef.current = null
      prevSearchKeywordRef.current = searchKeyword
      fetchGroups()
    }, 500)
    return () => {
      if (searchTimerRef.current !== null) {
        window.clearTimeout(searchTimerRef.current)
        searchTimerRef.current = null
      }
    }
  }, [searchKeyword]) // eslint-disable-line react-hooks/exhaustive-deps

  const handleSearch = () => {
    if (searchTimerRef.current !== null) {
      window.clearTimeout(searchTimerRef.current)
      searchTimerRef.current = null
    }
    prevSearchKeywordRef.current = searchKeyword
    fetchGroups()
  }

  const loadMonitorMetaForDialog = async (targetGroup?: Group | null) => {
    setMonitorLoading(true)
    setMonitorConfigError(null)
    try {
      const res = await getPublicMonitorAdminConfig()
      setMonitorConfig(res.config)
      if (targetGroup) {
        const isAllowed = res.config.allowed_group_ids.includes(targetGroup.id)
        const boardsForGroup = isAllowed
          ? res.config.boards.filter((b) => b.group_ids.includes(targetGroup.id)).map((b) => b.id)
          : []
        setMonitorAllowed(isAllowed)
        setMonitorBoardIds(boardsForGroup)
        setInitialMonitorAllowed(isAllowed)
        setInitialMonitorBoardIds(boardsForGroup)
      } else {
        setMonitorAllowed(false)
        setMonitorBoardIds([])
        setInitialMonitorAllowed(false)
        setInitialMonitorBoardIds([])
      }
    } catch (err) {
      setMonitorConfigError(getErrorMessage(err, '读取公共监听大屏配置失败'))
    } finally {
      setMonitorLoading(false)
    }
  }

  const handleOpenAdd = () => {
    setEditingGroup(null)
    setDialogError(null)
    setFormData({
      name: '',
      type: 1,
      password: '',
      note: '',
      status: 1,
    })
    setMonitorAllowed(false)
    setMonitorBoardIds([])
    setInitialMonitorAllowed(false)
    setInitialMonitorBoardIds([])
    setDialogOpen(true)
    void loadMonitorMetaForDialog(null)
  }

  const handleOpenEdit = (group: Group) => {
    setEditingGroup(group)
    setDialogError(null)
    setFormData({
      name: group.name,
      type: group.type,
      password: '', // 编辑时不强制回显密码
      note: group.note || '',
      status: group.status ?? 1,
    })
    const cachedAllowed = Boolean(group.public_monitor_allowed)
    const cachedBoards = cachedAllowed ? (group.public_monitor_boards || []).map((b) => b.id) : []
    setMonitorAllowed(cachedAllowed)
    setMonitorBoardIds(cachedBoards)
    setInitialMonitorAllowed(cachedAllowed)
    setInitialMonitorBoardIds(cachedBoards)
    setDialogOpen(true)
    void loadMonitorMetaForDialog(group)
  }

  const handleOpenDelete = (group: Group) => {
    setDeletingGroup(group)
    setDeleteDialogOpen(true)
  }

  const handleSave = async () => {
    const boardsSame = (a: string[], b: string[]) => {
      if (a.length !== b.length) return false
      const sa = [...a].sort()
      const sb = [...b].sort()
      return sa.every((val, idx) => val === sb[idx])
    }

    setSavingGroup(true)
    setDialogError(null)
    let groupSaved = false
    try {
      let targetGroupId: number
      if (editingGroup) {
        await groupService.update(editingGroup.id, formData)
        targetGroupId = editingGroup.id
      } else {
        const created = await groupService.create(formData)
        targetGroupId = created.id
      }
      groupSaved = true

      const targetStatus = editingGroup ? formData.status : 1
      const monitorChanged =
        monitorAllowed !== initialMonitorAllowed ||
        (monitorAllowed && !boardsSame(monitorBoardIds, initialMonitorBoardIds))
      const shouldSyncMonitor =
        formData.type === GROUP_TYPE_PUBLIC &&
        targetStatus === 1 &&
        targetGroupId > 0 &&
        !monitorConfigError &&
        (editingGroup ? monitorChanged : monitorAllowed)

      if (shouldSyncMonitor) {
        await groupService.updatePublicMonitor(targetGroupId, {
          allowed: monitorAllowed,
          board_ids: monitorAllowed ? monitorBoardIds : [],
        })
      }

      setDialogOpen(false)
      void fetchGroups()
    } catch (err) {
      if (groupSaved) {
        void fetchGroups()
      }
      setDialogError(getErrorMessage(err, editingGroup ? '更新群组失败' : '创建群组失败'))
    } finally {
      setSavingGroup(false)
    }
  }

  const handleDelete = async () => {
    if (!deletingGroup) return
    try {
      await groupService.delete(deletingGroup.id)
      setDeleteDialogOpen(false)
      fetchGroups()
    } catch {
      setError('删除群组失败')
    }
  }

  // 快捷切换群组状态
  const handleToggleStatus = async (group: Group) => {
    const newStatus = group.status === 1 ? 0 : 1
    const actionText = newStatus === 1 ? '启用' : '禁用'
    setConfirmDialog({
      open: true,
      title: `${actionText}群组`,
      message: `确定要${actionText}群组 "${group.name}" 吗？`,
      type: newStatus === 1 ? 'info' : 'warning',
      onConfirm: async () => {
        try {
          await groupService.update(group.id, { status: newStatus })
          fetchGroups()
        } catch {
          setError(`${actionText}失败`)
        }
      },
    })
  }

  // 渲染状态列（管理员可切换）
  const renderStatusSwitch = (group: Group) => {
    return (
      <Tooltip title={group.status === 1 ? '点击禁用' : '点击启用'} describeChild>
        <Switch
          slotProps={{ input: { 'aria-label': `${group.status === 1 ? '禁用' : '启用'}群组 ${group.name}` } }}
          checked={group.status === 1}
          onChange={() => handleToggleStatus(group)}
          size="small"
          color={group.status === 1 ? 'success' : 'default'}
        />
      </Tooltip>
    )
  }

  // 渲染群组表格行
  const renderPublicMonitorCell = (group: Group) => {
    if (group.status !== 1) {
      return <Chip size="small" variant="outlined" label="已停用" disabled />
    }
    if (group.public_monitor_allowed) {
      const boards = group.public_monitor_boards || []
      if (boards.length > 0) {
        return (
          <Tooltip title={`已接入公共大屏：${boards.map((b) => b.name).join('、')}（点击修改）`}>
            <Chip
              size="small"
              color="primary"
              variant="outlined"
              icon={<GraphicEq />}
              label={boards.length === 1 ? boards[0].name : `${boards[0].name} +${boards.length - 1}`}
              onClick={() => setMonitorDialogGroup(group)}
              data-testid={`group-monitor-chip-${group.id}`}
            />
          </Tooltip>
        )
      }
      return (
        <Tooltip title="已允许接入公共大屏，但尚未分配看板（点击选择看板）">
          <Chip
            size="small"
            color="warning"
            variant="outlined"
            icon={<GraphicEq />}
            label="未分配看板"
            onClick={() => setMonitorDialogGroup(group)}
            data-testid={`group-monitor-chip-${group.id}`}
          />
        </Tooltip>
      )
    }
    return (
      <Tooltip title="点击配置是否接入公共实时监听大屏">
        <Chip
          size="small"
          variant="outlined"
          label="未接入"
          onClick={() => setMonitorDialogGroup(group)}
          data-testid={`group-monitor-chip-${group.id}`}
          sx={{ color: 'text.secondary' }}
        />
      </Tooltip>
    )
  }

  const renderGroupRow = (group: Group, showPublicMonitorColumn: boolean) => {
    const devCount = group.total_count || (group.devlist ? group.devlist.split(',').filter(Boolean).length : 0)

    return (
      <TableRow key={group.id} hover>
        <TableCell width={60}>{group.id}</TableCell>
        <TableCell>
          <Stack direction="row" alignItems="center" spacing={1}>
            <GroupTypeIcon type={group.type} />
            <Typography fontWeight={500}>{group.name}</Typography>
          </Stack>
        </TableCell>
        <TableCell>
          {group.ower_id ? (
            <Stack direction="row" alignItems="center" spacing={1}>
              <Stack
                direction="row"
                alignItems="center"
                spacing={1}
                sx={{
                  cursor: 'pointer',
                  '&:hover .owner-text': { color: 'primary.main', textDecoration: 'underline' },
                }}
                onClick={(event) => handleOpenUserDetail(event, group.ower_id!)}
              >
                <Person color="primary" fontSize="small" />
                <Typography className="owner-text" variant="body2">
                  {getUserInfo(group.ower_id)?.username || getUserInfo(group.ower_id)?.callsign || group.ower_callsign || '-'}
                </Typography>
              </Stack>
            </Stack>
          ) : (group.ower_name || group.ower_callsign || '-')}
        </TableCell>
        <TableCell>
          <Stack direction="row" alignItems="center" spacing={1}>
            <Typography>{group.online_count ?? 0}/{group.total_count ?? devCount}</Typography>
            <Tooltip title="管理设备">
              <IconButton size="small" onClick={() => setManagedGroup(group)}>
                <SettingsInputAntenna fontSize="small" />
              </IconButton>
            </Tooltip>
          </Stack>
        </TableCell>
        <TableCell>{renderStatusSwitch(group)}</TableCell>
        {showPublicMonitorColumn && <TableCell>{renderPublicMonitorCell(group)}</TableCell>}
        <TableCell>
          <Typography sx={{ maxWidth: 150, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
            {group.note || '-'}
          </Typography>
        </TableCell>
        <TableCell align="right" width={155} sx={{ whiteSpace: 'nowrap' }}>
          {!group.is_virtual && (
            <Tooltip title="自动播报">
              <IconButton size="small" onClick={() => setBroadcastGroup(group)}><Campaign fontSize="small" /></IconButton>
            </Tooltip>
          )}
          {group.type === GROUP_TYPE_PRIVATE && (
            <Tooltip title="管理成员">
              <IconButton size="small" onClick={() => setManagedMembersGroup(group)}><ManageAccounts fontSize="small" /></IconButton>
            </Tooltip>
          )}
          <Tooltip title="编辑">
            <IconButton size="small" onClick={() => handleOpenEdit(group)}><Edit fontSize="small" /></IconButton>
          </Tooltip>
          <Tooltip title="删除">
            <IconButton size="small" color="error" onClick={() => handleOpenDelete(group)}><Delete fontSize="small" /></IconButton>
          </Tooltip>
        </TableCell>
      </TableRow>
    )
  }

  // 分类群组
  const publicGroups = groups.filter(g => g.type === GROUP_TYPE_PUBLIC)
  const privateGroups = groups.filter(g => g.type === GROUP_TYPE_PRIVATE)

  return (
    <Box sx={{ height: 'calc(100vh - 120px)', display: 'flex', flexDirection: 'column' }}>
      <PageHeader
        title="群组管理"
        actions={
          <Stack direction="row" spacing={1}>
            <Button
              startIcon={<Add />}
              onClick={handleOpenAdd}
              variant="contained"
              size="small"
            >
              添加群组
            </Button>
          </Stack>
        }
      />

      {error && (
        <Alert severity="error" sx={{ mb: 2, flexShrink: 0 }} onClose={() => setError(null)}>
          {error}
        </Alert>
      )}

      {/* 搜索栏 */}
      <Paper sx={{ mb: 2, flexShrink: 0, p: 2 }}>
        <SearchBar
          value={searchKeyword}
          onChange={setSearchKeyword}
          onSearch={handleSearch}
          placeholder="搜索群组 ID 或名称..."
          loading={loading}
          fullWidth
        />
      </Paper>

      {/* 公开群组表格 - 占 2/3 */}
      <Paper variant="outlined" sx={{ flex: 2, display: 'flex', flexDirection: 'column', mb: 1, overflow: 'hidden' }}>
        <Box sx={{ bgcolor: 'action.selected', px: 2, py: 1, borderBottom: 1, borderColor: 'divider' }}>
          <Stack direction="row" alignItems="center" spacing={1}>
            <GroupTypeIcon type={GROUP_TYPE_PUBLIC} />
            <Typography component="h2" variant="subtitle1" fontWeight={600}>公开群组</Typography>
            <Typography variant="body2" color="text.secondary">({publicGroups.length} 个)</Typography>
          </Stack>
        </Box>
        <TableContainer tabIndex={0} role="region" aria-label="公开群组列表" sx={{ flex: 1, overflow: 'auto' }}>
          <Table sx={{ minWidth: 900 }}>
            <TableHead>
              <TableRow>
                <TableCell width={60}>ID</TableCell>
                <TableCell>群组名称</TableCell>
                <TableCell width={100}>拥有者</TableCell>
                <TableCell width={120}>设备数量</TableCell>
                <TableCell width={100}>状态</TableCell>
                <TableCell width={160}>公共大屏</TableCell>
                <TableCell>备注</TableCell>
                <TableCell align="right" width={155}>操作</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {loading ? (
                <TableRow><TableCell colSpan={8} align="center">加载中...</TableCell></TableRow>
              ) : publicGroups.length === 0 ? (
                <TableRow><TableCell colSpan={8} align="center">暂无公开群组</TableCell></TableRow>
              ) : (
                publicGroups.map((group) => renderGroupRow(group, true))
              )}
            </TableBody>
          </Table>
        </TableContainer>
      </Paper>

      {/* 私有群组表格 - 占 1/3 */}
      <Paper variant="outlined" sx={{ flex: 1, display: 'flex', flexDirection: 'column', overflow: 'hidden' }}>
        <Box sx={{ bgcolor: 'secondary.50', px: 2, py: 1, borderBottom: 1, borderColor: 'divider' }}>
          <Stack direction="row" alignItems="center" spacing={1}>
            <GroupTypeIcon type={GROUP_TYPE_PRIVATE} />
            <Typography component="h2" variant="subtitle1" fontWeight={600}>私有群组</Typography>
            <Typography variant="body2" color="text.secondary">({privateGroups.length} 个)</Typography>
          </Stack>
        </Box>
        <TableContainer tabIndex={0} role="region" aria-label="私有群组列表" sx={{ flex: 1, overflow: 'auto' }}>
          <Table sx={{ minWidth: 900 }}>
            <TableHead>
              <TableRow>
                <TableCell width={60}>ID</TableCell>
                <TableCell>群组名称</TableCell>
                <TableCell width={100}>拥有者</TableCell>
                <TableCell width={120}>设备数量</TableCell>
                <TableCell width={100}>状态</TableCell>
                <TableCell>备注</TableCell>
                <TableCell align="right" width={155}>操作</TableCell>
              </TableRow>
            </TableHead>
            <TableBody>
              {loading ? (
                <TableRow><TableCell colSpan={7} align="center">加载中...</TableCell></TableRow>
              ) : privateGroups.length === 0 ? (
                <TableRow><TableCell colSpan={7} align="center">暂无私有群组</TableCell></TableRow>
              ) : (
                privateGroups.map((group) => renderGroupRow(group, false))
              )}
            </TableBody>
          </Table>
        </TableContainer>
      </Paper>

      {/* 添加/编辑对话框 */}
      <Dialog open={dialogOpen} onClose={savingGroup ? undefined : () => setDialogOpen(false)} maxWidth="sm" fullWidth>
        <DialogTitle>
          {editingGroup ? `编辑群组 · #${editingGroup.id} ${editingGroup.name}` : '添加群组'}
        </DialogTitle>
        <DialogContent>
          <Stack spacing={2} sx={{ mt: 1 }}>
            {dialogError && (
              <Alert severity="error" onClose={() => setDialogError(null)}>
                {dialogError}
              </Alert>
            )}
            <TextField
              label="群组名称"
              fullWidth
              value={formData.name}
              onChange={(e) => setFormData({ ...formData, name: e.target.value })}
            />
            <FormControl fullWidth>
              <InputLabel>群组类型</InputLabel>
              <Select
                value={formData.type}
                label="群组类型"
                onChange={(e) => setFormData({ ...formData, type: e.target.value as number })}
              >
                <MenuItem value={GROUP_TYPE_PUBLIC}>
                  <Stack direction="row" alignItems="center" spacing={1}>
                    <GroupTypeIcon type={GROUP_TYPE_PUBLIC} />
                    <span>公开群组</span>
                  </Stack>
                </MenuItem>
                <MenuItem value={GROUP_TYPE_PRIVATE}>
                  <Stack direction="row" alignItems="center" spacing={1}>
                    <GroupTypeIcon type={GROUP_TYPE_PRIVATE} />
                    <span>私有群组</span>
                  </Stack>
                </MenuItem>
              </Select>
            </FormControl>
            {/* 修改点：只有私有群组才显示密码输入框 */}
            {formData.type === GROUP_TYPE_PRIVATE && (
              <TextField
                label={editingGroup ? "新密码 (留空则不修改)" : "密码"}
                fullWidth
                type="password"
                value={formData.password}
                onChange={(e) => setFormData({ ...formData, password: e.target.value })}
              />
            )}

            <TextField
              label="备注"
              fullWidth
              multiline
              rows={2}
              value={formData.note}
              onChange={(e) => setFormData({ ...formData, note: e.target.value })}
            />

            <Divider />
            <Box>
              <Typography variant="subtitle2" fontWeight={600} sx={{ mb: 1 }}>
                公共实时监听大屏
              </Typography>
              <GroupPublicMonitorFields
                groupType={formData.type}
                groupStatus={editingGroup ? formData.status : 1}
                editingGroupId={editingGroup?.id}
                monitorConfig={monitorConfig}
                loadingConfig={monitorLoading}
                configError={monitorConfigError}
                allowed={monitorAllowed}
                boardIds={monitorBoardIds}
                disabled={savingGroup}
                onAllowedChange={setMonitorAllowed}
                onBoardIdsChange={setMonitorBoardIds}
              />
            </Box>
          </Stack>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setDialogOpen(false)} disabled={savingGroup}>取消</Button>
          <Button onClick={() => void handleSave()} variant="contained" disabled={savingGroup}>
            {savingGroup ? '保存中...' : '保存'}
          </Button>
        </DialogActions>
      </Dialog>

      {/* 删除确认对话框 */}
      <Dialog open={deleteDialogOpen} onClose={() => setDeleteDialogOpen(false)}>
        <DialogTitle>确认删除</DialogTitle>
        <DialogContent>
          <Typography>
            确定要删除群组 <strong>{deletingGroup?.name}</strong> 吗？此操作不可撤销。
          </Typography>
        </DialogContent>
        <DialogActions>
          <Button onClick={() => setDeleteDialogOpen(false)}>取消</Button>
          <Button onClick={handleDelete} color="error" variant="contained">
            删除
          </Button>
        </DialogActions>
      </Dialog>

      <GroupDeviceManagementDialog
        open={Boolean(managedGroup)}
        group={managedGroup}
        onClose={() => setManagedGroup(null)}
        onChanged={() => void fetchGroups()}
      />

      <GroupMemberManagementDialog
        open={Boolean(managedMembersGroup)}
        group={managedMembersGroup}
        onClose={() => setManagedMembersGroup(null)}
        onChanged={() => void fetchGroups()}
      />

      <BroadcastManagementDialog
        open={Boolean(broadcastGroup)}
        group={broadcastGroup}
        onClose={() => setBroadcastGroup(null)}
      />

      <GroupPublicMonitorDialog
        open={Boolean(monitorDialogGroup)}
        group={monitorDialogGroup}
        onClose={() => setMonitorDialogGroup(null)}
        onSaved={() => void fetchGroups()}
      />

      {/* 用户详情弹窗 */}
      <UserDetailPopover
        open={Boolean(userDetailAnchorEl)}
        anchorEl={userDetailAnchorEl}
        onClose={handleCloseUserDetail}
        user={selectedUser}
      />

      {/* 通用确认对话框 */}
      <ConfirmDialog
        isOpen={confirmDialog.open}
        title={confirmDialog.title}
        message={confirmDialog.message}
        type={confirmDialog.type}
        onConfirm={() => {
          confirmDialog.onConfirm()
          setConfirmDialog(prev => ({ ...prev, open: false }))
        }}
        onCancel={() => setConfirmDialog(prev => ({ ...prev, open: false }))}
      />
    </Box>
  )
}
