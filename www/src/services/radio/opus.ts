import { debugLog } from '../../utils/debugLog.ts'
/**
 * Opus 音频引擎
 * 处理音频采集、编码、解码和播放
 */

import { OpusEncoder, OpusApplication } from '@minceraftmc/opus-encoder'
import { OpusDecoder } from 'opus-decoder'

// Opus 编码器配置
const OPUS_SAMPLE_RATE = 16000 as const
const OPUS_CHANNELS = 1
const OPUS_FRAME_DURATION = 60 // ms（优化：从 20ms 改为 60ms，减少发包频率）
const OPUS_FRAME_SIZE = OPUS_SAMPLE_RATE * OPUS_FRAME_DURATION / 1000 // 960 samples

// 帧合并配置（优化：2 帧合并发送，降低弱网下的丢包影响）
const OPUS_FRAMES_PER_PACKET = 2 // 每个数据包包含的 Opus 帧数
const OPUS_SEND_INTERVAL = OPUS_FRAME_DURATION * OPUS_FRAMES_PER_PACKET // 120ms

// 音频状态
export type AudioState = 'idle' | 'capturing' | 'playing'

// 回调类型
export type AudioDataCallback = (opusData: Uint8Array) => void
export type StateChangeCallback = (state: AudioState) => void

/**
 * 音频采集器
 * 使用 Web Audio API 采集麦克风音频并编码为 Opus
 */
export class AudioCapture {
  private audioContext: AudioContext | null = null
  private mediaStream: MediaStream | null = null
  private initPromise: Promise<void> | null = null
  private startGeneration = 0
  private destroyed = false
  private state: AudioState = 'idle'
  private onDataCallback: AudioDataCallback | null = null
  private onStateChangeCallback: StateChangeCallback | null = null

  // 音频处理缓冲
  private buffer: Float32Array[] = []
  private bufferSize = 0
  private targetBufferSize = OPUS_FRAME_SIZE

  // 【优化】帧合并发送机制
  // 累积 2 个 Opus 帧后合并发送，降低发包频率，改善弱网性能
  private frameAccumulator: Uint8Array[] = [] // 累积的 Opus 帧队列
  private sendIntervalId: ReturnType<typeof setInterval> | null = null
  private readonly SEND_INTERVAL = OPUS_SEND_INTERVAL // 120ms

  // 【关键修复】保存节点引用，以便后续销毁
  // 防止 ScriptProcessorNode 内存泄漏导致重音和卡顿
  private processor: ScriptProcessorNode | null = null
  private source: MediaStreamAudioSourceNode | null = null

  // Opus 编码器
  private opusEncoder: OpusEncoder<typeof OPUS_SAMPLE_RATE> | null = null
  private encoderReady = false

  /**
   * 设置数据回调
   */
  onData(callback: AudioDataCallback) {
    this.onDataCallback = callback
  }

  /**
   * 设置状态变化回调
   */
  onStateChange(callback: StateChangeCallback) {
    this.onStateChangeCallback = callback
  }

  /**
   * 获取当前状态
   */
  getState(): AudioState {
    return this.state
  }

  /**
   * 获取可用的输入设备列表
   */
  static async getInputDevices(): Promise<MediaDeviceInfo[]> {
    const devices = await navigator.mediaDevices.enumerateDevices()
    return devices.filter(device => device.kind === 'audioinput')
  }

  /**
   * 初始化音频采集
   */
  async init(deviceId?: string): Promise<void> {
    if (this.destroyed) {
      throw new Error('AudioCapture has been destroyed')
    }

    try {
      // 请求麦克风权限
      const constraints: MediaStreamConstraints = {
        audio: {
          deviceId: deviceId ? { exact: deviceId } : undefined,
          sampleRate: OPUS_SAMPLE_RATE,
          channelCount: OPUS_CHANNELS,
          echoCancellation: true,
          noiseSuppression: true,
          autoGainControl: true,
        }
      }

      this.mediaStream = await navigator.mediaDevices.getUserMedia(constraints)

      // 创建 AudioContext
      this.audioContext = new AudioContext({
        sampleRate: OPUS_SAMPLE_RATE,
        latencyHint: 'interactive',
      })

      // 初始化 Opus 编码器
      await this.initOpusEncoder()

      debugLog('[AudioCapture] Initialized with Opus 16K encoder')
    } catch (error) {
      console.error('[AudioCapture] Init failed:', error)
      throw error
    }
  }

  /**
   * 初始化 Opus 编码器
   * 使用 @minceraftmc/opus-encoder 生成原始 Opus 帧
   */
  private async initOpusEncoder(): Promise<void> {
    try {
      this.opusEncoder = new OpusEncoder({
        sampleRate: OPUS_SAMPLE_RATE,
        application: OpusApplication.VOIP,
      })

      // 等待 WASM 编译完成
      await this.opusEncoder.ready
      this.encoderReady = true

      debugLog('[AudioCapture] Opus encoder ready (16kHz VOIP mode)')
    } catch (error) {
      console.error('[AudioCapture] Opus encoder init failed:', error)
      throw error
    }
  }

  /**
   * 开始采集
   */
  async start(): Promise<void> {
    if (this.destroyed) {
      throw new Error('AudioCapture has been destroyed')
    }

    const generation = ++this.startGeneration

    if (!this.audioContext || !this.mediaStream) {
      if (!this.initPromise) {
        this.initPromise = this.init().finally(() => {
          this.initPromise = null
        })
      }

      try {
        await this.initPromise
      } catch (error) {
        if (this.destroyed) {
          this.releaseAudioResources()
        }
        throw error
      }
    }

    // PTT may have been released while getUserMedia or the WASM encoder was
    // still initializing. A stale start must never create capture nodes.
    if (generation !== this.startGeneration || this.destroyed) {
      if (this.destroyed) {
        this.releaseAudioResources()
      }
      return
    }

    if (this.state === 'capturing') {
      return
    }

    if (!this.encoderReady || !this.opusEncoder) {
      console.error('[AudioCapture] Opus encoder not ready')
      throw new Error('Opus encoder not ready')
    }

    try {
      // 【修改】将创建的节点赋值给类的私有属性
      // 创建音频源
      this.source = this.audioContext!.createMediaStreamSource(this.mediaStream!)

      // 创建 ScriptProcessor (旧 API，但兼容性好)
      // 实际项目中建议使用 AudioWorklet
      // 【关键修复】：将 4096 改为 1024
      // 1024 样本 @16kHz = 64ms 触发一次，确保数据发送间隔远低于 200ms 超时阈值，消除 UI 闪烁
      this.processor = this.audioContext!.createScriptProcessor(1024, 1, 1)

      this.processor.onaudioprocess = (event) => {
        if (this.state !== 'capturing') return

        const inputData = event.inputBuffer.getChannelData(0)
        this.processAudioData(inputData)
      }

      this.source.connect(this.processor)
      this.processor.connect(this.audioContext!.destination)

      // 【修复爆音方案2】启动发送定时器
      this.startSendTimer()

      this.setState('capturing')
      debugLog('[AudioCapture] Started capturing')

    } catch (error) {
      console.error('[AudioCapture] Start failed:', error)
      throw error
    }
  }

