import { createContext, useCallback, useContext, useState, useEffect, useRef, type ReactNode } from 'react'
import { apiClient } from '../services'
import { SITE_CONFIG } from '../config/site'

export interface PublicConfig {
  icp: { icp: string }
  systemInfo: {
    name: string
    nameshorthand: string
    logo_url: string
    logo_dark_url?: string
    favicon_url?: string
    language: string
  }
  registration: {
    require_email_verification: boolean
  }
  captcha?: {
    provider: 'system' | 'geetest'
    geetest_captcha_id?: string
  }
  sso_enabled: boolean
  sso_name: string
  monitor_enabled?: boolean
}

const DEFAULT_CONFIG: PublicConfig = {
  icp: { icp: '' },
  systemInfo: {
    name: SITE_CONFIG.NAME,
    nameshorthand: SITE_CONFIG.SHORT_NAME,
    logo_url: '',
    logo_dark_url: '',
    favicon_url: '',
    language: 'zh',
  },
  registration: {
    require_email_verification: true,
  },
  captcha: {
    provider: 'system',
    geetest_captcha_id: '',
  },
  sso_enabled: false,
  sso_name: 'SSO',
  monitor_enabled: false,
}

interface ConfigContextValue {
  config: PublicConfig
  loading: boolean
  refresh: () => Promise<void>
}

const ConfigContext = createContext<ConfigContextValue | null>(null)

// 全局配置缓存（用于跨组件共享）
let globalConfig: PublicConfig | null = null
let pendingRequest: Promise<void> | null = null

export function ConfigProvider({ children }: { children: ReactNode }) {
  const [config, setConfig] = useState<PublicConfig>(() => globalConfig || DEFAULT_CONFIG)
  const [loading, setLoading] = useState(() => !globalConfig)
  const mounted = useRef(true)

  const fetchConfig = useCallback(async () => {
    // 如果已有全局缓存，直接使用
    if (globalConfig) {
      setConfig(globalConfig)
      setLoading(false)
      return
    }

    // 如果已有正在进行的请求，复用它
    if (pendingRequest) {
      return pendingRequest
    }

    pendingRequest = (async () => {
      try {
        const res = await apiClient.get<{ code: number; data?: PublicConfig }>('/api/config/public')
        if (res.code === 200 && res.data) {
          globalConfig = res.data
          if (mounted.current) {
            setConfig(res.data)
          }
        }
      } catch (err) {
        console.error('Failed to fetch public config:', err)
      } finally {
        if (mounted.current) {
          setLoading(false)
        }
        pendingRequest = null
      }
    })()

    return pendingRequest
  }, [])

  const refresh = useCallback(async () => {
    globalConfig = null
    pendingRequest = null
    setLoading(true)
    await fetchConfig()
  }, [fetchConfig])

  useEffect(() => {
    mounted.current = true // StrictMode 重新执行时重置
    fetchConfig()
    return () => {
      mounted.current = false
    }
  }, [fetchConfig])

  // 监听配置更新事件
  useEffect(() => {
    const handleConfigUpdate = () => {
      refresh()
    }
    window.addEventListener('config-updated', handleConfigUpdate)
    return () => {
      window.removeEventListener('config-updated', handleConfigUpdate)
    }
  }, [refresh])

  useEffect(() => {
    if (loading) return
    let favicon = document.querySelector<HTMLLinkElement>('link[rel="icon"]')
    if (!favicon) {
      favicon = document.createElement('link')
      favicon.rel = 'icon'
      document.head.appendChild(favicon)
    }
    favicon.removeAttribute('type')
    favicon.href = config.systemInfo.favicon_url || '/vite.svg'
  }, [config.systemInfo.favicon_url, loading])

  return (
    <ConfigContext.Provider value={{ config, loading, refresh }}>
      {children}
    </ConfigContext.Provider>
  )
}

export function useConfig() {
  const context = useContext(ConfigContext)
  if (!context) {
    throw new Error('useConfig must be used within a ConfigProvider')
  }
  return context
}
