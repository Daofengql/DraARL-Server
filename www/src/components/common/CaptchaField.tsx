import { useEffect, useRef, useState } from 'react'
import { Alert, Box, Button, CircularProgress, IconButton, TextField, Typography } from '@mui/material'
import CheckCircleOutline from '@mui/icons-material/CheckCircleOutline'
import Refresh from '@mui/icons-material/Refresh'
import VerifiedUser from '@mui/icons-material/VerifiedUser'
import { captchaService, type CaptchaResponse } from '../../services/auth'
import { getErrorMessage } from '../../utils/errorMessage'

type GeetestValidateResult = {
  lot_number: string
  captcha_output: string
  pass_token: string
  gen_time: string
}

type GeetestInstance = {
  showCaptcha?: () => void
  destroy?: () => void
  onReady: (callback: () => void) => GeetestInstance
  onSuccess: (callback: () => void) => GeetestInstance
  onError: (callback: () => void) => GeetestInstance
  getValidate: () => GeetestValidateResult | false
}

declare global {
  interface Window {
    initGeetest4?: (
      options: {
        captchaId: string
        product: 'bind'
        language: 'zho'
        protocol: 'https://'
        timeout: number
        hideSuccess: boolean
        offlineCb: () => void
        onError: () => void
      },
      callback: (instance: GeetestInstance) => void,
    ) => void
  }
}

const GEETEST_SDK_URL = 'https://static.geetest.com/v4/gt4.js'
const sdkLoadPromises = new Map<string, Promise<void>>()

function loadExternalScript(url: string): Promise<void> {
  let promise = sdkLoadPromises.get(url)
  if (!promise) {
    promise = new Promise<void>((resolve, reject) => {
      const script = document.createElement('script')
      const cleanupFail = () => {
        window.clearTimeout(timer)
        sdkLoadPromises.delete(url)
        script.remove()
        reject(new Error('验证码组件加载失败，请检查网络后重试'))
      }
      const timer = window.setTimeout(cleanupFail, 15000)
      script.src = url
      script.async = true
      script.referrerPolicy = 'strict-origin-when-cross-origin'
      script.onload = () => {
        window.clearTimeout(timer)
        resolve()
      }
      script.onerror = cleanupFail
      document.head.appendChild(script)
    })
    sdkLoadPromises.set(url, promise)
  }
  return promise
}

export interface CaptchaFieldProps {
  captcha: CaptchaResponse | null
  value: string
  onChange: (value: string) => void
  onRefresh: () => void
  disabled?: boolean
  required?: boolean
}

export function CaptchaField({
  captcha,
  value,
  onChange,
  onRefresh,
  disabled = false,
  required = true,
}: CaptchaFieldProps) {
  if (captcha?.provider === 'geetest') {
    return (
      <GeetestCaptchaPanel
        key={captcha.captcha_id}
        captcha={captcha}
        value={value}
        onChange={onChange}
        onRefresh={onRefresh}
        disabled={disabled}
      />
    )
  }

  return (
    <Box
      sx={{
        display: 'flex',
        flexDirection: { xs: 'column', sm: 'row' },
        gap: 1,
        alignItems: { xs: 'stretch', sm: 'center' },
      }}
    >
      <TextField
        fullWidth
        label="图片验证码"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        required={required}
        disabled={disabled}
        autoComplete="off"
        sx={{ flex: 1, minWidth: 160 }}
      />
      <Button
        type="button"
        variant="outlined"
        aria-label="刷新图片验证码"
        onClick={onRefresh}
        disabled={disabled}
        sx={{
          height: 64,
          width: { xs: '100%', sm: 168 },
          maxWidth: { xs: '100%', sm: 168 },
          p: 0,
          flexShrink: 0,
          alignSelf: 'flex-start',
        }}
      >
        {captcha?.captcha_image ? (
          <Box
            component="img"
            src={captcha.captcha_image}
            alt="图片验证码"
            sx={{ width: '100%', height: '100%', objectFit: 'contain' }}
          />
        ) : (
          '刷新图片验证码'
        )}
      </Button>
    </Box>
  )
}

interface GeetestCaptchaPanelProps {
  captcha: CaptchaResponse
  value: string
  onChange: (value: string) => void
  onRefresh: () => void
  disabled: boolean
}

