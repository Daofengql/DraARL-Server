import { apiClient } from '../../services/api'
import { logService } from '../../services'
import type { OperatorLog } from '../../types'
import { normalizeCaptchaConfig, normalizePublicMonitorConfig, normalizeSiteConfigs, serializeSystemInfo } from './configNormalization'
import { buildOperatorLogParams } from './operatorLogQuery'
import type { OperatorLogQuery } from './operatorLogQuery'
import type {
  AccessDiscoveryConfig,
  APRSConfig,
  APRSLogEntry,
  BackendResponse,
  CaptchaConfig,
  CommSettingsConfig,
  ConfigEntry,
  PublicMonitorAdminResponse,
  PublicMonitorAdminStats,
  PublicMonitorConfig,
  RegistrationConfig,
  SiteConfigs,
  SMTPConfig,
  SystemInfoConfig,
} from './types'
import type { BrandResourceKind } from './brandResources'

export async function getSiteConfigs(): Promise<SiteConfigs> {
  const [icp, system, accessDiscovery, aprs, commSettings, registration, captcha, smtp] = await Promise.all([
    apiClient.get<BackendResponse<ConfigEntry[]>>('/api/config/category/icp'),
    apiClient.get<BackendResponse<ConfigEntry[]>>('/api/config/category/system'),
    apiClient.get<BackendResponse<AccessDiscoveryConfig>>('/api/config/access-discovery'),
    apiClient.get<BackendResponse<APRSConfig>>('/api/config/aprs'),
    apiClient.get<BackendResponse<CommSettingsConfig>>('/api/config/comm-settings'),
    apiClient.get<BackendResponse<RegistrationConfig>>('/api/config/registration'),
    apiClient.get<BackendResponse<Partial<CaptchaConfig>>>('/api/config/captcha'),
    apiClient.get<BackendResponse<SMTPConfig>>('/api/config/smtp'),
  ])

  return normalizeSiteConfigs({ icp, system, accessDiscovery, aprs, commSettings, registration, captcha, smtp })
}

export async function saveSystemInfo(config: SystemInfoConfig): Promise<void> {
  const payload = serializeSystemInfo(config)
  await apiClient.put('/api/config/system', payload.system)
  await apiClient.put('/api/config/icp', payload.icp)
}

export async function saveAccessDiscovery(config: AccessDiscoveryConfig): Promise<AccessDiscoveryConfig | undefined> {
  const response = await apiClient.put<BackendResponse<AccessDiscoveryConfig>>('/api/config/access-discovery', config)
  return response.code === 200 ? response.data : undefined
}

export function saveAPRS(config: APRSConfig) {
  return apiClient.put('/api/config/aprs', config)
}

export function saveCommSettings(config: CommSettingsConfig) {
  return apiClient.put('/api/config/comm-settings', config)
}

export function saveRegistration(config: RegistrationConfig) {
  return apiClient.put('/api/config/registration', config)
}

export async function saveCaptchaConfig(config: CaptchaConfig): Promise<CaptchaConfig | undefined> {
  const response = await apiClient.put<BackendResponse<Partial<CaptchaConfig>>>('/api/config/captcha', {
    provider: config.provider,
    geetest_captcha_id: config.geetest_captcha_id.trim(),
    geetest_captcha_key: config.geetest_captcha_key.trim(),
    clear_geetest_key: config.clear_geetest_key,
  })
  return response.code === 200 && response.data ? normalizeCaptchaConfig(response.data) : undefined
}

export function saveSMTP(config: SMTPConfig) {
  return apiClient.put('/api/config/smtp', config)
}

function normalizePublicMonitorStats(raw?: Partial<PublicMonitorAdminStats>): PublicMonitorAdminStats {
  return {
    active_connections:
      typeof raw?.active_connections === 'number' && Number.isFinite(raw.active_connections) && raw.active_connections >= 0
        ? raw.active_connections
        : 0,
    uplink_rejected_total:
      typeof raw?.uplink_rejected_total === 'number' && Number.isFinite(raw.uplink_rejected_total) && raw.uplink_rejected_total >= 0
        ? raw.uplink_rejected_total
        : 0,
  }
}

export async function getPublicMonitorAdminConfig(): Promise<PublicMonitorAdminResponse> {
  const response = await apiClient.get<BackendResponse<PublicMonitorAdminResponse>>('/api/config/public-monitor')
  return {
    config: normalizePublicMonitorConfig(response.code === 200 ? response.data?.config : undefined),
    available_groups: response.code === 200 && Array.isArray(response.data?.available_groups)
      ? response.data.available_groups
      : [],
    pruned_group_ids: response.code === 200 && Array.isArray(response.data?.pruned_group_ids)
      ? response.data.pruned_group_ids.filter((id): id is number => Number.isInteger(id) && id > 0)
      : [],
    stats: normalizePublicMonitorStats(response.code === 200 ? response.data?.stats : undefined),
  }
}

export async function savePublicMonitor(config: PublicMonitorConfig): Promise<PublicMonitorAdminResponse | undefined> {
  const response = await apiClient.put<BackendResponse<PublicMonitorAdminResponse>>('/api/config/public-monitor', config)
  if (response.code !== 200 || !response.data) return undefined
  return {
    config: normalizePublicMonitorConfig(response.data.config),
    available_groups: Array.isArray(response.data.available_groups) ? response.data.available_groups : [],
    pruned_group_ids: Array.isArray(response.data.pruned_group_ids) ? response.data.pruned_group_ids : [],
    stats: normalizePublicMonitorStats(response.data.stats),
  }
}

export async function getAPRSLogs(): Promise<APRSLogEntry[]> {
  const response = await apiClient.get<BackendResponse<APRSLogEntry[]>>('/api/config/aprs/logs')
  return response.code === 200 && response.data ? response.data : []
}

export async function uploadBrandResource(kind: BrandResourceKind, file: File, theme: 'light' | 'dark' = 'light'): Promise<boolean> {
  const formData = new FormData()
  formData.append('file', file)
  const query = kind === 'logo' ? `?theme=${theme}` : ''
  const response = await apiClient.post<BackendResponse<{ file_url: string }>>(`/api/upload/${kind}${query}`, formData, {
    headers: { 'Content-Type': 'multipart/form-data' },
  })
  return response.code === 200 && Boolean(response.data?.file_url)
}

export function deleteBrandResource(kind: BrandResourceKind, theme: 'light' | 'dark' = 'light') {
  const query = kind === 'logo' ? `?theme=${theme}` : ''
  return apiClient.delete(`/api/config/${kind}${query}`)
}

export async function getOperatorLogs(query: OperatorLogQuery): Promise<{ items: OperatorLog[]; total: number }> {
  const data = await logService.getList(buildOperatorLogParams(query))
  const items = data.items || data
  const normalizedItems = Array.isArray(items) ? items : []
  return {
    items: normalizedItems,
    total: data.total || normalizedItems.length,
  }
}
