package udphub

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	ToneModeOff    = "off"
	ToneModeCTCSS  = "ctcss"
	ToneModeCDCSSN = "cdcss_n"
	ToneModeCDCSSI = "cdcss_i"

	ConfigKeyRxToneMode  = "rx_tone_mode"
	ConfigKeyRxToneValue = "rx_tone_value"
	ConfigKeyTxToneMode  = "tx_tone_mode"
	ConfigKeyTxToneValue = "tx_tone_value"

	ConfigKeyADCGainDB      = "adc_gain_db"
	ConfigKeyADCVolume      = "adc_volume"
	ConfigKeyDACVolume      = "dac_volume"
	ConfigKeySQLActiveHigh  = "sql_active_high"
	ConfigKeyPTTActiveHigh  = "ptt_active_high"
	ConfigKeyOLEDBrightness = "oled_brightness"
	ConfigKeyOLEDSleepS     = "oled_sleep_s"
	ConfigKeyBLEEnabled     = "ble_enabled"
	ConfigKeyBLEKey         = "ble_key"
	ConfigKeyPttToggleMode  = "ptt_toggle_mode"
	ConfigKeyVolDownAsPtt   = "vol_down_as_ptt"
	ConfigKeySpeakerphone   = "speakerphone"
	ConfigKeyRogerBeep      = "roger_beep"
	ConfigKeyTtsEnabled     = "tts_enabled"
	ConfigKeyTotSeconds     = "tot_seconds"
	ADCGainMinDB            = 0
	ADCGainMaxDB            = 24
	ADCGainStepDB           = 3
	ADCGainDefaultDB        = 18
	AudioVolumeMin          = 0
	AudioVolumeMax          = 100
	ADCVolumeDefault        = 100
	DACVolumeDefault        = 80
	SQLActiveHighDefault    = false
	PTTActiveHighDefault    = false
	OLEDBrightnessMin       = 10
	OLEDBrightnessMax       = 100
	OLEDBrightnessStep      = 10
	OLEDBrightnessDefault   = 50
	OLEDSleepMinS           = 0
	OLEDSleepMaxS           = 600
	OLEDSleepStepS          = 15
	OLEDSleepDefaultS       = 0
	BLEEnabledDefault       = false
	BLEKeyDefault           = 104 // F13 (0x68)
	PttToggleModeDefault    = false
	VolDownAsPttDefault     = false
	SpeakerphoneDefault     = true
	RogerBeepDefault        = true
	TtsEnabledDefault       = true
	TotMinSeconds           = 15
	TotMaxSeconds           = 180
	TotDefaultSeconds       = 60
)

// IsValidBLEKey reports whether key is an allowed USB HID keyboard usage ID for Box32 BLE PTT.
func IsValidBLEKey(key uint64) bool {
	return (key >= 0x04 && key <= 0x2C) ||
		(key >= 0x3A && key <= 0x45) ||
		(key >= 0x4F && key <= 0x52) ||
		(key >= 0x68 && key <= 0x73)
}

var dcsTonePattern = regexp.MustCompile(`^(\d{3})([NI])$`)

