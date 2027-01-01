import { getErrorMessage } from '../../utils/errorMessage'
import { useState, useEffect, useCallback, useMemo, useRef } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import {
  Box,
  Card,
  CardContent,
  TextField,
  Button,
  Typography,
  Alert,
  Link,
  Divider,
  Snackbar,
  Tabs,
  Tab,
  CircularProgress,
  useMediaQuery,
} from '@mui/material'
import { useTheme } from '@mui/material/styles'
import OpenInNew from '@mui/icons-material/OpenInNew'
import {
  authService,
  ssoService,
  captchaService,
  emailAuthService,
  qrLoginService,
  type CaptchaResponse,
  type QRLoginStatus,
} from '../../services/auth'
import { encodeQrCode, qrCodeToSvgPath } from '../../utils/qrCode'
import { launchAppScheme } from '../../utils/appScheme'
import { usePublicConfig } from '../../hooks/usePublicConfig'
import { useSiteLogo } from '../../hooks/useSiteLogo'
import { usePageTitle } from '../../hooks/usePageTitle'
import { PublicPageLayout } from '../../components/layout'
import { AntennaIcon } from '../../components/icons/BlueprintIcons'
import { CaptchaField } from '../../components/common/CaptchaField'

type MobileAuthStatus = 'idle' | 'creating' | QRLoginStatus | 'error'