  /**
   * 停止采集
   */
  stop(): void {
    // Cancel start() even when initialization has not reached "capturing" yet.
    this.startGeneration++

    if (this.state !== 'capturing') return

    this.setState('idle')
    this.buffer = []
    this.bufferSize = 0

    // 【修复爆音方案2】停止发送定时器
    this.stopSendTimer()

    // 【关键修复：彻底清理节点】
    // 必须在此处断开并销毁音频处理节点，否则下一次 start() 会产生重复的事件监听，
    // 导致同一段音频被捕获多次，进而引发服务器收到的 Opus 数据翻倍产生重音和卡顿。
    if (this.processor) {
      this.processor.disconnect()
      this.processor.onaudioprocess = null
      this.processor = null
    }

    if (this.source) {
      this.source.disconnect()
      this.source = null
    }

    debugLog('[AudioCapture] Stopped and nodes cleaned up')
  }

  /**
   * 处理音频数据
   */
  private processAudioData(data: Float32Array): void {
    // 将数据添加到缓冲区
    this.buffer.push(new Float32Array(data))
    this.bufferSize += data.length

    // 当缓冲区足够大时，进行编码
    while (this.bufferSize >= this.targetBufferSize) {
      // 合并缓冲区中的数据
      const frame = this.extractFrame()

      // 编码为 Opus
      this.encodeOpus(frame)
    }
  }

  /**
   * 提取一个 Opus 帧的数据
   */
  private extractFrame(): Float32Array {
    const frame = new Float32Array(this.targetBufferSize)
    let offset = 0

    while (offset < this.targetBufferSize && this.buffer.length > 0) {
      const chunk = this.buffer[0]
      const needed = this.targetBufferSize - offset

      if (chunk.length <= needed) {
        frame.set(chunk, offset)
        offset += chunk.length
        this.buffer.shift()
      } else {
        frame.set(chunk.slice(0, needed), offset)
        this.buffer[0] = chunk.slice(needed)
        offset = this.targetBufferSize
      }
    }

    this.bufferSize -= offset
    return frame
  }

  /**
   * 编码为 Opus
   * 使用真正的 Opus 编码器生成原始 Opus 帧
   * 【优化】累积 2 帧后合并发送
   */
  private encodeOpus(pcmData: Float32Array): void {
    if (!this.opusEncoder || !this.encoderReady) {
      console.warn('[AudioCapture] Opus encoder not ready, skipping encode')
      return
    }

    try {
      // 使用 Opus 编码器编码 PCM 数据
      const opusFrame = this.opusEncoder.encodeFrame(pcmData)

      if (opusFrame.length > 0) {
        // 累积帧
        this.frameAccumulator.push(opusFrame)

        // 当累积够 2 帧时，合并发送
        if (this.frameAccumulator.length >= OPUS_FRAMES_PER_PACKET) {
          this.sendMergedFrames()
        }
      }
    } catch (error) {
      console.error('[AudioCapture] Opus encode failed:', error)
    }
  }

  /**
   * 【优化的合并发送累积的 Opus 帧
   * 将 2 个 60ms 帧合并为一个 120ms 的数据包发送
   */
  private sendMergedFrames(): void {
    if (this.frameAccumulator.length === 0 || !this.onDataCallback) {
      return
    }

    // 取出累积的帧（最多取 2 帧）
    const framesToSend = this.frameAccumulator.splice(0, OPUS_FRAMES_PER_PACKET)

    if (framesToSend.length === 0) {
      return
    }

    // 计算合并后的总长度
    // 每帧前面加 2 字节的长度前缀
    const headerSize = 2 * framesToSend.length
    const dataLength = framesToSend.reduce((sum, frame) => sum + frame.length, 0)
    const totalLength = headerSize + dataLength

    // 合并帧数据
    const mergedData = new Uint8Array(totalLength)
    let offset = 0
    for (const frame of framesToSend) {
      // 写入帧长度（大端序，2 字节）
      mergedData[offset] = (frame.length >> 8) & 0xFF
      mergedData[offset + 1] = frame.length & 0xFF
      offset += 2
      // 写入帧数据
      mergedData.set(frame, offset)
      offset += frame.length
    }

    // 发送合并后的数据
    this.onDataCallback(mergedData)
  }

  /**
   * 【优化】启动发送定时器
   * 用于在停止录音时刷新剩余未发送的帧
   */
  private startSendTimer(): void {
    if (this.sendIntervalId !== null) {
      return
    }

    // 定期检查是否有需要刷新的剩余帧
    this.sendIntervalId = setInterval(() => {
      // 如果有累积的帧超过一定时间，强制发送
      if (this.frameAccumulator.length > 0 && this.onDataCallback) {
        this.sendMergedFrames()
      }
    }, this.SEND_INTERVAL)
  }

  /**
   * 【优化】停止发送定时器
   */
  private stopSendTimer(): void {
    if (this.sendIntervalId !== null) {
      clearInterval(this.sendIntervalId)
      this.sendIntervalId = null
    }
    // 停止前发送剩余的帧
    if (this.frameAccumulator.length > 0 && this.onDataCallback) {
      this.sendMergedFrames()
    }
    // 清空累积队列
    this.frameAccumulator = []
  }

  /**
   * 设置状态
   */
  private setState(state: AudioState): void {
    if (this.state !== state) {
      this.state = state
      if (this.onStateChangeCallback) {
        this.onStateChangeCallback(state)
      }
    }
  }

  /**
   * 销毁
   */
  destroy(): void {
    this.destroyed = true
    this.stop()

    this.releaseAudioResources()
  }

  private releaseAudioResources(): void {
    if (this.mediaStream) {
      this.mediaStream.getTracks().forEach(track => track.stop())
      this.mediaStream = null
    }

    if (this.audioContext) {
      this.audioContext.close()
      this.audioContext = null
    }

    if (this.opusEncoder) {
      this.opusEncoder.free()
      this.opusEncoder = null
      this.encoderReady = false
    }
  }
}

/**
 * 音频播放器
 * 解码 Opus 数据并播放
 * 使用预调度机制 (Ahead-of-time Scheduling) 实现无缝拼接播放
 */
