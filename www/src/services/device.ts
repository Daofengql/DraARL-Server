import { apiClient } from './api'
import type {
  Device,
  DeviceQTH,
  ListResponse,
} from '../types'

interface BackendResponse<T> {
  code: number
  message: string
  data?: T
}

// 后端设备响应格式
interface BackendDevice {
  id: number
  name: string
  callsign: string
  ssid: number
  dev_model: number
  group_id: number
  is_online: boolean
  status: number
  priority?: number
  disable_send?: boolean
  disable_recv?: boolean
  disable_self_switch?: boolean
  qth?: string
  last_online_ip?: string
  last_online_ip_location?: string
  note?: string
  password?: string
  online_time?: string
  owner_id?: number
  owner_name?: string
  owner_callsign?: string
  create_time?: string
  update_time?: string
}

// 标准化设备数据
const normalizeDevice = (d: BackendDevice): Device => ({
  id: d.id,
  name: d.name,
  callsign: d.callsign,
  ssid: d.ssid,
  dev_model: d.dev_model,
  model: d.dev_model, // 前端兼容
  group_id: d.group_id,
  is_online: d.is_online,
  online: d.is_online, // 前端兼容
  status: d.status,
  priority: d.priority,
  disable_send: d.disable_send,
  disable_recv: d.disable_recv,
  disable_self_switch: d.disable_self_switch,
  qth: d.qth,
  last_online_ip: d.last_online_ip,
  last_online_ip_location: d.last_online_ip_location,
  note: d.note,
  owner_id: d.owner_id,
  owner_name: d.owner_name,
  owner_callsign: d.owner_callsign,
  online_time: d.online_time,
  last_heartbeat: d.online_time,
  create_time: d.create_time,
  created_at: d.create_time, // 前端兼容
  update_time: d.update_time,
  updated_at: d.update_time, // 前端兼容
})

export const deviceService = {
  // 获取设备列表
  async getList(params?: {
    page?: number
    page_size?: number
    keyword?: string
    group_id?: number
    owner_only?: boolean
  }): Promise<ListResponse<Device>> {
    const query = params ? {
      ...params,
      limit: params.page_size,
      page_size: undefined,
    } : undefined
    const res = await apiClient.get<BackendResponse<{ items: BackendDevice[]; total: number }>>('/api/devices', { params: query })
    const items = (res.data?.items || []).map(normalizeDevice)
    return { items, total: res.data?.total || 0, page: params?.page || 1, page_size: params?.page_size || 10 }
  },

  // 获取设备列表（兼容旧接口）
  async list(): Promise<Device[]> {
    return this.listAll({ ownerOnly: true })
  },

  async listAll(options?: { ownerOnly?: boolean }): Promise<Device[]> {
    const pageSize = 100
    const result: Device[] = []
    let page = 1
    let total = Number.POSITIVE_INFINITY

    while (result.length < total) {
      const current = await this.getList({
        page,
        page_size: pageSize,
        owner_only: options?.ownerOnly,
      })
      result.push(...current.items)
      total = current.total
      if (current.items.length === 0 || current.items.length < pageSize) break
      page += 1
    }
    return result
  },

  async getDefaultGroup(): Promise<number | null> {
    const res = await apiClient.get<BackendResponse<{ group_id: number | null }>>('/api/user/device-default-group')
    return res.data?.group_id ?? null
  },

  async setDefaultGroup(groupId: number | null): Promise<number | null> {
    const res = await apiClient.put<BackendResponse<{ group_id: number | null }>>('/api/user/device-default-group', {
      group_id: groupId,
    })
    return res.data?.group_id ?? null
  },

  // 获取单个设备
  async get(id: number): Promise<Device> {
    const res = await apiClient.get<BackendResponse<BackendDevice>>(`/api/devices/${id}`)
    return normalizeDevice(res.data!)
  },

  // 获取单个设备（兼容旧接口）
  async getById(id: number): Promise<Device> {
    const res = await apiClient.get<BackendResponse<BackendDevice>>('/api/device/get', { params: { id } })
    return normalizeDevice(res.data!)
  },

  // 更新设备
  async update(id: number, data: Partial<Device>): Promise<Device> {
    const backendData: Partial<BackendDevice> = {
      id: data.id,
      name: data.name,
      callsign: data.callsign,
      ssid: data.ssid,
      group_id: data.group_id,
      is_online: data.online ?? data.is_online,
      status: data.status,
      priority: data.priority,
      disable_send: data.disable_send,
      disable_recv: data.disable_recv,
      disable_self_switch: data.disable_self_switch,
      qth: data.qth,
      note: data.note,
      password: data.password,
      online_time: data.last_heartbeat ?? data.online_time,
      create_time: data.created_at ?? data.create_time,
      update_time: data.updated_at ?? data.update_time,
    }
    const res = await apiClient.put<BackendResponse<BackendDevice>>(`/api/devices/${id}`, backendData)
    return normalizeDevice(res.data!)
  },

  // 删除设备
  async delete(id: number): Promise<void> {
    await apiClient.delete<BackendResponse<unknown>>(`/api/devices/${id}`)
  },

  // 获取设备位置列表
  async getQTHs(): Promise<DeviceQTH[]> {
    const res = await apiClient.get<BackendResponse<{ items: DeviceQTH[] }>>('/api/device/qths')
    return res.data?.items || []
  },

  // 获取设备位置（兼容旧接口）
  async getQTH(id: number): Promise<string> {
    const res = await apiClient.get<BackendResponse<string>>('/api/device/qth', { params: { id } })
    return res.data || ''
  },

  // 修改设备群组
  async changeGroup(data: { device_id: number; group_id: number; password?: string }): Promise<void> {
    await apiClient.post<BackendResponse<unknown>>('/api/device/changegroup', data)
  },

  // 切换设备群组
  async switchGroup(
    deviceId: number,
    groupId: number,
    password?: string
  ): Promise<void> {
    await apiClient.post<BackendResponse<unknown>>('/api/device/changegroup', {
      device_id: deviceId,
      group_id: groupId,
      password: password || ''
    })
  },

  // ============================================================
  // 设备配置同步 API（UDP 普通设备）
  // ============================================================

  // 获取设备配置
  async getConfig(deviceId: number): Promise<Record<string, string>> {
    const res = await apiClient.get<BackendResponse<Record<string, string>>>(`/api/devices/${deviceId}/config`)
    return res.data || {}
  },

  async getConfigSnapshot(deviceId: number): Promise<{ configs: Record<string, string>; devModel?: number }> {
    const res = await apiClient.get<BackendResponse<Record<string, string>> & { dev_model?: number }>(`/api/devices/${deviceId}/config`)
    return { configs: res.data || {}, devModel: res.dev_model }
  },

  // 更新设备配置
  async updateConfig(deviceId: number, config: Partial<DeviceConfig>): Promise<Record<string, string>> {
    const res = await apiClient.put<BackendResponse<Record<string, string>>>(`/api/devices/${deviceId}/config`, config)
    return res.data || {}
  },

  // 立即同步配置到设备
  async syncConfig(deviceId: number): Promise<{ message: string }> {
    const res = await apiClient.post<BackendResponse<{ message: string }>>(`/api/devices/${deviceId}/config/sync`)
    return res.data || { message: '同步请求已发送' }
  },
}

