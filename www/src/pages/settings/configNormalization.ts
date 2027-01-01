import { createDefaultSiteConfigs } from './types.ts'
import type {
  AccessDiscoveryConfig,
  APRSConfig,
  BackendResponse,
  CaptchaConfig,
  CommSettingsConfig,
  ConfigEntry,
  PublicMonitorAdminResponse,
  PublicMonitorConfig,
  RegistrationConfig,
  SiteConfigs,
  SMTPConfig,
  SystemInfoConfig,
} from './types'

export interface RawSiteConfigResponses {
  icp: BackendResponse<ConfigEntry[]>
  system: BackendResponse<ConfigEntry[]>
  accessDiscovery: BackendResponse<AccessDiscoveryConfig>
  aprs: BackendResponse<APRSConfig>
  commSettings: BackendResponse<CommSettingsConfig>
  registration: BackendResponse<RegistrationConfig>
  captcha?: BackendResponse<Partial<CaptchaConfig>>
  smtp: BackendResponse<SMTPConfig>
  publicMonitor?: BackendResponse<PublicMonitorAdminResponse>
}

export function normalizeCaptchaConfig(raw?: Partial<CaptchaConfig> | null): CaptchaConfig {
  const defaults = createDefaultSiteConfigs().captcha
  if (!raw) return defaults
  return {
    provider: raw.provider === 'geetest' ? 'geetest' : 'system',
    geetest_captcha_id: typeof raw.geetest_captcha_id === 'string' ? raw.geetest_captcha_id.trim() : '',
    geetest_captcha_key: '',
    geetest_key_configured: Boolean(raw.geetest_key_configured),
    clear_geetest_key: false,
    revision: typeof raw.revision === 'number' && Number.isInteger(raw.revision) && raw.revision > 0
      ? raw.revision
      : defaults.revision,
  }
}

export function normalizePublicMonitorConfig(raw?: Partial<PublicMonitorConfig> | null): PublicMonitorConfig {
  const defaults = createDefaultSiteConfigs().publicMonitor
  if (!raw) return defaults
  return {
    enabled: Boolean(raw.enabled),
    allowed_group_ids: Array.isArray(raw.allowed_group_ids)
      ? Array.from(new Set(raw.allowed_group_ids.filter((id): id is number => Number.isInteger(id) && id > 0)))
      : [],
    boards: Array.isArray(raw.boards)
      ? raw.boards.map((board) => ({
          id: typeof board?.id === 'string' ? board.id : '',
          name: typeof board?.name === 'string' ? board.name : '',
          group_ids: Array.isArray(board?.group_ids)
            ? Array.from(new Set(board.group_ids.filter((id): id is number => Number.isInteger(id) && id > 0)))
            : [],
        }))
      : [],
    max_connections: Number.isInteger(raw.max_connections) && (raw.max_connections as number) > 0
      ? (raw.max_connections as number)
      : defaults.max_connections,
    max_connections_per_ip: Number.isInteger(raw.max_connections_per_ip) && (raw.max_connections_per_ip as number) > 0
      ? (raw.max_connections_per_ip as number)
      : defaults.max_connections_per_ip,
    max_groups_per_board: Number.isInteger(raw.max_groups_per_board) && (raw.max_groups_per_board as number) > 0
      ? (raw.max_groups_per_board as number)
      : defaults.max_groups_per_board,
  }
}

function configValue(entries: ConfigEntry[] | undefined, key: string, fallback = ''): string {
  return entries?.find((entry) => entry.key === key)?.value || fallback
}

export function normalizeSiteConfigs(responses: Partial<RawSiteConfigResponses>): SiteConfigs {
  const configs = createDefaultSiteConfigs()
  const systemEntries = responses.system?.code === 200 ? responses.system.data : undefined
  const icpEntries = responses.icp?.code === 200 ? responses.icp.data : undefined

  if (systemEntries?.length) {
    configs.systemInfo = {
      name: configValue(systemEntries, 'system.name'),
      nameshorthand: configValue(systemEntries, 'system.nameshorthand'),
      logo_url: configValue(systemEntries, 'system.logo_url'),
      logo_dark_url: configValue(systemEntries, 'system.logo_dark_url'),
      favicon_url: configValue(systemEntries, 'system.favicon_url'),
      language: configValue(systemEntries, 'system.language', 'zh'),
      icp: configValue(icpEntries, 'web.icp'),
    }
  }

  if (responses.accessDiscovery?.code === 200 && responses.accessDiscovery.data) {
    configs.accessDiscovery = responses.accessDiscovery.data
  }
  if (responses.aprs?.code === 200 && responses.aprs.data) configs.aprs = responses.aprs.data
  if (responses.commSettings?.code === 200 && responses.commSettings.data) {
    configs.commSettings = responses.commSettings.data
  }
  if (responses.registration?.code === 200 && responses.registration.data) {
    configs.registration = responses.registration.data
  }
  if (responses.captcha?.code === 200 && responses.captcha.data) {
    configs.captcha = normalizeCaptchaConfig(responses.captcha.data)
  }
  if (responses.smtp?.code === 200 && responses.smtp.data) configs.smtp = responses.smtp.data
  if (responses.publicMonitor?.code === 200 && responses.publicMonitor.data?.config) {
    configs.publicMonitor = normalizePublicMonitorConfig(responses.publicMonitor.data.config)
  }

  return configs
}

export function serializeSystemInfo(config: SystemInfoConfig) {
  return {
    system: {
      name: config.name,
      nameshorthand: config.nameshorthand,
      logo_url: config.logo_url,
      logo_dark_url: config.logo_dark_url,
      favicon_url: config.favicon_url,
      language: config.language,
    },
    icp: { icp: config.icp },
  }
}