export class AudioPlayer {
  private audioContext: AudioContext | null = null
  private state: AudioState = 'idle'
  private onStateChangeCallback: StateChangeCallback | null = null

  // 播放队列
  private audioQueue: AudioBuffer[] = []
  private isPlaying = false
  private nextStartTime = 0

  // --- 抖动缓冲配置 ---
  // 注意：现在每个数据包包含 2 个 60ms Opus 帧（共 120ms），参数已针对合并帧优化
  private maxQueueLength = 8 // 最大队列长度：8 × 120ms ≈ 1 秒，平衡延迟与抗抖动
  private minBufferFrames = 3 // 预缓冲帧数：3 × 120ms = 360ms，公网环境下更稳健
  private isBuffering = true  // 标记当前是否处于"等待缓冲积攒"的状态

  // --- 防抖容忍期配置（修复移动端卡顿导致语音被切断的问题）---
  // 当音频队列空时，不立即判定结束，而是等待一段容忍期
  // 这样可以应对移动端 JS 主线程拥堵导致的"假中断"
  private idleTimeoutId: ReturnType<typeof setTimeout> | null = null
  private readonly IDLE_GRACE_PERIOD = 400 // 容忍时间 400ms，移动端建议 300-500ms

  // 音量控制
  private gainNode: GainNode | null = null
  private volume = 0.8

  // Opus 解码器
  private opusDecoder: OpusDecoder<16000> | null = null
  private decoderReady = false

  /**
   * 设置状态变化回调
   */
  onStateChange(callback: StateChangeCallback) {
    this.onStateChangeCallback = callback
  }

  /**
   * 获取当前状态
   */
  getState(): AudioState {
    return this.state
  }

  /**
   * 初始化
   */
  async init(): Promise<void> {
    if (!this.audioContext) {
      this.audioContext = new AudioContext({
        sampleRate: OPUS_SAMPLE_RATE,
        latencyHint: 'interactive',
      })

      this.gainNode = this.audioContext.createGain()
      this.gainNode.gain.value = this.volume
      this.gainNode.connect(this.audioContext.destination)
    }

    // 恢复 AudioContext（如果被暂停）
    if (this.audioContext.state === 'suspended') {
      await this.audioContext.resume()
    }

    // 初始化 Opus 解码器
    if (!this.decoderReady) {
      try {
        const decoder = new OpusDecoder({
          sampleRate: OPUS_SAMPLE_RATE,
          channels: OPUS_CHANNELS,
        })
        await decoder.ready
        this.opusDecoder = decoder
        this.decoderReady = true
        debugLog('[AudioPlayer] Opus decoder ready (16kHz)')
      } catch (error) {
        console.error('[AudioPlayer] Opus decoder init failed:', error)
        // 解码器初始化失败时，回退到 PCM 模式
      }
    }
  }

  /**
   * 播放 Opus 数据
   * 【优化】支持解析合并帧格式：[Frame1 Length(2B)][Frame1 Data][Frame2 Length(2B)][Frame2 Data]
   */
  async play(opusData: Uint8Array): Promise<void> {
    await this.init()

    // 检查 AudioContext 是否已激活（浏览器自动播放策略）
    if (this.audioContext && this.audioContext.state === 'suspended') {
      console.warn('[AudioPlayer] AudioContext 未激活，跳过播放')
      return
    }

    try {
      // 解析合并帧格式
      const frames = this.parseMergedFrames(opusData)

      // 解码所有帧并合并 PCM 数据
      const pcmBuffers: Float32Array[] = []
      let totalSamples = 0

      for (const frame of frames) {
        const pcmData = await this.decodeFrameToPCM(frame)
        if (pcmData) {
          pcmBuffers.push(pcmData)
          totalSamples += pcmData.length
        }
      }

      if (totalSamples === 0) return

      // 合并所有 PCM 数据
      const combinedPCM = new Float32Array(totalSamples)
      let offset = 0
      for (const buffer of pcmBuffers) {
        combinedPCM.set(buffer, offset)
        offset += buffer.length
      }

      // 创建 AudioBuffer
      const audioBuffer = this.createAudioBufferFromPCM(combinedPCM)
      if (audioBuffer) {
        this.queueAudio(audioBuffer)
      }
    } catch (error) {
      console.error('[AudioPlayer] Play failed:', error)
    }
  }

  /**
   * 【优化】解析合并帧格式
   * 格式：[Frame1 Length(2B)][Frame1 Data][Frame2 Length(2B)][Frame2 Data]
   * 兼容单帧格式（无长度前缀）
   */
  private parseMergedFrames(data: Uint8Array): Uint8Array[] {
    const frames: Uint8Array[] = []
    let offset = 0

    // 检查是否是合并帧格式
    // 如果第一个字节的值小于 0x80，很可能是长度前缀（Opus 帧通常以 0x80+ 开头）
    while (offset + 2 <= data.length) {
      const frameLength = (data[offset] << 8) | data[offset + 1]

      // 安全检查：帧长度必须合理
      if (frameLength === 0 || frameLength > 1000 || offset + 2 + frameLength > data.length) {
        // 不是合并帧格式，当作单帧处理
        if (offset === 0) {
          return [data]
        }
        break
      }

      // 提取帧数据
      frames.push(data.slice(offset + 2, offset + 2 + frameLength))
      offset += 2 + frameLength
    }

    // 如果没有解析出任何帧，返回原始数据作为单帧
    if (frames.length === 0) {
      return [data]
    }

    return frames
  }

  /**
   * 编码单个 Opus 帧为 PCM 数据
   */
  private async decodeFrameToPCM(data: Uint8Array): Promise<Float32Array | null> {
    if (!this.audioContext) return null

    try {
      // 优先使用 Opus 解码器
      if (this.decoderReady && this.opusDecoder) {
        const decoded = this.opusDecoder.decodeFrame(data)
        // 添加空值检查，防止解码失败导致的 undefined 错误
        if (!decoded || !decoded.channelData || !decoded.channelData[0]) {
          console.warn('[AudioPlayer] Opus decode returned empty result')
          return null
        }
        return decoded.channelData[0]
      } else {
        // 回退：假设数据是 Int16 PCM（兼容旧格式）
        const int16Data = new Int16Array(data.buffer, data.byteOffset, data.byteLength / 2)
        const float32Data = new Float32Array(int16Data.length)
        for (let i = 0; i < int16Data.length; i++) {
          float32Data[i] = int16Data[i] / (int16Data[i] < 0 ? 0x8000 : 0x7FFF)
        }
        return float32Data
      }
    } catch (error) {
      console.error('[AudioPlayer] Decode frame failed:', error)
      return null
    }
  }

