package udphub

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"time"

	"draarl/internal/gormdb"
	"draarl/internal/models"
	"draarl/internal/protocol"
)

// ==========================================
// Config 包协议常量 (Type=0x03)
// 仅用于 UDP 普通设备的配置同步
// ==========================================

// Config 包 DATA 区域操作类型
const (
	ConfigTypeQuery    byte = 0x01 // 查询配置请求
	ConfigTypeSet      byte = 0x02 // 配置下发/上报
	ConfigTypeTimeSync byte = 0x03 // 时间同步
)

// TLV 配置项 Type 定义
const (
	TLVTypeRxFreq         byte = 0x01 // 接收频率 (8 bytes, big-endian uint64 Hz)
	TLVTypeTxFreq         byte = 0x02 // 发射频率 (8 bytes, big-endian uint64 Hz)
	TLVTypeRxCtcss        byte = 0x03 // 接收亚音 (4 bytes, big-endian float32 Hz, 0=关闭)
	TLVTypeTxCtcss        byte = 0x04 // 发射亚音 (4 bytes, big-endian float32 Hz, 0=关闭)
	TLVTypeSqlLevel       byte = 0x05 // 静噪等级 (1 byte, uint8 0-8)
	TLVTypePowerLevel     byte = 0x06 // 功率等级 (1 byte, uint8 1=低, 3=高；历史 2 兼容映射为高)
	TLVTypeTxBandwidth    byte = 0x07 // 发射带宽 (1 byte, uint8 1=窄带, 2=宽带)
	TLVTypeRxToneMode     byte = 0x08 // 接收亚音类型 (1 byte, 0=OFF,1=CTCSS,2=CDCSS_N,3=CDCSS_I)
	TLVTypeRxToneValue    byte = 0x09 // 接收亚音值 (8 bytes, ASCII, 如 88.5/023)
	TLVTypeTxToneMode     byte = 0x0A // 发射亚音类型 (1 byte, 0=OFF,1=CTCSS,2=CDCSS_N,3=CDCSS_I)
	TLVTypeTxToneValue    byte = 0x0B // 发射亚音值 (8 bytes, ASCII, 如 88.5/023)
	TLVTypeTimestamp      byte = 0x10 // 时间戳 (8 bytes, big-endian int64 Unix毫秒)
	TLVTypeADCGainDB      byte = 0x11 // ADC 增益 (1 byte, uint8 0-24 dB)
	TLVTypeADCVolume      byte = 0x12 // ADC 音量 (1 byte, uint8 0-100)
	TLVTypeDACVolume      byte = 0x13 // DAC 音量 (1 byte, uint8 0-100)
	TLVTypeSQLActiveHigh  byte = 0x14 // SQL 触发极性 (1 byte, uint8 0=低有效,1=高有效)
	TLVTypePTTActiveHigh  byte = 0x15 // PTT 激活极性 (1 byte, uint8 0=低有效,1=高有效)
	TLVTypeOLEDBrightness byte = 0x16 // OLED 屏幕亮度 (1 byte, uint8 10-100%, 步进 10)
	TLVTypeOLEDSleepS     byte = 0x17 // OLED 自动息屏秒数 (2 bytes, big-endian uint16 0-600, 步进 15)
	TLVTypeBLEEnabled     byte = 0x18 // BLE PTT 开关 (1 byte, uint8 0=关闭, 1=开启)
	TLVTypeBLEKey         byte = 0x19 // BLE PTT HID 键码 (1 byte, uint8 USB HID usage ID)
	TLVTypePttToggleMode  byte = 0x1A // 公网机 PTT 模式 (1 byte, 0=按住说话, 1=点按切换)
	TLVTypeVolDownAsPtt   byte = 0x1B // 公网机音量下键作 PTT (1 byte, 0=关闭, 1=开启)
	TLVTypeSpeakerphone   byte = 0x1C // 公网机外放扬声器 (1 byte, 0=听筒, 1=外放)
	TLVTypeRogerBeep      byte = 0x1D // 公网机 PTT 提示音 (1 byte, 0=关闭, 1=开启)
	TLVTypeTtsEnabled     byte = 0x1E // 公网机 TTS 播报 (1 byte, 0=关闭, 1=开启)
	TLVTypeTotSeconds     byte = 0x1F // 公网机发射限时 TOT 秒数 (1 byte, 15-180)
)

