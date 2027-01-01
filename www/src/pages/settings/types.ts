export interface APRSLogEntry {
  timestamp: string
  message: string
}

export interface SystemInfoConfig {
  name: string
  nameshorthand: string
  logo_url: string
  logo_dark_url: string
  favicon_url: string
  language: string
  icp: string
}

export interface APRSConfig {
  aprs_server_host: string
  aprs_server_port: string
  self_address: string
  self_port: string
  callsign: string
  ssid: string
  latitude: number
  longitude: number
  altitude: string
}

export interface AccessDiscoveryConfig {
  node_id: string
  udp_host: string
  udp_port: number
}

export interface CommSettingsConfig {
  enabled: boolean
  retention_days: number
  min_duration_ms: number
  max_duration_sec: number
  batch_upload_sec: number
}

export interface RegistrationConfig {
  require_email_verification: boolean
}

export type CaptchaProvider = 'system' | 'geetest'

export interface CaptchaConfig {
  provider: CaptchaProvider
  geetest_captcha_id: string
  geetest_captcha_key: string
  geetest_key_configured: boolean
  clear_geetest_key: boolean
  revision: number
}

export interface SMTPConfig {
  host: string
  port: number
  use_ssl: boolean
  sender_name: string
  sender_email: string
  password: string
}

export interface PublicMonitorGroupOption {
  id: number
  name: string
}

export interface PublicMonitorGroupBoard {
  id: string
  name: string
  group_ids: number[]
}

export interface PublicMonitorConfig {
  enabled: boolean
  allowed_group_ids: number[]
  boards: PublicMonitorGroupBoard[]
  max_connections: number
  max_connections_per_ip: number
  max_groups_per_board: number
}

export interface PublicMonitorAdminStats {
  active_connections: number
  uplink_rejected_total: number
}

export interface PublicMonitorAdminResponse {
  config: PublicMonitorConfig
  available_groups: PublicMonitorGroupOption[]
  pruned_group_ids?: number[]
  stats?: PublicMonitorAdminStats
}

export interface SiteConfigs {
  systemInfo: SystemInfoConfig
  accessDiscovery: AccessDiscoveryConfig
  aprs: APRSConfig
  commSettings: CommSettingsConfig
  registration: RegistrationConfig
  captcha: CaptchaConfig
  smtp: SMTPConfig
  publicMonitor: PublicMonitorConfig
}

export type SiteMessage = { type: 'success' | 'error'; text: string }

export interface ConfigEntry {
  key: string
  value: string
}

export interface BackendResponse<T> {
  code: number
  data?: T
}

export const DEFAULT_SITE_CONFIGS: SiteConfigs = {
  systemInfo: {
    name: '',
    nameshorthand: '',
    logo_url: '',
    logo_dark_url: '',
    favicon_url: '',
    language: 'zh',
    icp: '',
  },
  accessDiscovery: {
    node_id: 'center',
    udp_host: '',
    udp_port: 60050,
  },
  aprs: {
    aprs_server_host: '',
    aprs_server_port: '',
    self_address: '',
    self_port: '',
    callsign: '',
    ssid: '',
    latitude: 0,
    longitude: 0,
    altitude: '',
  },
  commSettings: {
    enabled: false,
    retention_days: 30,
    min_duration_ms: 500,
    max_duration_sec: 300,
    batch_upload_sec: 10,
  },
  registration: { require_email_verification: true },
  captcha: {
    provider: 'system',
    geetest_captcha_id: '',
    geetest_captcha_key: '',
    geetest_key_configured: false,
    clear_geetest_key: false,
    revision: 1,
  },
  smtp: {
    host: 'smtp.qq.com',
    port: 465,
    use_ssl: true,
    sender_name: '',
    sender_email: '',
    password: '',
  },
  publicMonitor: {
    enabled: false,
    allowed_group_ids: [],
    boards: [],
    max_connections: 100,
    max_connections_per_ip: 3,
    max_groups_per_board: 12,
  },
}

export function createDefaultSiteConfigs(): SiteConfigs {
  return structuredClone(DEFAULT_SITE_CONFIGS)
}
