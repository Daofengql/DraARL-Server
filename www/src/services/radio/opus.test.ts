import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { MultiChannelAudioMixer } from './opus'

const { decoded, readiness } = vi.hoisted(() => ({
  decoded: vi.fn(), readiness: { current: Promise.resolve() },
}))
vi.mock('opus-decoder', () => ({ OpusDecoder: class {
  ready = readiness.current
  decodeFrame(data: Uint8Array) { decoded(data); return { channelData: [new Float32Array(1920)] } }
  free() {}
} }))

const sources: { start: ReturnType<typeof vi.fn>; stop: ReturnType<typeof vi.fn>; disconnect: ReturnType<typeof vi.fn> }[] = []
class AudioContextMock {
  currentTime = 1
  state = 'running'
  destination = {}
  createGain = () => ({ gain: { value: 1 }, connect() {}, disconnect() {} })
  createDynamicsCompressor = () => ({ connect() {}, disconnect() {} })
  createBuffer = (_channels: number, samples: number, sampleRate: number) => ({
    duration: samples / sampleRate, copyToChannel() {},
  })
  createBufferSource = () => {
    const source = { buffer: null, onended: null, connect() {}, start: vi.fn(), stop: vi.fn(), disconnect: vi.fn() }
    sources.push(source)
    return source
  }
  close = vi.fn()
}
let mixer: MultiChannelAudioMixer
beforeEach(() => {
  vi.stubGlobal('AudioContext', AudioContextMock)
  decoded.mockClear()
  readiness.current = Promise.resolve()
  sources.length = 0
  mixer = new MultiChannelAudioMixer()
})
afterEach(() => { mixer.destroy(); vi.unstubAllGlobals() })
const play = (value = 1) => mixer.play('source', 1001, new Uint8Array([0x80, value]))
const context = () => (mixer as unknown as { audioContext: AudioContextMock }).audioContext

it('absorbs a 140ms delivery pause and counts/rebuffers an actual underrun', async () => {
  await play()
  expect(sources[0].start).toHaveBeenCalledWith(1.16)
  context().currentTime = 1.26
  await play()
  expect(sources[1].start.mock.calls[0][0]).toBeCloseTo(1.28)
  expect(mixer.getPlaybackStats().late).toBe(0)
  context().currentTime = 1.41
  await play()
  expect(sources[2].start.mock.calls[0][0]).toBeCloseTo(1.57)
  expect(mixer.getPlaybackStats().late).toBe(1)
})

it('replaces stale scheduled playback with the newest packet after a burst', async () => {
  for (let value = 0; value < 7; value++) await play(value)
  expect(sources[0].stop).toHaveBeenCalledTimes(1)
  expect(sources.at(-1)!.start.mock.calls[0][0]).toBeLessThan(1.6)
  expect(decoded.mock.calls.at(-1)![0][1]).toBe(6)
  expect(mixer.getPlaybackStats().droppedBacklog).toBeGreaterThan(0)
})

it('bounds packets waiting for decoder initialization and keeps the newest five', async () => {
  let ready!: () => void
  readiness.current = new Promise<void>(resolve => { ready = resolve })
  await mixer.init()
  const pending = Array.from({ length: 12 }, (_, value) => play(value))
  await Promise.resolve()
  ready()
  await Promise.all(pending)
  expect(decoded.mock.calls.map(call => call[0][1])).toEqual([0, 7, 8, 9, 10, 11])
  expect(mixer.getPlaybackStats().droppedBacklog).toBeGreaterThanOrEqual(6)
})

it('does not play buffered packets after the stream is removed', async () => {
  class PendingDecoder {
    ready = readiness.current
    free = vi.fn(() => { throw new Error('must not call free before ready settles') })
    decodeFrame() { return { channelData: [new Float32Array(1920)] } }
  }
  let ready!: () => void
  readiness.current = new Promise<void>(resolve => { ready = resolve })
  // Also verify removeChannel before decoder readiness completes without throwing
  const mixerWithPending = new MultiChannelAudioMixer({ enableChannelAnalysers: true })
  const pendingStream = (mixerWithPending as unknown as {
    streams: Map<string, { groupId: number; decoder: PendingDecoder; decoderReady: Promise<void>; decoderInitialized: boolean; stopped: boolean; sources: Set<unknown>; pending: unknown[] }>
  }).streams
  const d = new PendingDecoder()
  pendingStream.set('pending-s', {
    groupId: 999,
    decoder: d,
    decoderReady: readiness.current,
    decoderInitialized: false,
    stopped: false,
    sources: new Set(),
    pending: [],
  })
  expect(() => mixerWithPending.removeChannel(999)).not.toThrow()
  expect(d.free).not.toHaveBeenCalled()

  readiness.current = new Promise<void>(resolve => { ready = resolve })
  const pending = play()
  await Promise.resolve()
  mixer.resetStream('source')
  ready()
  await pending
  expect(sources).toHaveLength(0)
})

