package gormdb

import (
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"

	"draarl/internal/common"
	"draarl/pkg/crypto"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SiteConfigRepository 站点配置仓储
type SiteConfigRepository struct {
	db   *gorm.DB
	once sync.Once
}

var siteConfigInstance *SiteConfigRepository
var siteConfigOnce sync.Once

// GetSiteConfigRepo 获取站点配置仓储实例
func GetSiteConfigRepo() *SiteConfigRepository {
	siteConfigOnce.Do(func() {
		db := Get()
		siteConfigInstance = &SiteConfigRepository{db: db}
	})
	return siteConfigInstance
}

// SiteConfigValue 配置值接口
type SiteConfigValue interface{}

const encryptedSiteConfigPrefix = "enc:v1:"

// IsSensitiveSiteConfigKey reports whether a site-config value is a secret.
// Keep this policy in the repository so every write path (generic, batch and
// typed SMTP settings) applies the same at-rest protection.
func IsSensitiveSiteConfigKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, marker := range []string{"password", "secret", "apikey", "api_key", "token", "privatekey", "private_key"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func sealSiteConfigValue(key, value string) (string, error) {
	if !IsSensitiveSiteConfigKey(key) || value == "" {
		return value, nil
	}
	ciphertext, err := crypto.Encrypt(value)
	if err != nil {
		return "", fmt.Errorf("加密站点敏感配置 %q 失败: %w", key, err)
	}
	return encryptedSiteConfigPrefix + ciphertext, nil
}

func unsealSiteConfigValue(key, value string) (string, error) {
	if !IsSensitiveSiteConfigKey(key) || value == "" || !strings.HasPrefix(value, encryptedSiteConfigPrefix) {
		return value, nil
	}
	plaintext, err := crypto.Decrypt(strings.TrimPrefix(value, encryptedSiteConfigPrefix))
	if err != nil {
		return "", fmt.Errorf("解密站点敏感配置 %q 失败: %w", key, err)
	}
	return plaintext, nil
}

func unsealSiteConfig(config *SiteConfig) error {
	if config == nil {
		return nil
	}
	plaintext, err := unsealSiteConfigValue(config.Key, config.Value)
	if err != nil {
		return err
	}
	config.Value = plaintext
	return nil
}

func unsealSiteConfigs(configs []SiteConfig) error {
	for i := range configs {
		if err := unsealSiteConfig(&configs[i]); err != nil {
			return err
		}
	}
	return nil
}

func isLegacyPlainSensitiveSiteConfig(key, value string) bool {
	return IsSensitiveSiteConfigKey(key) && value != "" && !strings.HasPrefix(value, encryptedSiteConfigPrefix)
}

// unsealAndMigrateSiteConfig keeps legacy plaintext readable while
// opportunistically replacing it with the current versioned AES-GCM format.
// A short row-locking transaction compares the old value in Go, preventing a
// concurrent administrator update from being overwritten without placing the
// plaintext in a SQL predicate (and therefore in SQL error/slow-query logs).
// Migration is deliberately best-effort: failure must not make an existing
// SMTP configuration unusable during an upgrade, and warnings never include
// the secret value.
func (r *SiteConfigRepository) unsealAndMigrateSiteConfig(config *SiteConfig) error {
	if config == nil {
		return nil
	}
	storedValue := config.Value
	if err := unsealSiteConfig(config); err != nil {
		return err
	}
	if r == nil || r.db == nil || config.ID == 0 || !isLegacyPlainSensitiveSiteConfig(config.Key, storedValue) {
		return nil
	}

	sealedValue, err := sealSiteConfigValue(config.Key, storedValue)
	if err != nil {
		log.Printf("[WARN] 站点敏感配置 %q 历史明文惰性加密失败: %v", config.Key, err)
		return nil
	}
	err = r.db.Transaction(func(tx *gorm.DB) error {
		var current SiteConfig
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "config_value").
			Where("id = ?", config.ID).
			First(&current).Error; err != nil {
			return err
		}
		if current.Value != storedValue {
			return nil
		}
		return tx.Model(&SiteConfig{}).
			Where("id = ?", config.ID).
			Update("config_value", sealedValue).Error
	})
	if err != nil {
		log.Printf("[WARN] 站点敏感配置 %q 历史明文惰性加密写库失败: %v", config.Key, err)
	}
	return nil
}

func (r *SiteConfigRepository) unsealAndMigrateSiteConfigs(configs []SiteConfig) error {
	for i := range configs {
		if err := r.unsealAndMigrateSiteConfig(&configs[i]); err != nil {
			return err
		}
	}
	return nil
}

// ConfigCategory 配置分类
const (
	CategoryICP             = "icp"
	CategorySystem          = "system"
	CategoryAPRS            = "aprs"
	CategoryCommConfig      = "comm_config"
	CategorySMTP            = "smtp"
	CategoryRegistration    = "registration"
	CategoryCaptcha         = "captcha"
	CategoryAccessDiscovery = "access_discovery"
	CategoryPublicMonitor   = "public_monitor"
)

const (
	CaptchaProviderSystem  = "system"
	CaptchaProviderGeetest = "geetest"
)

// CaptchaConfig 验证码配置
type CaptchaConfig struct {
	Provider             string `json:"provider"`
	GeetestCaptchaID     string `json:"geetest_captcha_id"`
	GeetestCaptchaKey    string `json:"geetest_captcha_key"`
	GeetestKeyConfigured bool   `json:"geetest_key_configured"`
	Revision             int64  `json:"revision"`
}

// PublicCaptchaConfig 非敏感公开验证码配置
type PublicCaptchaConfig struct {
	Provider         string `json:"provider"`
	GeetestCaptchaID string `json:"geetest_captcha_id,omitempty"`
	Revision         int64  `json:"-"`
}

// DefaultCaptchaConfig 返回默认验证码配置
func DefaultCaptchaConfig() *CaptchaConfig {
	return &CaptchaConfig{
		Provider: CaptchaProviderSystem,
		Revision: 1,
	}
}

// PublicView 返回不含密钥的公开视图
func (c *CaptchaConfig) PublicView() *PublicCaptchaConfig {
	if c == nil || c.Provider != CaptchaProviderGeetest {
		rev := int64(1)
		if c != nil && c.Revision > 0 {
			rev = c.Revision
		}
		return &PublicCaptchaConfig{
			Provider: CaptchaProviderSystem,
			Revision: rev,
		}
	}
	rev := c.Revision
	if rev <= 0 {
		rev = 1
	}
	return &PublicCaptchaConfig{
		Provider:         CaptchaProviderGeetest,
		GeetestCaptchaID: c.GeetestCaptchaID,
		Revision:         rev,
	}
}

const (
	PublicMonitorDefaultMaxConnections      = 100
	PublicMonitorMinMaxConnections          = 1
	PublicMonitorMaxMaxConnections          = 5000
	PublicMonitorDefaultMaxConnectionsPerIP = 3
	PublicMonitorMinMaxConnectionsPerIP     = 1
	PublicMonitorMaxMaxConnectionsPerIP     = 20
	PublicMonitorDefaultMaxGroupsPerBoard   = 12
	PublicMonitorMinMaxGroupsPerBoard       = 1
	PublicMonitorHardMaxGroupsPerBoard      = 16
	PublicMonitorMaxBoards                  = 32
)

// PublicMonitorGroupBoard 公共实时监听大屏二次分组看板
type PublicMonitorGroupBoard struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	GroupIDs []int  `json:"group_ids"`
}