export function LoginPage() {
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const { config } = usePublicConfig()
  const theme = useTheme()
  const isDesktop = useMediaQuery(theme.breakpoints.up('md'))

  const [loginMode, setLoginMode] = useState(0) // 0: 密码登录, 1: 验证码登录

  // 密码登录状态
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')

  // 验证码登录与共用人机验证状态
  const [email, setEmail] = useState('')
  const [captcha, setCaptcha] = useState<CaptchaResponse | null>(null)
  const [captchaCode, setCaptchaCode] = useState('')
  const [emailCode, setEmailCode] = useState('')
  const [sessionId, setSessionId] = useState('')
  const [countdown, setCountdown] = useState(0)

  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [ssoMessage, setSsoMessage] = useState<{ type: 'success' | 'error'; message: string } | null>(null)

  // 桌面端扫码登录状态
  const [qrToken, setQrToken] = useState('')
  const [qrContent, setQrContent] = useState('')
  const [qrStatus, setQrStatus] = useState<QRLoginStatus | 'loading' | 'error'>('loading')
  const [qrError, setQrError] = useState('')
  const [qrScannedCallsign, setQrScannedCallsign] = useState('')
  const [qrExpiresIn, setQrExpiresIn] = useState(0)
  const qrExchangingRef = useRef(false)
  const qrCreateSeqRef = useRef(0)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  // 移动端 Schema 唤起 App 授权登录状态
  const [mobileAuthToken, setMobileAuthToken] = useState('')
  const [mobileAuthUri, setMobileAuthUri] = useState('')
  const [mobileAuthStatus, setMobileAuthStatus] = useState<MobileAuthStatus>('idle')
  const [mobileAuthExpiresIn, setMobileAuthExpiresIn] = useState(0)
  const [mobileAuthScannedCallsign, setMobileAuthScannedCallsign] = useState('')
  const [mobileAuthError, setMobileAuthError] = useState('')
  const [mobileAuthFallbackHint, setMobileAuthFallbackHint] = useState(false)
  const mobileAuthSeqRef = useRef(0)
  const mobileAuthExchangingRef = useRef(false)
  const mobileFallbackTimerRef = useRef<number | null>(null)

  const qrVisible = isDesktop

  const qrSvg = useMemo(() => {
    if (!qrContent) return null
    try {
      return qrCodeToSvgPath(encodeQrCode(qrContent), 4)
    } catch {
      return null
    }
  }, [qrContent])

  usePageTitle()

  const clearMobileFallbackTimer = useCallback(() => {
    if (mobileFallbackTimerRef.current !== null) {
      window.clearTimeout(mobileFallbackTimerRef.current)
      mobileFallbackTimerRef.current = null
    }
  }, [])

  const getCaptcha = useCallback(async () => {
    setCaptchaCode('')
    try {
      const res = await captchaService.getCaptcha()
      setCaptcha(res)
    } catch {
      // 静默失败
    }
  }, [])

  useEffect(() => {
    void getCaptcha()
  }, [getCaptcha])

  useEffect(() => {
    const ssoError = searchParams.get('sso_error')
    const isPopup = window.opener && window.opener !== window

    if (ssoError) {
      if (isPopup) {
        window.opener.postMessage(
          {
            type: 'SSO_LOGIN_ERROR',
            error: ssoError,
          },
          window.location.origin,
        )
        setTimeout(() => window.close(), 100)
        return
      }

      setError(ssoError)
      window.history.replaceState({}, '', '/login')
    }
  }, [searchParams])

  useEffect(() => {
    const handleMessage = (event: MessageEvent) => {
      if (event.origin !== window.location.origin) return

      const { type, token, user, error: ssoError } = event.data || {}

      if (type === 'SSO_LOGIN_SUCCESS' && token && user) {
        authService.saveAuth(token, user)
        setSsoMessage({ type: 'success', message: 'SSO 登录成功' })
        setTimeout(() => navigate('/dashboard'), 500)
      } else if (type === 'SSO_LOGIN_ERROR' && ssoError) {
        setError(ssoError)
        setLoading(false)
      }
    }

    window.addEventListener('message', handleMessage)
    return () => window.removeEventListener('message', handleMessage)
  }, [navigate])

  const startQrLogin = useCallback(async () => {
    const seq = ++qrCreateSeqRef.current
    qrExchangingRef.current = false
    setQrStatus('loading')
    setQrError('')
    setQrScannedCallsign('')
    setQrToken('')
    setQrContent('')
    setQrExpiresIn(0)
    try {
      const res = await qrLoginService.create()
      if (seq !== qrCreateSeqRef.current) return
      setQrToken(res.qr_token)
      setQrContent(res.qr_content)
      setQrExpiresIn(res.expires_in)
      setQrStatus('pending')
    } catch (err) {
      if (seq !== qrCreateSeqRef.current) return
      setQrStatus('error')
      setQrError(getErrorMessage(err, '生成登录二维码失败'))
    }
  }, [])

  useEffect(() => {
    if (!qrVisible) {
      qrCreateSeqRef.current += 1
      return
    }
    void startQrLogin()
  }, [qrVisible, startQrLogin])

  useEffect(() => {
    if (!qrVisible || !qrToken) return

    const seq = qrCreateSeqRef.current
    let stopped = false
    let inFlight = false
    let timer = 0

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        void pollOnce()
      }
    }
    const onFocus = () => {
      void pollOnce()
    }
    const stopPolling = () => {
      stopped = true
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisibilityChange)
      window.removeEventListener('focus', onFocus)
    }

    const pollOnce = async () => {
      if (stopped || inFlight || qrExchangingRef.current) return
      inFlight = true
      let res
      try {
        res = await qrLoginService.status(qrToken)
      } catch {
        inFlight = false
        return
      }
      inFlight = false
      if (stopped || !mountedRef.current || seq !== qrCreateSeqRef.current) return

      setQrExpiresIn(res.expires_in)
      if (res.status === 'scanned') {
        setQrStatus('scanned')
        setQrScannedCallsign(res.scanned_callsign || '')
      } else if (res.status === 'confirmed' && res.exchange_ticket) {
        stopPolling()
        qrExchangingRef.current = true
        setQrStatus('confirmed')
        try {
          const auth = await qrLoginService.exchange(qrToken, res.exchange_ticket)
          if (!mountedRef.current || seq !== qrCreateSeqRef.current) return
          authService.saveAuth(auth.token, auth.user)
          navigate('/dashboard', { replace: true })
        } catch (err) {
          if (mountedRef.current && seq === qrCreateSeqRef.current) {
            qrExchangingRef.current = false
            setQrStatus('error')
            setQrError(getErrorMessage(err, '扫码登录换取凭证失败，请刷新重试'))
          }
        }
      } else if (res.status === 'expired' || res.status === 'rejected') {
        stopPolling()
        setQrStatus(res.status)
      }
    }

    timer = window.setInterval(() => {
      void pollOnce()
    }, 2000)
    document.addEventListener('visibilitychange', onVisibilityChange)
    window.addEventListener('focus', onFocus)

    return stopPolling
  }, [qrVisible, qrToken, navigate])

  const cancelMobileAppAuth = useCallback(() => {
    mobileAuthSeqRef.current += 1
    mobileAuthExchangingRef.current = false
    clearMobileFallbackTimer()
    setMobileAuthToken('')
    setMobileAuthUri('')
    setMobileAuthStatus('idle')
    setMobileAuthExpiresIn(0)
    setMobileAuthScannedCallsign('')
    setMobileAuthError('')
    setMobileAuthFallbackHint(false)
  }, [clearMobileFallbackTimer])

  useEffect(() => {
    if (!isDesktop) return
    mobileAuthSeqRef.current += 1
    mobileAuthExchangingRef.current = false
    clearMobileFallbackTimer()
  }, [isDesktop, clearMobileFallbackTimer])

  useEffect(() => () => {
    clearMobileFallbackTimer()
  }, [clearMobileFallbackTimer])

  useEffect(() => {
    const handleVisibility = () => {
      if (document.visibilityState === 'hidden') {
        clearMobileFallbackTimer()
      }
    }
    document.addEventListener('visibilitychange', handleVisibility)
    return () => document.removeEventListener('visibilitychange', handleVisibility)
  }, [clearMobileFallbackTimer])

  const startMobileAppAuth = useCallback(async () => {
    const seq = ++mobileAuthSeqRef.current
    mobileAuthExchangingRef.current = false
    clearMobileFallbackTimer()
    setError('')
    setMobileAuthStatus('creating')
    setMobileAuthToken('')
    setMobileAuthUri('')
    setMobileAuthExpiresIn(0)
    setMobileAuthScannedCallsign('')
    setMobileAuthError('')
    setMobileAuthFallbackHint(false)

    try {
      const res = await qrLoginService.create()
      if (seq !== mobileAuthSeqRef.current) return
      setMobileAuthToken(res.qr_token)
      setMobileAuthUri(res.qr_content)
      setMobileAuthExpiresIn(res.expires_in)
      setMobileAuthStatus('pending')

      launchAppScheme(res.qr_content)

      mobileFallbackTimerRef.current = window.setTimeout(() => {
        mobileFallbackTimerRef.current = null
        if (seq === mobileAuthSeqRef.current && document.visibilityState === 'visible') {
          setMobileAuthFallbackHint(true)
        }
      }, 2500)
    } catch (err) {
      if (seq !== mobileAuthSeqRef.current) return
      setMobileAuthStatus('error')
      setMobileAuthError(getErrorMessage(err, '发起 App 授权失败'))
    }
  }, [clearMobileFallbackTimer])

  useEffect(() => {
    if (isDesktop || !mobileAuthToken) return

    const seq = mobileAuthSeqRef.current
    let stopped = false
    let inFlight = false
    let timer = 0

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        void pollOnce()
      }
    }
    const onFocus = () => {
      void pollOnce()
    }
    const stopPolling = () => {
      stopped = true
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', onVisibilityChange)
      window.removeEventListener('focus', onFocus)
    }

    const pollOnce = async () => {
      if (stopped || inFlight || mobileAuthExchangingRef.current) return
      inFlight = true
      let res
      try {
        res = await qrLoginService.status(mobileAuthToken)
      } catch {
        inFlight = false
        return
      }
      inFlight = false
      if (stopped || !mountedRef.current || seq !== mobileAuthSeqRef.current) return

      setMobileAuthExpiresIn(res.expires_in)
      if (res.status === 'scanned') {
        clearMobileFallbackTimer()
        setMobileAuthFallbackHint(false)
        setMobileAuthStatus('scanned')
        setMobileAuthScannedCallsign(res.scanned_callsign || '')
      } else if (res.status === 'confirmed' && res.exchange_ticket) {
        clearMobileFallbackTimer()
        stopPolling()
        mobileAuthExchangingRef.current = true
        setMobileAuthStatus('confirmed')
        try {
          const auth = await qrLoginService.exchange(mobileAuthToken, res.exchange_ticket)
          if (!mountedRef.current || seq !== mobileAuthSeqRef.current) return
          authService.saveAuth(auth.token, auth.user)
          navigate('/dashboard', { replace: true })
        } catch (err) {
          if (mountedRef.current && seq === mobileAuthSeqRef.current) {
            mobileAuthExchangingRef.current = false
            setMobileAuthStatus('error')
            setMobileAuthError(getErrorMessage(err, 'App 授权换取凭证失败，请重试'))
          }
        }
      } else if (res.status === 'expired' || res.status === 'rejected') {
        clearMobileFallbackTimer()
        stopPolling()
        setMobileAuthStatus(res.status)
      }
    }

    timer = window.setInterval(() => {
      void pollOnce()
    }, 2000)
    document.addEventListener('visibilitychange', onVisibilityChange)
    window.addEventListener('focus', onFocus)

    return stopPolling
  }, [isDesktop, mobileAuthToken, navigate, clearMobileFallbackTimer])

  const handleLoginModeChange = (_: React.SyntheticEvent, value: number) => {
    setLoginMode(value)
    setError('')
    void getCaptcha()
  }

  const missingCaptchaMessage = captcha?.provider === 'geetest'
    ? '请先完成安全验证'
    : '请输入图片验证码'

  const handlePasswordLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    setError('')
    if (!captchaCode) {
      setError(missingCaptchaMessage)
      return
    }
    setLoading(true)

    try {
      const response = await authService.login({
        username,
        password,
        captcha_id: captcha?.captcha_id || '',
        captcha_code: captchaCode,
      })
      authService.saveAuth(response.token, response.user)
      navigate('/dashboard')
    } catch (err) {
      setError(getErrorMessage(err, '登录失败，请检查用户名和密码'))
      void getCaptcha()
    } finally {
      setLoading(false)
    }
  }

  const handleSendEmailCode = async () => {
    if (!email) {
      setError('请输入邮箱地址')
      return
    }
    if (!captchaCode) {
      setError(missingCaptchaMessage)
      return
    }

    setLoading(true)
    setError('')
    try {
      const res = await emailAuthService.sendCode({
        email,
        purpose: 'login',
        captcha_id: captcha?.captcha_id || '',
        captcha_code: captchaCode,
      })
      setSessionId(res.session_id)
      setCountdown(60)
      const timer = setInterval(() => {
        setCountdown((prev) => {
          if (prev <= 1) {
            clearInterval(timer)
            return 0
          }
          return prev - 1
        })
      }, 1000)
    } catch (err) {
      setError(getErrorMessage(err, '发送验证码失败'))
      void getCaptcha()
    } finally {
      setLoading(false)
    }
  }

  const handleEmailLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!sessionId) {
      setError('请先获取邮箱验证码')
      return
    }
    if (!emailCode) {
      setError('请输入邮箱验证码')
      return
    }

    setError('')
    setLoading(true)

    try {
      const response = await emailAuthService.emailLogin({
        session_id: sessionId,
        code: emailCode,
      })
      authService.saveAuth(response.token, response.user)
      navigate('/dashboard')
    } catch (err) {
      setError(getErrorMessage(err, '登录失败'))
    } finally {
      setLoading(false)
    }
  }

  const handleSSOLogin = async () => {
    try {
      setLoading(true)
      setError('')
      const res = await ssoService.getLoginURL()
      const width = 600
      const height = 700
      const left = window.screenX + (window.outerWidth - width) / 2
      const top = window.screenY + (window.outerHeight - height) / 2
      window.open(
        res.url,
        'SSO Login',
        `width=${width},height=${height},left=${left},top=${top},toolbar=no,menubar=no,resizable=yes`,
      )
    } catch (err) {
      setError(getErrorMessage(err, '获取SSO登录地址失败'))
      setLoading(false)
    }
  }

  const logoUrl = useSiteLogo()
  const siteName = config.systemInfo.name || 'DraARL'
  const siteShorthand = config.systemInfo.nameshorthand || 'DraARL'

  const qrPanel = (
    <Box
      sx={{
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        justifyContent: 'center',
        px: { xs: 3, md: 5 },
        py: { xs: 3, md: 4.5 },
        gap: 2,
        borderRight: '1px solid',
        borderColor: 'divider',
        bgcolor: 'action.hover',
      }}
    >
      <Typography variant="caption" color="secondary.main" sx={{ letterSpacing: '0.08em' }}>
        {siteShorthand} / 扫码登录
      </Typography>
      <Typography variant="h6" component="h2" fontWeight={600} textAlign="center">
        手机 App 扫码登录
      </Typography>

      <Box
        sx={{
          position: 'relative',
          p: 1.5,
          border: '1px solid',
          borderColor: 'divider',
          bgcolor: 'background.paper',
        }}
      >
        <Box sx={{ position: 'absolute', top: -1, left: -1, width: 12, height: 12, borderTop: '2px solid', borderLeft: '2px solid', borderColor: 'secondary.main', pointerEvents: 'none' }} />
        <Box sx={{ position: 'absolute', top: -1, right: -1, width: 12, height: 12, borderTop: '2px solid', borderRight: '2px solid', borderColor: 'secondary.main', pointerEvents: 'none' }} />
        <Box sx={{ position: 'absolute', bottom: -1, left: -1, width: 12, height: 12, borderBottom: '2px solid', borderLeft: '2px solid', borderColor: 'secondary.main', pointerEvents: 'none' }} />
        <Box sx={{ position: 'absolute', bottom: -1, right: -1, width: 12, height: 12, borderBottom: '2px solid', borderRight: '2px solid', borderColor: 'secondary.main', pointerEvents: 'none' }} />

        <Box
          sx={{
            width: 220,
            height: 220,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            bgcolor: '#ffffff',
            position: 'relative',
            overflow: 'hidden',
          }}
        >
          {qrStatus === 'loading' && <CircularProgress size={32} sx={{ color: '#006b82' }} />}
          {qrSvg && qrStatus !== 'loading' && (
            <Box
              component="svg"
              viewBox={`0 0 ${qrSvg.viewBoxSize} ${qrSvg.viewBoxSize}`}
              role="img"
              aria-label="扫码登录二维码"
              sx={{
                width: 210,
                height: 210,
                display: 'block',
                opacity: qrStatus === 'expired' || qrStatus === 'rejected' || qrStatus === 'error' ? 0.16 : 1,
              }}
            >
              <rect width={qrSvg.viewBoxSize} height={qrSvg.viewBoxSize} fill="#ffffff" />
              <path d={qrSvg.path} fill="#000000" />
            </Box>
          )}
          {(qrStatus === 'expired' || qrStatus === 'rejected' || qrStatus === 'error') && (
            <Box
              sx={{
                position: 'absolute',
                inset: 0,
                display: 'flex',
                flexDirection: 'column',
                alignItems: 'center',
                justifyContent: 'center',
                gap: 1.25,
                bgcolor: 'rgba(255,255,255,0.94)',
                color: '#172c40',
                px: 2,
              }}
            >
              <Typography variant="body2" fontWeight={600} sx={{ color: '#172c40', textAlign: 'center' }}>
                {qrStatus === 'expired' ? '二维码已过期' : qrStatus === 'rejected' ? '已在手机端取消' : '二维码加载失败'}
              </Typography>
              <Button variant="contained" size="small" onClick={() => void startQrLogin()}>
                刷新二维码
              </Button>
            </Box>
          )}
        </Box>
      </Box>

      <Typography
        variant="body2"
        color={qrStatus === 'error' ? 'error' : 'text.secondary'}
        textAlign="center"
        sx={{ minHeight: 36 }}
      >
        {qrStatus === 'pending' && `请使用 DraARL 手机 App「扫一扫」登录（剩余 ${qrExpiresIn}s）`}
        {qrStatus === 'scanned' && (
          qrScannedCallsign
            ? `已由 ${qrScannedCallsign} 扫描，请在手机端确认登录`
            : '已扫描，请在手机端确认登录'
        )}
        {qrStatus === 'confirmed' && '正在验证登录凭证...'}
        {qrStatus === 'expired' && '二维码已过期，请点击刷新重新生成'}
        {qrStatus === 'rejected' && '已取消本次登录，请点击刷新重试'}
        {qrStatus === 'loading' && '正在生成二维码...'}
        {qrStatus === 'error' && (qrError || '生成二维码失败，请点击刷新重试')}
      </Typography>

      {(qrStatus === 'pending' || qrStatus === 'scanned') && (
        <Button variant="text" size="small" onClick={() => void startQrLogin()}>
          刷新二维码
        </Button>
      )}
    </Box>
  )

  return (
    <PublicPageLayout maxWidth="lg">
      <Card
        sx={{
          position: 'relative',
          overflow: 'hidden',
          borderTop: '2px solid',
          borderTopColor: 'secondary.main',
          maxWidth: { xs: 460, md: 980 },
          mx: 'auto',
        }}
      >
        <Box
          sx={{
            display: 'grid',
            gridTemplateColumns: isDesktop ? '400px minmax(0, 1fr)' : '1fr',
            minHeight: isDesktop ? 480 : undefined,
          }}
        >
          {qrVisible && qrPanel}

          <CardContent
            sx={{
              display: 'flex',
              flexDirection: 'column',
              justifyContent: 'center',
              px: { xs: 3, sm: 4, md: 5.5 },
              py: { xs: 3, md: 4 },
            }}
          >
            <Box sx={{ textAlign: 'left', mb: 2 }}>
              <Typography variant="caption" color="secondary.main" sx={{ display: 'block', mb: 1 }}>
                {siteShorthand} / 账户接入
              </Typography>
              <Box sx={{ display: 'flex', alignItems: 'center', gap: 1.75 }}>
                {logoUrl ? (
                  <Box
                    component="img"
                    src={logoUrl}
                    alt={siteName}
                    onClick={() => navigate('/')}
                    sx={{
                      height: 40,
                      maxWidth: 168,
                      objectFit: 'contain',
                      cursor: 'pointer',
                      flexShrink: 0,
                    }}
                    onError={(e) => {
                      (e.target as HTMLImageElement).style.display = 'none'
                    }}
                  />
                ) : (
                  <AntennaIcon sx={{ fontSize: 32, color: 'secondary.main', flexShrink: 0 }} />
                )}
                <Box sx={{ minWidth: 0 }}>
                  <Typography variant="h2" component="h1" sx={{ lineHeight: 1.2 }}>
                    登录控制台
                  </Typography>
                  <Typography variant="body2" color="text.secondary" noWrap>
                    {siteName}
                  </Typography>
                </Box>
              </Box>
            </Box>

            {error && (
              <Alert severity="error" sx={{ mb: 1.5 }}>
                {error}
              </Alert>
            )}

            <Tabs
              value={loginMode}
              onChange={handleLoginModeChange}
              variant="fullWidth"
              sx={{ mb: 1.75 }}
            >
              <Tab label="密码登录" />
              <Tab label="验证码登录" />
            </Tabs>

            {loginMode === 0 && (
              <form onSubmit={handlePasswordLogin}>
                <TextField
                  fullWidth
                  label="用户名/邮箱"
                  autoComplete="username"
                  value={username}
                  onChange={(e) => setUsername(e.target.value)}
                  margin="dense"
                  required
                  autoFocus
                />
                <TextField
                  fullWidth
                  label="密码"
                  type="password"
                  autoComplete="current-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  margin="dense"
                  required
                />
                <Box sx={{ mt: 1.5 }}>
                  <CaptchaField
                    captcha={captcha}
                    value={captchaCode}
                    onChange={setCaptchaCode}
                    onRefresh={() => void getCaptcha()}
                    disabled={loading}
                  />
                </Box>
                <Button
                  fullWidth
                  type="submit"
                  variant="contained"
                  size="large"
                  sx={{ mt: 2, mb: 1 }}
                  disabled={loading}
                >
                  {loading ? '登录中...' : '登录'}
                </Button>
              </form>
            )}

            {loginMode === 1 && (
              <form onSubmit={handleEmailLogin}>
                <TextField
                  fullWidth
                  label="邮箱地址"
                  autoComplete="email"
                  type="email"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  margin="dense"
                  required
                  autoFocus
                />
                <Box sx={{ mt: 1.5 }}>
                  <CaptchaField
                    captcha={captcha}
                    value={captchaCode}
                    onChange={setCaptchaCode}
                    onRefresh={() => void getCaptcha()}
                    disabled={loading}
                  />
                </Box>
                <Box sx={{ display: 'flex', gap: 1, alignItems: 'center', mt: 1.5 }}>
                  <TextField
                    label="邮箱验证码"
                    autoComplete="one-time-code"
                    value={emailCode}
                    onChange={(e) => setEmailCode(e.target.value)}
                    required
                    sx={{ flex: 1 }}
                  />
                  <Button
                    variant="outlined"
                    onClick={handleSendEmailCode}
                    disabled={loading || countdown > 0}
                    sx={{ minWidth: 112 }}
                  >
                    {countdown > 0 ? `${countdown}s` : '发送验证码'}
                  </Button>
                </Box>
                <Button
                  fullWidth
                  type="submit"
                  variant="contained"
                  size="large"
                  sx={{ mt: 2, mb: 1 }}
                  disabled={loading}
                >
                  {loading ? '登录中...' : '登录'}
                </Button>
              </form>
            )}

            <Box sx={{ textAlign: 'center', mt: 1.25, display: 'flex', justifyContent: 'center', gap: 2 }}>
              <Link component="button" type="button" variant="body2" onClick={() => navigate('/register')}>
                没有账号？立即注册
              </Link>
              <Link component="button" type="button" variant="body2" onClick={() => navigate('/forgot-password')}>
                忘记密码？
              </Link>
            </Box>

            {(!isDesktop || config.sso_enabled) && (
              <Box sx={{ mt: 2, display: 'flex', flexDirection: 'column', gap: 1.25 }}>
                <Divider sx={{ my: 0.25 }}>或</Divider>

                {!isDesktop && (
                  <>
                    <Button
                      fullWidth
                      variant="outlined"
                      size="large"
                      startIcon={mobileAuthStatus === 'creating' ? <CircularProgress size={16} color="inherit" /> : <OpenInNew />}
                      onClick={() => void startMobileAppAuth()}
                      disabled={loading || mobileAuthStatus === 'creating'}
                      sx={{ color: 'text.primary', borderColor: 'secondary.main' }}
                    >
                      使用 DraARL App 授权登录
                    </Button>

                    {mobileAuthStatus !== 'idle' && (
                      <Box
                        sx={{
                          p: 1.75,
                          border: '1px solid',
                          borderColor:
                            mobileAuthStatus === 'error' || mobileAuthStatus === 'rejected'
                              ? 'error.main'
                              : mobileAuthStatus === 'confirmed'
                                ? 'success.main'
                                : 'secondary.main',
                          bgcolor: 'action.hover',
                          display: 'flex',
                          flexDirection: 'column',
                          gap: 1,
                        }}
                      >
                        <Typography variant="body2" color="text.primary">
                          {mobileAuthStatus === 'creating' && '正在创建授权请求...'}
                          {mobileAuthStatus === 'pending' && `已尝试唤起 DraARL App，请在 App 内点击「确认登录」后返回（剩余 ${mobileAuthExpiresIn}s）`}
                          {mobileAuthStatus === 'scanned' && (
                            mobileAuthScannedCallsign
                              ? `已由 ${mobileAuthScannedCallsign} 打开授权请求，请在 App 内点击「确认登录」`
                              : '已打开授权请求，请在 App 内点击「确认登录」'
                          )}
                          {mobileAuthStatus === 'confirmed' && '正在验证登录凭证...'}
                          {mobileAuthStatus === 'rejected' && '已在 App 端取消本次授权'}
                          {mobileAuthStatus === 'expired' && '授权请求已过期，请重新发起'}
                          {mobileAuthStatus === 'error' && (mobileAuthError || '发起 App 授权失败')}
                        </Typography>

                        {mobileAuthFallbackHint && mobileAuthStatus === 'pending' && (
                          <Typography variant="caption" color="text.secondary">
                            若未能自动跳转，请点击下方「重新唤起 App」；请确认已安装最新版 DraARL App，如在微信内打开请切换至系统浏览器。
                          </Typography>
                        )}

                        <Box sx={{ display: 'flex', flexWrap: 'wrap', gap: 1 }}>
                          {(mobileAuthStatus === 'pending' || mobileAuthStatus === 'scanned') && mobileAuthUri && (
                            <Button
                              component="a"
                              href={mobileAuthUri}
                              size="small"
                              variant="outlined"
                            >
                              重新唤起 App
                            </Button>
                          )}
                          {(mobileAuthStatus === 'expired' || mobileAuthStatus === 'rejected' || mobileAuthStatus === 'error') && (
                            <Button
                              size="small"
                              variant="contained"
                              onClick={() => void startMobileAppAuth()}
                            >
                              重新发起授权
                            </Button>
                          )}
                          <Button size="small" variant="text" onClick={cancelMobileAppAuth}>
                            取消
                          </Button>
                        </Box>
                      </Box>
                    )}
                  </>
                )}

                {config.sso_enabled && (
                  <Button
                    fullWidth
                    variant="outlined"
                    size="large"
                    onClick={handleSSOLogin}
                    disabled={loading}
                    sx={{ color: 'text.primary', borderColor: 'secondary.main' }}
                  >
                    使用 {config.sso_name || 'SSO'} 登录
                  </Button>
                )}
              </Box>
            )}
          </CardContent>
        </Box>
      </Card>

      <Snackbar
        open={ssoMessage !== null}
        autoHideDuration={3000}
        onClose={() => setSsoMessage(null)}
        anchorOrigin={{ vertical: 'top', horizontal: 'center' }}
      >
        <Alert severity={ssoMessage?.type} onClose={() => setSsoMessage(null)}>
          {ssoMessage?.message}
        </Alert>
      </Snackbar>
    </PublicPageLayout>
  )
}