it('wires optional per-channel AnalyserNode and reports spectrum and RMS levels cleanly', async () => {
  const analysers: Array<{
    fftSize: number
    frequencyBinCount: number
    smoothingTimeConstant: number
    minDecibels: number
    maxDecibels: number
    connect: ReturnType<typeof vi.fn>
    disconnect: ReturnType<typeof vi.fn>
    getByteFrequencyData: (arr: Uint8Array) => void
    getByteTimeDomainData: (arr: Uint8Array) => void
  }> = []

  class AnalyserAudioContextMock extends AudioContextMock {
    createAnalyser = () => {
      const analyser = {
        fftSize: 128,
        frequencyBinCount: 64,
        smoothingTimeConstant: 0.8,
        minDecibels: -100,
        maxDecibels: -30,
        connect: vi.fn(),
        disconnect: vi.fn(),
        getByteFrequencyData: (arr: Uint8Array) => {
          for (let i = 0; i < arr.length; i++) {
            arr[i] = i < 16 ? 255 : 128
          }
        },
        getByteTimeDomainData: (arr: Uint8Array) => {
          for (let i = 0; i < arr.length; i++) {
            arr[i] = i % 2 === 0 ? 192 : 64
          }
        },
      }
      analysers.push(analyser)
      return analyser
    }
  }

  vi.stubGlobal('AudioContext', AnalyserAudioContextMock)
  const monitorMixer = new MultiChannelAudioMixer({ enableChannelAnalysers: true })
  try {
    expect(monitorMixer.getAudioContextState()).toBe('uninitialized')
    expect(monitorMixer.getChannelLevel(999)).toBe(0)
    expect(monitorMixer.getChannelSpectrum(999, 8)).toEqual(new Array(8).fill(0))

    await monitorMixer.play('999:BG7XXX-7', 999, new Uint8Array([0x80, 0x01]))
    expect(monitorMixer.getAudioContextState()).toBe('running')
    expect(analysers).toHaveLength(1)
    expect(analysers[0].connect).toHaveBeenCalledTimes(1)

    // Pre-fader metering stays responsive even when the channel volume is muted to 0
    monitorMixer.setChannelVolume(999, 0)
    expect(monitorMixer.getChannelVolume(999)).toBe(0)
    expect(monitorMixer.getChannelLevel(999)).toBeGreaterThan(0.5)

    const out = new Array<number>(8).fill(0)
    const spectrum = monitorMixer.getChannelSpectrum(999, 8, out)
    expect(spectrum).toBe(out)
    expect(spectrum[0]).toBeCloseTo(1, 3)
    expect(spectrum[7]).toBeCloseTo(128 / 255, 2)

    monitorMixer.removeChannel(999)
    expect(analysers[0].disconnect).toHaveBeenCalledTimes(1)
    expect(monitorMixer.getChannelLevel(999)).toBe(0)
  } finally {
    monitorMixer.destroy()
  }
})

it('computes logarithmic speech-band spectrum from decoded PCM before AudioContext unlock', async () => {
  const monitorMixer = new MultiChannelAudioMixer({ enableChannelAnalysers: true, analyserFftSize: 256 })
  try {
    expect(monitorMixer.getAudioContextState()).toBe('uninitialized')

    // Synthesize 960 samples @16kHz combining 500Hz + 1800Hz speech formants
    const samples = new Float32Array(960)
    for (let i = 0; i < samples.length; i++) {
      samples[i] = 0.35 * Math.sin((2 * Math.PI * 500 * i) / 16000) + 0.25 * Math.sin((2 * Math.PI * 1800 * i) / 16000)
    }
    monitorMixer.updatePcmSpectrum(999, samples)

    expect(monitorMixer.getAudioContextState()).toBe('uninitialized')
    const spectrum = monitorMixer.getChannelSpectrum(999, 28)
    expect(spectrum).toHaveLength(28)
    const peak = Math.max(...spectrum)
    const floor = Math.min(...spectrum)
    expect(peak).toBeGreaterThan(0.5)
    expect(floor).toBeLessThan(peak)
    expect(monitorMixer.getChannelLevel(999)).toBeGreaterThan(0.5)

    monitorMixer.removeChannel(999)
    expect(monitorMixer.getChannelSpectrum(999, 28)).toEqual(new Array(28).fill(0))
  } finally {
    monitorMixer.destroy()
  }
})

it('does not hang init() if browser suspends AudioContext and keeps resume() pending', async () => {
  const listeners = new Map<string, Set<() => void>>()
  class SuspendedAudioContextMock extends AudioContextMock {
    state = 'suspended'
    addEventListener = (type: string, fn: () => void) => {
      if (!listeners.has(type)) listeners.set(type, new Set())
      listeners.get(type)!.add(fn)
    }
    removeEventListener = (type: string, fn: () => void) => {
      listeners.get(type)?.delete(fn)
    }
    resume = vi.fn(() => new Promise<void>(() => {}))
  }

  vi.stubGlobal('AudioContext', SuspendedAudioContextMock)
  const states: string[] = []
  const suspendedMixer = new MultiChannelAudioMixer({ enableChannelAnalysers: true })
  suspendedMixer.setAudioStateChangeHandler((s) => states.push(s))
  try {
    await suspendedMixer.init()
    expect(suspendedMixer.getAudioContextState()).toBe('suspended')
    expect(states).toContain('suspended')
  } finally {
    suspendedMixer.destroy()
  }
})