// PublicMonitorConfig 公共实时监听大屏配置
type PublicMonitorConfig struct {
	Enabled             bool                      `json:"enabled"`
	AllowedGroupIDs     []int                     `json:"allowed_group_ids"`
	Boards              []PublicMonitorGroupBoard `json:"boards"`
	MaxConnections      int                       `json:"max_connections"`
	MaxConnectionsPerIP int                       `json:"max_connections_per_ip"`
	MaxGroupsPerBoard   int                       `json:"max_groups_per_board"`
}

// DefaultPublicMonitorConfig 返回公共实时监听大屏默认配置
func DefaultPublicMonitorConfig() *PublicMonitorConfig {
	return &PublicMonitorConfig{
		Enabled:             false,
		AllowedGroupIDs:     []int{},
		Boards:              []PublicMonitorGroupBoard{},
		MaxConnections:      PublicMonitorDefaultMaxConnections,
		MaxConnectionsPerIP: PublicMonitorDefaultMaxConnectionsPerIP,
		MaxGroupsPerBoard:   PublicMonitorDefaultMaxGroupsPerBoard,
	}
}

// ICPConfig ICP配置
type ICPConfig struct {
	ICP string `json:"icp"`
}

// SystemInfoConfig 系统信息配置
type SystemInfoConfig struct {
	Name          string `json:"name"`
	NameShorthand string `json:"nameshorthand"`
	LogoURL       string `json:"logo_url"`
	LogoDarkURL   string `json:"logo_dark_url"`
	FaviconURL    string `json:"favicon_url"`
	Language      string `json:"language"`
}

