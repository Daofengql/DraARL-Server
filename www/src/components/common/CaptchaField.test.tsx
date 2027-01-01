import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ThemeProvider } from '@mui/material/styles'
import { useState } from 'react'
import { createBlueprintTheme } from '../../theme/blueprint'
import { CaptchaField } from './CaptchaField'
import { captchaService, type CaptchaResponse } from '../../services/auth'

describe('CaptchaField', () => {
  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
    delete window.initGeetest4
  })

  it('renders system image captcha and handles input and refresh', () => {
    const onChange = vi.fn()
    const onRefresh = vi.fn()
    const captcha: CaptchaResponse = {
      captcha_id: 'sys-1',
      captcha_image: 'data:image/png;base64,AAAA',
      expire: 300,
      provider: 'system',
    }

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <CaptchaField captcha={captcha} value="" onChange={onChange} onRefresh={onRefresh} />
      </ThemeProvider>,
    )

    fireEvent.change(screen.getByRole('textbox', { name: /图片验证码/ }), { target: { value: 'Ab12' } })
    expect(onChange).toHaveBeenCalledWith('Ab12')

    fireEvent.click(screen.getByRole('button', { name: '刷新图片验证码' }))
    expect(onRefresh).toHaveBeenCalledTimes(1)
  })

  it('initializes GeeTest v4, deduplicates onSuccess exchange, and shows verified state', async () => {
    let onReadyCb: (() => void) | undefined
    let onSuccessCb: (() => void) | undefined
    const showCaptcha = vi.fn()
    const destroy = vi.fn()

    window.initGeetest4 = vi.fn((_opts, cb) => {
      const widget = {
        showCaptcha,
        destroy,
        onReady(fn: () => void) {
          onReadyCb = fn
          return widget
        },
        onSuccess(fn: () => void) {
          onSuccessCb = fn
          return widget
        },
        onError() {
          return widget
        },
        getValidate: () => ({
          lot_number: '11111111111111111111111111111111',
          captcha_output: 'out',
          pass_token: 'pass',
          gen_time: '1700000000',
        }),
      }
      cb(widget)
    })

    const verifySpy = vi.spyOn(captchaService, 'verifyVendor').mockResolvedValue({
      captcha_id: 'gt.2.nonce',
      captcha_code: 'proof-abc',
      expire: 120,
    })

    const onRefresh = vi.fn()
    const captcha: CaptchaResponse = {
      captcha_id: 'gt.2.nonce',
      captcha_image: '',
      expire: 300,
      provider: 'geetest',
      public_config: { captcha_id: '0123456789abcdef0123456789abcdef' },
    }

    function Harness() {
      const [val, setVal] = useState('')
      return (
        <ThemeProvider theme={createBlueprintTheme('dark')}>
          <CaptchaField captcha={captcha} value={val} onChange={setVal} onRefresh={onRefresh} />
        </ThemeProvider>
      )
    }

    const { unmount } = render(<Harness />)

    act(() => {
      onReadyCb?.()
    })
    const btn = await screen.findByRole('button', { name: '点击完成极验安全验证' })
    fireEvent.click(btn)
    expect(showCaptcha).toHaveBeenCalledTimes(1)

    // Emit onSuccess twice to verify single-exchange deduplication.
    act(() => {
      onSuccessCb?.()
      onSuccessCb?.()
    })

    await waitFor(() => {
      expect(screen.getByText('已完成极验安全验证')).toBeInTheDocument()
    })
    expect(verifySpy).toHaveBeenCalledTimes(1)
    expect(verifySpy).toHaveBeenCalledWith(
      'gt.2.nonce',
      JSON.stringify({
        lot_number: '11111111111111111111111111111111',
        captcha_output: 'out',
        pass_token: 'pass',
        gen_time: '1700000000',
      }),
    )

    unmount()
    expect(destroy).toHaveBeenCalledTimes(1)
  })

  it('shows error state and triggers refresh on retry when verification fails', async () => {
    let onErrorCb: (() => void) | undefined
    window.initGeetest4 = vi.fn((_opts, cb) => {
      const widget = {
        showCaptcha: vi.fn(),
        destroy: vi.fn(),
        onReady() {
          return widget
        },
        onSuccess() {
          return widget
        },
        onError(fn: () => void) {
          onErrorCb = fn
          return widget
        },
        getValidate: () => false as const,
      }
      cb(widget)
    })

    const onRefresh = vi.fn()
    const captcha: CaptchaResponse = {
      captcha_id: 'gt.2.err',
      captcha_image: '',
      expire: 300,
      provider: 'geetest',
      public_config: { captcha_id: '0123456789abcdef0123456789abcdef' },
    }

    render(
      <ThemeProvider theme={createBlueprintTheme('dark')}>
        <CaptchaField captcha={captcha} value="" onChange={vi.fn()} onRefresh={onRefresh} />
      </ThemeProvider>,
    )

    act(() => {
      onErrorCb?.()
    })

    const retryBtn = await screen.findByRole('button', { name: '验证未通过或已过期，点击重试' })
    expect(screen.getByRole('alert')).toHaveTextContent('极验服务暂时不可用')
    fireEvent.click(retryBtn)
    expect(onRefresh).toHaveBeenCalledTimes(1)
  })
})
