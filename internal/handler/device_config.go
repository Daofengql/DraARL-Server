package handler

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	gormdb "draarl/internal/gormdb"
	oplog "draarl/internal/log"
	"draarl/internal/udphub"

	"github.com/gin-gonic/gin"
)

// ============================================================
// 前台设备配置 API（需要二次校验设备归属）
// ============================================================

// GetDeviceConfig 获取设备配置
// GET /api/devices/:id/config
func GetDeviceConfig(c *gin.Context) {
	// 获取设备 ID
	deviceIDStr := c.Param("id")
	deviceID, err := strconv.Atoi(deviceIDStr)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "无效的设备 ID",
		})
		return
	}

	currentUser, ok := requireCurrentUser(c)
	if !ok {
		return
	}

	// 验证设备归属
	repo := gormdb.NewDeviceRepository().WithContext(c.Request.Context())
	device, err := repo.GetDeviceByID(deviceID)
	if err != nil || device == nil {
		writeErrorResponse(c, http.StatusNotFound, gin.H{
			"code":    404,
			"message": "设备不存在",
		})
		return
	}

	// 检查设备归属（必须为设备所有者或管理员）
	if !canManageDevice(currentUser, device) {
		writeErrorResponse(c, http.StatusForbidden, gin.H{
			"code":    http.StatusForbidden,
			"message": "无权访问此设备的配置",
		})
		return
	}

	// 获取设备配置
	configs, err := gormdb.NewDeviceConfigRepository().GetDeviceConfigs(deviceID)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "获取设备配置失败",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":           200,
		"data":           udphub.FilterDeviceConfigs(device.DevModel, configs),
		"dev_model":      device.DevModel,
		"config_profile": udphub.DeviceConfigProfile(device.DevModel),
		"supported_keys": udphub.DeviceConfigKeys(device.DevModel),
	})
}

// UpdateDeviceConfigRequest 更新设备配置请求
type UpdateDeviceConfigRequest struct {
	RxFreq         *string `json:"rx_freq"`         // 接收频率 (Hz)
	TxFreq         *string `json:"tx_freq"`         // 发射频率 (Hz)
	RxCtcss        *string `json:"rx_ctcss"`        // 接收亚音旧字段 (Hz, 0=关闭)
	TxCtcss        *string `json:"tx_ctcss"`        // 发射亚音旧字段 (Hz, 0=关闭)
	RxToneMode     *string `json:"rx_tone_mode"`    // 接收亚音类型 (off/ctcss/cdcss_n/cdcss_i)
	RxToneValue    *string `json:"rx_tone_value"`   // 接收亚音值 (88.5/023)
	TxToneMode     *string `json:"tx_tone_mode"`    // 发射亚音类型 (off/ctcss/cdcss_n/cdcss_i)
	TxToneValue    *string `json:"tx_tone_value"`   // 发射亚音值 (88.5/023)
	SqlLevel       *string `json:"sql_level"`       // 静噪等级 (0-8)
	PowerLevel     *string `json:"power_level"`     // 功率等级 (1=低, 3=高)
	TxBandwidth    *string `json:"tx_bandwidth"`    // 发射带宽 (1=窄带, 2=宽带)
	ADCGainDB      *string `json:"adc_gain_db"`     // ADC 增益 (0-24 dB)
	ADCVolume      *string `json:"adc_volume"`      // ADC 音量 (0-100)
	DACVolume      *string `json:"dac_volume"`      // DAC 音量 (0-100)
	SQLActiveHigh  *string `json:"sql_active_high"` // SQL 触发极性 (0=低有效, 1=高有效)
	PTTActiveHigh  *string `json:"ptt_active_high"` // PTT 激活极性 (0=低有效, 1=高有效)
	OLEDBrightness *string `json:"oled_brightness"` // OLED 亮度 (10-100%, 步进 10)
	OLEDSleepS     *string `json:"oled_sleep_s"`    // OLED 自动息屏秒数 (0-600, 步进 15)
	BLEEnabled     *string `json:"ble_enabled"`     // BLE PTT 开关 (0=关, 1=开)
	BLEKey         *string `json:"ble_key"`         // BLE PTT HID 键码
	PttToggleMode  *string `json:"ptt_toggle_mode"` // 公网机 PTT 模式 (0=按住, 1=点按切换)
	VolDownAsPtt   *string `json:"vol_down_as_ptt"` // 公网机音量下键作 PTT (0=关, 1=开)
	Speakerphone   *string `json:"speakerphone"`    // 公网机外放扬声器 (0=听筒, 1=外放)
	RogerBeep      *string `json:"roger_beep"`      // 公网机提示音 (0=关, 1=开)
	TtsEnabled     *string `json:"tts_enabled"`     // 公网机 TTS 播报 (0=关, 1=开)
	TotSeconds     *string `json:"tot_seconds"`     // 公网机发射限时 (15-180 秒)
}