// APRSConfig APRS配置
type APRSConfig struct {
	APRSServerHost string  `json:"aprs_server_host"`
	APRSServerPort string  `json:"aprs_server_port"`
	SelfAddress    string  `json:"self_address"`
	SelfPort       string  `json:"self_port"`
	CallSign       string  `json:"callsign"`
	SSID           string  `json:"ssid"`
	Latitude       float64 `json:"latitude"`
	Longitude      float64 `json:"longitude"`
	Altitude       string  `json:"altitude"`
}

// AccessDiscoveryConfig publishes this site's single device endpoint.
type AccessDiscoveryConfig struct {
	NodeID  string `json:"node_id"`
	UDPHost string `json:"udp_host"`
	UDPPort int    `json:"udp_port"`
}

const AccessDiscoveryTokenTTLSeconds = 300
const AccessDiscoveryCacheMaxAgeSeconds = 5

// CommSettingsConfig 通信设置配置
type CommSettingsConfig struct {
	Enabled        bool `json:"enabled"`
	RetentionDays  int  `json:"retention_days"`
	MinDurationMs  int  `json:"min_duration_ms"`
	MaxDurationSec int  `json:"max_duration_sec"`
	BatchUploadSec int  `json:"batch_upload_sec"`
}

// RegistrationConfig 注册相关配置
type RegistrationConfig struct {
	RequireEmailVerification bool `json:"require_email_verification"`
}

// SMTPConfig SMTP邮件配置
type SMTPConfig struct {
	Host   string `json:"host"`    // SMTP服务器地址
	Port   int    `json:"port"`    // SMTP端口
	UseSSL bool   `json:"use_ssl"` // 是否使用SSL
	// 仅用于本地调试。生产环境会强制拒绝该选项。
	InsecureSkipVerify bool   `json:"insecure_skip_verify"` // 是否跳过 TLS 证书校验
	SenderName         string `json:"sender_name"`          // 发件人昵称
	SenderEmail        string `json:"sender_email"`         // 发件人邮箱
	Password           string `json:"password"`             // 邮箱授权码
}

// GetAll 获取所有配置
func (r *SiteConfigRepository) GetAll() ([]SiteConfig, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("repository not initialized")
	}
	var configs []SiteConfig
	err := r.db.Find(&configs).Error
	if err != nil {
		return nil, err
	}
	if err := r.unsealAndMigrateSiteConfigs(configs); err != nil {
		return nil, err
	}
	return configs, err
}

// GetByCategory 根据分类获取配置
func (r *SiteConfigRepository) GetByCategory(category string) ([]SiteConfig, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("repository not initialized")
	}
	var configs []SiteConfig
	err := r.db.Where("category = ?", category).Find(&configs).Error
	if err != nil {
		return nil, err
	}
	if err := r.unsealAndMigrateSiteConfigs(configs); err != nil {
		return nil, err
	}
	return configs, err
}

// GetByKey 根据key获取配置
func (r *SiteConfigRepository) GetByKey(key string) (*SiteConfig, error) {
	var config SiteConfig
	err := r.db.Where("config_key = ?", key).First(&config).Error
	if err != nil {
		return nil, err
	}
	if err := r.unsealAndMigrateSiteConfig(&config); err != nil {
		return nil, err
	}
	return &config, nil
}

// GetValue 获取配置值
func (r *SiteConfigRepository) GetValue(key string) (string, error) {
	config, err := r.GetByKey(key)
	if err != nil {
		return "", err
	}
	return config.Value, nil
}

// Set 设置配置（如果不存在则创建，存在则更新）
func (r *SiteConfigRepository) Set(key, value, category, description string) error {
	sealedValue, err := sealSiteConfigValue(key, value)
	if err != nil {
		return err
	}
	// 使用 map 来确保零值（空字符串）也能被更新
	// 注意：必须使用数据库列名，而不是结构体字段名
	updateData := map[string]interface{}{
		"config_key":   key,
		"config_value": sealedValue,
		"category":     category,
		"description":  description,
	}

	// 先尝试更新
	result := r.db.Model(&SiteConfig{}).Where("config_key = ?", key).Updates(updateData)
	if result.Error != nil {
		return result.Error
	}

	// 如果没有行被更新，说明记录不存在，创建新记录
	if result.RowsAffected == 0 {
		config := SiteConfig{
			Key:         key,
			Value:       sealedValue,
			Category:    category,
			Description: description,
		}
		return r.db.Create(&config).Error
	}

	return nil
}