// 配置键名映射 (TLV Type -> 数据库 Key)
var tlvTypeToKeyMap = map[byte]string{
	TLVTypeRxFreq:         "rx_freq",
	TLVTypeTxFreq:         "tx_freq",
	TLVTypeRxCtcss:        "rx_ctcss",
	TLVTypeTxCtcss:        "tx_ctcss",
	TLVTypeSqlLevel:       "sql_level",
	TLVTypePowerLevel:     "power_level",
	TLVTypeTxBandwidth:    "tx_bandwidth",
	TLVTypeRxToneMode:     ConfigKeyRxToneMode,
	TLVTypeRxToneValue:    ConfigKeyRxToneValue,
	TLVTypeTxToneMode:     ConfigKeyTxToneMode,
	TLVTypeTxToneValue:    ConfigKeyTxToneValue,
	TLVTypeTimestamp:      "timestamp",
	TLVTypeADCGainDB:      ConfigKeyADCGainDB,
	TLVTypeADCVolume:      ConfigKeyADCVolume,
	TLVTypeDACVolume:      ConfigKeyDACVolume,
	TLVTypeSQLActiveHigh:  ConfigKeySQLActiveHigh,
	TLVTypePTTActiveHigh:  ConfigKeyPTTActiveHigh,
	TLVTypeOLEDBrightness: ConfigKeyOLEDBrightness,
	TLVTypeOLEDSleepS:     ConfigKeyOLEDSleepS,
	TLVTypeBLEEnabled:     ConfigKeyBLEEnabled,
	TLVTypeBLEKey:         ConfigKeyBLEKey,
	TLVTypePttToggleMode:  ConfigKeyPttToggleMode,
	TLVTypeVolDownAsPtt:   ConfigKeyVolDownAsPtt,
	TLVTypeSpeakerphone:   ConfigKeySpeakerphone,
	TLVTypeRogerBeep:      ConfigKeyRogerBeep,
	TLVTypeTtsEnabled:     ConfigKeyTtsEnabled,
	TLVTypeTotSeconds:     ConfigKeyTotSeconds,
}

// 配置键名反向映射 (数据库 Key -> TLV Type)
var keyToTlvTypeMap = map[string]byte{
	"rx_freq":               TLVTypeRxFreq,
	"tx_freq":               TLVTypeTxFreq,
	"rx_ctcss":              TLVTypeRxCtcss,
	"tx_ctcss":              TLVTypeTxCtcss,
	"sql_level":             TLVTypeSqlLevel,
	"power_level":           TLVTypePowerLevel,
	"tx_bandwidth":          TLVTypeTxBandwidth,
	ConfigKeyRxToneMode:     TLVTypeRxToneMode,
	ConfigKeyRxToneValue:    TLVTypeRxToneValue,
	ConfigKeyTxToneMode:     TLVTypeTxToneMode,
	ConfigKeyTxToneValue:    TLVTypeTxToneValue,
	"timestamp":             TLVTypeTimestamp,
	ConfigKeyADCGainDB:      TLVTypeADCGainDB,
	ConfigKeyADCVolume:      TLVTypeADCVolume,
	ConfigKeyDACVolume:      TLVTypeDACVolume,
	ConfigKeySQLActiveHigh:  TLVTypeSQLActiveHigh,
	ConfigKeyPTTActiveHigh:  TLVTypePTTActiveHigh,
	ConfigKeyOLEDBrightness: TLVTypeOLEDBrightness,
	ConfigKeyOLEDSleepS:     TLVTypeOLEDSleepS,
	ConfigKeyBLEEnabled:     TLVTypeBLEEnabled,
	ConfigKeyBLEKey:         TLVTypeBLEKey,
	ConfigKeyPttToggleMode:  TLVTypePttToggleMode,
	ConfigKeyVolDownAsPtt:   TLVTypeVolDownAsPtt,
	ConfigKeySpeakerphone:   TLVTypeSpeakerphone,
	ConfigKeyRogerBeep:      TLVTypeRogerBeep,
	ConfigKeyTtsEnabled:     TLVTypeTtsEnabled,
	ConfigKeyTotSeconds:     TLVTypeTotSeconds,
}

const (
	deviceConfigProfileSA818          = "sa818-radio-v1"
	deviceConfigProfileBoxV1EXAudio   = "esp32-no-radio-audio-v1"
	deviceConfigProfileBox32ANARadio  = "box32-ana-radio-v1"
	deviceConfigProfileBox32ANAEAudio = "box32-ana-e-audio-v1"
	deviceConfigProfileNetRadio       = "netradio-v1"
)