// UpdateDeviceConfig 更新设备配置
// PUT /api/devices/:id/config
func UpdateDeviceConfig(c *gin.Context) {
	// 获取设备 ID
	deviceIDStr := c.Param("id")
	deviceID, err := strconv.Atoi(deviceIDStr)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "无效的设备 ID",
		})
		return
	}

	currentUser, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	userID := currentUser.ID

	// 验证设备归属
	repo := gormdb.NewDeviceRepository().WithContext(c.Request.Context())
	device, err := repo.GetDeviceByID(deviceID)
	if err != nil || device == nil {
		writeErrorResponse(c, http.StatusNotFound, gin.H{
			"code":    404,
			"message": "设备不存在",
		})
		return
	}

	// 检查设备归属（必须为设备所有者或管理员）
	if !canManageDevice(currentUser, device) {
		writeErrorResponse(c, http.StatusForbidden, gin.H{
			"code":    http.StatusForbidden,
			"message": "无权修改此设备的配置",
		})
		return
	}

	// 解析请求
	var req UpdateDeviceConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "无效的请求参数",
		})
		return
	}

	// 构建配置 map（只包含非空字段）
	configs := make(map[string]string)
	if req.RxFreq != nil {
		configs["rx_freq"] = *req.RxFreq
	}
	if req.TxFreq != nil {
		configs["tx_freq"] = *req.TxFreq
	}
	if req.RxCtcss != nil {
		configs["rx_ctcss"] = *req.RxCtcss
	}
	if req.TxCtcss != nil {
		configs["tx_ctcss"] = *req.TxCtcss
	}
	if req.RxToneMode != nil {
		configs["rx_tone_mode"] = *req.RxToneMode
	}
	if req.RxToneValue != nil {
		configs["rx_tone_value"] = *req.RxToneValue
	}
	if req.TxToneMode != nil {
		configs["tx_tone_mode"] = *req.TxToneMode
	}
	if req.TxToneValue != nil {
		configs["tx_tone_value"] = *req.TxToneValue
	}
	if req.SqlLevel != nil {
		configs["sql_level"] = *req.SqlLevel
	}
	if req.PowerLevel != nil {
		configs["power_level"] = *req.PowerLevel
	}
	if req.TxBandwidth != nil {
		configs["tx_bandwidth"] = *req.TxBandwidth
	}
	if req.ADCGainDB != nil {
		configs[udphub.ConfigKeyADCGainDB] = *req.ADCGainDB
	}
	if req.ADCVolume != nil {
		configs[udphub.ConfigKeyADCVolume] = *req.ADCVolume
	}
	if req.DACVolume != nil {
		configs[udphub.ConfigKeyDACVolume] = *req.DACVolume
	}
	if req.SQLActiveHigh != nil {
		configs[udphub.ConfigKeySQLActiveHigh] = *req.SQLActiveHigh
	}
	if req.PTTActiveHigh != nil {
		configs[udphub.ConfigKeyPTTActiveHigh] = *req.PTTActiveHigh
	}
	if req.OLEDBrightness != nil {
		configs[udphub.ConfigKeyOLEDBrightness] = *req.OLEDBrightness
	}
	if req.OLEDSleepS != nil {
		configs[udphub.ConfigKeyOLEDSleepS] = *req.OLEDSleepS
	}
	if req.BLEEnabled != nil {
		configs[udphub.ConfigKeyBLEEnabled] = *req.BLEEnabled
	}
	if req.BLEKey != nil {
		configs[udphub.ConfigKeyBLEKey] = *req.BLEKey
	}
	if req.PttToggleMode != nil {
		configs[udphub.ConfigKeyPttToggleMode] = *req.PttToggleMode
	}
	if req.VolDownAsPtt != nil {
		configs[udphub.ConfigKeyVolDownAsPtt] = *req.VolDownAsPtt
	}
	if req.Speakerphone != nil {
		configs[udphub.ConfigKeySpeakerphone] = *req.Speakerphone
	}
	if req.RogerBeep != nil {
		configs[udphub.ConfigKeyRogerBeep] = *req.RogerBeep
	}
	if req.TtsEnabled != nil {
		configs[udphub.ConfigKeyTtsEnabled] = *req.TtsEnabled
	}
	if req.TotSeconds != nil {
		configs[udphub.ConfigKeyTotSeconds] = *req.TotSeconds
	}

	if len(configs) == 0 {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "未提供任何配置项",
		})
		return
	}
	if unsupported := unsupportedDeviceConfigKeys(device.DevModel, configs); len(unsupported) > 0 {
		writeErrorResponse(c, http.StatusConflict, gin.H{"code": 409, "message": "设备能力已变化，请重新加载配置", "dev_model": device.DevModel, "unsupported_keys": unsupported})
		return
	}

	// 【配置校验】非法值原样入库并下发会导致设备异常
	if err := validateDeviceConfigValues(configs); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "配置值不合法: " + err.Error(),
		})
		return
	}

	// 保存配置到数据库（如果设备在线会自动下发）
	if err := udphub.SaveDeviceConfigsToDB(deviceID, configs); err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "保存配置失败",
		})
		return
	}

	// 记录审计日志
	operatorID, operatorName, operatorCallSign := getDeviceConfigAuditOperator(c, userID)
	configKeys := make([]string, 0, len(configs))
	for k := range configs {
		configKeys = append(configKeys, k)
	}
	oplog.AddLog(
		fmt.Sprintf("更新设备配置: device_id=%d, owner_id=%d, config_keys=%v", deviceID, device.OwnerID, configKeys),
		"device_config_update",
		operatorID,
		operatorName,
		operatorCallSign,
		c.ClientIP(),
	)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "配置已保存",
		"data":    configs,
	})
}