  /**
   * 从 PCM 数据创建 AudioBuffer
   */
  private createAudioBufferFromPCM(pcmData: Float32Array): AudioBuffer | null {
    if (!this.audioContext) return null

    const audioBuffer = this.audioContext.createBuffer(
      OPUS_CHANNELS,
      pcmData.length,
      OPUS_SAMPLE_RATE
    )
    audioBuffer.getChannelData(0).set(pcmData)
    return audioBuffer
  }

  /**
   * 将 AudioBuffer 加入播放队列
   * 重构缓冲调度机制，实现预缓冲状态机
   */
  private queueAudio(audioBuffer: AudioBuffer): void {
    // 【核心修复】如果在新数据包到达时有等待中的"宣告结束"定时器，立刻取消！
    // 这挽救了因为移动端主线程卡顿导致的"假中断"问题
    if (this.idleTimeoutId) {
      clearTimeout(this.idleTimeoutId)
      this.idleTimeoutId = null
      debugLog('[AudioPlayer] 新数据到达，取消防抖定时器')
    }

    // 1. 防止内存和延迟无限增长
    if (this.audioQueue.length >= this.maxQueueLength) {
      console.warn('[AudioPlayer] 队列溢出，丢弃最旧的音频帧以追赶实时进度')
      this.audioQueue.shift()
    }

    this.audioQueue.push(audioBuffer)

    // 2. 状态机调度逻辑
    if (this.isBuffering) {
      // 处于缓冲饥饿期，必须等攒够一定帧数才开播
      if (this.audioQueue.length >= this.minBufferFrames) {
        this.isBuffering = false
        this.isPlaying = true
        this.setState('playing')
        this.scheduleQueue() // 调用批量调度
      }
    } else {
      // 非缓冲期，直接将新来的帧安排进底层播放计划
      this.scheduleQueue() // 调用批量调度
    }
  }

  /**
   * 批量调度音频队列
   * 将队列中的音频帧全部提前推入底层音频线程，实现完美的无缝拼接
   */
  private scheduleQueue(): void {
    if (!this.audioContext || !this.gainNode) return

    const currentTime = this.audioContext.currentTime

    // 如果 nextStartTime 落后于当前时间，说明发生了音频饥饿（或者刚起播）
    // 需要重新对齐时间轴，并增加 100ms (0.1秒) 的初始安全缓冲，对抗公网抖动
    if (this.nextStartTime < currentTime) {
      this.nextStartTime = currentTime + 0.1
    }

    // 将队列中所有的帧立刻全部推入 Web Audio API 的调度队列
    while (this.audioQueue.length > 0) {
      const audioBuffer = this.audioQueue.shift()!

      const source = this.audioContext.createBufferSource()
      source.buffer = audioBuffer
      source.connect(this.gainNode)

      // 精确安排在未来的时间点播放，底层会自动严丝合缝地拼接
      source.start(this.nextStartTime)

      // 累加时间，推算下一帧的开始时间
      const nodeEndTime = this.nextStartTime + audioBuffer.duration
      this.nextStartTime = nodeEndTime

      // onended 用于检测播放是否结束
      // 【核心修复】移动端防抖容忍期：不要在队列刚空就立刻判定结束
      // 移动端 JS 主线程容易拥堵，可能导致 WebSocket 包积压在底层未被处理
      // 等待 400ms，如果期间有新数据到达，会被 queueAudio 取消这个定时器
      source.onended = () => {
        if (this.audioQueue.length === 0 && this.audioContext) {
          // 放宽检测条件，使用 50ms 容差
          if (this.audioContext.currentTime >= this.nextStartTime - 0.05) {
            // 不再立刻设置 idle，而是开启容忍期防抖
            if (!this.idleTimeoutId) {
              this.idleTimeoutId = setTimeout(() => {
                this.isPlaying = false
                this.isBuffering = true // 必须重置回缓冲状态，为下一段语音做准备
                this.setState('idle')
                this.idleTimeoutId = null
                debugLog('[AudioPlayer] 容忍期结束，进入 idle 状态')
              }, this.IDLE_GRACE_PERIOD)
            }
          }
        }
      }
    }
  }

  /**
   * 设置音量
   */
  setVolume(volume: number): void {
    this.volume = Math.max(0, Math.min(1, volume))
    if (this.gainNode) {
      this.gainNode.gain.value = this.volume
    }
  }

  /**
   * 获取音量
   */
  getVolume(): number {
    return this.volume
  }

  /**
   * 静音
   */
  mute(): void {
    if (this.gainNode) {
      this.gainNode.gain.value = 0
    }
  }

  /**
   * 取消静音
   */
  unmute(): void {
    if (this.gainNode) {
      this.gainNode.gain.value = this.volume
    }
  }

  /**
   * 停止播放
   */
  stop(): void {
    // 清理防抖定时器
    if (this.idleTimeoutId) {
      clearTimeout(this.idleTimeoutId)
      this.idleTimeoutId = null
    }
    this.audioQueue = []
    this.isPlaying = false
    this.nextStartTime = 0
    this.isBuffering = true
    this.setState('idle')
    debugLog('[AudioPlayer] Stopped and queue cleared')
  }

  /**
   * 重置解码器状态
   * 用于 WebSocket 重连或新说话人开始时清除 Opus 解码器的内部状态
   * Opus 解码器是带状态的，如果不重置，旧连接的残留状态会导致重音和卡顿
   */
  resetDecoder(): void {
    if (this.opusDecoder) {
      try {
        // 释放旧的解码器
        this.opusDecoder.free()
        this.opusDecoder = null
        this.decoderReady = false
        debugLog('[AudioPlayer] Decoder reset for new stream')
      } catch (error) {
        console.error('[AudioPlayer] Failed to reset decoder:', error)
      }
    }
    // 同时重置播放状态
    this.stop()
  }

  /**
   * 重置播放调度（用于新说话人开始时）
   * 清除队列并重置时间调度，避免旧数据干扰新语音流
   */
  resetSchedule(): void {
    this.audioQueue = []
    this.nextStartTime = 0
    // 重置时必须恢复初始的缓冲保护状态
    this.isBuffering = true
    this.isPlaying = false
    debugLog('[AudioPlayer] Schedule reset for new speaker')
  }

  /**
   * 设置状态
   */
  private setState(state: AudioState): void {
    if (this.state !== state) {
      this.state = state
      if (this.onStateChangeCallback) {
        this.onStateChangeCallback(state)
      }
    }
  }

  /**
   * 销毁
   */
  destroy(): void {
    this.stop()

    if (this.audioContext) {
      this.audioContext.close()
      this.audioContext = null
    }

    this.gainNode = null

    if (this.opusDecoder) {
      this.opusDecoder.free()
      this.opusDecoder = null
      this.decoderReady = false
    }
  }
}