// 设备配置类型定义
export interface DeviceConfig {
  rx_freq?: string       // 接收频率 (Hz)
  tx_freq?: string       // 发射频率 (Hz)
  rx_ctcss?: string      // 接收亚音旧字段 (Hz, 0=关闭)
  tx_ctcss?: string      // 发射亚音旧字段 (Hz, 0=关闭)
  rx_tone_mode?: string  // 接收亚音类型 (off/ctcss/cdcss_n/cdcss_i)
  rx_tone_value?: string // 接收亚音值 (88.5/023)
  tx_tone_mode?: string  // 发射亚音类型 (off/ctcss/cdcss_n/cdcss_i)
  tx_tone_value?: string // 发射亚音值 (88.5/023)
  sql_level?: string     // 静噪等级 (0-8)
  power_level?: string   // 功率等级 (1=低, 3=高)
  tx_bandwidth?: string  // 发射带宽 (1=窄带, 2=宽带)
  adc_gain_db?: string                 // ADC 增益 (0-24 dB)
  adc_volume?: string                  // ADC 音量 (0-100)
  dac_volume?: string                  // DAC 音量 (0-100)
  sql_active_high?: string             // SQL 触发极性 (0=低有效, 1=高有效)
  ptt_active_high?: string             // PTT 激活极性 (0=低有效, 1=高有效)
  oled_brightness?: string             // OLED 亮度 (10-100%, 步进 10)
  oled_sleep_s?: string                // OLED 自动息屏秒数 (0-600, 步进 15)
  ble_enabled?: string                 // BLE PTT 开关 (0=关, 1=开)
  ble_key?: string                     // BLE PTT HID 键码
  ptt_toggle_mode?: string             // 点按切换发射 (0=长按, 1=切换)
  vol_down_as_ptt?: string             // 音量下键作 PTT (0=关, 1=开)
  speakerphone?: string                // 外放扬声器 (0=关, 1=开)
  roger_beep?: string                  // PTT 提示音 (0=关, 1=开)
  tts_enabled?: string                 // TTS 语音播报 (0=关, 1=开)
  tot_seconds?: string                 // 发射超时保护 TOT (15-180 秒)
}
