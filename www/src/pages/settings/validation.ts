import type { APRSConfig, AccessDiscoveryConfig, CaptchaConfig, CommSettingsConfig, PublicMonitorConfig } from './types'

export function validateCommSettings(config: CommSettingsConfig): string | null {
  if (!Number.isInteger(config.retention_days) || config.retention_days < 1 || config.retention_days > 365) return '数据保留天数必须在 1-365 之间'
  if (!Number.isSafeInteger(config.min_duration_ms) || config.min_duration_ms < 0) return '最小录制阈值必须为非负整数'
  if (!Number.isSafeInteger(config.max_duration_sec) || config.max_duration_sec < 0) return '最大录制时长必须为非负整数'
  if (config.max_duration_sec > 0 && config.min_duration_ms > config.max_duration_sec * 1000) return '最小录制阈值不能超过最大录制时长'
  if (!Number.isInteger(config.batch_upload_sec) || config.batch_upload_sec < 1 || config.batch_upload_sec > 300) return '批量上传间隔必须在 1-300 秒之间'
  return null
}

export function validateAPRS(config: APRSConfig): string | null {
  if (config.longitude < -180 || config.longitude > 180) return '经度必须在 -180 到 180 之间'
  if (config.latitude < -90 || config.latitude > 90) return '纬度必须在 -90 到 90 之间'
  return null
}

export function validateAccessDiscovery(config: AccessDiscoveryConfig): string | null {
  if (!/^[a-z0-9](?:[a-z0-9_-]{0,62}[a-z0-9])?$/.test(config.node_id.trim().toLowerCase())) return '节点 ID 应为 1-64 位字母、数字、横线或下划线，首尾为字母或数字'
  if (!Number.isInteger(config.udp_port) || config.udp_port < 1 || config.udp_port > 65535) return '节点 UDP 端口必须在 1-65535 之间'
  return null
}

const GEETEST_ID_REGEX = /^[a-fA-F0-9]{32}$/

export function validateCaptchaConfig(config: CaptchaConfig): string | null {
  if (config.provider !== 'system' && config.provider !== 'geetest') {
    return '验证码提供方仅支持系统图片或极验 v4'
  }
  const captchaId = config.geetest_captcha_id.trim()
  const captchaKey = config.geetest_captcha_key.trim()
  if (captchaId && !GEETEST_ID_REGEX.test(captchaId)) {
    return '极验 Captcha ID 必须为 32 位十六进制字符'
  }
  if (captchaKey.length > 128) {
    return '极验 Captcha Key 长度不能超过 128 个字符'
  }
  if (config.provider === 'geetest') {
    if (!GEETEST_ID_REGEX.test(captchaId)) {
      return '启用极验 v4 前请填写有效的 32 位 Captcha ID'
    }
    const hasEffectiveKey = (!config.clear_geetest_key && config.geetest_key_configured) || captchaKey.length > 0
    if (!hasEffectiveKey) {
      return '启用极验 v4 前请配置 Captcha Key'
    }
  }
  return null
}

export function validatePublicMonitor(config: PublicMonitorConfig): string | null {
  if (!Number.isInteger(config.max_connections) || config.max_connections < 1 || config.max_connections > 5000) {
    return '全局最大匿名监听连接数必须在 1-5000 之间'
  }
  if (!Number.isInteger(config.max_connections_per_ip) || config.max_connections_per_ip < 1 || config.max_connections_per_ip > 20) {
    return '单 IP 最大匿名监听连接数必须在 1-20 之间'
  }
  if (!Number.isInteger(config.max_groups_per_board) || config.max_groups_per_board < 1 || config.max_groups_per_board > 16) {
    return '单个二次分组频道数上限必须在 1-16 之间'
  }
  if (config.boards.length > 32) {
    return '二次分组数量不能超过 32 个'
  }

  const allowedSet = new Set(config.allowed_group_ids)
  const seenBoardIds = new Set<string>()
  for (let i = 0; i < config.boards.length; i++) {
    const board = config.boards[i]
    const name = board.name.trim()
    if (!name) {
      return `第 ${i + 1} 个二次分组名称不能为空`
    }
    if (Array.from(name).length > 64) {
      return `二次分组「${name}」名称不能超过 64 个字符`
    }
    const id = board.id.trim()
    if (id) {
      if (!/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$/.test(id)) {
        return `二次分组 ID "${id}" 格式无效`
      }
      if (seenBoardIds.has(id)) {
        return `二次分组 ID "${id}" 重复`
      }
      seenBoardIds.add(id)
    }
    if (board.group_ids.length > config.max_groups_per_board) {
      return `二次分组「${name}」已选 ${board.group_ids.length} 个频道，超过上限 ${config.max_groups_per_board}`
    }
    for (const groupId of board.group_ids) {
      if (!allowedSet.has(groupId)) {
        return `二次分组「${name}」包含未在白名单中的群组 #${groupId}`
      }
    }
  }

  if (config.enabled) {
    if (config.allowed_group_ids.length === 0) {
      return '开启公共实时监听大屏前请至少在一个公开群组开启接入'
    }
    if (config.boards.length === 0) {
      return '开启公共实时监听大屏前请至少创建一个监听看板'
    }
    if (!config.boards.some((board) => board.group_ids.length > 0)) {
      return '开启公共实时监听大屏前请至少在其中一个看板接入 1 个公开群组'
    }
  }

  return null
}