var deviceConfigProfileAllowedKeys = map[string]map[string]struct{}{
	deviceConfigProfileSA818: {
		"rx_freq":            {},
		"tx_freq":            {},
		"rx_ctcss":           {},
		"tx_ctcss":           {},
		ConfigKeyRxToneMode:  {},
		ConfigKeyRxToneValue: {},
		ConfigKeyTxToneMode:  {},
		ConfigKeyTxToneValue: {},
		"sql_level":          {},
		"power_level":        {},
		"tx_bandwidth":       {},
		ConfigKeyADCGainDB:   {},
		ConfigKeyADCVolume:   {},
		ConfigKeyDACVolume:   {},
	},
	deviceConfigProfileBoxV1EXAudio: {
		ConfigKeyADCGainDB:     {},
		ConfigKeyADCVolume:     {},
		ConfigKeyDACVolume:     {},
		ConfigKeySQLActiveHigh: {},
		ConfigKeyPTTActiveHigh: {},
	},
	deviceConfigProfileBox32ANARadio: {
		"rx_freq":               {},
		"tx_freq":               {},
		"rx_ctcss":              {},
		"tx_ctcss":              {},
		ConfigKeyRxToneMode:     {},
		ConfigKeyRxToneValue:    {},
		ConfigKeyTxToneMode:     {},
		ConfigKeyTxToneValue:    {},
		"sql_level":             {},
		"power_level":           {},
		"tx_bandwidth":          {},
		ConfigKeyADCGainDB:      {},
		ConfigKeyADCVolume:      {},
		ConfigKeyDACVolume:      {},
		ConfigKeyOLEDBrightness: {},
		ConfigKeyOLEDSleepS:     {},
		ConfigKeyBLEEnabled:     {},
		ConfigKeyBLEKey:         {},
	},
	deviceConfigProfileBox32ANAEAudio: {
		ConfigKeyADCGainDB:      {},
		ConfigKeyADCVolume:      {},
		ConfigKeyDACVolume:      {},
		ConfigKeyOLEDBrightness: {},
		ConfigKeyOLEDSleepS:     {},
		ConfigKeyBLEEnabled:     {},
		ConfigKeyBLEKey:         {},
	},
	deviceConfigProfileNetRadio: {
		ConfigKeyDACVolume:     {},
		ConfigKeyPttToggleMode: {},
		ConfigKeyVolDownAsPtt:  {},
		ConfigKeySpeakerphone:  {},
		ConfigKeyRogerBeep:     {},
		ConfigKeyTtsEnabled:    {},
		ConfigKeyTotSeconds:    {},
	},
}

func resolveDeviceConfigProfile(dev *models.Device) string {
	if dev == nil {
		return ""
	}
	return DeviceConfigProfile(int(dev.RuntimeSnapshot().DevModel))
}

// DeviceConfigProfile describes the capabilities currently reported by hardware.
func DeviceConfigProfile(devModel int) string {
	switch devModel {
	case int(protocol.DraARLDevModelBoxV1RF):
		return deviceConfigProfileSA818
	case int(protocol.DraARLDevModelBoxV1EX):
		return deviceConfigProfileBoxV1EXAudio
	case int(protocol.DraARLDevModelBox32ANA):
		return deviceConfigProfileBox32ANARadio
	case int(protocol.DraARLDevModelBox32ANAE):
		return deviceConfigProfileBox32ANAEAudio
	case int(protocol.DraARLDevModelNetRadio):
		return deviceConfigProfileNetRadio
	default:
		return ""
	}
}