// SetBatch 批量设置配置
func (r *SiteConfigRepository) SetBatch(configs []SiteConfig) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		for i := range configs {
			stored := configs[i]
			sealedValue, err := sealSiteConfigValue(stored.Key, stored.Value)
			if err != nil {
				return err
			}
			stored.Value = sealedValue
			// Upsert explicit columns so clearing a value persists an empty string.
			// Assign(struct) omits zero fields when updating an existing row.
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "config_key"}},
				DoUpdates: clause.AssignmentColumns([]string{"config_value", "category", "description", "update_time"}),
			}).Create(&stored).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// Delete 删除配置
func (r *SiteConfigRepository) Delete(key string) error {
	return r.db.Where("config_key = ?", key).Delete(&SiteConfig{}).Error
}

// GetICPConfig 获取ICP配置
func (r *SiteConfigRepository) GetICPConfig() (*ICPConfig, error) {
	icp, err := r.GetValue("web.icp")
	if err != nil {
		// 返回默认值
		return &ICPConfig{ICP: ""}, nil
	}
	return &ICPConfig{ICP: icp}, nil
}

// SetICPConfig 设置ICP配置
func (r *SiteConfigRepository) SetICPConfig(icp string) error {
	return r.Set("web.icp", icp, CategoryICP, "网站备案号")
}

// GetSystemInfoConfig 获取系统信息配置
func (r *SiteConfigRepository) GetSystemInfoConfig() (*SystemInfoConfig, error) {
	configs, err := r.GetByCategory(CategorySystem)
	if err != nil {
		return nil, err
	}

	result := &SystemInfoConfig{
		Name:          common.SiteName,
		NameShorthand: common.SiteShortName,
		LogoURL:       "",
		FaviconURL:    "",
		Language:      "zh",
	}

	for _, config := range configs {
		switch config.Key {
		case "system.name":
			result.Name = config.Value
		case "system.nameshorthand":
			result.NameShorthand = config.Value
		case "system.logo_url":
			result.LogoURL = config.Value
		case "system.logo_dark_url":
			result.LogoDarkURL = config.Value
		case "system.favicon_url":
			result.FaviconURL = config.Value
		case "system.language":
			result.Language = config.Value
		}
	}

	return result, nil
}

// SetSystemInfoConfig 设置系统信息配置
func (r *SiteConfigRepository) SetSystemInfoConfig(config SystemInfoConfig) error {
	configs := []SiteConfig{
		{Key: "system.name", Value: config.Name, Category: CategorySystem, Description: "站点名称"},
		{Key: "system.nameshorthand", Value: config.NameShorthand, Category: CategorySystem, Description: "站点简称"},
		{Key: "system.logo_url", Value: config.LogoURL, Category: CategorySystem, Description: "站点Logo URL"},
		{Key: "system.logo_dark_url", Value: config.LogoDarkURL, Category: CategorySystem, Description: "暗色主题Logo"},
		{Key: "system.favicon_url", Value: config.FaviconURL, Category: CategorySystem, Description: "站点Favicon URL"},
		{Key: "system.language", Value: config.Language, Category: CategorySystem, Description: "站点语言"},
	}
	return r.SetBatch(configs)
}

// GetAPRSConfig 获取APRS配置
func (r *SiteConfigRepository) GetAPRSConfig() (*APRSConfig, error) {
	configs, err := r.GetByCategory(CategoryAPRS)
	if err != nil {
		return nil, err
	}

	result := &APRSConfig{
		APRSServerHost: "china.aprs2.net",
		APRSServerPort: "14580",
		SelfAddress:    "nrl.4l2.cn",
		SelfPort:       "60050",
		CallSign:       "",
		SSID:           "10",
		Latitude:       0,
		Longitude:      0,
		Altitude:       "000000",
	}

	for _, config := range configs {
		switch config.Key {
		case "aprs.server_host":
			result.APRSServerHost = config.Value
		case "aprs.server_port":
			result.APRSServerPort = config.Value
		case "aprs.self_address":
			result.SelfAddress = config.Value
		case "aprs.self_port":
			result.SelfPort = config.Value
		case "aprs.callsign":
			result.CallSign = config.Value
		case "aprs.ssid":
			result.SSID = config.Value
		case "aprs.latitude":
			var lat float64
			if _, err := fmt.Sscanf(config.Value, "%f", &lat); err == nil {
				result.Latitude = lat
			}
		case "aprs.longitude":
			var lon float64
			if _, err := fmt.Sscanf(config.Value, "%f", &lon); err == nil {
				result.Longitude = lon
			}
		case "aprs.altitude":
			result.Altitude = config.Value
		}
	}

	return result, nil
}

