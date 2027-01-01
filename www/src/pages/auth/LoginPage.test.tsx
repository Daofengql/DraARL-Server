import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { ThemeProvider } from '@mui/material/styles'
import { createBlueprintTheme } from '../../theme/blueprint'
import { LoginPage } from './LoginPage'
import { authService, captchaService, qrLoginService } from '../../services/auth'
import * as appScheme from '../../utils/appScheme'

vi.mock('../../contexts/ConfigContext', () => ({
  useConfig: () => ({
    config: {
      icp: { icp: '' },
      systemInfo: { name: '鳞链互联平台', nameshorthand: 'DRA', logo_url: '', language: 'zh' },
      registration: { require_email_verification: true },
      captcha: { provider: 'system', geetest_captcha_id: '' },
      sso_enabled: false,
      sso_name: 'SSO',
      monitor_enabled: false,
    },
    loading: false,
    refresh: vi.fn(async () => {}),
  }),
}))

vi.mock('../../contexts/ThemeContext', () => ({
  useColorMode: () => ({ mode: 'dark', toggleMode: vi.fn() }),
}))

vi.mock('../../hooks/usePageTitle', () => ({
  usePageTitle: () => {},
}))

function setViewportMatch(isDesktop: boolean) {
  window.matchMedia = vi.fn().mockImplementation((query: string) => ({
    matches: query.includes('min-width') ? isDesktop : !isDesktop,
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }))
}

