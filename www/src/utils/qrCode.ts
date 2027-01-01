// Pure TypeScript ISO/IEC 18004 QR Code encoder (Byte mode, ECC Level M, Versions 1-10).
// Zero external dependencies.

export interface QrCodeMatrix {
  version: number
  size: number
  modules: boolean[][]
}

interface VersionSpec {
  version: number
  ecPerBlock: number
  group1Blocks: number
  group1Data: number
  group2Blocks: number
  group2Data: number
  alignCenters: number[]
  remainderBits: number
}

// ISO/IEC 18004 Table 9 & Table 13 for Error Correction Level M (0b00)
const VERSION_SPECS_M: VersionSpec[] = [
  { version: 1, ecPerBlock: 10, group1Blocks: 1, group1Data: 16, group2Blocks: 0, group2Data: 0, alignCenters: [], remainderBits: 0 },
  { version: 2, ecPerBlock: 16, group1Blocks: 1, group1Data: 28, group2Blocks: 0, group2Data: 0, alignCenters: [6, 18], remainderBits: 7 },
  { version: 3, ecPerBlock: 26, group1Blocks: 1, group1Data: 44, group2Blocks: 0, group2Data: 0, alignCenters: [6, 22], remainderBits: 7 },
  { version: 4, ecPerBlock: 18, group1Blocks: 2, group1Data: 32, group2Blocks: 0, group2Data: 0, alignCenters: [6, 26], remainderBits: 7 },
  { version: 5, ecPerBlock: 24, group1Blocks: 2, group1Data: 43, group2Blocks: 0, group2Data: 0, alignCenters: [6, 30], remainderBits: 7 },
  { version: 6, ecPerBlock: 16, group1Blocks: 4, group1Data: 27, group2Blocks: 0, group2Data: 0, alignCenters: [6, 34], remainderBits: 7 },
  { version: 7, ecPerBlock: 18, group1Blocks: 4, group1Data: 31, group2Blocks: 0, group2Data: 0, alignCenters: [6, 22, 38], remainderBits: 0 },
  { version: 8, ecPerBlock: 22, group1Blocks: 2, group1Data: 38, group2Blocks: 2, group2Data: 39, alignCenters: [6, 24, 42], remainderBits: 0 },
  { version: 9, ecPerBlock: 22, group1Blocks: 3, group1Data: 36, group2Blocks: 2, group2Data: 37, alignCenters: [6, 26, 46], remainderBits: 0 },
  { version: 10, ecPerBlock: 26, group1Blocks: 4, group1Data: 43, group2Blocks: 1, group2Data: 44, alignCenters: [6, 28, 50], remainderBits: 0 },
]

// GF(256) log/exp tables with primitive polynomial x^8 + x^4 + x^3 + x^2 + 1 (0x11D)
const GF_EXP = new Uint8Array(512)
const GF_LOG = new Uint8Array(256)
{
  let x = 1
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x
    GF_LOG[x] = i
    x <<= 1
    if (x & 0x100) x ^= 0x11d
  }
  for (let i = 255; i < 512; i++) {
    GF_EXP[i] = GF_EXP[i - 255]
  }
}

function gfMul(a: number, b: number): number {
  if (a === 0 || b === 0) return 0
  return GF_EXP[GF_LOG[a] + GF_LOG[b]]
}

function polyMul(a: Uint8Array, b: Uint8Array): Uint8Array {
  const res = new Uint8Array(a.length + b.length - 1)
  for (let i = 0; i < a.length; i++) {
    for (let j = 0; j < b.length; j++) {
      res[i + j] ^= gfMul(a[i], b[j])
    }
  }
  return res
}

function rsGeneratorPoly(degree: number): Uint8Array {
  let g: Uint8Array = new Uint8Array([1])
  for (let i = 0; i < degree; i++) {
    g = polyMul(g, new Uint8Array([1, GF_EXP[i]]))
  }
  return g
}

function rsRemainder(data: Uint8Array, ecCount: number): Uint8Array {
  const gen = rsGeneratorPoly(ecCount)
  const rem = new Uint8Array(ecCount)
  for (let i = 0; i < data.length; i++) {
    const factor = data[i] ^ rem[0]
    rem.copyWithin(0, 1)
    rem[ecCount - 1] = 0
    if (factor !== 0) {
      for (let j = 0; j < ecCount; j++) {
        rem[j] ^= gfMul(gen[j + 1], factor)
      }
    }
  }
  return rem
}