func DeviceConfigKeys(devModel int) []string {
	keys := make([]string, 0)
	for key := range deviceConfigProfileAllowedKeys[DeviceConfigProfile(devModel)] {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// FilterDeviceConfigs omits inactive capabilities without deleting their stored values.
func FilterDeviceConfigs(devModel int, configs map[string]string) map[string]string {
	filtered := make(map[string]string)
	allowed := deviceConfigProfileAllowedKeys[DeviceConfigProfile(devModel)]
	for key, value := range buildConfigSnapshot(configs) {
		if _, ok := allowed[key]; ok {
			filtered[key] = value
		}
	}
	return filtered
}

func filterConfigsForDevice(dev *models.Device, configs map[string]string) map[string]string {
	configs = filterSendableConfigs(NormalizeDeviceConfigs(configs))
	if len(configs) == 0 {
		return configs
	}

	profile := resolveDeviceConfigProfile(dev)
	allowedKeys, ok := deviceConfigProfileAllowedKeys[profile]
	if !ok {
		return map[string]string{}
	}

	filtered := make(map[string]string, len(configs))
	for key, value := range configs {
		if _, allowed := allowedKeys[key]; !allowed {
			continue
		}
		filtered[key] = value
	}
	return filtered
}

// TLV 长度定义
var tlvLengthMap = map[byte]int{
	TLVTypeRxFreq:         8,
	TLVTypeTxFreq:         8,
	TLVTypeRxCtcss:        4,
	TLVTypeTxCtcss:        4,
	TLVTypeSqlLevel:       1,
	TLVTypePowerLevel:     1,
	TLVTypeTxBandwidth:    1,
	TLVTypeRxToneMode:     1,
	TLVTypeRxToneValue:    8,
	TLVTypeTxToneMode:     1,
	TLVTypeTxToneValue:    8,
	TLVTypeTimestamp:      8,
	TLVTypeADCGainDB:      1,
	TLVTypeADCVolume:      1,
	TLVTypeDACVolume:      1,
	TLVTypeSQLActiveHigh:  1,
	TLVTypePTTActiveHigh:  1,
	TLVTypeOLEDBrightness: 1,
	TLVTypeOLEDSleepS:     2,
	TLVTypeBLEEnabled:     1,
	TLVTypeBLEKey:         1,
	TLVTypePttToggleMode:  1,
	TLVTypeVolDownAsPtt:   1,
	TLVTypeSpeakerphone:   1,
	TLVTypeRogerBeep:      1,
	TLVTypeTtsEnabled:     1,
	TLVTypeTotSeconds:     1,
}

// DeviceConfig 设备配置结构体（用于内存表示）
type DeviceConfig struct {
	RxFreq        uint64  // 接收频率 (Hz)
	TxFreq        uint64  // 发射频率 (Hz)
	RxCtcss       float32 // 接收亚音 (Hz, 0=关闭)
	TxCtcss       float32 // 发射亚音 (Hz, 0=关闭)
	SqlLevel      uint8   // 静噪等级 (0-8)
	PowerLevel    uint8   // 功率等级 (1=低, 3=高；历史 2 兼容映射为高)
	TxBandwidth   uint8   // 发射带宽 (1=窄带, 2=宽带)
	ADCGainDB     uint8   // ADC 增益 (0-24 dB，3 dB 步进)
	ADCVolume     uint8   // ADC 音量 (0-100)
	DACVolume     uint8   // DAC 音量 (0-100)
	SQLActiveHigh uint8   // SQL 触发极性 (0=低有效,1=高有效)
	PTTActiveHigh uint8   // PTT 激活极性 (0=低有效,1=高有效)
}

// ==========================================
// TLV 编解码函数
// ==========================================

// encodeTLV 将配置 map 编码为 TLV 格式的 []byte
// 返回: 完整的 TLV 列表（不含 DATA[0] 和 DATA[1]）以及实际编码数量
func encodeTLV(configs map[string]string) ([]byte, int) {
	if len(configs) == 0 {
		return nil, 0
	}

	configs = NormalizeDeviceConfigs(configs)

	// 对 key 排序以确保编码顺序确定性，防止不同执行产生不同结果
	keys := make([]string, 0, len(configs))
	for key := range configs {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	// 预估容量：最多 7 个配置项，每个最大 10 字节 (1+1+8)
	result := make([]byte, 0, len(configs)*10)
	count := 0

	for _, key := range keys {
		value := strings.TrimSpace(configs[key])
		if value == "" {
			continue
		}

		tlvType, ok := keyToTlvTypeMap[key]
		if !ok {
			continue // 忽略未知的配置键
		}

		length, ok := tlvLengthMap[tlvType]
		if !ok || length < 0 || length > 255 {
			continue
		}

		// 编码 TLV
		result = append(result, tlvType)      // Type (1 byte)
		result = append(result, byte(length)) // #nosec G115 -- Protocol fixed-width values are range checked or intentionally encode signed timestamp bits.

		// Value (N bytes)
		valueBytes, ok := encodeTLVValue(tlvType, value)
		if !ok {
			// 回滚本次 TLV 头，避免写入不可解析的条目
			result = result[:len(result)-2]
			continue
		}
		result = append(result, valueBytes...)
		count++
	}

	return result, count
}

// encodeTLVValue 编码单个 TLV 值
func encodeTLVValue(tlvType byte, value string) ([]byte, bool) {
	switch tlvType {
	case TLVTypeRxFreq, TLVTypeTxFreq:
		// 8 bytes, big-endian uint64
		var freq uint64
		if _, err := fmt.Sscanf(value, "%d", &freq); err != nil {
			return nil, false
		}
		buf := make([]byte, 8)
		binary.BigEndian.PutUint64(buf, freq)
		return buf, true

	case TLVTypeRxCtcss, TLVTypeTxCtcss:
		// 4 bytes, big-endian float32
		var ctcss float64
		if _, err := fmt.Sscanf(value, "%f", &ctcss); err != nil {
			return nil, false
		}
		buf := make([]byte, 4)
		binary.BigEndian.PutUint32(buf, math.Float32bits(float32(ctcss)))
		return buf, true

	case TLVTypeSqlLevel, TLVTypePowerLevel, TLVTypeTxBandwidth,
		TLVTypeADCGainDB, TLVTypeADCVolume, TLVTypeDACVolume,
		TLVTypeSQLActiveHigh, TLVTypePTTActiveHigh,
		TLVTypeOLEDBrightness, TLVTypeBLEEnabled, TLVTypeBLEKey,
		TLVTypePttToggleMode, TLVTypeVolDownAsPtt, TLVTypeSpeakerphone,
		TLVTypeRogerBeep, TLVTypeTtsEnabled, TLVTypeTotSeconds:
		// 1 byte, uint8
		var val uint8
		if _, err := fmt.Sscanf(value, "%d", &val); err != nil {
			return nil, false
		}
		return []byte{val}, true

	case TLVTypeOLEDSleepS:
		// 2 bytes, big-endian uint16
		var val uint16
		if _, err := fmt.Sscanf(value, "%d", &val); err != nil {
			return nil, false
		}
		buf := make([]byte, 2)
		binary.BigEndian.PutUint16(buf, val)
		return buf, true

	case TLVTypeRxToneMode, TLVTypeTxToneMode:
		mode := normalizeToneMode(value)
		if mode == "" && strings.TrimSpace(value) != "0" {
			return nil, false
		}
		return []byte{toneModeToByte(value)}, true

	case TLVTypeRxToneValue, TLVTypeTxToneValue:
		buf := make([]byte, tlvLengthMap[tlvType])
		copy(buf, []byte(strings.TrimSpace(value)))
		return buf, true

	case TLVTypeTimestamp:
		// 8 bytes, big-endian int64 (Unix毫秒)
		var ts int64
		if _, err := fmt.Sscanf(value, "%d", &ts); err != nil {
			return nil, false
		}
		buf := make([]byte, 8)
		binary.BigEndian.PutUint64(buf, uint64(ts)) // #nosec G115 -- Protocol fixed-width values are range checked or intentionally encode signed timestamp bits.
		return buf, true

	default:
		return nil, false
	}
}

// decodeTLV 将 TLV 格式的 []byte 解码为配置 map
// 输入: DATA[2:] 开始的 TLV 列表（跳过 DATA[0] 和 DATA[1]）
func decodeTLV(data []byte) map[string]string {
	result := make(map[string]string)

	if len(data) == 0 {
		return result
	}

	offset := 0
	for offset < len(data) {
		if offset+2 > len(data) {
			break // 剩余字节不足以解析 TLV 头
		}

		tlvType := data[offset]
		length := int(data[offset+1]) // #nosec G602 -- The loop checks offset+2 against the datagram length before reading the TLV header.
		offset += 2

		key, knownType := tlvTypeToKeyMap[tlvType]
		if offset+length > len(data) {
			// 读取失败直接回填空值，避免保留陈旧数据。
			if knownType {
				result[key] = ""
			}
			break
		}

		valueBytes := data[offset : offset+length]
		offset += length

		if !knownType {
			continue // 忽略未知的 TLV Type
		}

		if expectedLen, ok := tlvLengthMap[tlvType]; ok && expectedLen != length {
			result[key] = ""
			continue
		}

		value, ok := decodeTLVValue(tlvType, valueBytes)
		if !ok {
			result[key] = ""
			continue
		}
		result[key] = value
	}

	return NormalizeDeviceConfigs(result)
}

// decodeTLVValue 解码单个 TLV 值
func decodeTLVValue(tlvType byte, data []byte) (string, bool) {
	switch tlvType {
	case TLVTypeRxFreq, TLVTypeTxFreq:
		// 8 bytes, big-endian uint64
		if len(data) != 8 {
			return "", false
		}
		freq := binary.BigEndian.Uint64(data)
		return fmt.Sprintf("%d", freq), true

	case TLVTypeRxCtcss, TLVTypeTxCtcss:
		// 4 bytes, big-endian float32
		if len(data) != 4 {
			return "", false
		}
		ctcss := math.Float32frombits(binary.BigEndian.Uint32(data))
		if math.IsNaN(float64(ctcss)) || math.IsInf(float64(ctcss), 0) {
			return "", false
		}
		return fmt.Sprintf("%.1f", ctcss), true

	case TLVTypeSqlLevel, TLVTypePowerLevel, TLVTypeTxBandwidth,
		TLVTypeADCGainDB, TLVTypeADCVolume, TLVTypeDACVolume,
		TLVTypeSQLActiveHigh, TLVTypePTTActiveHigh:
		// 1 byte, uint8
		if len(data) != 1 {
			return "", false
		}
		return fmt.Sprintf("%d", data[0]), true

	case TLVTypeOLEDBrightness:
		if len(data) != 1 || data[0] < OLEDBrightnessMin || data[0] > OLEDBrightnessMax {
			return "", false
		}
		return fmt.Sprintf("%d", data[0]), true

	case TLVTypeOLEDSleepS:
		if len(data) != 2 {
			return "", false
		}
		sleepS := binary.BigEndian.Uint16(data)
		if sleepS > OLEDSleepMaxS {
			return "", false
		}
		return fmt.Sprintf("%d", sleepS), true

	case TLVTypeBLEEnabled:
		if len(data) != 1 || data[0] > 1 {
			return "", false
		}
		return fmt.Sprintf("%d", data[0]), true

	case TLVTypePttToggleMode, TLVTypeVolDownAsPtt, TLVTypeSpeakerphone,
		TLVTypeRogerBeep, TLVTypeTtsEnabled:
		if len(data) != 1 || data[0] > 1 {
			return "", false
		}
		return fmt.Sprintf("%d", data[0]), true

	case TLVTypeTotSeconds:
		if len(data) != 1 || int(data[0]) < TotMinSeconds || int(data[0]) > TotMaxSeconds {
			return "", false
		}
		return fmt.Sprintf("%d", data[0]), true

	case TLVTypeBLEKey:
		if len(data) != 1 || !IsValidBLEKey(uint64(data[0])) {
			return "", false
		}
		return fmt.Sprintf("%d", data[0]), true

	case TLVTypeRxToneMode, TLVTypeTxToneMode:
		if len(data) != 1 {
			return "", false
		}
		if data[0] > 3 {
			return "", false
		}
		return byteToToneMode(data[0]), true

	case TLVTypeRxToneValue, TLVTypeTxToneValue:
		return strings.TrimSpace(string(bytes.TrimRight(data, "\x00"))), true

	case TLVTypeTimestamp:
		// 8 bytes, big-endian int64 (Unix毫秒)
		if len(data) != 8 {
			return "", false
		}
		ts := int64(binary.BigEndian.Uint64(data)) // #nosec G115 -- Protocol fixed-width values are range checked or intentionally encode signed timestamp bits.
		return fmt.Sprintf("%d", ts), true

	default:
		return "", false
	}
}

// buildConfigSnapshot keeps only actual reported values. Missing fields must
// never become defaults that overwrite settings when hardware capabilities change.
func buildConfigSnapshot(configs map[string]string) map[string]string {
	snapshot := make(map[string]string, len(configs))
	for key, value := range configs {
		if _, ok := keyToTlvTypeMap[key]; ok && strings.TrimSpace(value) != "" {
			snapshot[key] = value
		}
	}
	return NormalizeDeviceConfigs(snapshot)
}

func filterSendableConfigs(configs map[string]string) map[string]string {
	filtered := make(map[string]string, len(configs))
	for key, value := range configs {
		if key == "timestamp" {
			continue
		}
		if _, ok := keyToTlvTypeMap[key]; !ok {
			continue
		}
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		filtered[key] = trimmed
	}
	return filtered
}

// ==========================================
// Config 包构建函数
// ==========================================

// buildConfigQueryPacket 构建配置查询包 (DATA[0] = 0x01)
func buildConfigQueryPacket() []byte {
	return []byte{ConfigTypeQuery}
}

// buildConfigSetPacket 构建配置下发/上报包 (DATA[0] = 0x02)
// configs: 要下发的配置项 map
func buildConfigSetPacket(configs map[string]string) []byte {
	if len(configs) == 0 {
		return []byte{ConfigTypeSet, 0x00}
	}

	tlvData, itemCount := encodeTLV(configs)
	result := make([]byte, 2+len(tlvData))
	result[0] = ConfigTypeSet
	if itemCount < 0 || itemCount > 255 {
		return []byte{ConfigTypeSet, 0x00}
	}
	result[1] = byte(itemCount) // 配置项数量
	copy(result[2:], tlvData)

	return result
}

// buildTimeSyncPacket 构建时间同步包 (DATA[0] = 0x03)
func buildTimeSyncPacket() []byte {
	result := make([]byte, 10)
	result[0] = ConfigTypeTimeSync
	timestamp := time.Now().UnixMilli()
	binary.BigEndian.PutUint64(result[2:10], uint64(timestamp))
	return result
}

// ==========================================
// 配置同步核心函数
// ==========================================

const deviceConfigDeliveryTimeout = 3 * time.Second

func encodeDeviceConfigPacket(dev *models.Device, data []byte) ([]byte, error) {
	if dev == nil {
		return nil, fmt.Errorf("device not ready")
	}
	state := dev.RuntimeSnapshot()
	if state.ID <= 0 || !protocol.IsValidNormalSSID(state.SSID) {
		return nil, fmt.Errorf("device not ready")
	}
	return protocol.EncodeDraARLv1(
		state.Username,
		"",
		state.SSID,
		protocol.DraARLTypeConfig,
		0,
		0,
		state.CallSign,
		data,
	), nil
}

func sendDeviceConfigPacket(dev *models.Device, packet []byte) error {
	if dev == nil || len(packet) < protocol.DraARLv1HeaderSize {
		return fmt.Errorf("device not ready")
	}
	state := dev.RuntimeSnapshot()
	if state.UDPAddr == nil || globalConn == nil {
		return fmt.Errorf("device not ready")
	}
	if _, err := globalConn.WriteToUDP(packet, state.UDPAddr); err != nil {
		return fmt.Errorf("send config failed: %w", err)
	}
	return nil
}

// sendConfigToDevice 向设备下发配置
// 仅下发指定的配置项（动态下发）
func sendConfigToDevice(dev *models.Device, configs map[string]string) error {
	if dev == nil {
		return fmt.Errorf("device not ready")
	}

	configs = filterConfigsForDevice(dev, configs)
	if len(configs) == 0 {
		return nil // 无配置需要下发
	}

	packet, err := encodeDeviceConfigPacket(dev, buildConfigSetPacket(configs))
	if err != nil {
		return err
	}
	if err := sendDeviceConfigPacket(dev, packet); err != nil {
		return err
	}

	state := dev.RuntimeSnapshot()
	log.Printf("[CONFIG] 发送配置到设备 %s-%d: %d 项", state.CallSign, state.SSID, len(configs))
	return nil
}

// queryDeviceConfig 向设备发送配置查询请求
func queryDeviceConfig(dev *models.Device) error {
	packet, err := encodeDeviceConfigPacket(dev, buildConfigQueryPacket())
	if err != nil {
		return err
	}
	if err := sendDeviceConfigPacket(dev, packet); err != nil {
		return fmt.Errorf("send query failed: %w", err)
	}

	state := dev.RuntimeSnapshot()
	log.Printf("[CONFIG] 发送配置查询到设备 %s-%d", state.CallSign, state.SSID)
	return nil
}

// sendTimeSync 向设备发送时间同步
func sendTimeSync(dev *models.Device) error {
	packet, err := encodeDeviceConfigPacket(dev, buildTimeSyncPacket())
	if err != nil {
		return err
	}
	if err := sendDeviceConfigPacket(dev, packet); err != nil {
		return fmt.Errorf("send time sync failed: %w", err)
	}

	state := dev.RuntimeSnapshot()
	log.Printf("[CONFIG] 发送时间同步到设备 %s-%d", state.CallSign, state.SSID)
	return nil
}

func syncDeviceConfigAsync(dev *models.Device) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[CONFIG] 异步配置同步 panic: %v", r)
			}
		}()
		SyncDeviceConfig(dev)
	}()
}

