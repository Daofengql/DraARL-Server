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
} from '@mui/material'
import { authService, ssoService, captchaService, emailAuthService, qrLoginService, type QRLoginStatus } from '../../services/auth'
import { encodeQrCode, qrCodeToSvgPath } from '../../utils/qrCode'
import { usePublicConfig } from '../../hooks/usePublicConfig'
import { useSiteLogo } from '../../hooks/useSiteLogo'
import { usePageTitle } from '../../hooks/usePageTitle'
import { PublicPageLayout } from '../../components/layout'
import { AntennaIcon } from '../../components/icons/BlueprintIcons'

export function LoginPage() {
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const { config } = usePublicConfig()
  const [loginMode, setLoginMode] = useState(0) // 0: 密码登录, 1: 验证码登录, 2: 扫码登录

  // 密码登录状态
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')

  // 验证码登录状态
  const [email, setEmail] = useState('')
  const [captchaId, setCaptchaId] = useState('')
  const [captchaCode, setCaptchaCode] = useState('')
  const [captchaImage, setCaptchaImage] = useState('')
  const [emailCode, setEmailCode] = useState('')
  const [sessionId, setSessionId] = useState('')
  const [countdown, setCountdown] = useState(0)

  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [ssoMessage, setSsoMessage] = useState<{ type: 'success' | 'error'; message: string } | null>(null)

  // 扫码登录状态
  const [qrToken, setQrToken] = useState('')
  const [qrContent, setQrContent] = useState('')
  const [qrStatus, setQrStatus] = useState<QRLoginStatus | 'loading' | 'error'>('loading')
  const [qrScannedCallsign, setQrScannedCallsign] = useState('')
  const [qrExpiresIn, setQrExpiresIn] = useState(0)
  const qrExchangingRef = useRef(false)
  const qrSvg = useMemo(() => {
    if (!qrContent) return null
    try {
      return qrCodeToSvgPath(encodeQrCode(qrContent), 4)
    } catch {
      return null
    }
  }, [qrContent])

  // 同步页面标题
  usePageTitle()

  // 自动加载图片验证码
  useEffect(() => {
    getCaptcha()
  }, [])

  // 处理 URL 中的 sso_error 参数
  useEffect(() => {
    const ssoError = searchParams.get('sso_error')

    // 检查是否在弹出窗口中（SSO 回调失败时后端重定向到此）
    const isPopup = window.opener && window.opener !== window

    if (ssoError) {
      if (isPopup) {
        // 在弹出窗口中，通过 postMessage 通知父窗口并关闭自己
        window.opener.postMessage(
          {
            type: 'SSO_LOGIN_ERROR',
            error: ssoError,
          },
          window.location.origin
        )
        setTimeout(() => window.close(), 100)
        return
      }

      // 不在弹出窗口中，正常显示错误
      setError(ssoError)
      // 清除 URL 中的错误参数
      window.history.replaceState({}, '', '/login')
    }
  }, [searchParams])

  // 监听来自 SSO 回调窗口的消息
  useEffect(() => {
    const handleMessage = (event: MessageEvent) => {
      // 安全检查：确保消息来自可信源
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

  // 获取图片验证码
  const getCaptcha = async () => {
    try {
      const res = await captchaService.getCaptcha()
      setCaptchaId(res.captcha_id)
      setCaptchaImage(res.captcha_image)
    } catch {
      // 静默失败
    }
  }

  const startQrLogin = useCallback(async () => {
    qrExchangingRef.current = false
    setQrStatus('loading')
    setQrScannedCallsign('')
    setQrToken('')
    setQrContent('')
    setQrExpiresIn(0)
    setError('')
    try {
      const res = await qrLoginService.create()
      setQrToken(res.qr_token)
      setQrContent(res.qr_content)
      setQrExpiresIn(res.expires_in)
      setQrStatus('pending')
    } catch (err: any) {
      setQrStatus('error')
      setError(getErrorMessage(err, '生成登录二维码失败'))
    }
  }, [])

  useEffect(() => {
    if (loginMode !== 2) return
    void startQrLogin()
  }, [loginMode, startQrLogin])

  useEffect(() => {
    if (loginMode !== 2 || !qrToken) return
    if (qrStatus !== 'pending' && qrStatus !== 'scanned') return

    let cancelled = false
    const timer = window.setInterval(async () => {
      if (cancelled || qrExchangingRef.current) return
      try {
        const res = await qrLoginService.status(qrToken)
        if (cancelled) return
        setQrExpiresIn(res.expires_in)
        if (res.status === 'scanned') {
          setQrStatus('scanned')
          setQrScannedCallsign(res.scanned_callsign || '')
        } else if (res.status === 'confirmed' && res.exchange_ticket) {
          qrExchangingRef.current = true
          setQrStatus('confirmed')
          const auth = await qrLoginService.exchange(qrToken, res.exchange_ticket)
          if (cancelled) return
          authService.saveAuth(auth.token, auth.user)
          setSsoMessage({ type: 'success', message: '扫码登录成功' })
          setTimeout(() => navigate('/dashboard'), 300)
        } else if (res.status === 'expired' || res.status === 'rejected') {
          setQrStatus(res.status)
        }
      } catch (err: any) {
        if (!cancelled && qrExchangingRef.current) {
          qrExchangingRef.current = false
          setQrStatus('error')
          setError(getErrorMessage(err, '扫码登录换取凭证失败，请刷新重试'))
        }
      }
    }, 2000)

    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [loginMode, qrToken, qrStatus, navigate])

  const handleLoginModeChange = (_: React.SyntheticEvent, value: number) => {
    setLoginMode(value)
    setError('')
    setCaptchaCode('')
    if (value !== 2) {
      getCaptcha()
    }
  }

  // 密码登录
  const handlePasswordLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    setError('')
    if (!captchaCode) {
      setError('请输入图片验证码')
      return
    }
    setLoading(true)

    try {
      const response = await authService.login({
        username,
        password,
        captcha_id: captchaId,
        captcha_code: captchaCode,
      })
      authService.saveAuth(response.token, response.user)
      navigate('/dashboard')
    } catch (err: any) {
      setError(getErrorMessage(err, '登录失败，请检查用户名和密码'))
      setCaptchaCode('')
      getCaptcha()
    } finally {
      setLoading(false)
    }
  }

  // 发送邮箱验证码
  const handleSendEmailCode = async () => {
    if (!email) {
      setError('请输入邮箱地址')
      return
    }
    if (!captchaCode) {
      setError('请输入图片验证码')
      return
    }

    setLoading(true)
    setError('')
    try {
      const res = await emailAuthService.sendCode({
        email,
        purpose: 'login',
        captcha_id: captchaId,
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
    } catch (err: any) {
      setError(getErrorMessage(err, '发送验证码失败'))
      setCaptchaCode('')
      getCaptcha()
    } finally {
      setLoading(false)
    }
  }

  // 邮箱验证码登录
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
    } catch (err: any) {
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
      // 打开新窗口进行 SSO 登录
      const width = 600
      const height = 700
      const left = window.screenX + (window.outerWidth - width) / 2
      const top = window.screenY + (window.outerHeight - height) / 2
      window.open(
        res.url,
        'SSO Login',
        `width=${width},height=${height},left=${left},top=${top},toolbar=no,menubar=no,resizable=yes`
      )
      // 注意：不在这里设置 loading = false，等待 postMessage 回调
    } catch (err: any) {
      setError(getErrorMessage(err, '获取SSO登录地址失败'))
      setLoading(false)
    }
  }

  const logoUrl = useSiteLogo()
  const siteName = config.systemInfo.name || 'DraARL'
  const siteShorthand = config.systemInfo.nameshorthand || 'DraARL'

  return (
    <PublicPageLayout>
      <Card sx={{ borderTop: '2px solid', borderTopColor: 'secondary.main' }}>
        <CardContent sx={{ p: { xs: 3, sm: 4 } }}>
          <Box sx={{ textAlign: 'left', mb: 3 }}>
            <Typography variant="caption" color="secondary.main" sx={{ display: 'block', mb: 2 }}>
              {siteShorthand} / 账户接入
            </Typography>
            {logoUrl ? (
              <Box
                component="img"
                src={logoUrl}
                alt={siteName}
                onClick={() => navigate('/')}
                sx={{
                  height: 80,
                  mb: 1.5,
                  objectFit: 'contain',
                  cursor: 'pointer',
                }}
                onError={(e) => {
                  (e.target as HTMLImageElement).style.display = 'none'
                }}
              />
            ) : (
              <AntennaIcon
                sx={{ fontSize: 36, color: 'secondary.main', mb: 1 }}
              />
            )}
            <Typography variant="h2" component="h1" gutterBottom>
              登录控制台
            </Typography>
            <Typography variant="body1" color="text.secondary">
              {siteName}
            </Typography>
          </Box>

          {error && (
            <Alert severity="error" sx={{ mb: 3 }}>
              {error}
            </Alert>
          )}

          {/* 登录方式切换 */}
          <Tabs
            value={loginMode}
            onChange={handleLoginModeChange}
            variant="fullWidth"
            sx={{ mb: 3 }}
          >
            <Tab label="密码登录" />
            <Tab label="验证码登录" />
            <Tab label="扫码登录" />
          </Tabs>

          {/* 密码登录表单 */}
          {loginMode === 0 && (
            <form onSubmit={handlePasswordLogin}>
              <TextField
                fullWidth
                label="用户名/邮箱"
                autoComplete="username"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                margin="normal"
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
                margin="normal"
                required
              />
              <Box sx={{ display: 'flex', flexDirection: { xs: 'column', sm: 'row' }, gap: 1, alignItems: { xs: 'stretch', sm: 'center' }, mt: 2 }}>
                <TextField
                  fullWidth
                  label="图片验证码"
                  value={captchaCode}
                  onChange={(e) => setCaptchaCode(e.target.value)}
                  required
                  sx={{ flex: 1, minWidth: 180 }}
                />
                <Button
                  type="button"
                  variant="outlined"
                  aria-label="刷新图片验证码"
                  onClick={getCaptcha}
                  sx={{ height: 64, width: { xs: '100%', sm: 180 }, maxWidth: 180, p: 0, flexShrink: 0, alignSelf: 'flex-start' }}
                >
                  {captchaImage ? (
                    <Box component="img" src={captchaImage} alt="图片验证码" sx={{ width: '100%', height: '100%', objectFit: 'contain' }} />
                  ) : '刷新图片验证码'}
                </Button>
              </Box>
              <Button
                fullWidth
                type="submit"
                variant="contained"
                size="large"
                sx={{ mt: 3, mb: 2 }}
                disabled={loading}
              >
                {loading ? '登录中...' : '登录'}
              </Button>
            </form>
          )}

          {/* 扫码登录面板 */}
          {loginMode === 2 && (
            <Box sx={{ display: 'flex', flexDirection: 'column', alignItems: 'center', py: 2, gap: 2 }}>
              <Box
                sx={{
                  width: 220,
                  height: 220,
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  border: '1px solid',
                  borderColor: 'divider',
                  borderRadius: 1,
                  bgcolor: '#ffffff',
                  position: 'relative',
                  overflow: 'hidden',
                }}
              >
                {qrStatus === 'loading' && <CircularProgress size={32} />}
                {qrSvg && qrStatus !== 'loading' && (
                  <Box
                    component="svg"
                    viewBox={`0 0 ${qrSvg.viewBoxSize} ${qrSvg.viewBoxSize}`}
                    role="img"
                    aria-label="扫码登录二维码"
                    sx={{
                      width: 204,
                      height: 204,
                      display: 'block',
                      opacity: qrStatus === 'expired' || qrStatus === 'rejected' || qrStatus === 'error' ? 0.18 : 1,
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
                      gap: 1,
                      bgcolor: 'rgba(255,255,255,0.75)',
                    }}
                  >
                    <Typography variant="body2" fontWeight={600} color="text.primary">
                      {qrStatus === 'expired' ? '二维码已过期' : qrStatus === 'rejected' ? '已在手机端取消' : '加载失败'}
                    </Typography>
                    <Button variant="contained" size="small" onClick={() => void startQrLogin()}>
                      刷新二维码
                    </Button>
                  </Box>
                )}
              </Box>
              <Typography variant="body2" color="text.secondary" textAlign="center">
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
                {qrStatus === 'error' && '生成二维码失败，请点击刷新重试'}
              </Typography>
              {(qrStatus === 'pending' || qrStatus === 'scanned') && (
                <Button variant="text" size="small" onClick={() => void startQrLogin()}>
                  刷新二维码
                </Button>
              )}
            </Box>
          )}

          {/* 验证码登录表单 */}
          {loginMode === 1 && (
            <form onSubmit={handleEmailLogin}>
              <TextField
                fullWidth
                label="邮箱地址"
                autoComplete="email"
                type="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                margin="normal"
                required
                autoFocus
              />
              <Box sx={{ display: 'flex', flexDirection: { xs: 'column', sm: 'row' }, gap: 1, alignItems: { xs: 'stretch', sm: 'center' }, mt: 2 }}>
                <TextField
                  fullWidth
                  label="图片验证码"
                  value={captchaCode}
                  onChange={(e) => setCaptchaCode(e.target.value)}
                  required
                  sx={{ flex: 1, minWidth: 180 }}
                />
                <Button
                  type="button"
                  variant="outlined"
                  aria-label="刷新图片验证码"
                  onClick={getCaptcha}
                  sx={{ height: 64, width: { xs: '100%', sm: 180 }, maxWidth: 180, p: 0, flexShrink: 0, alignSelf: 'flex-start' }}
                >
                  {captchaImage ? (
                    <Box component="img" src={captchaImage} alt="图片验证码" sx={{ width: '100%', height: '100%', objectFit: 'contain' }} />
                  ) : '刷新图片验证码'}
                </Button>
              </Box>
              <Box sx={{ display: 'flex', gap: 1, alignItems: 'center', mt: 2 }}>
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
                  sx={{ minWidth: 120 }}
                >
                  {countdown > 0 ? `${countdown}s` : '发送验证码'}
                </Button>
              </Box>
              <Button
                fullWidth
                type="submit"
                variant="contained"
                size="large"
                sx={{ mt: 3, mb: 2 }}
                disabled={loading}
              >
                {loading ? '登录中...' : '登录'}
              </Button>
            </form>
          )}

          {/* 扫码登录面板 */}
          {loginMode === 2 && (
            <Box sx={{ display: 'flex', flexDirection: 'column', alignItems: 'center', py: 2, gap: 2 }}>
              <Box
                sx={{
                  width: 220,
                  height: 220,
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'center',
                  border: '1px solid',
                  borderColor: 'divider',
                  borderRadius: 1,
                  bgcolor: '#ffffff',
                  position: 'relative',
                  overflow: 'hidden',
                }}
              >
                {qrStatus === 'loading' && <CircularProgress size={32} />}
                {qrSvg && qrStatus !== 'loading' && (
                  <Box
                    component="svg"
                    viewBox={`0 0 ${qrSvg.viewBoxSize} ${qrSvg.viewBoxSize}`}
                    role="img"
                    aria-label="扫码登录二维码"
                    sx={{
                      width: 204,
                      height: 204,
                      display: 'block',
                      opacity: qrStatus === 'expired' || qrStatus === 'rejected' || qrStatus === 'error' ? 0.18 : 1,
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
                      gap: 1,
                      bgcolor: 'rgba(255,255,255,0.75)',
                    }}
                  >
                    <Typography variant="body2" fontWeight={600} color="text.primary">
                      {qrStatus === 'expired' ? '二维码已过期' : qrStatus === 'rejected' ? '已在手机端取消' : '加载失败'}
                    </Typography>
                    <Button variant="contained" size="small" onClick={() => void startQrLogin()}>
                      刷新二维码
                    </Button>
                  </Box>
                )}
              </Box>
              <Typography variant="body2" color="text.secondary" textAlign="center">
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
                {qrStatus === 'error' && '生成二维码失败，请点击刷新重试'}
              </Typography>
              {(qrStatus === 'pending' || qrStatus === 'scanned') && (
                <Button variant="text" size="small" onClick={() => void startQrLogin()}>
                  刷新二维码
                </Button>
              )}
            </Box>
          )}

          <Box sx={{ textAlign: 'center', mt: 2, display: 'flex', justifyContent: 'center', gap: 2 }}>
            <Link
              component="button"
              type="button"
              variant="body2"
              onClick={() => navigate('/register')}
            >
              没有账号？立即注册
            </Link>
            <Link
              component="button"
              type="button"
              variant="body2"
              onClick={() => navigate('/forgot-password')}
            >
              忘记密码？
            </Link>
          </Box>

          {config.sso_enabled && (
            <Box sx={{ mt: 3 }}>
              <Divider sx={{ my: 2 }}>或</Divider>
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
            </Box>
          )}
        </CardContent>
      </Card>

      {/* SSO 登录成功提示 */}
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