function selectSpec(byteLen: number): VersionSpec {
  for (const spec of VERSION_SPECS_M) {
    const totalData = spec.group1Blocks * spec.group1Data + spec.group2Blocks * spec.group2Data
    const maxBytes = Math.floor((totalData * 8 - 4 - 8) / 8)
    if (byteLen <= maxBytes) return spec
  }
  throw new Error(`QR payload too long (${byteLen} bytes) for versions 1-10 level M`)
}

function buildDataCodewords(bytes: Uint8Array, spec: VersionSpec): Uint8Array {
  const totalData = spec.group1Blocks * spec.group1Data + spec.group2Blocks * spec.group2Data
  const bits: number[] = []
  const pushBits = (val: number, len: number) => {
    for (let i = len - 1; i >= 0; i--) {
      bits.push((val >>> i) & 1)
    }
  }

  // Byte mode indicator (0100) + 8-bit length (valid for versions 1-9, and wait: v10 uses 16-bit length!)
  pushBits(0b0100, 4)
  pushBits(bytes.length, spec.version >= 10 ? 16 : 8)
  for (let i = 0; i < bytes.length; i++) {
    pushBits(bytes[i], 8)
  }

  const maxBits = totalData * 8
  const terminatorLen = Math.min(4, maxBits - bits.length)
  for (let i = 0; i < terminatorLen; i++) bits.push(0)
  while (bits.length % 8 !== 0) bits.push(0)

  const out = new Uint8Array(totalData)
  const byteCount = bits.length / 8
  for (let i = 0; i < byteCount; i++) {
    let v = 0
    for (let b = 0; b < 8; b++) v = (v << 1) | bits[i * 8 + b]
    out[i] = v
  }
  const pads = [0xec, 0x11]
  for (let i = byteCount; i < totalData; i++) {
    out[i] = pads[(i - byteCount) & 1]
  }
  return out
}

function interleaveWithEc(data: Uint8Array, spec: VersionSpec): Uint8Array {
  const dataBlocks: Uint8Array[] = []
  const ecBlocks: Uint8Array[] = []
  let offset = 0
  for (let i = 0; i < spec.group1Blocks; i++) {
    const blk = data.slice(offset, offset + spec.group1Data)
    offset += spec.group1Data
    dataBlocks.push(blk)
    ecBlocks.push(rsRemainder(blk, spec.ecPerBlock))
  }
  for (let i = 0; i < spec.group2Blocks; i++) {
    const blk = data.slice(offset, offset + spec.group2Data)
    offset += spec.group2Data
    dataBlocks.push(blk)
    ecBlocks.push(rsRemainder(blk, spec.ecPerBlock))
  }

  const totalData = spec.group1Blocks * spec.group1Data + spec.group2Blocks * spec.group2Data
  const totalBlocks = spec.group1Blocks + spec.group2Blocks
  const maxDataLen = Math.max(spec.group1Data, spec.group2Data)
  const result = new Uint8Array(totalData + totalBlocks * spec.ecPerBlock)
  let pos = 0
  for (let col = 0; col < maxDataLen; col++) {
    for (const blk of dataBlocks) {
      if (col < blk.length) result[pos++] = blk[col]
    }
  }
  for (let col = 0; col < spec.ecPerBlock; col++) {
    for (const blk of ecBlocks) {
      result[pos++] = blk[col]
    }
  }
  return result
}

function computeFormatBits(mask: number): number {
  // Level M = 00
  const data = (0b00 << 3) | (mask & 0b111)
  let rem = data << 10
  for (let i = 14; i >= 10; i--) {
    if (rem & (1 << i)) rem ^= 0x537 << (i - 10)
  }
  return ((data << 10) | rem) ^ 0x5412
}

function computeVersionBits(version: number): number {
  let rem = version << 12
  for (let i = 17; i >= 12; i--) {
    if (rem & (1 << i)) rem ^= 0x1f25 << (i - 12)
  }
  return (version << 12) | rem
}