// SyncDeviceConfig 设备上线时同步配置。
// 数据库中有配置则下发，否则查询设备；两种情况最后都会发送时间同步包。
func SyncDeviceConfig(dev *models.Device) {
	if dev == nil {
		return
	}

	repo := gormdb.NewDeviceConfigRepository()
	hasConfigs, err := repo.HasDeviceConfigs(dev.ID)
	if err != nil {
		log.Printf("[CONFIG] 查询设备配置失败: %v", err)
		return
	}

	if hasConfigs {
		// 数据库中有配置记录，下发配置到设备
		configs, err := repo.GetDeviceConfigs(dev.ID)
		if err != nil {
			log.Printf("[CONFIG] 获取设备配置失败: %v", err)
			return
		}
		configs = buildConfigSnapshot(configs)

		// 按设备能力过滤，只下发当前设备支持的参数
		paramConfigs := filterConfigsForDevice(dev, configs)

		if len(paramConfigs) > 0 {
			if err := sendConfigToDevice(dev, paramConfigs); err != nil {
				log.Printf("[CONFIG] 下发配置失败: %v", err)
			}
		}
		if len(paramConfigs) < len(deviceConfigProfileAllowedKeys[resolveDeviceConfigProfile(dev)]) {
			if err := queryDeviceConfig(dev); err != nil {
				log.Printf("[CONFIG] 查询新增设备能力失败: %v", err)
			}
		}
	} else {
		// 数据库中没有配置记录，发送查询请求
		if err := queryDeviceConfig(dev); err != nil {
			log.Printf("[CONFIG] 发送查询请求失败: %v", err)
		}
	}

	// 无论是否有配置，都发送时间同步包
	if err := sendTimeSync(dev); err != nil {
		log.Printf("[CONFIG] 发送时间同步失败: %v", err)
	}
}