// NormalizeDeviceConfigs 统一设备配置的存储与回显格式。
// 当前策略：
// 1. 新字段 rx/tx_tone_mode + rx/tx_tone_value 作为唯一可信表达。
// 2. 旧字段 rx/tx_ctcss 只作为镜像输出，不再反向推导新字段。
// 3. 若历史数据缺少新字段，则保持空值/原值，等待后续用户保存时覆盖。
func NormalizeDeviceConfigs(configs map[string]string) map[string]string {
	if len(configs) == 0 {
		return map[string]string{}
	}

	normalized := make(map[string]string, len(configs)+4)
	for key, value := range configs {
		if strings.HasPrefix(key, "rf_guard_") {
			continue // Obsolete settings are ignored, including legacy stored values.
		}
		normalized[key] = strings.TrimSpace(value)
	}

	if hasAnyConfigKey(normalized, ConfigKeyRxToneMode, ConfigKeyRxToneValue) {
		normalizeToneConfig(normalized, "rx")
	}
	if hasAnyConfigKey(normalized, ConfigKeyTxToneMode, ConfigKeyTxToneValue) {
		normalizeToneConfig(normalized, "tx")
	}

	if value, ok := normalized["sql_level"]; ok {
		normalized["sql_level"] = normalizeSQLLevel(value)
	}
	if value, ok := normalized["power_level"]; ok {
		normalized["power_level"] = normalizePowerLevel(value)
	}
	if value, ok := normalized["tx_bandwidth"]; ok {
		normalized["tx_bandwidth"] = normalizeBandwidthLevel(value)
	}
	if value, ok := normalized[ConfigKeyADCGainDB]; ok {
		normalized[ConfigKeyADCGainDB] = normalizeADCGainDB(value)
	}
	if value, ok := normalized[ConfigKeyADCVolume]; ok {
		normalized[ConfigKeyADCVolume] = normalizeAudioVolume(value, ADCVolumeDefault)
	}
	if value, ok := normalized[ConfigKeyDACVolume]; ok {
		normalized[ConfigKeyDACVolume] = normalizeAudioVolume(value, DACVolumeDefault)
	}
	if value, ok := normalized[ConfigKeySQLActiveHigh]; ok {
		normalized[ConfigKeySQLActiveHigh] = normalizeActiveHigh(value, SQLActiveHighDefault)
	}
	if value, ok := normalized[ConfigKeyPTTActiveHigh]; ok {
		normalized[ConfigKeyPTTActiveHigh] = normalizeActiveHigh(value, PTTActiveHighDefault)
	}
	if value, ok := normalized[ConfigKeyOLEDBrightness]; ok {
		normalized[ConfigKeyOLEDBrightness] = normalizeOLEDBrightness(value)
	}
	if value, ok := normalized[ConfigKeyOLEDSleepS]; ok {
		normalized[ConfigKeyOLEDSleepS] = normalizeOLEDSleepS(value)
	}
	if value, ok := normalized[ConfigKeyBLEEnabled]; ok {
		normalized[ConfigKeyBLEEnabled] = normalizeActiveHigh(value, BLEEnabledDefault)
	}
	if value, ok := normalized[ConfigKeyBLEKey]; ok {
		normalized[ConfigKeyBLEKey] = normalizeBLEKey(value)
	}
	if value, ok := normalized[ConfigKeyPttToggleMode]; ok {
		normalized[ConfigKeyPttToggleMode] = normalizeActiveHigh(value, PttToggleModeDefault)
	}
	if value, ok := normalized[ConfigKeyVolDownAsPtt]; ok {
		normalized[ConfigKeyVolDownAsPtt] = normalizeActiveHigh(value, VolDownAsPttDefault)
	}
	if value, ok := normalized[ConfigKeySpeakerphone]; ok {
		normalized[ConfigKeySpeakerphone] = normalizeActiveHigh(value, SpeakerphoneDefault)
	}
	if value, ok := normalized[ConfigKeyRogerBeep]; ok {
		normalized[ConfigKeyRogerBeep] = normalizeActiveHigh(value, RogerBeepDefault)
	}
	if value, ok := normalized[ConfigKeyTtsEnabled]; ok {
		normalized[ConfigKeyTtsEnabled] = normalizeActiveHigh(value, TtsEnabledDefault)
	}
	if value, ok := normalized[ConfigKeyTotSeconds]; ok {
		normalized[ConfigKeyTotSeconds] = normalizeTotSeconds(value)
	}

	return normalized
}

func normalizeToneConfig(configs map[string]string, prefix string) {
	modeKey := prefix + "_tone_mode"
	valueKey := prefix + "_tone_value"
	legacyKey := prefix + "_ctcss"

	mode := normalizeToneMode(configs[modeKey])
	value := strings.TrimSpace(configs[valueKey])
	mode, value = normalizeTonePair(mode, value)

	configs[modeKey] = mode
	configs[valueKey] = value
	configs[legacyKey] = buildLegacyToneValue(mode, value)
}

func hasAnyConfigKey(configs map[string]string, keys ...string) bool {
	for _, key := range keys {
		if _, ok := configs[key]; ok {
			return true
		}
	}
	return false
}

func normalizeTonePair(modeRaw, valueRaw string) (string, string) {
	mode := normalizeToneMode(modeRaw)
	value := strings.TrimSpace(strings.ToUpper(valueRaw))

	if match := dcsTonePattern.FindStringSubmatch(value); len(match) == 3 {
		switch match[2] {
		case "N":
			mode = ToneModeCDCSSN
		case "I":
			mode = ToneModeCDCSSI
		}
		value = match[1]
	}

	if mode == "" {
		return ToneModeOff, "0"
	}

	switch mode {
	case ToneModeOff:
		return ToneModeOff, "0"
	case ToneModeCTCSS:
		if value == "" || value == "0" || value == "OFF" {
			return ToneModeOff, "0"
		}
		if !looksLikeCTCSS(value) {
			return ToneModeOff, "0"
		}
		return ToneModeCTCSS, normalizeCTCSSValue(value)
	case ToneModeCDCSSN, ToneModeCDCSSI:
		dcsValue := normalizeDCSValue(value)
		if dcsValue == "" {
			return ToneModeOff, "0"
		}
		return mode, dcsValue
	default:
		return ToneModeOff, "0"
	}
}

func normalizeToneMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "0":
		return ""
	case ToneModeOff:
		return ToneModeOff
	case ToneModeCTCSS:
		return ToneModeCTCSS
	case ToneModeCDCSSN, "cdcss-n", "cdcssn", "dcsn":
		return ToneModeCDCSSN
	case ToneModeCDCSSI, "cdcss-i", "cdcssi", "dcsi":
		return ToneModeCDCSSI
	default:
		return ""
	}
}