func unsupportedDeviceConfigKeys(devModel int, configs map[string]string) []string {
	allowed := make(map[string]bool)
	for _, key := range udphub.DeviceConfigKeys(devModel) {
		allowed[key] = true
	}
	unsupported := make([]string, 0)
	for key := range configs {
		if !allowed[key] {
			unsupported = append(unsupported, key)
		}
	}
	sort.Strings(unsupported)
	return unsupported
}

// SyncDeviceConfig 立即同步配置到设备
// POST /api/devices/:id/config/sync
func SyncDeviceConfig(c *gin.Context) {
	// 获取设备 ID
	deviceIDStr := c.Param("id")
	deviceID, err := strconv.Atoi(deviceIDStr)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "无效的设备 ID",
		})
		return
	}

	currentUser, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	userID := currentUser.ID

	// 验证设备归属
	repo := gormdb.NewDeviceRepository().WithContext(c.Request.Context())
	device, err := repo.GetDeviceByID(deviceID)
	if err != nil || device == nil {
		writeErrorResponse(c, http.StatusNotFound, gin.H{
			"code":    404,
			"message": "设备不存在",
		})
		return
	}

	// 检查设备归属（必须为设备所有者或管理员）
	if !canManageDevice(currentUser, device) {
		writeErrorResponse(c, http.StatusForbidden, gin.H{
			"code":    http.StatusForbidden,
			"message": "无权同步此设备的配置",
		})
		return
	}

	// 获取设备配置
	configs, err := udphub.GetDeviceConfigsFromDB(deviceID)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "获取设备配置失败",
		})
		return
	}

	if len(configs) == 0 {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "设备没有保存的配置",
		})
		return
	}

	// 过滤掉 timestamp，只下发设备参数
	paramConfigs := make(map[string]string)
	for k, v := range configs {
		if k != "timestamp" {
			paramConfigs[k] = v
		}
	}

	operatorID, operatorName, operatorCallSign := getDeviceConfigAuditOperator(c, userID)

	// 尝试发送配置到设备
	if err := udphub.SendConfigToDeviceByID(deviceID, paramConfigs); err != nil {
		oplog.AddLog(
			fmt.Sprintf("同步设备配置: device_id=%d, owner_id=%d, result=deferred_offline, config_count=%d", deviceID, device.OwnerID, len(paramConfigs)),
			"device_config_sync",
			operatorID,
			operatorName,
			operatorCallSign,
			c.ClientIP(),
		)
		c.JSON(http.StatusOK, gin.H{
			"code":    200,
			"message": "设备离线，配置将在设备上线时自动同步",
		})
		return
	}

	oplog.AddLog(
		fmt.Sprintf("同步设备配置: device_id=%d, owner_id=%d, result=sent, config_count=%d", deviceID, device.OwnerID, len(paramConfigs)),
		"device_config_sync",
		operatorID,
		operatorName,
		operatorCallSign,
		c.ClientIP(),
	)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "配置已发送到设备",
	})
}

func getDeviceConfigAuditOperator(c *gin.Context, fallbackUserID int) (int, string, string) {
	username, _ := c.Get("username")
	usernameStr, _ := username.(string)
	if usernameStr == "" {
		return fallbackUserID, "", ""
	}

	user, err := gormdb.NewUserRepository().WithContext(c.Request.Context()).GetUserByName(usernameStr)
	if err != nil || user == nil {
		return fallbackUserID, usernameStr, ""
	}

	return user.ID, user.Name, user.CallSign
}