interface MixerStream {
  groupId: number
  decoder: OpusDecoder<16000> | null
  decoderReady: Promise<void> | null
  decoderInitialized: boolean
  nextStartTime: number
  chain: Promise<void>
  sources: Set<AudioBufferSourceNode>
  pending: Uint8Array[]
  stopped: boolean
  processing: boolean
  lastActiveAt: number
}

export function resolveMixerStartTime(nextStartTime: number, now: number, startupBuffer = 0.16): number {
  return nextStartTime > now ? nextStartTime : now + startupBuffer
}

const SPECTRUM_FFT_SIZE = 256
const SPECTRUM_HALF_BINS = SPECTRUM_FFT_SIZE / 2
const SPECTRUM_MIN_DB = -76
const SPECTRUM_MAX_DB = -16
const PCM_SPECTRUM_TTL_MS = 500

const SPECTRUM_HANN_WINDOW = (() => {
  const win = new Float32Array(SPECTRUM_FFT_SIZE)
  for (let i = 0; i < SPECTRUM_FFT_SIZE; i++) {
    win[i] = 0.5 * (1 - Math.cos((2 * Math.PI * i) / (SPECTRUM_FFT_SIZE - 1)))
  }
  return win
})()

function mapFrequencyBinsToBars(
  bins: ArrayLike<number>,
  binScale: number,
  sampleRate: number,
  barCount: number,
  out: number[],
  envelopeScale = 1,
): void {
  const binCount = bins.length
  if (binCount <= 0 || barCount <= 0) {
    out.fill(0)
    return
  }
  const nyquist = (sampleRate > 0 ? sampleRate : OPUS_SAMPLE_RATE) / 2
  const minFreq = Math.min(120, nyquist * 0.25)
  const maxFreq = Math.min(4400, nyquist * 0.9)
  const ratio = Math.max(1.01, maxFreq / Math.max(1, minFreq))
  const hzPerBin = nyquist / binCount

  for (let i = 0; i < barCount; i++) {
    const fLow = minFreq * Math.pow(ratio, i / barCount)
    const fHigh = minFreq * Math.pow(ratio, (i + 1) / barCount)
    const start = Math.max(1, Math.min(binCount - 1, Math.floor(fLow / hzPerBin)))
    const end = Math.max(start + 1, Math.min(binCount, Math.ceil(fHigh / hzPerBin)))
    let peak = 0
    for (let bin = start; bin < end; bin++) {
      if (bins[bin] > peak) peak = bins[bin]
    }
    const normalized = (peak / binScale) * envelopeScale
    out[i] = normalized > 1 ? 1 : normalized < 0 ? 0 : normalized
  }
}

function radix2FFT(re: Float32Array, im: Float32Array): void {
  const n = re.length
  for (let i = 1, j = 0; i < n; i++) {
    let bit = n >> 1
    while (j & bit) {
      j ^= bit
      bit >>= 1
    }
    j ^= bit
    if (i < j) {
      const tr = re[i]
      re[i] = re[j]
      re[j] = tr
      const ti = im[i]
      im[i] = im[j]
      im[j] = ti
    }
  }
  for (let len = 2; len <= n; len <<= 1) {
    const half = len >> 1
    const angle = (-2 * Math.PI) / len
    const wStepRe = Math.cos(angle)
    const wStepIm = Math.sin(angle)
    for (let i = 0; i < n; i += len) {
      let wRe = 1
      let wIm = 0
      for (let j = 0; j < half; j++) {
        const even = i + j
        const odd = even + half
        const tRe = wRe * re[odd] - wIm * im[odd]
        const tIm = wRe * im[odd] + wIm * re[odd]
        re[odd] = re[even] - tRe
        im[odd] = im[even] - tIm
        re[even] += tRe
        im[even] += tIm
        const nextWRe = wRe * wStepRe - wIm * wStepIm
        wIm = wRe * wStepIm + wIm * wStepRe
        wRe = nextWRe
      }
    }
  }
}

export interface MultiChannelAudioMixerOptions {
  enableChannelAnalysers?: boolean
  analyserFftSize?: number
}

interface PcmSpectrumSnapshot {
  bins: Float32Array
  updatedAt: number
}

/**
 * 多流 Opus 混音器。
 * 每个来源流使用独立解码器和时间轴，各频道经独立增益节点（可选前置 AnalyserNode）汇入主混音总线。
 */
export class MultiChannelAudioMixer {
  private audioContext: AudioContext | null = null
  private masterGain: GainNode | null = null
  private compressor: DynamicsCompressorNode | null = null
  private streams = new Map<string, MixerStream>()
  private channelGains = new Map<number, GainNode>()
  private channelAnalysers = new Map<number, AnalyserNode>()
  private channelFreqBuffers = new Map<number, Uint8Array<ArrayBuffer>>()
  private channelTimeBuffers = new Map<number, Uint8Array<ArrayBuffer>>()
  private channelPcmSpectra = new Map<number, PcmSpectrumSnapshot>()
  private channelVolumes = new Map<number, number>()
  private readonly fftRe = new Float32Array(SPECTRUM_FFT_SIZE)
  private readonly fftIm = new Float32Array(SPECTRUM_FFT_SIZE)
  private readonly enableChannelAnalysers: boolean
  private readonly analyserFftSize: number
  private volume = 0.8
  private muted = false
  private startupBuffer = 0.16
  private playbackStats = { late: 0, droppedBacklog: 0 }
  private audioStateHandler: ((state: AudioContextState | 'uninitialized') => void) | null = null
  private readonly handleAudioContextStateChange = () => {
    this.audioStateHandler?.(this.getAudioContextState())
  }

  constructor(options: MultiChannelAudioMixerOptions = {}) {
    this.enableChannelAnalysers = Boolean(options.enableChannelAnalysers)
    this.analyserFftSize = options.analyserFftSize ?? SPECTRUM_FFT_SIZE
  }

  setAudioStateChangeHandler(handler: ((state: AudioContextState | 'uninitialized') => void) | null): void {
    this.audioStateHandler = handler
  }

  getAudioContextState(): AudioContextState | 'uninitialized' {
    return this.audioContext ? this.audioContext.state : 'uninitialized'
  }

  getVolume(): number {
    return this.volume
  }

  isMuted(): boolean {
    return this.muted
  }

  setPlaybackBuffer(milliseconds: 80 | 160 | 240): void {
    this.startupBuffer = milliseconds / 1000
  }

  getPlaybackStats(): { late: number; droppedBacklog: number } {
    return { ...this.playbackStats }
  }

