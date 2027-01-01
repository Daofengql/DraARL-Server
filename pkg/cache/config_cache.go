package cache

import (
	"context"
	"fmt"
	"time"

	gormdb "draarl/internal/gormdb"
)

// ConfigCache 系统配置缓存管理器
type ConfigCache struct {
	cache       *TwoLevelCache
	loadCaptcha func(context.Context) (*gormdb.CaptchaConfig, error)
}

type cachedPublicCaptchaConfig struct {
	Provider         string `json:"provider"`
	GeetestCaptchaID string `json:"geetest_captcha_id,omitempty"`
	Revision         int64  `json:"revision"`
}

// ConfigCacheConfig 配置缓存配置
type ConfigCacheConfig struct {
	LocalTTL time.Duration // 默认 5 分钟
	MaxSize  int           // 默认 1000
}

// NewConfigCache 创建配置缓存管理器
func NewConfigCache(config ConfigCacheConfig) (*ConfigCache, error) {
	// 设置默认值
	if config.LocalTTL == 0 {
		config.LocalTTL = 5 * time.Minute
	}
	if config.MaxSize == 0 {
		config.MaxSize = 1000
	}

	cache, err := NewTwoLevelCache(CacheConfig(config))
	if err != nil {
		return nil, err
	}

	return &ConfigCache{cache: cache}, nil
}

// 缓存键生成函数

// configKey 通用配置缓存键
func configKey(key string) string {
	return fmt.Sprintf("config:system:%s", key)
}

// configByCategoryKey 按分类的配置缓存键
func configByCategoryKey(category string) string {
	return fmt.Sprintf("config:category:%s", category)
}

// icpConfigKey ICP配置缓存键
func icpConfigKey() string {
	return "config:system:icp"
}

// systemInfoConfigKey 系统信息配置缓存键
func systemInfoConfigKey() string {
	return "config:system:info"
}

// aprsConfigKey APRS配置缓存键
func aprsConfigKey() string {
	return "config:system:aprs"
}

func accessDiscoveryConfigKey() string {
	return "config:system:access_discovery:v2"
}

func registrationConfigKey() string {
	return "config:system:registration:v1"
}

func captchaConfigKey() string {
	return "config:system:captcha:v1"
}

func publicMonitorConfigKey() string {
	return "config:system:public_monitor:v1"
}

// allConfigsKey 所有配置缓存键
func allConfigsKey() string {
	return "config:all"
}

// GetConfigByKey 根据key获取单个配置（带缓存）
func (c *ConfigCache) GetConfigByKey(ctx context.Context, key string) (*gormdb.SiteConfig, error) {
	cacheKey := configKey(key)

	var config gormdb.SiteConfig
	if err := c.cache.Get(ctx, cacheKey, &config); err == nil {
		return &config, nil
	}

	// 缓存未命中，从数据库查询
	repo := gormdb.GetSiteConfigRepo().WithContext(ctx)
	dbConfig, err := repo.GetByKey(key)
	if err != nil {
		return nil, err
	}
	if dbConfig == nil {
		return nil, nil
	}

	// 写入缓存
	_ = c.cache.Set(ctx, cacheKey, dbConfig, 0)

	return dbConfig, nil
}

// GetConfigsByCategory 按分类获取配置（带缓存）
func (c *ConfigCache) GetConfigsByCategory(ctx context.Context, category string) ([]gormdb.SiteConfig, error) {
	key := configByCategoryKey(category)

	var configs []gormdb.SiteConfig
	if err := c.cache.Get(ctx, key, &configs); err == nil {
		return configs, nil
	}

	// 缓存未命中，从数据库查询
	repo := gormdb.GetSiteConfigRepo().WithContext(ctx)
	dbConfigs, err := repo.GetByCategory(category)
	if err != nil {
		return nil, err
	}

	// 缓存穿透保护
	if dbConfigs == nil {
		dbConfigs = make([]gormdb.SiteConfig, 0)
	}

	// 写入缓存
	_ = c.cache.Set(ctx, key, dbConfigs, 0)

	return dbConfigs, nil
}

// GetICPConfig 获取ICP配置（带缓存）
func (c *ConfigCache) GetICPConfig(ctx context.Context) (*gormdb.ICPConfig, error) {
	key := icpConfigKey()

	var config gormdb.ICPConfig
	if err := c.cache.Get(ctx, key, &config); err == nil {
		return &config, nil
	}

	// 缓存未命中，从数据库查询
	repo := gormdb.GetSiteConfigRepo().WithContext(ctx)
	dbConfig, err := repo.GetICPConfig()
	if err != nil {
		return nil, err
	}
	if dbConfig == nil {
		return nil, nil
	}

	// 写入缓存
	_ = c.cache.Set(ctx, key, dbConfig, 0)

	return dbConfig, nil
}