// validateDeviceConfigValues 校验设备配置值范围/枚举，防止非法值入库下发导致设备异常。
func validateDeviceConfigValues(configs map[string]string) error {
	if len(configs) == 0 {
		return nil
	}
	for key, value := range configs {
		value = strings.TrimSpace(value)
		switch key {
		case "rx_freq", "tx_freq":
			// 频率（Hz，整数）；覆盖 VHF/UHF/900M/业余频段并留有余量
			if _, ok := parseUintInRange(value, 100000, 10000000000); !ok {
				return fmt.Errorf("%s 必须是 100kHz-10GHz 之间的整数频率(Hz)", key)
			}
		case udphub.ConfigKeyRxToneMode, udphub.ConfigKeyTxToneMode:
			if !isSupportedToneMode(value) {
				return fmt.Errorf("%s 音调模式不受支持", key)
			}
		case "sql_level":
			if v, ok := parseUintInRange(value, 0, 15); !ok {
				return fmt.Errorf("%s 必须是 0-15 之间的整数", key)
			} else {
				_ = v
			}
		case "power_level":
			if v, ok := parseUintInRange(value, 0, 15); !ok {
				return fmt.Errorf("%s 必须是 0-15 之间的整数", key)
			} else {
				_ = v
			}
		case "tx_bandwidth":
			if _, ok := parseUintInRange(value, 0, 3); !ok {
				return fmt.Errorf("%s 必须是 0-3 之间的整数", key)
			}
		case udphub.ConfigKeySQLActiveHigh, udphub.ConfigKeyPTTActiveHigh, udphub.ConfigKeyBLEEnabled,
			udphub.ConfigKeyPttToggleMode, udphub.ConfigKeyVolDownAsPtt, udphub.ConfigKeySpeakerphone,
			udphub.ConfigKeyRogerBeep, udphub.ConfigKeyTtsEnabled:
			if _, ok := parseUintInRange(value, 0, 1); !ok {
				return fmt.Errorf("%s 必须是 0 或 1", key)
			}
		case udphub.ConfigKeyTotSeconds:
			if _, ok := parseUintInRange(value, udphub.TotMinSeconds, udphub.TotMaxSeconds); !ok {
				return fmt.Errorf("%s 必须是 %d-%d 之间的整数(秒)", key, udphub.TotMinSeconds, udphub.TotMaxSeconds)
			}
		case udphub.ConfigKeyOLEDBrightness:
			v, ok := parseUintInRange(value, udphub.OLEDBrightnessMin, udphub.OLEDBrightnessMax)
			if !ok || v%udphub.OLEDBrightnessStep != 0 {
				return fmt.Errorf("%s 必须是 10-100 之间且为 10 步进的整数", key)
			}
		case udphub.ConfigKeyOLEDSleepS:
			v, ok := parseUintInRange(value, udphub.OLEDSleepMinS, udphub.OLEDSleepMaxS)
			if !ok || v%udphub.OLEDSleepStepS != 0 {
				return fmt.Errorf("%s 必须是 0-600 之间且为 15 步进的整数(秒)", key)
			}
		case udphub.ConfigKeyBLEKey:
			v, ok := parseUintInRange(value, 0x04, 0x73)
			if !ok || !udphub.IsValidBLEKey(v) {
				return fmt.Errorf("%s 不是受支持的 BLE HID 键码", key)
			}
		case udphub.ConfigKeyADCGainDB:
			if _, ok := parseUintInRange(value, 0, 24); !ok {
				return fmt.Errorf("%s 必须是 0-24 之间的整数(dB)", key)
			}
		case udphub.ConfigKeyADCVolume, udphub.ConfigKeyDACVolume:
			if _, ok := parseUintInRange(value, 0, 100); !ok {
				return fmt.Errorf("%s 必须是 0-100 之间的整数", key)
			}
		case "rx_ctcss", "tx_ctcss":
			f, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 300 {
				return fmt.Errorf("%s 必须是 0-300 之间的亚音频率", key)
			}
		}
	}
	return nil
}

// parseUintInRange 将字符串解析为 [min,max] 范围内的整数。
func parseUintInRange(value string, min, max uint64) (uint64, bool) {
	v, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, false
	}
	if v < min || v > max {
		return 0, false
	}
	return v, true
}

// isSupportedToneMode mirrors radio_config's accepted canonical values and
// historical aliases. Unknown values must not silently normalize to OFF.
func isSupportedToneMode(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "0", udphub.ToneModeOff, udphub.ToneModeCTCSS,
		udphub.ToneModeCDCSSN, udphub.ToneModeCDCSSI,
		"cdcss-n", "cdcss-i", "cdcssn", "cdcssi", "dcsn", "dcsi":
		return true
	default:
		return false
	}
}