// HandleDeviceConfigReport 处理设备上报的配置
// 解析 TLV 数据，与数据库比对，存储变化的配置
// 处理完成后发送时间同步包作为 ACK
func HandleDeviceConfigReport(dev *models.Device, data []byte) {
	if dev == nil {
		return
	}
	packet, err := SaveDeviceConfigReportAndBuildAck(dev.ID, data)
	if err != nil {
		log.Printf("[CONFIG] 保存设备配置失败: %v", err)
		return
	}
	if err := sendDeviceConfigPacket(dev, packet); err != nil {
		log.Printf("[CONFIG] 发送时间同步ACK失败: %v", err)
	}
}

// SendConfigToDeviceByID 通过设备ID发送配置（供 API 调用）
func SendConfigToDeviceByID(deviceID int, configs map[string]string) error {
	// 从内存查找设备
	dev := GetDeviceByID(deviceID)
	if dev == nil {
		return fmt.Errorf("device not found")
	}

	if !dev.RuntimeSnapshot().ISOnline {
		return fmt.Errorf("device is offline")
	}

	return sendConfigToDevice(dev, configs)
}

// GetDeviceConfigsFromDB 从数据库获取设备配置（供 API 调用）
func GetDeviceConfigsFromDB(deviceID int) (map[string]string, error) {
	device, err := gormdb.NewDeviceRepository().GetDeviceByID(deviceID)
	if err != nil {
		return nil, err
	}
	repo := gormdb.NewDeviceConfigRepository()
	configs, err := repo.GetDeviceConfigs(deviceID)
	if err != nil {
		return nil, err
	}
	if len(configs) == 0 {
		return map[string]string{}, nil
	}
	return FilterDeviceConfigs(device.DevModel, configs), nil
}