// SetAPRSConfig 设置APRS配置
func (r *SiteConfigRepository) SetAPRSConfig(config APRSConfig) error {
	configs := []SiteConfig{
		{Key: "aprs.server_host", Value: config.APRSServerHost, Category: CategoryAPRS, Description: "APRS服务器地址"},
		{Key: "aprs.server_port", Value: config.APRSServerPort, Category: CategoryAPRS, Description: "APRS服务器端口"},
		{Key: "aprs.self_address", Value: config.SelfAddress, Category: CategoryAPRS, Description: "本机地址"},
		{Key: "aprs.self_port", Value: config.SelfPort, Category: CategoryAPRS, Description: "本机端口"},
		{Key: "aprs.callsign", Value: config.CallSign, Category: CategoryAPRS, Description: "呼号"},
		{Key: "aprs.ssid", Value: config.SSID, Category: CategoryAPRS, Description: "SSID"},
		{Key: "aprs.latitude", Value: fmt.Sprintf("%.6f", config.Latitude), Category: CategoryAPRS, Description: "纬度"},
		{Key: "aprs.longitude", Value: fmt.Sprintf("%.6f", config.Longitude), Category: CategoryAPRS, Description: "经度"},
		{Key: "aprs.altitude", Value: config.Altitude, Category: CategoryAPRS, Description: "海拔高度"},
	}
	return r.SetBatch(configs)
}

// GetAccessDiscoveryConfig reads only the supported local endpoint settings.
func (r *SiteConfigRepository) GetAccessDiscoveryConfig() (*AccessDiscoveryConfig, error) {
	configs, err := r.GetByCategory(CategoryAccessDiscovery)
	if err != nil {
		return nil, err
	}
	result := &AccessDiscoveryConfig{NodeID: "center"}
	for _, config := range configs {
		switch config.Key {
		case "access_discovery.node_id":
			result.NodeID = config.Value
		case "access_discovery.udp_host":
			result.UDPHost = config.Value
		case "access_discovery.udp_port":
			if port, err := strconv.Atoi(config.Value); err == nil {
				result.UDPPort = port
			}
		}
	}
	return result, nil
}

func (r *SiteConfigRepository) SetAccessDiscoveryConfig(config AccessDiscoveryConfig) error {
	return r.SetBatch([]SiteConfig{
		{Key: "access_discovery.node_id", Value: config.NodeID, Category: CategoryAccessDiscovery, Description: "节点 ID"},
		{Key: "access_discovery.udp_host", Value: config.UDPHost, Category: CategoryAccessDiscovery, Description: "对外 UDP 地址"},
		{Key: "access_discovery.udp_port", Value: strconv.Itoa(config.UDPPort), Category: CategoryAccessDiscovery, Description: "对外 UDP 端口"},
	})
}

// GetCommSettingsConfig 获取通信设置配置
func (r *SiteConfigRepository) GetCommSettingsConfig() (*CommSettingsConfig, error) {
	configs, err := r.GetByCategory(CategoryCommConfig)
	if err != nil {
		return nil, err
	}

	result := &CommSettingsConfig{
		Enabled:        false,
		RetentionDays:  30,
		MinDurationMs:  500,
		MaxDurationSec: 300,
		BatchUploadSec: 10,
	}

	for _, config := range configs {
		switch config.Key {
		case "comm.enabled":
			result.Enabled = config.Value == "true"
		case "comm.retention_days":
			if val, err := strconv.Atoi(config.Value); err == nil {
				result.RetentionDays = val
			}
		case "comm.min_duration_ms":
			if val, err := strconv.Atoi(config.Value); err == nil {
				result.MinDurationMs = val
			}
		case "comm.max_duration_sec":
			if val, err := strconv.Atoi(config.Value); err == nil {
				result.MaxDurationSec = val
			}
		case "comm.batch_upload_sec":
			if val, err := strconv.Atoi(config.Value); err == nil {
				result.BatchUploadSec = val
			}
		}
	}

	return result, nil
}

