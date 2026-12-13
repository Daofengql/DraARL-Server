import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { useState } from 'react'
import { ThemeProvider } from '@mui/material/styles'
import { createBlueprintTheme } from '../../theme/blueprint'
import { GroupPublicMonitorDialog } from './GroupPublicMonitorDialog'
import { PublicMonitorTab } from '../../pages/settings/PublicMonitorTab'
import * as settingsApi from '../../pages/settings/api'
import { groupService } from '../../services/group'
import type { PublicMonitorConfig } from '../../pages/settings/types'

describe('GroupPublicMonitorDialog & refactored PublicMonitorTab', () => {
  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
  })

  it('loads boards in group popup and saves per-group public monitor membership', async () => {
    vi.spyOn(settingsApi, 'getPublicMonitorAdminConfig').mockResolvedValue({
      config: {
        enabled: true,
        allowed_group_ids: [999],
        boards: [
          { id: 'main', name: '重点值守频道', group_ids: [999] },
          { id: 'east', name: '华东应急看板', group_ids: [] },
        ],
        max_connections: 100,
        max_connections_per_ip: 3,
        max_groups_per_board: 12,
      },
      available_groups: [],
    })

    const updateSpy = vi.spyOn(groupService, 'updatePublicMonitor').mockResolvedValue({
      group_id: 1005,
      allowed: true,
      board_ids: ['east'],
    })
    const onSaved = vi.fn()
    const onClose = vi.fn()

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <GroupPublicMonitorDialog
            open
            group={{ id: 1005, name: '华东应急', type: 1, status: 1 }}
            onClose={onClose}
            onSaved={onSaved}
          />
        </MemoryRouter>
      </ThemeProvider>,
    )

    const toggle = await screen.findByRole('switch', { name: '允许加入公共实时监听大屏' })
    expect(toggle).not.toBeChecked()

    fireEvent.click(toggle)
    const eastCheckbox = await screen.findByRole('checkbox', { name: '华东应急看板' })
    fireEvent.click(eastCheckbox)

    fireEvent.click(screen.getByRole('button', { name: '保存设置' }))

    await waitFor(() => {
      expect(updateSpy).toHaveBeenCalledWith(1005, {
        allowed: true,
        board_ids: ['east'],
      })
    })
    expect(onSaved).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('renders PublicMonitorTab without redundant global group whitelist picker', () => {
    function Harness() {
      const [cfg, setCfg] = useState<PublicMonitorConfig>({
        enabled: true,
        allowed_group_ids: [999],
        boards: [{ id: 'main', name: '重点值守频道', group_ids: [999] }],
        max_connections: 100,
        max_connections_per_ip: 3,
        max_groups_per_board: 12,
      })
      return (
        <PublicMonitorTab
          value={6}
          config={cfg}
          setConfig={setCfg}
          availableGroups={[{ id: 999, name: '全网互联' }]}
          stats={{ active_connections: 7, uplink_rejected_total: 2 }}
          loading={false}
          onSave={vi.fn()}
          onRefresh={vi.fn()}
        />
      )
    }

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <Harness />
        </MemoryRouter>
      </ThemeProvider>,
    )

    expect(screen.queryByText('第一层：总的可监听公开群组白名单')).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: /前往群组管理分配频道/ })).toBeInTheDocument()
    expect(screen.getByText('#999 · 全网互联')).toBeInTheDocument()
    expect(screen.getByTestId('admin-monitor-active-connections')).toHaveTextContent('当前在线监听 7 / 100')
    expect(screen.getByText('异常上行拦截 2')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '刷新公共大屏状态' })).toBeInTheDocument()

    // Adding an empty draft board works cleanly without pre-requiring allowed group checkboxes
    fireEvent.click(screen.getByRole('button', { name: '新建看板' }))
    expect(screen.getByLabelText('看板 2 名称')).toHaveValue('监听看板 2')
  })
})