// SaveDeviceConfigsToDB 保存设备配置到数据库（供 API 调用）
// 同时如果设备在线，则下发配置
func SaveDeviceConfigsToDB(deviceID int, configs map[string]string) error {
	repo := gormdb.NewDeviceConfigRepository()
	configs = NormalizeDeviceConfigs(configs)

	// 保存到数据库
	if err := repo.SetDeviceConfigs(deviceID, configs); err != nil {
		return err
	}

	// 如果设备在线，下发配置
	dev := GetDeviceByID(deviceID)
	if dev != nil && dev.RuntimeSnapshot().ISOnline {
		if err := sendConfigToDevice(dev, configs); err != nil {
			log.Printf("[CONFIG] 下发配置到在线设备失败: %v", err)
			// 不返回错误，因为数据库已保存成功
		}
	}

	return nil
}

// SaveDeviceConfigReportAndBuildAck persists a native device report and returns its time-sync acknowledgement.
func SaveDeviceConfigReportAndBuildAck(deviceID int, data []byte) ([]byte, error) {
	dev := GetDeviceByID(deviceID)
	if dev == nil || !protocol.IsValidNormalSSID(dev.RuntimeSnapshot().SSID) {
		return nil, fmt.Errorf("device not found")
	}
	if len(data) < 2 || data[0] != ConfigTypeSet {
		return nil, fmt.Errorf("invalid device config report")
	}
	configs := filterConfigsForDevice(dev, buildConfigSnapshot(decodeTLV(data[2:])))
	if err := gormdb.NewDeviceConfigRepository().SetDeviceConfigs(dev.ID, configs); err != nil {
		return nil, err
	}
	state := dev.RuntimeSnapshot()
	log.Printf("[CONFIG] 设备 %s-%d 上报配置，已更新 %d 项", state.CallSign, state.SSID, len(configs))
	return encodeDeviceConfigPacket(dev, buildTimeSyncPacket())
}