// SetCommSettingsConfig 设置通信设置配置
func (r *SiteConfigRepository) SetCommSettingsConfig(config CommSettingsConfig) error {
	enabledStr := "false"
	if config.Enabled {
		enabledStr = "true"
	}
	configs := []SiteConfig{
		{Key: "comm.enabled", Value: enabledStr, Category: CategoryCommConfig, Description: "是否启用通信记录"},
		{Key: "comm.retention_days", Value: strconv.Itoa(config.RetentionDays), Category: CategoryCommConfig, Description: "数据保留天数"},
		{Key: "comm.min_duration_ms", Value: strconv.Itoa(config.MinDurationMs), Category: CategoryCommConfig, Description: "最小录制阈值(毫秒)"},
		{Key: "comm.max_duration_sec", Value: strconv.Itoa(config.MaxDurationSec), Category: CategoryCommConfig, Description: "最大录制时长(秒)"},
		{Key: "comm.batch_upload_sec", Value: strconv.Itoa(config.BatchUploadSec), Category: CategoryCommConfig, Description: "批量上传间隔(秒)"},
	}
	return r.SetBatch(configs)
}

// GetRegistrationConfig 获取注册配置
func (r *SiteConfigRepository) GetRegistrationConfig() (*RegistrationConfig, error) {
	configs, err := r.GetByCategory(CategoryRegistration)
	if err != nil {
		return nil, err
	}

	result := &RegistrationConfig{
		RequireEmailVerification: true,
	}

	for _, config := range configs {
		switch config.Key {
		case "registration.require_email_verification":
			result.RequireEmailVerification = config.Value != "false"
		}
	}

	return result, nil
}

// SetRegistrationConfig 设置注册配置
func (r *SiteConfigRepository) SetRegistrationConfig(config RegistrationConfig) error {
	requireEmailVerificationStr := "false"
	if config.RequireEmailVerification {
		requireEmailVerificationStr = "true"
	}

	configs := []SiteConfig{
		{
			Key:         "registration.require_email_verification",
			Value:       requireEmailVerificationStr,
			Category:    CategoryRegistration,
			Description: "注册时是否必须验证邮箱",
		},
	}
	return r.SetBatch(configs)
}

// GetCaptchaConfig 获取验证码配置（密钥列经 unsealAndMigrateSiteConfigs 自动解密）
func (r *SiteConfigRepository) GetCaptchaConfig() (*CaptchaConfig, error) {
	configs, err := r.GetByCategory(CategoryCaptcha)
	if err != nil {
		return nil, err
	}

	result := DefaultCaptchaConfig()
	for _, cfg := range configs {
		switch cfg.Key {
		case "captcha.provider":
			if strings.TrimSpace(cfg.Value) == CaptchaProviderGeetest {
				result.Provider = CaptchaProviderGeetest
			} else {
				result.Provider = CaptchaProviderSystem
			}
		case "captcha.geetest_captcha_id":
			result.GeetestCaptchaID = strings.TrimSpace(cfg.Value)
		case "captcha.geetest_secret_key":
			result.GeetestCaptchaKey = strings.TrimSpace(cfg.Value)
		case "captcha.revision":
			if val, parseErr := strconv.ParseInt(strings.TrimSpace(cfg.Value), 10, 64); parseErr == nil && val > 0 {
				result.Revision = val
			}
		}
	}
	result.GeetestKeyConfigured = result.GeetestCaptchaKey != ""
	return result, nil
}

// SetCaptchaConfig 保存验证码配置（captcha.geetest_secret_key 自动走 AES-GCM 静态加密）
func (r *SiteConfigRepository) SetCaptchaConfig(cfg CaptchaConfig) error {
	provider := CaptchaProviderSystem
	if strings.TrimSpace(cfg.Provider) == CaptchaProviderGeetest {
		provider = CaptchaProviderGeetest
	}
	revision := cfg.Revision
	if revision <= 0 {
		revision = 1
	}
	configs := []SiteConfig{
		{Key: "captcha.provider", Value: provider, Category: CategoryCaptcha, Description: "验证码提供方(system/geetest)"},
		{Key: "captcha.geetest_captcha_id", Value: strings.TrimSpace(cfg.GeetestCaptchaID), Category: CategoryCaptcha, Description: "极验 v4 Captcha ID"},
		{Key: "captcha.geetest_secret_key", Value: strings.TrimSpace(cfg.GeetestCaptchaKey), Category: CategoryCaptcha, Description: "极验 v4 Captcha Key"},
		{Key: "captcha.revision", Value: strconv.FormatInt(revision, 10), Category: CategoryCaptcha, Description: "验证码配置版本号"},
	}
	return r.SetBatch(configs)
}