function createTemplate(spec: VersionSpec): { modules: boolean[][]; isFunc: boolean[][] } {
  const size = 17 + 4 * spec.version
  const modules = Array.from({ length: size }, () => Array<boolean>(size).fill(false))
  const isFunc = Array.from({ length: size }, () => Array<boolean>(size).fill(false))

  const setFunc = (r: number, c: number, dark: boolean) => {
    if (r >= 0 && r < size && c >= 0 && c < size) {
      modules[r][c] = dark
      isFunc[r][c] = true
    }
  }

  const drawFinder = (top: number, left: number) => {
    for (let dy = -1; dy <= 7; dy++) {
      for (let dx = -1; dx <= 7; dx++) {
        const r = top + dy
        const c = left + dx
        if (r < 0 || r >= size || c < 0 || c >= size) continue
        const inOuter = dy >= 0 && dy <= 6 && dx >= 0 && dx <= 6
        const inBorder = inOuter && (dy === 0 || dy === 6 || dx === 0 || dx === 6)
        const inCenter = dy >= 2 && dy <= 4 && dx >= 2 && dx <= 4
        setFunc(r, c, inBorder || inCenter)
      }
    }
  }

  drawFinder(0, 0)
  drawFinder(0, size - 7)
  drawFinder(size - 7, 0)

  // Timing patterns
  for (let i = 8; i < size - 8; i++) {
    setFunc(6, i, i % 2 === 0)
    setFunc(i, 6, i % 2 === 0)
  }

  // Alignment patterns
  const centers = spec.alignCenters
  for (const cy of centers) {
    for (const cx of centers) {
      const overlapsTopLeft = cy === 6 && cx === 6
      const overlapsTopRight = cy === 6 && cx === centers[centers.length - 1]
      const overlapsBottomLeft = cy === centers[centers.length - 1] && cx === 6
      if (overlapsTopLeft || overlapsTopRight || overlapsBottomLeft) continue
      for (let dy = -2; dy <= 2; dy++) {
        for (let dx = -2; dx <= 2; dx++) {
          const dist = Math.max(Math.abs(dy), Math.abs(dx))
          setFunc(cy + dy, cx + dx, dist !== 1)
        }
      }
    }
  }

  // Reserve format info strips
  for (let i = 0; i <= 5; i++) setFunc(8, i, false)
  setFunc(8, 7, false)
  setFunc(8, 8, false)
  setFunc(7, 8, false)
  for (let i = 0; i <= 5; i++) setFunc(i, 8, false)
  for (let i = 0; i < 8; i++) setFunc(8, size - 1 - i, false)
  for (let i = 0; i < 7; i++) setFunc(size - 1 - i, 8, false)
  // Dark module
  setFunc(4 * spec.version + 9, 8, true)

  // Version info (versions >= 7)
  if (spec.version >= 7) {
    const vBits = computeVersionBits(spec.version)
    for (let i = 0; i < 18; i++) {
      const dark = ((vBits >>> i) & 1) === 1
      const a = size - 11 + (i % 3)
      const b = Math.floor(i / 3)
      setFunc(b, a, dark)
      setFunc(a, b, dark)
    }
  }

  return { modules, isFunc }
}

function drawFormatBits(modules: boolean[][], mask: number): void {
  const size = modules.length
  const bits = computeFormatBits(mask)
  // Left vertical + bottom-left vertical
  for (let i = 0; i <= 5; i++) modules[8][i] = ((bits >>> (14 - i)) & 1) === 1
  modules[8][7] = ((bits >>> 8) & 1) === 1
  modules[8][8] = ((bits >>> 7) & 1) === 1
  modules[7][8] = ((bits >>> 6) & 1) === 1
  for (let i = 9; i <= 14; i++) modules[14 - i][8] = ((bits >>> (14 - i)) & 1) === 1

  // Top-right horizontal + bottom-left vertical
  for (let i = 0; i <= 6; i++) modules[size - 1 - i][8] = ((bits >>> (14 - i)) & 1) === 1
  for (let i = 7; i <= 14; i++) modules[8][size - 15 + i] = ((bits >>> (14 - i)) & 1) === 1
}