function GeetestCaptchaPanel({
  captcha,
  value,
  onChange,
  onRefresh,
  disabled,
}: GeetestCaptchaPanelProps) {
  const widgetRef = useRef<GeetestInstance | null>(null)
  const onChangeRef = useRef(onChange)
  const [ready, setReady] = useState(false)
  const [verifying, setVerifying] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    onChangeRef.current = onChange
  }, [onChange])

  useEffect(() => {
    let disposed = false
    let expiryTimer: number | undefined
    let readyTimer: number | undefined
    let exchangePromise: Promise<void> | undefined

    const fail = (message: string) => {
      window.clearTimeout(readyTimer)
      if (!disposed) {
        onChangeRef.current('')
        setVerifying(false)
        setReady(false)
        setError(message)
      }
    }

    const exchange = async (token: string) => {
      window.clearTimeout(expiryTimer)
      setVerifying(true)
      setError('')
      onChangeRef.current('')
      try {
        const res = await captchaService.verifyVendor(captcha.captcha_id, token)
        if (disposed) return
        onChangeRef.current(res.captcha_code)
        const expireMs = Math.max((res.expire || 120) * 1000, 1000)
        expiryTimer = window.setTimeout(() => {
          fail('安全验证已过期，请重新验证')
        }, expireMs)
      } catch (err) {
        fail(getErrorMessage(err, '安全验证未通过，请重试'))
      } finally {
        if (!disposed) {
          setVerifying(false)
        }
      }
    }

    const triggerExchange = (token: string) => {
      if (disposed) return
      // GeeTest v4 may emit onSuccess more than once; exchange a one-use challenge once.
      exchangePromise ??= exchange(token)
    }

    const challengeExpireMs = Math.max((captcha.expire || 300) * 1000, 1000)
    expiryTimer = window.setTimeout(() => {
      fail('安全验证已过期，请重新验证')
    }, challengeExpireMs)

    const geetestId = captcha.public_config?.captcha_id?.trim() || ''

    const init = async () => {
      if (!geetestId) {
        fail('极验配置不完整，请联系管理员')
        return
      }
      if (!window.initGeetest4) {
        await loadExternalScript(GEETEST_SDK_URL)
      }
      if (disposed) return
      if (!window.initGeetest4) {
        fail('验证码组件未就绪，请重试')
        return
      }
      const unavailable = () => fail('极验服务暂时不可用，请重试')
      readyTimer = window.setTimeout(unavailable, 15000)
      window.initGeetest4(
        {
          captchaId: geetestId,
          product: 'bind',
          language: 'zho',
          protocol: 'https://',
          timeout: 15000,
          hideSuccess: true,
          offlineCb: unavailable,
          onError: unavailable,
        },
        (widget) => {
          if (disposed) {
            widget.destroy?.()
            return
          }
          widgetRef.current = widget
          widget
            .onReady(() => {
              window.clearTimeout(readyTimer)
              if (!disposed) {
                setReady(true)
              }
            })
            .onSuccess(() => {
              if (disposed) return
              const result = widget.getValidate()
              if (!result) {
                unavailable()
                return
              }
              const { lot_number, captcha_output, pass_token, gen_time } = result
              triggerExchange(JSON.stringify({ lot_number, captcha_output, pass_token, gen_time }))
            })
            .onError(unavailable)
        },
      )
    }

    void init().catch((err) => fail(getErrorMessage(err, '验证码组件加载失败')))

    return () => {
      disposed = true
      window.clearTimeout(expiryTimer)
      window.clearTimeout(readyTimer)
      widgetRef.current?.destroy?.()
      widgetRef.current = null
    }
  }, [captcha.captcha_id, captcha.expire, captcha.public_config?.captcha_id])

  const handleOpen = () => {
    if (error) {
      onRefresh()
      return
    }
    widgetRef.current?.showCaptcha?.()
  }

  return (
    <Box sx={{ display: 'flex', flexDirection: 'column', gap: 1 }}>
      {value ? (
        <Box
          role="status"
          sx={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            px: 1.5,
            minHeight: 44,
            border: '1px solid',
            borderColor: 'success.main',
            bgcolor: 'background.paper',
          }}
        >
          <Box sx={{ display: 'flex', alignItems: 'center', gap: 1, color: 'success.main' }}>
            <CheckCircleOutline fontSize="small" />
            <Typography variant="body2" fontWeight={600} color="success.main">
              已完成极验安全验证
            </Typography>
          </Box>
          <IconButton
            size="small"
            aria-label="重新进行安全验证"
            onClick={onRefresh}
            disabled={disabled}
          >
            <Refresh fontSize="small" />
          </IconButton>
        </Box>
      ) : (
        <Button
          type="button"
          variant="outlined"
          color={error ? 'error' : 'secondary'}
          fullWidth
          disabled={disabled || verifying || (!ready && !error)}
          onClick={handleOpen}
          startIcon={
            verifying || (!ready && !error)
              ? <CircularProgress size={16} color="inherit" />
              : error
                ? <Refresh />
                : <VerifiedUser />
          }
          sx={{
            minHeight: 44,
            justifyContent: 'center',
            color: error ? 'error.main' : 'text.primary',
            borderColor: error ? 'error.main' : 'divider',
          }}
        >
          {verifying
            ? '正在核验安全结果...'
            : error
              ? '验证未通过或已过期，点击重试'
              : ready
                ? '点击完成极验安全验证'
                : '正在加载极验组件...'}
        </Button>
      )}
      {error && (
        <Alert severity="error" sx={{ py: 0.25 }}>
          {error}
        </Alert>
      )}
    </Box>
  )
}