// GetAllConfigMap 获取所有配置的map形式
func (r *SiteConfigRepository) GetAllConfigMap() (map[string]string, error) {
	configs, err := r.GetAll()
	if err != nil {
		return nil, err
	}

	result := make(map[string]string)
	for _, config := range configs {
		result[config.Key] = config.Value
	}
	return result, nil
}

// InitDefaultConfigs 初始化默认配置（从YAML配置迁移）
func (r *SiteConfigRepository) InitDefaultConfigs(yamlICP, yamlName, yamlNameShorthand, yamlLogoURL, yamlLanguage string,
	yamlAPRSServerHost, yamlAPRSServerPort, yamlSelfAddress, yamlSelfPort, yamlCallSign, yamlSSID, yamlAltitude string,
	yamlLatitude, yamlLongitude float64) error {

	// ICP配置
	if err := r.SetICPConfig(yamlICP); err != nil {
		return err
	}

	// 系统信息配置
	systemConfig := SystemInfoConfig{
		Name:          yamlName,
		NameShorthand: yamlNameShorthand,
		LogoURL:       yamlLogoURL,
		Language:      yamlLanguage,
	}
	if err := r.SetSystemInfoConfig(systemConfig); err != nil {
		return err
	}

	// APRS配置
	aprsConfig := APRSConfig{
		APRSServerHost: yamlAPRSServerHost,
		APRSServerPort: yamlAPRSServerPort,
		SelfAddress:    yamlSelfAddress,
		SelfPort:       yamlSelfPort,
		CallSign:       yamlCallSign,
		SSID:           yamlSSID,
		Latitude:       yamlLatitude,
		Longitude:      yamlLongitude,
		Altitude:       yamlAltitude,
	}
	if err := r.SetAPRSConfig(aprsConfig); err != nil {
		return err
	}

	return nil
}

// ToJSON 辅助函数：将对象转为JSON字符串
func ToJSON(v interface{}) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// FromJSON 辅助函数：从JSON字符串解析到对象
func FromJSON(data string, v interface{}) error {
	return json.Unmarshal([]byte(data), v)
}

// GetSMTPConfig 获取SMTP配置
func (r *SiteConfigRepository) GetSMTPConfig() (*SMTPConfig, error) {
	configs, err := r.GetByCategory(CategorySMTP)
	if err != nil {
		return nil, err
	}

	result := &SMTPConfig{
		Host:               "smtp.qq.com",
		Port:               465,
		UseSSL:             true,
		InsecureSkipVerify: false,
		SenderName:         "DraARL麟链",
		SenderEmail:        "",
		Password:           "",
	}

	for _, config := range configs {
		switch config.Key {
		case "smtp.host":
			result.Host = config.Value
		case "smtp.port":
			if val, err := strconv.Atoi(config.Value); err == nil {
				result.Port = val
			}
		case "smtp.use_ssl":
			result.UseSSL = config.Value == "true"
		case "smtp.insecure_skip_verify":
			result.InsecureSkipVerify = config.Value == "true"
		case "smtp.sender_name":
			result.SenderName = config.Value
		case "smtp.sender_email":
			result.SenderEmail = config.Value
		case "smtp.password":
			result.Password = config.Value
		}
	}

	return result, nil
}

// SetSMTPConfig 设置SMTP配置
func (r *SiteConfigRepository) SetSMTPConfig(config SMTPConfig) error {
	useSSLStr := "false"
	if config.UseSSL {
		useSSLStr = "true"
	}
	insecureSkipVerifyStr := "false"
	if config.InsecureSkipVerify {
		insecureSkipVerifyStr = "true"
	}
	configs := []SiteConfig{
		{Key: "smtp.host", Value: config.Host, Category: CategorySMTP, Description: "SMTP服务器地址"},
		{Key: "smtp.port", Value: strconv.Itoa(config.Port), Category: CategorySMTP, Description: "SMTP端口"},
		{Key: "smtp.use_ssl", Value: useSSLStr, Category: CategorySMTP, Description: "是否使用SSL"},
		{Key: "smtp.insecure_skip_verify", Value: insecureSkipVerifyStr, Category: CategorySMTP, Description: "是否跳过 TLS 证书校验（仅调试）"},
		{Key: "smtp.sender_name", Value: config.SenderName, Category: CategorySMTP, Description: "发件人昵称"},
		{Key: "smtp.sender_email", Value: config.SenderEmail, Category: CategorySMTP, Description: "发件人邮箱"},
		{Key: "smtp.password", Value: config.Password, Category: CategorySMTP, Description: "邮箱授权码"},
	}
	return r.SetBatch(configs)
}

