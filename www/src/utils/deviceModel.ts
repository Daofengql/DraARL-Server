import { createElement, type ReactNode } from 'react'
import Devices from '@mui/icons-material/Devices'
import ChatBubble from '@mui/icons-material/ChatBubble'
import Android from '@mui/icons-material/Android'
import PhoneAndroid from '@mui/icons-material/PhoneAndroid'
import PhoneIphone from '@mui/icons-material/PhoneIphone'
import DesktopWindows from '@mui/icons-material/DesktopWindows'
import LaptopMac from '@mui/icons-material/LaptopMac'
import Language from '@mui/icons-material/Language'
import SettingsInputAntenna from '@mui/icons-material/SettingsInputAntenna'

export type DeviceConfigTabKey = 'freq' | 'system' | 'platform'

type DeviceModelOption = {
  value: number
  label: string
  icon: typeof Devices
  selectable?: boolean
}

const DEVICE_MODEL_DEFINITIONS: DeviceModelOption[] = [
  { value: 0, label: '未知设备', icon: Devices, selectable: false },
  { value: 1, label: 'BoxV1-RF', icon: SettingsInputAntenna, selectable: true },
  { value: 2, label: 'BoxV1-EX', icon: Devices, selectable: true },
  { value: 3, label: 'Box32-ANA', icon: SettingsInputAntenna, selectable: true },
  { value: 4, label: 'Box32-ANA-E', icon: Devices, selectable: true },
  { value: 5, label: '公网对讲机', icon: PhoneAndroid, selectable: true },
  { value: 100, label: '微信小程序', icon: ChatBubble, selectable: true },
  { value: 101, label: 'Android 客户端', icon: Android, selectable: true },
  { value: 102, label: 'iOS 客户端', icon: PhoneIphone, selectable: true },
  { value: 103, label: 'Windows 客户端', icon: DesktopWindows, selectable: true },
  { value: 104, label: 'macOS 客户端', icon: LaptopMac, selectable: true },
  { value: 105, label: '浏览器客户端', icon: Language, selectable: true },
  { value: 106, label: '历史互联设备', icon: SettingsInputAntenna, selectable: false },
  { value: 107, label: '历史 ESP32 链路台/手咪', icon: SettingsInputAntenna, selectable: false },
  { value: 236, label: '南山对讲软件桥接器', icon: SettingsInputAntenna, selectable: true },
  { value: 237, label: '涛涛对讲软件桥接器', icon: SettingsInputAntenna, selectable: true },
  { value: 238, label: '本视对讲（HT）软件桥接器', icon: SettingsInputAntenna, selectable: true },
  { value: 239, label: 'NRL2 系统软件桥接器', icon: SettingsInputAntenna, selectable: true },
]

export const ALL_DEVICE_MODELS = DEVICE_MODEL_DEFINITIONS
export const DEVICE_MODELS = DEVICE_MODEL_DEFINITIONS.filter((model) => model.selectable)
export type DeviceModelValue = (typeof DEVICE_MODELS)[number]['value']

const UNKNOWN_MODEL: DeviceModelOption = { value: -1, label: '未知设备', icon: Devices, selectable: false }

export function getDeviceInfo(devModel: number): DeviceModelOption {
  const exactModel = ALL_DEVICE_MODELS.find((model) => model.value === devModel)
  if (exactModel) {
    return exactModel
  }
  if (devModel >= 3 && devModel <= 99) {
    return { value: devModel, label: `互联产品 (${devModel})`, icon: SettingsInputAntenna, selectable: false }
  }
  if (devModel >= 151 && devModel <= 255) {
    return { value: devModel, label: `待定型号 (${devModel})`, icon: SettingsInputAntenna, selectable: false }
  }
  return UNKNOWN_MODEL
}

export function getDevModelName(devModel: number): string {
  return getDeviceInfo(devModel).label
}

export function getDevModelIcon(devModel: number): ReactNode {
  const IconComponent = getDeviceInfo(devModel).icon
  return createElement(IconComponent, { fontSize: 'small' })
}

export function formatDeviceDisplayName(deviceName: string, devModel: number): string {
  if (isGhostDevice(devModel)) {
    const [callsign] = deviceName.split('-')
    return `${callsign}-${getDevModelName(devModel)}`
  }
  return deviceName
}

export function isGhostDevice(devModel: number): boolean {
  return devModel >= 100 && devModel <= 105
}

export function isPlatformOnlyDeviceModel(devModel: number): boolean {
  return devModel >= 236 && devModel <= 239
}

export function supportsFrequencyConfig(devModel: number): boolean {
  if (isPlatformOnlyDeviceModel(devModel)) {
    return false
  }
  return devModel === 1 || devModel === 3
}

export function supportsAudioConfig(devModel: number): boolean {
  return devModel === 1 || devModel === 2 || devModel === 3 || devModel === 4
}

export function supportsBoardIOPolarityConfig(devModel: number): boolean {
  return devModel === 2
}

export function supportsBox32DeviceConfig(devModel: number): boolean {
  return devModel === 3 || devModel === 4
}

export function supportsNetRadioDeviceConfig(devModel: number): boolean {
  return devModel === 5
}

export function supportsSystemConfig(devModel: number): boolean {
  return !isPlatformOnlyDeviceModel(devModel)
}

export function getDeviceConfigTabs(devModel: number): Array<{ key: DeviceConfigTabKey; label: string }> {
  if (isPlatformOnlyDeviceModel(devModel)) {
    return [{ key: 'platform', label: '平台设置' }]
  }

  if (devModel === 2 || devModel === 4) {
    return [
      { key: 'system', label: '系统设置' },
      { key: 'platform', label: '平台设置' },
    ]
  }

  const tabs: Array<{ key: DeviceConfigTabKey; label: string }> = []
  if (supportsFrequencyConfig(devModel)) {
    tabs.push({ key: 'freq', label: '频率设置' })
  }
  if (supportsSystemConfig(devModel)) {
    tabs.push({ key: 'system', label: '系统设置' })
  }
  tabs.push({ key: 'platform', label: '平台设置' })
  return tabs
}