  async init(): Promise<void> {
    if (!this.audioContext) {
      this.audioContext = new AudioContext({
        sampleRate: OPUS_SAMPLE_RATE,
        latencyHint: 'interactive',
      })
      if (typeof this.audioContext.addEventListener === 'function') {
        this.audioContext.addEventListener('statechange', this.handleAudioContextStateChange)
      }
      this.masterGain = this.audioContext.createGain()
      this.compressor = this.audioContext.createDynamicsCompressor()
      this.masterGain.gain.value = this.muted ? 0 : this.volume
      this.masterGain.connect(this.compressor)
      this.compressor.connect(this.audioContext.destination)
    }
    if (this.audioContext.state === 'suspended' && typeof this.audioContext.resume === 'function') {
      // 某些浏览器在无用户手势时会将 resume() 永久挂起，限定短等待窗口以免阻塞调用方；
      // 若浏览器随后解锁并触发 statechange，audioStateHandler 会立即同步通知 UI。
      let timerId: ReturnType<typeof setTimeout> | null = null
      const resumePromise = this.audioContext.resume().catch(() => undefined)
      await Promise.race([
        resumePromise,
        new Promise<void>((resolve) => {
          timerId = setTimeout(resolve, 120)
        }),
      ])
      if (timerId !== null) clearTimeout(timerId)
    }
    this.audioStateHandler?.(this.getAudioContextState())
  }

  async play(streamKey: string, groupId: number, opusData: Uint8Array): Promise<void> {
    if (!streamKey || groupId <= 0 || opusData.length === 0) return
    await this.init()
    if (!this.audioContext || this.audioContext.state === 'suspended') return

    const stream = this.getOrCreateStream(streamKey, groupId)
    if (stream.pending.length >= 5) {
      stream.pending.shift()
      this.playbackStats.droppedBacklog++
    }
    stream.pending.push(new Uint8Array(opusData))
    if (!stream.processing) {
      stream.processing = true
      stream.chain = (async () => {
        try {
          while (stream.pending.length > 0 && !stream.stopped) {
            await this.decodeAndSchedule(stream, stream.pending.shift()!)
          }
        } finally {
          stream.processing = false
        }
      })().catch(error => console.error(`[AudioMixer] Stream ${streamKey} failed:`, error))
    }
    await stream.chain
  }

  /**
   * 在浏览器 AudioContext 尚未解锁前（如未点击开启音频的投屏值守模式），
   * 仅解码瞬时 Opus 帧计算 256 点语音频谱用于驱动声谱显示，不创建 AudioContext 也不留存音频。
   */
  async previewSpectrum(streamKey: string, groupId: number, opusData: Uint8Array): Promise<void> {
    if (!this.enableChannelAnalysers || !streamKey || groupId <= 0 || opusData.length === 0) return
    const stream = this.getOrCreateStream(streamKey, groupId)
    try {
      const combined = await this.decodePacketToPCM(stream, opusData)
      if (!combined || stream.stopped) return
      stream.lastActiveAt = Date.now()
      this.updatePcmSpectrum(groupId, combined)
      this.pruneInactiveStreams()
    } catch {
      // Malformed/mock Opus packets in preview mode never disrupt live card display.
    }
  }

  private getOrCreateStream(streamKey: string, groupId: number): MixerStream {
    const existing = this.streams.get(streamKey)
    if (existing) return existing

    const stream: MixerStream = {
      groupId,
      decoder: null,
      decoderReady: null,
      decoderInitialized: false,
      nextStartTime: 0,
      chain: Promise.resolve(),
      sources: new Set(),
      pending: [],
      stopped: false,
      processing: false,
      lastActiveAt: Date.now(),
    }
    this.streams.set(streamKey, stream)
    return stream
  }

  private async ensureDecoder(stream: MixerStream): Promise<OpusDecoder<16000>> {
    if (!stream.decoder) {
      stream.decoder = new OpusDecoder({
        sampleRate: OPUS_SAMPLE_RATE,
        channels: OPUS_CHANNELS,
      })
      stream.decoderReady = stream.decoder.ready
    }
    await stream.decoderReady
    stream.decoderInitialized = true
    if (stream.stopped && stream.decoder) {
      try {
        stream.decoder.free()
      } catch {
        // Ignore duplicate free after asynchronous teardown.
      }
      stream.decoder = null
    }
    return stream.decoder as OpusDecoder<16000>
  }

  private async decodePacketToPCM(stream: MixerStream, opusData: Uint8Array): Promise<Float32Array<ArrayBuffer> | null> {
    const decoder = await this.ensureDecoder(stream)
    if (stream.stopped) return null
    const decodedFrames: Float32Array[] = []
    let totalSamples = 0

    for (const frame of this.parseMergedFrames(opusData)) {
      const decoded = decoder.decodeFrame(frame)
      const channel = decoded?.channelData?.[0]
      if (channel?.length) {
        decodedFrames.push(channel)
        totalSamples += channel.length
      }
    }
    if (totalSamples === 0) return null

    const combined = new Float32Array(totalSamples)
    let offset = 0
    for (const frame of decodedFrames) {
      combined.set(frame, offset)
      offset += frame.length
    }
    return combined
  }

  private async decodeAndSchedule(stream: MixerStream, opusData: Uint8Array): Promise<void> {
    if (!this.audioContext) return
    const combined = await this.decodePacketToPCM(stream, opusData)
    if (!combined || stream.stopped || !this.audioContext) return
    if (this.enableChannelAnalysers) {
      this.updatePcmSpectrum(stream.groupId, combined)
    }

    const context = this.audioContext
    const now = context.currentTime
    if (stream.nextStartTime - now > 0.6) {
      // Web Audio sources cannot be rescheduled after start(). Cancel the
      // stale schedule, then keep the newest packet on a fresh timeline.
      for (const source of stream.sources) {
        source.stop()
        source.disconnect()
        this.playbackStats.droppedBacklog++
      }
      stream.sources.clear()
      stream.nextStartTime = 0
    }
    if (stream.nextStartTime > 0 && stream.nextStartTime <= now) this.playbackStats.late++

    const audioBuffer = context.createBuffer(OPUS_CHANNELS, combined.length, OPUS_SAMPLE_RATE)
    audioBuffer.copyToChannel(combined, 0)
    const source = context.createBufferSource()
    source.buffer = audioBuffer
    source.connect(this.getChannelInputNode(stream.groupId))

    const startTime = resolveMixerStartTime(stream.nextStartTime, now, this.startupBuffer)
    stream.nextStartTime = startTime + audioBuffer.duration
    stream.lastActiveAt = Date.now()
    stream.sources.add(source)
    source.onended = () => stream.sources.delete(source)
    source.start(startTime)
    this.pruneInactiveStreams()
  }