describe('LoginPage responsive QR & mobile App-scheme auth', () => {
  beforeEach(() => {
    vi.spyOn(qrLoginService, 'create').mockResolvedValue({
      qr_token: 'a'.repeat(64),
      qr_content: 'draarl://qr-login?token=' + 'a'.repeat(64),
      expires_in: 120,
    })
    vi.spyOn(qrLoginService, 'status').mockResolvedValue({
      status: 'pending',
      expires_in: 118,
    })
  })

  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
    delete window.initGeetest4
  })

  it('desktop renders exactly one QR code side-by-side with 2 login tabs', async () => {
    setViewportMatch(true)
    vi.spyOn(captchaService, 'getCaptcha').mockResolvedValue({
      captcha_id: 'sys-1',
      captcha_image: 'data:image/png;base64,AAAA',
      expire: 300,
      provider: 'system',
    })

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <LoginPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    await waitFor(() => {
      expect(screen.getAllByRole('img', { name: '扫码登录二维码' })).toHaveLength(1)
    })

    const tabs = screen.getAllByRole('tab')
    expect(tabs.map((tab) => tab.textContent)).toEqual(['密码登录', '验证码登录'])
    expect(screen.queryByRole('tab', { name: '扫码登录' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '使用 DraARL App 授权登录' })).not.toBeInTheDocument()
  })

  it('desktop completes QR exchange even after confirmed state commits while request is in flight', async () => {
    setViewportMatch(true)
    vi.spyOn(captchaService, 'getCaptcha').mockResolvedValue({
      captcha_id: 'sys-1',
      captcha_image: 'data:image/png;base64,AAAA',
      expire: 300,
      provider: 'system',
    })
    const saveAuthSpy = vi.spyOn(authService, 'saveAuth').mockImplementation(() => {})
    const statusSpy = vi.spyOn(qrLoginService, 'status').mockResolvedValue({
      status: 'confirmed',
      expires_in: 90,
      exchange_ticket: 'ticket-desktop',
    })
    let resolveExchange!: (value: {
      token: string
      user: { id: number; username: string; nickname: string; callsign: string; role: 'user'; status: number; approval_status: number }
    }) => void
    const exchangePromise = new Promise<{
      token: string
      user: { id: number; username: string; nickname: string; callsign: string; role: 'user'; status: number; approval_status: number }
    }>((resolve) => {
      resolveExchange = resolve
    })
    const exchangeSpy = vi.spyOn(qrLoginService, 'exchange').mockReturnValue(exchangePromise)

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <LoginPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    await waitFor(() => {
      expect(screen.getAllByRole('img', { name: '扫码登录二维码' })).toHaveLength(1)
    })

    act(() => {
      window.dispatchEvent(new Event('focus'))
    })

    expect(await screen.findByText('正在验证登录凭证...')).toBeInTheDocument()
    expect(statusSpy).toHaveBeenCalledWith('a'.repeat(64))
    expect(exchangeSpy).toHaveBeenCalledWith('a'.repeat(64), 'ticket-desktop')

    await act(async () => {
      resolveExchange({
        token: 'desktop-jwt',
        user: {
          id: 2,
          username: 'bob',
          nickname: 'Bob',
          callsign: 'BG7YYY',
          role: 'user',
          status: 1,
          approval_status: 1,
        },
      })
      await exchangePromise
    })

    await waitFor(() => {
      expect(saveAuthSpy).toHaveBeenCalledWith('desktop-jwt', expect.objectContaining({ username: 'bob' }))
    })
  })

  it('mobile hides QR code and launches App via URL scheme, completing deferred exchange on return focus', async () => {
    setViewportMatch(false)
    vi.spyOn(captchaService, 'getCaptcha').mockResolvedValue({
      captcha_id: 'sys-1',
      captcha_image: 'data:image/png;base64,AAAA',
      expire: 300,
      provider: 'system',
    })
    const expectedUri = 'draarl://qr-login?token=' + 'a'.repeat(64)
    const createSpy = vi.spyOn(qrLoginService, 'create')
    const launchSpy = vi.spyOn(appScheme, 'launchAppScheme').mockImplementation(() => {})
    const saveAuthSpy = vi.spyOn(authService, 'saveAuth').mockImplementation(() => {})
    const statusSpy = vi.spyOn(qrLoginService, 'status').mockResolvedValue({
      status: 'confirmed',
      expires_in: 90,
      exchange_ticket: 'ticket-1',
    })
    let resolveExchange!: (value: {
      token: string
      user: { id: number; username: string; nickname: string; callsign: string; role: 'user'; status: number; approval_status: number }
    }) => void
    const exchangePromise = new Promise<{
      token: string
      user: { id: number; username: string; nickname: string; callsign: string; role: 'user'; status: number; approval_status: number }
    }>((resolve) => {
      resolveExchange = resolve
    })
    const exchangeSpy = vi.spyOn(qrLoginService, 'exchange').mockReturnValue(exchangePromise)

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <LoginPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    // No QR code and no corner-peel switcher on mobile; session is not created on mount.
    expect(screen.queryByRole('img', { name: '扫码登录二维码' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '切换到扫码登录' })).not.toBeInTheDocument()
    expect(createSpy).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: '使用 DraARL App 授权登录' }))

    await waitFor(() => {
      expect(createSpy).toHaveBeenCalledTimes(1)
      expect(launchSpy).toHaveBeenCalledWith(expectedUri)
    })

    const relaunchLink = await screen.findByRole('link', { name: '重新唤起 App' })
    expect(relaunchLink).toHaveAttribute('href', expectedUri)
    expect(screen.queryByRole('img', { name: '扫码登录二维码' })).not.toBeInTheDocument()

    // Returning from the App fires window focus, committing 'confirmed' while exchange is pending.
    act(() => {
      window.dispatchEvent(new Event('focus'))
    })

    expect(await screen.findByText('正在验证登录凭证...')).toBeInTheDocument()
    expect(statusSpy).toHaveBeenCalledWith('a'.repeat(64))
    expect(exchangeSpy).toHaveBeenCalledWith('a'.repeat(64), 'ticket-1')

    await act(async () => {
      resolveExchange({
        token: 'jwt-token',
        user: {
          id: 1,
          username: 'alice',
          nickname: 'Alice',
          callsign: 'BG7XXX',
          role: 'user',
          status: 1,
          approval_status: 1,
        },
      })
      await exchangePromise
    })

    await waitFor(() => {
      expect(saveAuthSpy).toHaveBeenCalledWith('jwt-token', expect.objectContaining({ username: 'alice' }))
    })
  })

  it('supports GeeTest v4 captcha response in login form', async () => {
    setViewportMatch(true)
    let onReadyCb: (() => void) | undefined
    window.initGeetest4 = vi.fn((_opts, cb) => {
      const widget = {
        showCaptcha: vi.fn(),
        destroy: vi.fn(),
        onReady(fn: () => void) {
          onReadyCb = fn
          return widget
        },
        onSuccess() {
          return widget
        },
        onError() {
          return widget
        },
        getValidate: () => false as const,
      }
      cb(widget)
    })
    vi.spyOn(captchaService, 'getCaptcha').mockResolvedValue({
      captcha_id: 'gt.1.demo',
      captcha_image: '',
      expire: 300,
      provider: 'geetest',
      public_config: { captcha_id: '0123456789abcdef0123456789abcdef' },
    })

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <MemoryRouter>
          <LoginPage />
        </MemoryRouter>
      </ThemeProvider>,
    )

    await waitFor(() => {
      expect(window.initGeetest4).toHaveBeenCalledTimes(1)
    })
    act(() => {
      onReadyCb?.()
    })
    expect(await screen.findByRole('button', { name: '点击完成极验安全验证' })).toBeInTheDocument()
  })
})
