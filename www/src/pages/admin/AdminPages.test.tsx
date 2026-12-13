import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { ThemeProvider } from '@mui/material/styles'
import { createBlueprintTheme } from '../../theme/blueprint'
import { AdminDevicePage } from './DevicePage'
import { AdminGroupPage } from './GroupPage'
import { AdminDashboardPage } from './DashboardPage'
import { deviceService, groupService, userService } from '../../services'
import { platformService } from '../../services/platform'
import { commStatsService } from '../../services/commStats'
import { systemService } from '../../services/system'

vi.mock('../../contexts/ConfigContext', () => ({
  useConfig: () => ({
    config: {
      icp: { icp: '' },
      systemInfo: { name: 'DraARL', nameshorthand: 'DRA', logo_url: '', language: 'zh' },
      registration: { require_email_verification: true },
      sso_enabled: false,
      sso_name: 'SSO',
      monitor_enabled: false,
    },
    loading: false,
    refresh: vi.fn(async () => {}),
  }),
}))

function makeDevice(id: number, callsign = `BG7-${id}`) {
  return {
    id,
    name: `电台-${id}`,
    callsign,
    ssid: id,
    dev_model: 1,
    model: 1,
    group_id: 999,
    is_online: true,
    online: true,
    status: 1,
  }
}

describe('Admin pages fixes', () => {
  afterEach(() => {
    vi.useRealTimers()
    cleanup()
    vi.restoreAllMocks()
  })

  it('AdminDevicePage loads requested pages and resets to page 1 when searching from page 2', async () => {
    const getListSpy = vi.spyOn(deviceService, 'getList').mockImplementation(async (params) => {
      if (params?.keyword === 'BG7') {
        return { items: [makeDevice(99, 'BG7')], total: 1, page: params.page || 1, page_size: 10 }
      }
      if (params?.page === 2) {
        return { items: [makeDevice(11, 'BH2-11')], total: 12, page: 2, page_size: 10 }
      }
      return {
        items: Array.from({ length: 10 }, (_, idx) => makeDevice(idx + 1)),
        total: 12,
        page: 1,
        page_size: 10,
      }
    })
    vi.spyOn(groupService, 'listAll').mockResolvedValue([])
    vi.spyOn(userService, 'listAll').mockResolvedValue([])

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <AdminDevicePage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    await waitFor(() => {
      expect(getListSpy).toHaveBeenCalledWith({ page: 1, page_size: 10, keyword: undefined })
    })
    expect(await screen.findByText('电台-1')).toBeInTheDocument()
    expect(screen.getByText('1-10 / 共 12 条')).toBeInTheDocument()

    // Go to page 2 -> triggers backend query with page: 2
    fireEvent.click(screen.getByRole('button', { name: 'Go to next page' }))
    await waitFor(() => {
      expect(getListSpy).toHaveBeenCalledWith({ page: 2, page_size: 10, keyword: undefined })
    })
    expect(await screen.findByText('电台-11')).toBeInTheDocument()

    // Search from page 2 -> resets cleanly to page: 1 (not stale page: 2)
    const searchInput = screen.getByRole('textbox', { name: '搜索设备名称或呼号' })
    fireEvent.change(searchInput, { target: { value: 'BG7' } })
    fireEvent.keyDown(searchInput, { key: 'Enter' })

    await waitFor(() => {
      expect(getListSpy).toHaveBeenLastCalledWith({ page: 1, page_size: 10, keyword: 'BG7' })
    })
    expect(await screen.findByText('电台-99')).toBeInTheDocument()
  })

  it('AdminGroupPage fetches /api/admin/groups once on initial mount', async () => {
    vi.useFakeTimers()
    const listAllGroupsSpy = vi.spyOn(groupService, 'listAll').mockResolvedValue([])
    vi.spyOn(userService, 'listAll').mockResolvedValue([])

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <AdminGroupPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    await act(async () => {
      await vi.advanceTimersByTimeAsync(700)
    })

    expect(listAllGroupsSpy).toHaveBeenCalledTimes(1)
  })

  it('AdminDashboardPage clears transient overview error when subsequent refresh recovers', async () => {
    vi.spyOn(platformService, 'getTotalStats').mockResolvedValue({
      total_devices: 5,
      online_devices: 2,
      total_users: 3,
      total_groups: 2,
    })
    vi.spyOn(commStatsService, 'getSystemStats').mockResolvedValue({
      total_count: 10,
      total_size: 1024,
      total_duration: 5000,
    })
    vi.spyOn(commStatsService, 'getSystemTrend').mockResolvedValue([])
    const overviewSpy = vi
      .spyOn(systemService, 'getOverview')
      .mockRejectedValueOnce(new Error('temporary failure'))
      .mockResolvedValueOnce({
        hostname: 'node-1',
        os: 'linux',
        architecture: 'amd64',
        cpu_cores: 4,
        cpu_usage_percent: 12.5,
        load_average: [0.42],
        goroutines: 32,
        go_version: 'go1.24',
        server_version: 'v2.0.1-alpha16',
        build_time: '2026-12-13T00:00:00Z',
        uptime_seconds: 3600,
        memory: { available: true, total_bytes: 1024, used_bytes: 512, available_bytes: 512, used_percent: 50 },
        disk: { available: true, total_bytes: 2048, used_bytes: 512, free_bytes: 1536, used_percent: 25 },
        process: { alloc_bytes: 1024, heap_alloc_bytes: 1024, heap_inuse_bytes: 2048, sys_bytes: 4096, num_gc: 3 },
        sampled_at: '2026-12-13T08:00:00Z',
      })

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <AdminDashboardPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    expect(await screen.findByText('服务器负载暂时无法读取')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: '刷新数据' }))

    await waitFor(() => {
      expect(overviewSpy).toHaveBeenCalledTimes(2)
      expect(screen.queryByText('服务器负载暂时无法读取')).not.toBeInTheDocument()
    })
    expect(await screen.findByText('node-1')).toBeInTheDocument()
  })
})