  private parseMergedFrames(data: Uint8Array): Uint8Array[] {
    const frames: Uint8Array[] = []
    let offset = 0
    while (offset + 2 <= data.length) {
      const frameLength = (data[offset] << 8) | data[offset + 1]
      if (frameLength === 0 || frameLength > 1000 || offset + 2 + frameLength > data.length) {
        return offset === 0 ? [data] : frames
      }
      frames.push(data.slice(offset + 2, offset + 2 + frameLength))
      offset += 2 + frameLength
    }
    return frames.length > 0 ? frames : [data]
  }

  private getChannelGain(groupId: number): GainNode {
    const existing = this.channelGains.get(groupId)
    if (existing) return existing
    if (!this.audioContext || !this.masterGain) {
      throw new Error('audio mixer is not initialized')
    }

    const gain = this.audioContext.createGain()
    gain.gain.value = this.channelVolumes.get(groupId) ?? 1
    gain.connect(this.masterGain)
    this.channelGains.set(groupId, gain)
    return gain
  }

  private getChannelInputNode(groupId: number): AudioNode {
    const gain = this.getChannelGain(groupId)
    if (!this.enableChannelAnalysers || !this.audioContext || typeof this.audioContext.createAnalyser !== 'function') {
      return gain
    }
    const existing = this.channelAnalysers.get(groupId)
    if (existing) return existing

    const analyser = this.audioContext.createAnalyser()
    analyser.fftSize = this.analyserFftSize
    analyser.smoothingTimeConstant = 0.52
    analyser.minDecibels = SPECTRUM_MIN_DB
    analyser.maxDecibels = SPECTRUM_MAX_DB
    analyser.connect(gain)
    this.channelAnalysers.set(groupId, analyser)
    return analyser
  }

  /**
   * 仅在启用 enableChannelAnalysers 时对刚解码的 PCM 做零额外缓冲的瞬时频谱分析，
   * 供起播缓冲期与未解锁音频前的实时频谱显示使用。
   */
  updatePcmSpectrum(groupId: number, pcmData: Float32Array): void {
    if (!this.enableChannelAnalysers || groupId <= 0 || pcmData.length < 16) return
    let snapshot = this.channelPcmSpectra.get(groupId)
    if (!snapshot) {
      snapshot = { bins: new Float32Array(SPECTRUM_HALF_BINS), updatedAt: 0 }
      this.channelPcmSpectra.set(groupId, snapshot)
    } else {
      snapshot.bins.fill(0)
    }

    // 在当前帧内取最多两个窗口求峰值包络，既覆盖短音节又不保留历史帧。
    const step = Math.max(1, Math.floor(Math.max(0, pcmData.length - SPECTRUM_FFT_SIZE) / 2))
    const windowStarts =
      pcmData.length > SPECTRUM_FFT_SIZE * 1.5
        ? [0, pcmData.length - SPECTRUM_FFT_SIZE]
        : [Math.max(0, Math.min(step, pcmData.length - SPECTRUM_FFT_SIZE))]

    const normFactor = SPECTRUM_FFT_SIZE * 0.25
    const dbRange = SPECTRUM_MAX_DB - SPECTRUM_MIN_DB

    for (const winStart of windowStarts) {
      this.fftRe.fill(0)
      this.fftIm.fill(0)
      const count = Math.min(SPECTRUM_FFT_SIZE, pcmData.length - winStart)
      for (let i = 0; i < count; i++) {
        this.fftRe[i] = pcmData[winStart + i] * SPECTRUM_HANN_WINDOW[i]
      }
      radix2FFT(this.fftRe, this.fftIm)

      for (let bin = 1; bin < SPECTRUM_HALF_BINS; bin++) {
        const mag = Math.hypot(this.fftRe[bin], this.fftIm[bin]) / normFactor
        const db = 20 * Math.log10(Math.max(mag, 1e-6))
        const normalized = Math.max(0, Math.min(1, (db - SPECTRUM_MIN_DB) / dbRange))
        if (normalized > snapshot.bins[bin]) {
          snapshot.bins[bin] = normalized
        }
      }
    }
    snapshot.updatedAt = Date.now()
  }

  /**
   * 读取指定频道实时音频电平（0-1，基于时域 RMS，零逐帧分配）。
   * 仅在启用 enableChannelAnalysers 时返回有效值。
   */
  getChannelLevel(groupId: number): number {
    const analyser = this.channelAnalysers.get(groupId)
    if (analyser && this.audioContext && this.audioContext.state === 'running') {
      let buffer = this.channelTimeBuffers.get(groupId)
      if (!buffer || buffer.length !== analyser.fftSize) {
        buffer = new Uint8Array(new ArrayBuffer(analyser.fftSize))
        this.channelTimeBuffers.set(groupId, buffer)
      }
      analyser.getByteTimeDomainData(buffer)
      let sumSquares = 0
      for (let i = 0; i < buffer.length; i++) {
        const normalized = (buffer[i] - 128) / 128
        sumSquares += normalized * normalized
      }
      const rms = Math.sqrt(sumSquares / buffer.length)
      const level = Math.min(1, rms * 2.8)
      if (level > 0.005) return level
    }

    const pcmSnapshot = this.channelPcmSpectra.get(groupId)
    if (!pcmSnapshot) return 0
    const age = Date.now() - pcmSnapshot.updatedAt
    if (age >= PCM_SPECTRUM_TTL_MS) return 0
    let peak = 0
    for (let i = 1; i < pcmSnapshot.bins.length; i++) {
      if (pcmSnapshot.bins[i] > peak) peak = pcmSnapshot.bins[i]
    }
    const fade = 1 - Math.max(0, (age - 150) / (PCM_SPECTRUM_TTL_MS - 150))
    return peak * fade
  }

  /**
   * 读取指定频道实时频谱条能量（长度为 barCount，每项 0-1，复用内部缓冲降低 GC 开销）。
   * 按语音频段（120Hz–4.4kHz）对数分布映射，兼顾 Web Audio AnalyserNode 与瞬时解码频谱。
   */
  getChannelSpectrum(groupId: number, barCount: number, out?: number[]): number[] {
    const count = Math.max(1, Math.floor(barCount))
    const result = out && out.length === count ? out : new Array<number>(count).fill(0)
    const analyser = this.channelAnalysers.get(groupId)
    if (analyser && this.audioContext && this.audioContext.state === 'running') {
      const binCount = analyser.frequencyBinCount
      if (binCount > 0) {
        let buffer = this.channelFreqBuffers.get(groupId)
        if (!buffer || buffer.length !== binCount) {
          buffer = new Uint8Array(new ArrayBuffer(binCount))
          this.channelFreqBuffers.set(groupId, buffer)
        }
        analyser.getByteFrequencyData(buffer)
        let hasSignal = false
        for (let i = 1; i < binCount; i++) {
          if (buffer[i] > 0) {
            hasSignal = true
            break
          }
        }
        if (hasSignal) {
          mapFrequencyBinsToBars(buffer, 255, this.audioContext.sampleRate || OPUS_SAMPLE_RATE, count, result)
          return result
        }
      }
    }

    const pcmSnapshot = this.channelPcmSpectra.get(groupId)
    if (pcmSnapshot) {
      const age = Date.now() - pcmSnapshot.updatedAt
      if (age < PCM_SPECTRUM_TTL_MS) {
        const fade = 1 - Math.max(0, (age - 150) / (PCM_SPECTRUM_TTL_MS - 150))
        mapFrequencyBinsToBars(pcmSnapshot.bins, 1, OPUS_SAMPLE_RATE, count, result, fade)
        return result
      }
    }

    result.fill(0)
    return result
  }