// GetSystemInfoConfig 获取系统信息配置（带缓存）
func (c *ConfigCache) GetSystemInfoConfig(ctx context.Context) (*gormdb.SystemInfoConfig, error) {
	key := systemInfoConfigKey()

	var config gormdb.SystemInfoConfig
	if err := c.cache.Get(ctx, key, &config); err == nil {
		return &config, nil
	}

	// 缓存未命中，从数据库查询
	repo := gormdb.GetSiteConfigRepo().WithContext(ctx)
	dbConfig, err := repo.GetSystemInfoConfig()
	if err != nil {
		return nil, err
	}
	if dbConfig == nil {
		return nil, nil
	}

	// 写入缓存
	_ = c.cache.Set(ctx, key, dbConfig, 0)

	return dbConfig, nil
}

// GetAPRSConfig 获取APRS配置（带缓存）
func (c *ConfigCache) GetAPRSConfig(ctx context.Context) (*gormdb.APRSConfig, error) {
	key := aprsConfigKey()

	var config gormdb.APRSConfig
	if err := c.cache.Get(ctx, key, &config); err == nil {
		return &config, nil
	}

	// 缓存未命中，从数据库查询
	repo := gormdb.GetSiteConfigRepo().WithContext(ctx)
	dbConfig, err := repo.GetAPRSConfig()
	if err != nil {
		return nil, err
	}
	if dbConfig == nil {
		return nil, nil
	}

	// 写入缓存
	_ = c.cache.Set(ctx, key, dbConfig, 0)

	return dbConfig, nil
}

// GetAccessDiscoveryConfig 获取设备接入点发现配置（带缓存）。
func (c *ConfigCache) GetAccessDiscoveryConfig(ctx context.Context) (*gormdb.AccessDiscoveryConfig, error) {
	key := accessDiscoveryConfigKey()

	var config gormdb.AccessDiscoveryConfig
	if err := c.cache.Get(ctx, key, &config); err == nil {
		return &config, nil
	}

	dbConfig, err := gormdb.GetSiteConfigRepo().WithContext(ctx).GetAccessDiscoveryConfig()
	if err != nil {
		return nil, err
	}
	if dbConfig == nil {
		return nil, nil
	}
	_ = c.cache.Set(ctx, key, dbConfig, 0)
	return dbConfig, nil
}

// GetRegistrationConfig 获取用户注册配置（带缓存）。
func (c *ConfigCache) GetRegistrationConfig(ctx context.Context) (*gormdb.RegistrationConfig, error) {
	key := registrationConfigKey()

	var config gormdb.RegistrationConfig
	if err := c.cache.Get(ctx, key, &config); err == nil {
		return &config, nil
	}

	dbConfig, err := gormdb.GetSiteConfigRepo().WithContext(ctx).GetRegistrationConfig()
	if err != nil {
		return nil, err
	}
	if dbConfig == nil {
		return nil, nil
	}
	_ = c.cache.Set(ctx, key, dbConfig, 0)
	return dbConfig, nil
}

// GetPublicCaptchaConfig 获取公开的非敏感验证码配置（带缓存，绝不缓存密钥）。
func (c *ConfigCache) GetPublicCaptchaConfig(ctx context.Context) (*gormdb.PublicCaptchaConfig, error) {
	key := captchaConfigKey()

	var cached cachedPublicCaptchaConfig
	if err := c.cache.Get(ctx, key, &cached); err == nil && cached.Revision > 0 {
		return &gormdb.PublicCaptchaConfig{
			Provider:         cached.Provider,
			GeetestCaptchaID: cached.GeetestCaptchaID,
			Revision:         cached.Revision,
		}, nil
	}

	loader := c.loadCaptcha
	if loader == nil {
		loader = func(loadCtx context.Context) (*gormdb.CaptchaConfig, error) {
			return gormdb.GetSiteConfigRepo().WithContext(loadCtx).GetCaptchaConfig()
		}
	}
	dbConfig, err := loader(ctx)
	if err != nil {
		return nil, err
	}
	publicView := dbConfig.PublicView()
	_ = c.cache.Set(ctx, key, cachedPublicCaptchaConfig{
		Provider:         publicView.Provider,
		GeetestCaptchaID: publicView.GeetestCaptchaID,
		Revision:         publicView.Revision,
	}, 0)
	return publicView, nil
}