function maskBit(mask: number, r: number, c: number): boolean {
  switch (mask) {
    case 0: return (r + c) % 2 === 0
    case 1: return r % 2 === 0
    case 2: return c % 3 === 0
    case 3: return (r + c) % 3 === 0
    case 4: return (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0
    case 5: return ((r * c) % 2) + ((r * c) % 3) === 0
    case 6: return (((r * c) % 2) + ((r * c) % 3)) % 2 === 0
    case 7: return (((r + c) % 2) + ((r * c) % 3)) % 2 === 0
    default: return false
  }
}

function scorePenalty(modules: boolean[][]): number {
  const n = modules.length
  let penalty = 0

  // Rule 1: runs of 5+ same color in rows and cols
  for (let i = 0; i < n; i++) {
    let runR = 1
    let runC = 1
    for (let j = 1; j < n; j++) {
      if (modules[i][j] === modules[i][j - 1]) {
        runR++
      } else {
        if (runR >= 5) penalty += 3 + (runR - 5)
        runR = 1
      }
      if (modules[j][i] === modules[j - 1][i]) {
        runC++
      } else {
        if (runC >= 5) penalty += 3 + (runC - 5)
        runC = 1
      }
    }
    if (runR >= 5) penalty += 3 + (runR - 5)
    if (runC >= 5) penalty += 3 + (runC - 5)
  }

  // Rule 2: 2x2 blocks
  for (let r = 0; r < n - 1; r++) {
    for (let c = 0; c < n - 1; c++) {
      const v = modules[r][c]
      if (modules[r][c + 1] === v && modules[r + 1][c] === v && modules[r + 1][c + 1] === v) {
        penalty += 3
      }
    }
  }

  // Rule 3: finder-like pattern 1:1:3:1:1 with 4 light modules on either side
  const matches = (get: (k: number) => boolean, start: number) => {
    const p1 = [true, false, true, true, true, false, true, false, false, false, false]
    const p2 = [false, false, false, false, true, false, true, true, true, false, true]
    let m1 = true
    let m2 = true
    for (let k = 0; k < 11; k++) {
      const v = get(start + k)
      if (v !== p1[k]) m1 = false
      if (v !== p2[k]) m2 = false
      if (!m1 && !m2) return false
    }
    return true
  }
  for (let i = 0; i < n; i++) {
    for (let j = 0; j <= n - 11; j++) {
      if (matches((k) => modules[i][k], j)) penalty += 40
      if (matches((k) => modules[k][i], j)) penalty += 40
    }
  }

  // Rule 4: dark module balance
  let darkCount = 0
  for (let r = 0; r < n; r++) {
    for (let c = 0; c < n; c++) if (modules[r][c]) darkCount++
  }
  const pct = (darkCount * 100) / (n * n)
  const k = Math.floor(Math.abs(pct - 50) / 5)
  penalty += k * 10

  return penalty
}

export function encodeQrCode(text: string): QrCodeMatrix {
  const bytes = new TextEncoder().encode(text)
  const spec = selectSpec(bytes.length)
  // Fix length field check for v10 (16-bit header reduces max capacity by 1 byte)
  const effectiveSpec =
    spec.version === 10 &&
    bytes.length > Math.floor(((spec.group1Blocks * spec.group1Data + spec.group2Blocks * spec.group2Data) * 8 - 4 - 16) / 8)
      ? (() => { throw new Error(`QR payload too long (${bytes.length} bytes) for versions 1-10 level M`) })()
      : spec

  const data = buildDataCodewords(bytes, effectiveSpec)
  const stream = interleaveWithEc(data, effectiveSpec)
  const totalBits = stream.length * 8 + effectiveSpec.remainderBits

  const { modules: base, isFunc } = createTemplate(effectiveSpec)
  const size = base.length

  // Place data bits in zig-zag order
  let bitIdx = 0
  let upward = true
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5
    for (let step = 0; step < size; step++) {
      const r = upward ? size - 1 - step : step
      for (let colOff = 0; colOff < 2; colOff++) {
        const c = right - colOff
        if (isFunc[r][c]) continue
        let dark = false
        if (bitIdx < stream.length * 8) {
          dark = ((stream[bitIdx >>> 3] >>> (7 - (bitIdx & 7))) & 1) === 1
        }
        if (bitIdx < totalBits) bitIdx++
        base[r][c] = dark
      }
    }
    upward = !upward
  }

  let bestPenalty = Number.POSITIVE_INFINITY
  let bestModules = base

  for (let mask = 0; mask < 8; mask++) {
    const candidate = base.map((row) => row.slice())
    for (let r = 0; r < size; r++) {
      for (let c = 0; c < size; c++) {
        if (!isFunc[r][c] && maskBit(mask, r, c)) {
          candidate[r][c] = !candidate[r][c]
        }
      }
    }
    drawFormatBits(candidate, mask)
    const p = scorePenalty(candidate)
    if (p < bestPenalty) {
      bestPenalty = p
      bestModules = candidate
    }
  }

  return {
    version: effectiveSpec.version,
    size,
    modules: bestModules,
  }
}

export function qrCodeToSvgPath(matrix: QrCodeMatrix, quietZone = 4): { viewBoxSize: number; path: string } {
  const { size, modules } = matrix
  const parts: string[] = []
  for (let r = 0; r < size; r++) {
    let c = 0
    while (c < size) {
      if (!modules[r][c]) {
        c++
        continue
      }
      const start = c
      while (c < size && modules[r][c]) c++
      parts.push(`M${start + quietZone},${r + quietZone}h${c - start}v1h-${c - start}z`)
    }
  }
  return {
    viewBoxSize: size + quietZone * 2,
    path: parts.join(''),
  }
}