func buildLegacyToneValue(mode, value string) string {
	if mode == ToneModeCTCSS && value != "" && value != "0" {
		return value
	}
	return "0"
}

func looksLikeCTCSS(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false
	}
	parsed, err := strconv.ParseFloat(value, 64)
	return err == nil && parsed > 0
}

func normalizeCTCSSValue(raw string) string {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || parsed <= 0 {
		return "0"
	}
	return fmt.Sprintf("%.1f", parsed)
}

func normalizeDCSValue(raw string) string {
	value := strings.TrimSpace(strings.ToUpper(raw))
	if value == "" || value == "0" || value == "OFF" {
		return ""
	}

	digitsOnly := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, value)
	if digitsOnly == "" {
		return ""
	}

	parsed, err := strconv.Atoi(digitsOnly)
	if err != nil || parsed < 0 || parsed > 999 {
		return ""
	}

	return fmt.Sprintf("%03d", parsed)
}

func normalizeSQLLevel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	value, err := strconv.Atoi(trimmed)
	if err != nil {
		return ""
	}
	if value < 0 {
		value = 0
	}
	if value > 8 {
		value = 8
	}
	return strconv.Itoa(value)
}

func normalizePowerLevel(raw string) string {
	switch strings.TrimSpace(raw) {
	case "":
		return ""
	case "1":
		return "1"
	case "2", "3":
		return "3"
	default:
		return ""
	}
}

func normalizeBandwidthLevel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	switch trimmed {
	case "":
		return ""
	case "1":
		return "1"
	case "2":
		return "2"
	default:
		return ""
	}
}

func normalizeADCGainDB(raw string) string {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		value = ADCGainDefaultDB
	}
	if value < ADCGainMinDB {
		value = ADCGainMinDB
	}
	if value > ADCGainMaxDB {
		value = ADCGainMaxDB
	}
	value = ((value + ADCGainStepDB/2) / ADCGainStepDB) * ADCGainStepDB
	return strconv.Itoa(value)
}

func normalizeAudioVolume(raw string, defaultValue int) string {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		value = defaultValue
	}
	if value < AudioVolumeMin {
		value = AudioVolumeMin
	}
	if value > AudioVolumeMax {
		value = AudioVolumeMax
	}
	return strconv.Itoa(value)
}

func normalizeActiveHigh(raw string, defaultValue bool) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "1", "true", "high", "active_high":
		return "1"
	case "0", "false", "low", "active_low":
		return "0"
	default:
		if defaultValue {
			return "1"
		}
		return "0"
	}
}

func normalizeOLEDBrightness(raw string) string {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		value = OLEDBrightnessDefault
	}
	if value < OLEDBrightnessMin {
		value = OLEDBrightnessMin
	}
	if value > OLEDBrightnessMax {
		value = OLEDBrightnessMax
	}
	value = ((value + OLEDBrightnessStep/2) / OLEDBrightnessStep) * OLEDBrightnessStep
	if value < OLEDBrightnessMin {
		value = OLEDBrightnessMin
	}
	if value > OLEDBrightnessMax {
		value = OLEDBrightnessMax
	}
	return strconv.Itoa(value)
}

func normalizeOLEDSleepS(raw string) string {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		value = OLEDSleepDefaultS
	}
	if value < OLEDSleepMinS {
		value = OLEDSleepMinS
	}
	if value > OLEDSleepMaxS {
		value = OLEDSleepMaxS
	}
	value = ((value + OLEDSleepStepS/2) / OLEDSleepStepS) * OLEDSleepStepS
	if value > OLEDSleepMaxS {
		value = OLEDSleepMaxS
	}
	return strconv.Itoa(value)
}

func normalizeBLEKey(raw string) string {
	value, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 8)
	if err != nil || !IsValidBLEKey(uint64(value)) {
		return strconv.Itoa(BLEKeyDefault)
	}
	return strconv.FormatUint(value, 10)
}

func normalizeTotSeconds(raw string) string {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		value = TotDefaultSeconds
	}
	if value < TotMinSeconds {
		value = TotMinSeconds
	}
	if value > TotMaxSeconds {
		value = TotMaxSeconds
	}
	return strconv.Itoa(value)
}

func toneModeToByte(mode string) byte {
	switch normalizeToneMode(mode) {
	case ToneModeCTCSS:
		return 1
	case ToneModeCDCSSN:
		return 2
	case ToneModeCDCSSI:
		return 3
	default:
		return 0
	}
}

func byteToToneMode(value byte) string {
	switch value {
	case 1:
		return ToneModeCTCSS
	case 2:
		return ToneModeCDCSSN
	case 3:
		return ToneModeCDCSSI
	default:
		return ToneModeOff
	}
}
