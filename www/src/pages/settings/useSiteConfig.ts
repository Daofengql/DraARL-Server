import { useCallback, useEffect, useRef, useState } from 'react'
import {
  getPublicMonitorAdminConfig,
  getSiteConfigs,
  saveAccessDiscovery,
  saveAPRS,
  saveCaptchaConfig,
  saveCommSettings,
  savePublicMonitor,
  saveRegistration,
  saveSMTP,
  saveSystemInfo,
} from './api'
import { createDefaultSiteConfigs } from './types'
import type { PublicMonitorAdminStats, PublicMonitorGroupOption, SiteMessage } from './types'
import { validateAccessDiscovery, validateAPRS, validateCaptchaConfig, validateCommSettings, validatePublicMonitor } from './validation'
import { getErrorMessage } from '../../utils/errorMessage'

export function useSiteConfig() {
  const defaults = createDefaultSiteConfigs()
  const [systemInfo, setSystemInfo] = useState(defaults.systemInfo)
  const [accessDiscovery, setAccessDiscovery] = useState(defaults.accessDiscovery)
  const [aprs, setAPRS] = useState(defaults.aprs)
  const [commSettings, setCommSettings] = useState(defaults.commSettings)
  const [registration, setRegistration] = useState(defaults.registration)
  const [captcha, setCaptcha] = useState(defaults.captcha)
  const [smtp, setSMTP] = useState(defaults.smtp)
  const [publicMonitor, setPublicMonitor] = useState(defaults.publicMonitor)
  const [availableMonitorGroups, setAvailableMonitorGroups] = useState<PublicMonitorGroupOption[]>([])
  const [prunedMonitorGroupIds, setPrunedMonitorGroupIds] = useState<number[]>([])
  const [monitorStats, setMonitorStats] = useState<PublicMonitorAdminStats>({ active_connections: 0, uplink_rejected_total: 0 })
  const [message, setMessage] = useState<SiteMessage | null>(null)
  const [loading, setLoading] = useState(false)
  const messageTimer = useRef<ReturnType<typeof setTimeout> | null>(null)

  const showMessage = useCallback((type: SiteMessage['type'], text: string) => {
    setMessage({ type, text })
    if (messageTimer.current) clearTimeout(messageTimer.current)
    messageTimer.current = setTimeout(() => setMessage(null), 3000)
  }, [])

  useEffect(() => () => {
    if (messageTimer.current) clearTimeout(messageTimer.current)
  }, [])

  const loadConfigs = useCallback(async () => {
    try {
      const [configs, monitorAdmin] = await Promise.all([
        getSiteConfigs(),
        getPublicMonitorAdminConfig(),
      ])
      setSystemInfo(configs.systemInfo)
      setAccessDiscovery(configs.accessDiscovery)
      setAPRS(configs.aprs)
      setCommSettings(configs.commSettings)
      setRegistration(configs.registration)
      setCaptcha(configs.captcha)
      setSMTP(configs.smtp)
      setPublicMonitor(monitorAdmin.config)
      setAvailableMonitorGroups(monitorAdmin.available_groups)
      setPrunedMonitorGroupIds(monitorAdmin.pruned_group_ids ?? [])
      setMonitorStats(monitorAdmin.stats ?? { active_connections: 0, uplink_rejected_total: 0 })
    } catch (error) {
      console.error('Failed to load configs:', error)
      showMessage('error', '加载配置失败')
    }
  }, [showMessage])

  useEffect(() => {
    void loadConfigs()
  }, [loadConfigs])

  const runSave = useCallback(async (
    action: () => Promise<unknown>,
    successText: string,
    errorText: string,
    onSuccess?: () => void,
  ) => {
    setLoading(true)
    try {
      await action()
      showMessage('success', successText)
      onSuccess?.()
    } catch (error) {
      showMessage('error', getErrorMessage(error, errorText))
    } finally {
      setLoading(false)
    }
  }, [showMessage])

  const handleSaveSystemInfo = () => runSave(
    () => saveSystemInfo(systemInfo),
    '系统信息保存成功',
    '保存系统信息失败',
    () => window.dispatchEvent(new CustomEvent('config-updated')),
  )

  const handleSaveAccessDiscovery = async () => {
    const error = validateAccessDiscovery(accessDiscovery)
    if (error) return showMessage('error', error)
    await runSave(async () => {
      const saved = await saveAccessDiscovery(accessDiscovery)
      if (saved) setAccessDiscovery(saved)
    }, '接入点配置保存成功', '保存接入点配置失败')
  }

  const handleSaveAPRS = async () => {
    const error = validateAPRS(aprs)
    if (error) return showMessage('error', error)
    await runSave(() => saveAPRS(aprs), 'APRS配置保存成功', '保存APRS配置失败')
  }

  const handleSaveCommSettings = () => {
    const error = validateCommSettings(commSettings)
    if (error) return showMessage('error', error)
    return runSave(() => saveCommSettings(commSettings), '通信设置保存成功', '保存通信设置失败')
  }
  const handleSaveRegistration = () => runSave(
    () => saveRegistration(registration),
    '注册设置保存成功',
    '保存注册设置失败',
    () => window.dispatchEvent(new CustomEvent('config-updated')),
  )
  const handleSaveCaptcha = async () => {
    const error = validateCaptchaConfig(captcha)
    if (error) return showMessage('error', error)
    await runSave(
      async () => {
        const saved = await saveCaptchaConfig(captcha)
        if (saved) setCaptcha(saved)
      },
      '验证码设置保存成功',
      '保存验证码设置失败',
      () => window.dispatchEvent(new CustomEvent('config-updated')),
    )
  }
  const handleSaveSMTP = () => runSave(() => saveSMTP(smtp), 'SMTP配置保存成功', '保存SMTP配置失败')

  const handleSavePublicMonitor = async () => {
    const error = validatePublicMonitor(publicMonitor)
    if (error) return showMessage('error', error)
    await runSave(
      async () => {
        const saved = await savePublicMonitor(publicMonitor)
        if (saved) {
          setPublicMonitor(saved.config)
          setAvailableMonitorGroups(saved.available_groups)
          setPrunedMonitorGroupIds(saved.pruned_group_ids ?? [])
          if (saved.stats) setMonitorStats(saved.stats)
        }
      },
      '公共大屏配置保存成功',
      '保存公共大屏配置失败',
      () => window.dispatchEvent(new CustomEvent('config-updated')),
    )
  }

  const handleRefreshPublicMonitor = useCallback(async () => {
    try {
      const monitorAdmin = await getPublicMonitorAdminConfig()
      setPublicMonitor(monitorAdmin.config)
      setAvailableMonitorGroups(monitorAdmin.available_groups)
      setPrunedMonitorGroupIds(monitorAdmin.pruned_group_ids ?? [])
      setMonitorStats(monitorAdmin.stats ?? { active_connections: 0, uplink_rejected_total: 0 })
    } catch (error) {
      showMessage('error', getErrorMessage(error, '刷新公共大屏状态失败'))
    }
  }, [showMessage])

  return {
    systemInfo, setSystemInfo,
    accessDiscovery, setAccessDiscovery,
    aprs, setAPRS,
    commSettings, setCommSettings,
    registration, setRegistration,
    captcha, setCaptcha,
    smtp, setSMTP,
    publicMonitor, setPublicMonitor, availableMonitorGroups, prunedMonitorGroupIds, monitorStats,
    message, setMessage, showMessage,
    loading, loadConfigs,
    handleSaveSystemInfo, handleSaveAccessDiscovery, handleSaveAPRS,
    handleSaveCommSettings, handleSaveRegistration, handleSaveCaptcha, handleSaveSMTP,
    handleSavePublicMonitor, handleRefreshPublicMonitor,
  }
}