// GetPublicMonitorConfig 获取公共实时监听大屏配置
func (r *SiteConfigRepository) GetPublicMonitorConfig() (*PublicMonitorConfig, error) {
	configs, err := r.GetByCategory(CategoryPublicMonitor)
	if err != nil {
		return nil, err
	}

	result := DefaultPublicMonitorConfig()
	for _, config := range configs {
		switch config.Key {
		case "public_monitor.enabled":
			result.Enabled = config.Value == "true"
		case "public_monitor.allowed_group_ids":
			if strings.TrimSpace(config.Value) != "" {
				var ids []int
				if err := json.Unmarshal([]byte(config.Value), &ids); err == nil && ids != nil {
					result.AllowedGroupIDs = ids
				}
			}
		case "public_monitor.boards":
			if strings.TrimSpace(config.Value) != "" {
				var boards []PublicMonitorGroupBoard
				if err := json.Unmarshal([]byte(config.Value), &boards); err == nil && boards != nil {
					for i := range boards {
						if boards[i].GroupIDs == nil {
							boards[i].GroupIDs = []int{}
						}
					}
					result.Boards = boards
				}
			}
		case "public_monitor.max_connections":
			if val, err := strconv.Atoi(config.Value); err == nil && val > 0 {
				result.MaxConnections = val
			}
		case "public_monitor.max_connections_per_ip":
			if val, err := strconv.Atoi(config.Value); err == nil && val > 0 {
				result.MaxConnectionsPerIP = val
			}
		case "public_monitor.max_groups_per_board":
			if val, err := strconv.Atoi(config.Value); err == nil && val > 0 {
				result.MaxGroupsPerBoard = val
			}
		}
	}

	return result, nil
}

// SetPublicMonitorConfig 保存公共实时监听大屏配置
func (r *SiteConfigRepository) SetPublicMonitorConfig(config PublicMonitorConfig) error {
	enabledStr := "false"
	if config.Enabled {
		enabledStr = "true"
	}

	allowedGroupIDs := config.AllowedGroupIDs
	if allowedGroupIDs == nil {
		allowedGroupIDs = []int{}
	}
	allowedJSON, err := ToJSON(allowedGroupIDs)
	if err != nil {
		return fmt.Errorf("序列化公共大屏白名单失败: %w", err)
	}

	boards := make([]PublicMonitorGroupBoard, len(config.Boards))
	for i, board := range config.Boards {
		groupIDs := board.GroupIDs
		if groupIDs == nil {
			groupIDs = []int{}
		}
		boards[i] = PublicMonitorGroupBoard{
			ID:       board.ID,
			Name:     board.Name,
			GroupIDs: groupIDs,
		}
	}
	boardsJSON, err := ToJSON(boards)
	if err != nil {
		return fmt.Errorf("序列化公共大屏分组失败: %w", err)
	}

	configs := []SiteConfig{
		{Key: "public_monitor.enabled", Value: enabledStr, Category: CategoryPublicMonitor, Description: "是否开启公共实时监听大屏"},
		{Key: "public_monitor.allowed_group_ids", Value: allowedJSON, Category: CategoryPublicMonitor, Description: "公共实时监听大屏允许监听的公开群组 ID 列表"},
		{Key: "public_monitor.boards", Value: boardsJSON, Category: CategoryPublicMonitor, Description: "公共实时监听大屏二次分组看板列表"},
		{Key: "public_monitor.max_connections", Value: strconv.Itoa(config.MaxConnections), Category: CategoryPublicMonitor, Description: "公共实时监听大屏全局最大匿名并发连接数"},
		{Key: "public_monitor.max_connections_per_ip", Value: strconv.Itoa(config.MaxConnectionsPerIP), Category: CategoryPublicMonitor, Description: "公共实时监听大屏单 IP 最大匿名并发连接数"},
		{Key: "public_monitor.max_groups_per_board", Value: strconv.Itoa(config.MaxGroupsPerBoard), Category: CategoryPublicMonitor, Description: "公共实时监听大屏单二次分组频道数量上限"},
	}
	return r.SetBatch(configs)
}