// GetPublicMonitorConfig 获取公共实时监听大屏配置（带缓存）。
func (c *ConfigCache) GetPublicMonitorConfig(ctx context.Context) (*gormdb.PublicMonitorConfig, error) {
	key := publicMonitorConfigKey()

	var config gormdb.PublicMonitorConfig
	if err := c.cache.Get(ctx, key, &config); err == nil {
		return &config, nil
	}

	dbConfig, err := gormdb.GetSiteConfigRepo().WithContext(ctx).GetPublicMonitorConfig()
	if err != nil {
		return nil, err
	}
	if dbConfig == nil {
		return nil, nil
	}
	_ = c.cache.Set(ctx, key, dbConfig, 0)
	return dbConfig, nil
}

// GetAllConfigs 获取所有配置（带缓存）
func (c *ConfigCache) GetAllConfigs(ctx context.Context) ([]gormdb.SiteConfig, error) {
	key := allConfigsKey()

	var configs []gormdb.SiteConfig
	if err := c.cache.Get(ctx, key, &configs); err == nil {
		return configs, nil
	}

	// 缓存未命中，从数据库查询
	repo := gormdb.GetSiteConfigRepo().WithContext(ctx)
	dbConfigs, err := repo.GetAll()
	if err != nil {
		return nil, err
	}

	// 缓存穿透保护
	if dbConfigs == nil {
		dbConfigs = make([]gormdb.SiteConfig, 0)
	}

	// 写入缓存
	_ = c.cache.Set(ctx, key, dbConfigs, 0)

	return dbConfigs, nil
}

// InvalidateConfig 使单个配置缓存失效
func (c *ConfigCache) InvalidateConfig(ctx context.Context, key string) error {
	return c.cache.Delete(ctx, configKey(key))
}

// InvalidateCategory 使分类配置缓存失效
func (c *ConfigCache) InvalidateCategory(ctx context.Context, category string) error {
	return c.cache.Delete(ctx, configByCategoryKey(category))
}

// InvalidateICPConfig 使ICP配置缓存失效
func (c *ConfigCache) InvalidateICPConfig(ctx context.Context) error {
	return c.cache.Delete(ctx, icpConfigKey())
}

// InvalidateSystemInfoConfig 使系统信息配置缓存失效
func (c *ConfigCache) InvalidateSystemInfoConfig(ctx context.Context) error {
	return c.cache.Delete(ctx, systemInfoConfigKey())
}

// InvalidateAPRSConfig 使APRS配置缓存失效
func (c *ConfigCache) InvalidateAPRSConfig(ctx context.Context) error {
	return c.cache.Delete(ctx, aprsConfigKey())
}

// InvalidateAccessDiscoveryConfig 使设备接入点发现配置缓存失效。
func (c *ConfigCache) InvalidateAccessDiscoveryConfig(ctx context.Context) error {
	return c.cache.Delete(ctx, accessDiscoveryConfigKey())
}

// InvalidateRegistrationConfig 使用户注册配置缓存失效。
func (c *ConfigCache) InvalidateRegistrationConfig(ctx context.Context) error {
	return c.cache.Delete(ctx, registrationConfigKey())
}

// InvalidateCaptchaConfig 使验证码公开配置缓存失效。
func (c *ConfigCache) InvalidateCaptchaConfig(ctx context.Context) error {
	return c.cache.Delete(ctx, captchaConfigKey())
}

// InvalidatePublicMonitorConfig 使公共实时监听大屏配置缓存失效。
func (c *ConfigCache) InvalidatePublicMonitorConfig(ctx context.Context) error {
	return c.cache.Delete(ctx, publicMonitorConfigKey())
}

// InvalidateAll 使所有配置缓存失效
func (c *ConfigCache) InvalidateAll(ctx context.Context) error {
	return c.cache.Delete(ctx,
		allConfigsKey(),
		icpConfigKey(),
		systemInfoConfigKey(),
		aprsConfigKey(),
		accessDiscoveryConfigKey(),
		registrationConfigKey(),
		captchaConfigKey(),
		publicMonitorConfigKey(),
	)
}

// GetCache 获取底层缓存接口（用于特殊操作）
func (c *ConfigCache) GetCache() *TwoLevelCache {
	return c.cache
}
