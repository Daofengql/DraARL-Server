import { useEffect, useState } from 'react'
import {
  Alert,
  Button,
  Dialog,
  DialogActions,
  DialogContent,
  DialogTitle,
  Stack,
} from '@mui/material'
import GraphicEq from '@mui/icons-material/GraphicEq'
import { getPublicMonitorAdminConfig } from '../../pages/settings/api'
import type { PublicMonitorConfig } from '../../pages/settings/types'
import { groupService } from '../../services/group'
import type { Group } from '../../types'
import { getErrorMessage } from '../../utils/errorMessage'
import { GroupPublicMonitorFields } from './GroupPublicMonitorFields'

interface GroupPublicMonitorDialogProps {
  open: boolean
  group: Group | null
  onClose: () => void
  onSaved: () => void
}

export function GroupPublicMonitorDialog({
  open,
  group,
  onClose,
  onSaved,
}: GroupPublicMonitorDialogProps) {
  const [monitorConfig, setMonitorConfig] = useState<PublicMonitorConfig | null>(null)
  const [loadingConfig, setLoadingConfig] = useState(false)
  const [configError, setConfigError] = useState<string | null>(null)
  const [allowed, setAllowed] = useState(false)
  const [boardIds, setBoardIds] = useState<string[]>([])
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)

  const groupId = group?.id

  useEffect(() => {
    if (!open || !groupId) return
    let cancelled = false
    const load = async () => {
      setLoadingConfig(true)
      setConfigError(null)
      setSaveError(null)
      try {
        const res = await getPublicMonitorAdminConfig()
        if (cancelled) return
        setMonitorConfig(res.config)
        const isAllowed = res.config.allowed_group_ids.includes(groupId)
        setAllowed(isAllowed)
        setBoardIds(
          isAllowed
            ? res.config.boards.filter((b) => b.group_ids.includes(groupId)).map((b) => b.id)
            : [],
        )
      } catch (err) {
        if (cancelled) return
        setConfigError(getErrorMessage(err, '读取公共监听大屏配置失败'))
      } finally {
        if (!cancelled) {
          setLoadingConfig(false)
        }
      }
    }
    void load()
    return () => {
      cancelled = true
    }
  }, [open, groupId])

  const handleSave = async () => {
    if (!group) return
    setSaving(true)
    setSaveError(null)
    try {
      await groupService.updatePublicMonitor(group.id, {
        allowed,
        board_ids: allowed ? boardIds : [],
      })
      onSaved()
      onClose()
    } catch (err) {
      setSaveError(getErrorMessage(err, '保存群组公共大屏配置失败'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <Dialog open={open} onClose={saving ? undefined : onClose} maxWidth="sm" fullWidth>
      <DialogTitle>
        <Stack direction="row" alignItems="center" spacing={1}>
          <GraphicEq color="primary" />
          <span>
            公共监听大屏设置{group ? ` · #${group.id} ${group.name}` : ''}
          </span>
        </Stack>
      </DialogTitle>
      <DialogContent>
        <Stack spacing={2} sx={{ mt: 0.5 }}>
          {saveError && (
            <Alert severity="error" onClose={() => setSaveError(null)}>
              {saveError}
            </Alert>
          )}
          {group && (
            <GroupPublicMonitorFields
              groupType={group.type}
              groupStatus={group.status ?? 1}
              editingGroupId={group.id}
              monitorConfig={monitorConfig}
              loadingConfig={loadingConfig}
              configError={configError}
              allowed={allowed}
              boardIds={boardIds}
              disabled={saving}
              onAllowedChange={setAllowed}
              onBoardIdsChange={setBoardIds}
            />
          )}
        </Stack>
      </DialogContent>
      <DialogActions>
        <Button onClick={onClose} disabled={saving}>
          取消
        </Button>
        <Button
          variant="contained"
          onClick={() => void handleSave()}
          disabled={loadingConfig || saving || Boolean(configError) || !group}
        >
          {saving ? '保存中...' : '保存设置'}
        </Button>
      </DialogActions>
    </Dialog>
  )
}