  setVolume(volume: number): void {
    this.volume = Math.max(0, Math.min(1, volume))
    if (this.masterGain && !this.muted) this.masterGain.gain.value = this.volume
  }

  setChannelVolume(groupId: number, volume: number): void {
    const normalized = Math.max(0, Math.min(1, volume))
    this.channelVolumes.set(groupId, normalized)
    const gain = this.channelGains.get(groupId)
    if (gain) gain.gain.value = normalized
  }

  getChannelVolume(groupId: number): number {
    return this.channelVolumes.get(groupId) ?? 1
  }

  mute(): void {
    this.muted = true
    if (this.masterGain) this.masterGain.gain.value = 0
  }

  unmute(): void {
    this.muted = false
    if (this.masterGain) this.masterGain.gain.value = this.volume
  }

  resetStream(streamKey: string): void {
    const stream = this.streams.get(streamKey)
    if (!stream) return
    stream.stopped = true
    stream.pending.length = 0
    for (const source of stream.sources) {
      try {
        source.stop()
      } catch {
        // 已结束的节点无需再次停止。
      }
      source.disconnect()
    }
    if (stream.decoder && stream.decoderInitialized) {
      try {
        stream.decoder.free()
      } catch {
        // Ignore double-free if WASM instance already released.
      }
      stream.decoder = null
    }
    this.streams.delete(streamKey)
  }

  removeChannel(groupId: number): void {
    for (const [streamKey, stream] of this.streams) {
      if (stream.groupId === groupId) this.resetStream(streamKey)
    }
    const analyser = this.channelAnalysers.get(groupId)
    analyser?.disconnect()
    this.channelAnalysers.delete(groupId)
    this.channelFreqBuffers.delete(groupId)
    this.channelTimeBuffers.delete(groupId)
    this.channelPcmSpectra.delete(groupId)
    const gain = this.channelGains.get(groupId)
    gain?.disconnect()
    this.channelGains.delete(groupId)
  }

  private pruneInactiveStreams(): void {
    const cutoff = Date.now() - 60_000
    for (const [streamKey, stream] of this.streams) {
      if (stream.sources.size === 0 && stream.lastActiveAt < cutoff) {
        this.resetStream(streamKey)
      }
    }
  }

  destroy(): void {
    for (const streamKey of [...this.streams.keys()]) this.resetStream(streamKey)
    for (const analyser of this.channelAnalysers.values()) analyser.disconnect()
    this.channelAnalysers.clear()
    this.channelFreqBuffers.clear()
    this.channelTimeBuffers.clear()
    this.channelPcmSpectra.clear()
    for (const gain of this.channelGains.values()) gain.disconnect()
    this.channelGains.clear()
    this.masterGain?.disconnect()
    this.compressor?.disconnect()
    if (this.audioContext && typeof this.audioContext.removeEventListener === 'function') {
      this.audioContext.removeEventListener('statechange', this.handleAudioContextStateChange)
    }
    this.audioStateHandler = null
    void this.audioContext?.close()
    this.audioContext = null
    this.masterGain = null
    this.compressor = null
  }
}

/**
 * 音频可视化
 * 提供音频波形/频谱数据
 */
export class AudioVisualizer {
  private analyser: AnalyserNode | null = null
  private dataArray: Uint8Array | null = null

  /**
   * 初始化可视化
   */
  init(audioContext: AudioContext, source: AudioNode): void {
    this.analyser = audioContext.createAnalyser()
    this.analyser.fftSize = 256
    this.analyser.smoothingTimeConstant = 0.8

    source.connect(this.analyser)

    this.dataArray = new Uint8Array(this.analyser.frequencyBinCount)
  }

  /**
   * 获取频谱数据
   */
  getFrequencyData(): Uint8Array | null {
    if (!this.analyser || !this.dataArray) return null

    this.analyser.getByteFrequencyData(this.dataArray as Uint8Array<ArrayBuffer>)
    return this.dataArray
  }

  /**
   * 获取波形数据
   */
  getTimeDomainData(): Uint8Array | null {
    if (!this.analyser || !this.dataArray) return null

    this.analyser.getByteTimeDomainData(this.dataArray as Uint8Array<ArrayBuffer>)
    return this.dataArray
  }

  /**
   * 计算音量级别 (0-1)
   */
  getVolumeLevel(): number {
    const data = this.getFrequencyData()
    if (!data) return 0

    let sum = 0
    for (let i = 0; i < data.length; i++) {
      sum += data[i]
    }
    return sum / (data.length * 255)
  }
}

// 导出常量
export { OPUS_SAMPLE_RATE, OPUS_FRAME_SIZE }

// 导出单例工厂
let audioCaptureInstance: AudioCapture | null = null
let audioPlayerInstance: AudioPlayer | null = null
let audioMixerInstance: MultiChannelAudioMixer | null = null

export function getAudioCapture(): AudioCapture {
  if (!audioCaptureInstance) {
    audioCaptureInstance = new AudioCapture()
  }
  return audioCaptureInstance
}

export function getAudioPlayer(): AudioPlayer {
  if (!audioPlayerInstance) {
    audioPlayerInstance = new AudioPlayer()
  }
  return audioPlayerInstance
}

export function getAudioMixer(): MultiChannelAudioMixer {
  if (!audioMixerInstance) {
    audioMixerInstance = new MultiChannelAudioMixer()
  }
  return audioMixerInstance
}

export function destroyAudioInstances(): void {
  if (audioCaptureInstance) {
    audioCaptureInstance.destroy()
    audioCaptureInstance = null
  }
  if (audioPlayerInstance) {
    audioPlayerInstance.destroy()
    audioPlayerInstance = null
  }
  if (audioMixerInstance) {
    audioMixerInstance.destroy()
    audioMixerInstance = null
  }
}
