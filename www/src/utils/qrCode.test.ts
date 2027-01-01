import { expect, it } from 'vitest'
import { encodeQrCode, qrCodeToSvgPath } from './qrCode'

it('encodes short device bind URLs into a valid QR matrix with finder and timing patterns', () => {
  const matrix = encodeQrCode('draarl://bind?code=123456')
  expect(matrix.version).toBe(2)
  expect(matrix.size).toBe(25)
  // Top-left finder outer border corners
  expect(matrix.modules[0][0]).toBe(true)
  expect(matrix.modules[0][6]).toBe(true)
  expect(matrix.modules[6][0]).toBe(true)
  expect(matrix.modules[6][6]).toBe(true)
  expect(matrix.modules[3][3]).toBe(true)
  expect(matrix.modules[1][1]).toBe(false)
  // Dark module at (4*v + 9, 8)
  expect(matrix.modules[4 * matrix.version + 9][8]).toBe(true)
  // Timing pattern alternation
  for (let i = 8; i < matrix.size - 8; i++) {
    expect(matrix.modules[6][i]).toBe(i % 2 === 0)
    expect(matrix.modules[i][6]).toBe(i % 2 === 0)
  }
  const svg = qrCodeToSvgPath(matrix, 4)
  expect(svg.viewBoxSize).toBe(33)
  expect(svg.path.startsWith('M')).toBe(true)
})

it('encodes 88-byte QR login URLs into version 6 level M', () => {
  const token = 'a'.repeat(64)
  const matrix = encodeQrCode(`draarl://qr-login?token=${token}`)
  expect(matrix.version).toBe(6)
  expect(matrix.size).toBe(41)
  expect(matrix.modules[4 * matrix.version + 9][8]).toBe(true)
})
