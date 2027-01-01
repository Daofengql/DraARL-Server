package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"draarl/internal/captcha"
	"draarl/internal/common"
	"draarl/internal/config"
	"draarl/internal/gormdb"
	"draarl/internal/handler"
	"draarl/internal/middleware"
	"draarl/pkg/storage"
	ws "draarl/pkg/websocket"

	"github.com/gin-gonic/gin"
)

type Server struct {
	config        *config.Configuration
	engine        *gin.Engine
	server        *http.Server
	health        *dependencyHealth
	listenerMu    sync.Mutex
	listener      net.Listener
	acceptStopped atomic.Bool
}

type onceCloseListener struct {
	net.Listener
	once sync.Once
	err  error
}

func (l *onceCloseListener) Close() error {
	l.once.Do(func() {
		l.err = l.Listener.Close()
	})
	return l.err
}

func New(cfg *config.Configuration) *Server {
	engine := newHTTPEngine(cfg)
	engine.Use(gin.Recovery())
	engine.Use(securityHeadersMiddleware())
	engine.Use(requestObservability())
	engine.Use(databaseTimezoneHeader(cfg))
	engine.Use(accessLogMiddleware())

	allowedOrigins := cfg.GetAllowedOrigins()
	allowedOriginSet := make(map[string]struct{}, len(allowedOrigins))
	for _, origin := range allowedOrigins {
		allowedOriginSet[strings.ToLower(origin)] = struct{}{}
	}

	// 初始化站点配置（如果数据库为空则从YAML迁移）
	initSiteConfigs(cfg)
	handler.InitQRLoginStore(cfg)
	captcha.InitVendorStore(cfg)

	// WebSocket Origin 白名单
	ws.SetAllowedOrigins(allowedOrigins)

	// CORS 中间件
	engine.Use(originGuardMiddleware(allowedOriginSet))

	s := &Server{
		config: cfg,
		engine: engine,
		health: newDependencyHealth(cfg),
	}

	// Initialize local storage synchronously and make a best-effort synchronous
	// connection for object storage. A remote provider may be temporarily down;
	// the background retry keeps API startup resilient.
	if !storage.IsEnabled() {
		if err := storage.Init(cfg); err != nil {
			log.Printf("[STORAGE] initial storage setup failed: %v", err)
			storage.StartInitInBackground(cfg)
		}
	}

	s.setupRoutes()

	return s
}

func newHTTPEngine(cfg *config.Configuration) *gin.Engine {
	engine := gin.New()
	if err := engine.SetTrustedProxies(cfg.System.HTTPTrustedProxyCIDRs); err != nil {
		log.Printf("配置 HTTP trusted proxies 失败，回退为直连模式: %v", err)
		_ = engine.SetTrustedProxies(nil)
	}
	return engine
}

func (s *Server) setupRoutes() {
	// 前端静态文件服务（根据编译标签选择嵌入模式或磁盘模式）
	setupFrontend(s.engine, s.config)
	s.engine.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	s.engine.GET("/readyz", s.health.ready)
	s.engine.GET("/metrics", middleware.AuthMiddleware(), middleware.LoadUserInfo(), middleware.RequireAdmin(), prometheusMetrics)
	// 本地存储文件服务
	s.engine.GET("/files/*key", handler.ServeLocalFile)
	siteConfigHandler := handler.NewSiteConfigHandler()
	s.engine.GET("/logo.png", siteConfigHandler.ServeLogo)
	s.engine.HEAD("/logo.png", siteConfigHandler.ServeLogo)
	s.engine.GET("/logo-dark.png", siteConfigHandler.ServeLogo)
	s.engine.HEAD("/logo-dark.png", siteConfigHandler.ServeLogo)
	s.engine.GET("/favicon.ico", siteConfigHandler.ServeLogo)
	s.engine.HEAD("/favicon.ico", siteConfigHandler.ServeLogo)

	// API 路由
	api := s.engine.Group("/api")
	messageAPIGuard := middleware.NewMessageAPIGuard(s.config.MessageAPI)
	{
		// 本地存储直传（token 鉴权，无需 JWT）
		api.PUT("/storage/put", handler.StorageDirectPut)
		api.GET("/storage/get", handler.StorageDirectGet)

		// 认证路由（无需 JWT）
		auth := api.Group("/auth")
		{
			auth.POST("/login", handler.Login)
			auth.POST("/logout", handler.Logout)
			auth.POST("/refresh", handler.RefreshToken)
			auth.POST("/register", handler.Register)
			auth.POST("/ws-token/clear", handler.ClearWSTokenCookie)
			auth.POST("/email-login", handler.EmailLogin)         // 邮箱验证码登录
			auth.POST("/send-code", handler.SendVerificationCode) // 发送邮箱验证码
			auth.POST("/verify-email", handler.VerifyEmail)       // 验证邮箱（注册用）
			auth.POST("/reset-password", handler.ResetPassword)   // 重置密码
			auth.POST("/qr/create", middleware.QRLoginCreateRateLimit(), handler.CreateQRLogin)
			auth.POST("/qr/status", middleware.QRLoginStatusRateLimit(), handler.GetQRLoginStatus)
			auth.POST("/qr/exchange", middleware.QRLoginExchangeRateLimit(), handler.ExchangeQRLogin)
		}

		// 验证码路由（无需认证）
		api.GET("/captcha", middleware.CaptchaRateLimit(), handler.GetCaptcha)
		api.POST("/captcha/verify", middleware.CaptchaVerifyRateLimit(), handler.VerifyVendorCaptcha)

		// 平台信息（无需认证）
		api.GET("/platform/info", handler.GetPlatformInfo)
		api.GET("/platform/totalstats", handler.GetTotalStats)

		// 站点配置（公开配置，无需认证）
		api.GET("/config/public", siteConfigHandler.GetPublicConfigs)

		// 公开接口（无需认证）
		api.GET("/public/monitor/config", middleware.PublicMonitorConfigRateLimit(), siteConfigHandler.GetPublicMonitorView)
		api.GET("/public/relays", middleware.PublicRelaySearchRateLimit(), handler.PublicSearchRelays)
		api.GET("/public/firmware/latest", handler.GetLatestFirmware)
		api.GET("/public/firmware/:id/download", middleware.PublicClientResourceRateLimit(), handler.DownloadFirmwareProxy)
		api.GET("/public/client-resources/manifest", middleware.PublicClientResourceRateLimit(), handler.GetClientResourceManifest)
		api.GET("/public/client-resources/artifacts/:artifact_id/download", middleware.PublicClientResourceRateLimit(), handler.GetClientResourceArtifactDownload)

		// Keycloak SSO 路由（无需认证）
		sso := api.Group("/sso")
		{
			sso.GET("/login", handler.GetSSOLoginURL)
			sso.GET("/callback", handler.SSOCallback)
			sso.POST("/exchange", handler.ExchangeSSOCode)
		}

		// 设备动态码绑定接口（设备端，无需 JWT）
		device := api.Group("/device")
		{
			device.POST("/pre-check", middleware.PreCheckRateLimit(), handler.PreCheck)
			device.POST("/request-code", middleware.RequestCodeRateLimit(), handler.RequestCode)
			device.POST("/confirm-bind", middleware.ConfirmBindRateLimit(), handler.ConfirmBind)
			device.POST("/access-points/token", middleware.AccessDiscoveryTokenRateLimit(), handler.IssueDeviceAccessPointToken)
			device.POST("/self/token", middleware.AccessDiscoveryTokenRateLimit(), handler.IssueDeviceSelfToken)
		}

		deviceSelf := device.Group("/self")
		deviceSelf.Use(middleware.DeviceControlAuth())
		{
			deviceSelf.GET("/status", handler.GetDeviceSelfStatus)
			deviceSelf.GET("/groups", handler.ListDeviceSelfGroups)
			deviceSelf.PUT("/group", handler.SwitchDeviceSelfGroup)
			deviceSelf.GET("/group/members", handler.ListDeviceSelfGroupMembers)
		}

		api.GET("/access-points", middleware.AccessDiscoveryListIPRateLimit(), middleware.AccessDiscoveryAuth(), middleware.AccessDiscoveryListUserRateLimit(), handler.ListAccessPoints)

		// Low-frequency centre admission. It authenticates only an invitation
		// token and returns an ephemeral UDP session; it never grants a user or
		// administrator session.
		api.POST("/inter-center/admit", middleware.CenterPeerAdmissionRateLimit(), handler.AdmitCenterPeerInvite)

		// 需要认证的路由
		protected := api.Group("")
		protected.Use(middleware.AuthMiddleware())
		protected.Use(middleware.LoadUserInfo()) // 加载用户ID到context
		{
			// SSO 绑定相关（需认证）
			protected.GET("/sso/status", handler.GetSSOStatus)
			protected.POST("/sso/bind", handler.SSOBind)
			protected.DELETE("/sso/unbind", handler.SSOUnbind)
			protected.POST("/auth/ws-token/sync", handler.SyncWSTokenCookie)
			protected.POST("/auth/qr/scan", middleware.QRLoginActionRateLimit(), handler.ScanQRLogin)
			protected.POST("/auth/qr/confirm", middleware.QRLoginActionRateLimit(), handler.ConfirmQRLogin)
			protected.POST("/auth/qr/reject", middleware.QRLoginActionRateLimit(), handler.RejectQRLogin)

			// 当前用户信息（所有认证用户可访问）
			protected.GET("/me", handler.GetCurrentUser)
			protected.PUT("/me", handler.UpdateProfile)
			protected.PUT("/me/password", handler.ChangeOwnPassword)
			protected.PUT("/me/email", handler.ChangeEmail) // 修改邮箱

			// 设备密码管理（所有认证用户可访问）
			protected.GET("/user/device-password", handler.GetDevicePassword)
			protected.PUT("/user/device-password", handler.UpdateDevicePassword)
			protected.POST("/user/device-password/regenerate", handler.RegenerateDevicePassword)

			// 设备动态码绑定（Web 端，需要审核通过）
			protected.POST("/device/bind", middleware.BindRateLimit(), handler.BindDevice)
			protected.POST("/device/submit-config", middleware.SubmitConfigRateLimit(), handler.SubmitDeviceConfig)

			// 文件上传（所有认证用户可访问，用于头像上传）
			protected.POST("/upload/file", handler.UploadFile)

			// 存储直传
			protected.POST("/storage/presign-put", handler.PresignPut)

			// 操作证相关（所有认证用户可访问）
			protected.POST("/upload/operator-certificate", handler.UploadOperatorCertificate)
			protected.GET("/operator-certificate", handler.GetOperatorCertificate)

			// 通联日志（用户只能操作自己的记录）
			protected.GET("/logbooks", handler.GetLogbooks)
			protected.GET("/logbooks/:id", handler.GetLogbook)
			protected.POST("/logbooks", handler.CreateLogbook)
			protected.PUT("/logbooks/:id", handler.UpdateLogbook)
			protected.DELETE("/logbooks/:id", handler.DeleteLogbook)
			protected.DELETE("/logbooks/batch", handler.BatchDeleteLogbooks)

			// 电台预设（用户只能操作自己的预设）
			protected.GET("/user/radio-presets", handler.GetRadioPresets)
			protected.POST("/user/radio-presets", handler.CreateRadioPreset)
			protected.PUT("/user/radio-presets/:id", handler.UpdateRadioPreset)
			protected.DELETE("/user/radio-presets/:id", handler.DeleteRadioPreset)
			protected.PUT("/user/radio-presets/reorder", handler.ReorderRadioPresets)

			// 用户管理（部分需要管理员权限）
			admin := protected.Group("")
			admin.Use(middleware.RequireAdmin())
			{
				admin.GET("/users", handler.GetUsers)
				admin.PUT("/users/:id", handler.UpdateUser)
				admin.DELETE("/users/:id", handler.DeleteUser)
				admin.PUT("/users/:id/status", handler.UpdateUserStatus)
				admin.GET("/users/:id", handler.GetUserDetail)
				admin.GET("/admin/users/:id/device-password", handler.AdminGetUserDevicePassword)
				// 放在 /auth 路径下，使浏览器携带限定为 /api/auth 的 refresh cookie，
				// 切换成功时可以吊销当前管理员会话。
				admin.POST("/auth/switch-login/:id", handler.AdminSwitchLogin)

				// 用户审批相关
				admin.GET("/approvals/pending", handler.GetPendingApprovals)
				admin.PUT("/approvals/:id/approve", handler.ApproveUser)

				// 操作证审批相关
				admin.GET("/certificate-approvals", handler.GetCertificateApprovals)
				admin.PUT("/operator-certificates/:id/approve", handler.ApproveOperatorCertificate)

				// Logo和Favicon管理（管理员专用）
				admin.POST("/upload/logo", handler.UploadLogo)
				admin.DELETE("/config/logo", siteConfigHandler.DeleteLogo)
				admin.POST("/upload/favicon", handler.UploadFavicon)
				admin.DELETE("/config/favicon", siteConfigHandler.DeleteFavicon)

				// 通联日志管理（管理员可操作所有记录）
				admin.GET("/admin/logbooks", handler.AdminGetLogbooks)
				admin.GET("/admin/logbooks/:id", handler.AdminGetLogbook)
				admin.PUT("/admin/logbooks/:id", handler.AdminUpdateLogbook)
				admin.DELETE("/admin/logbooks/:id", handler.AdminDeleteLogbook)
				admin.DELETE("/admin/logbooks/batch", handler.AdminBatchDeleteLogbooks)

				// 管理员群组管理使用独立的全量视角，避免复用普通用户可见性过滤。
				admin.GET("/admin/groups", handler.GetAdminGroups)
				admin.GET("/admin/radio/sessions", handler.AdminGetRadioSessions)
				admin.DELETE("/admin/radio/sessions/:session_id", handler.AdminDeleteRadioSession)
			}

			// 修改用户密码（用户本人或管理员可访问）
			protected.PUT("/users/:id/password", handler.UpdateUserPassword)
			// 获取用户公开信息（任何登录用户可访问）
			protected.GET("/users/:id/public", handler.GetUserPublicInfo)
			// 通过用户名获取用户公开信息（任何登录用户可访问）
			protected.GET("/users/name/:username/public", handler.GetUserPublicInfoByName)

			// 设备相关（需要审核通过）
			approved := protected.Group("")
			approved.Use(middleware.RequireApproved())
			{
				approved.GET("/devices", handler.GetDevices)
				approved.GET("/devices/list", handler.GetDevices) // 兼容旧接口
				approved.GET("/device/get", handler.GetDevice)
				approved.GET("/devices/:id", handler.GetDevice)
				approved.GET("/device/qths", handler.GetDeviceQTHs)
				approved.GET("/user/device-default-group", handler.GetDeviceDefaultGroup)
				approved.PUT("/user/device-default-group", handler.UpdateDeviceDefaultGroup)
				approved.PUT("/devices/:id", handler.UpdateDevice)
				approved.DELETE("/devices/:id", handler.DeleteDevice)
				approved.POST("/device/changegroup", handler.ChangeDeviceGroup)
				approved.PUT("/devices/:id/group", handler.ChangeDeviceGroup) // RESTful 风格

				approved.GET("/device/qth", handler.GetDevice) // 兼容旧接口

				// 设备配置同步 API（UDP 普通设备）
				approved.GET("/devices/:id/config", handler.GetDeviceConfig)
				approved.PUT("/devices/:id/config", handler.UpdateDeviceConfig)
				approved.POST("/devices/:id/config/sync", handler.SyncDeviceConfig)

				// 群组相关
				approved.GET("/groups", handler.GetGroups)
				approved.GET("/group/list", handler.GetGroups) // 兼容旧接口
				approved.GET("/groups/:id", handler.GetGroup)
				approved.GET("/groups/:id/devices", handler.GetGroupDevices)
				approved.GET("/groups/:id/messages", messageAPIGuard.Middleware(), handler.GetGroupMessages)
				approved.GET("/groups/:id/messages/:message_id", messageAPIGuard.Middleware(), handler.GetGroupMessage)
				approved.POST("/groups", handler.CreateGroup)
				approved.POST("/group/create", handler.CreateGroup) // 兼容旧接口
				approved.POST("/groups/search", handler.SearchGroups)
				// 加入群组
				approved.POST("/groups/:id/join", middleware.GroupJoinPasswordRateLimit(), handler.JoinGroup)
				// 获取群组成员列表
				approved.GET("/groups/:id/members", handler.GetGroupMembers)
				// 离开群组
				approved.POST("/groups/:id/leave", handler.LeaveGroup)

				// 实体群组自动播报；handler 内再次校验群主或站点管理员权限。
				approved.GET("/groups/:id/broadcast-audios", handler.ListBroadcastAudios)
				approved.GET("/groups/:id/broadcast-context", handler.GetBroadcastContext)
				approved.POST("/groups/:id/broadcast-audios", handler.UploadBroadcastAudio)
				approved.GET("/groups/:id/broadcast-audios/:audioId", handler.GetBroadcastAudio)
				approved.DELETE("/groups/:id/broadcast-audios/:audioId", handler.DeleteBroadcastAudio)
				approved.GET("/groups/:id/broadcast-schedules", handler.ListBroadcastSchedules)
				approved.POST("/groups/:id/broadcast-schedules", handler.CreateBroadcastSchedule)
				approved.PATCH("/groups/:id/broadcast-schedules/:scheduleId", handler.UpdateBroadcastSchedule)
				approved.DELETE("/groups/:id/broadcast-schedules/:scheduleId", handler.DeleteBroadcastSchedule)
				approved.POST("/groups/:id/broadcast-schedules/:scheduleId/run", handler.RunBroadcastSchedule)
				approved.GET("/groups/:id/broadcast-runs", handler.ListBroadcastRuns)
				approved.POST("/groups/:id/broadcast-runs/:runId/cancel", handler.CancelBroadcastRun)

				// 群组管理操作（需要群组所有者或管理员权限）
				groupOwner := approved.Group("")
				groupOwner.Use(middleware.RequireAdminOrOwner())
				{
					groupOwner.PUT("/groups/:id", handler.UpdateGroup)
					groupOwner.DELETE("/groups/:id", handler.DeleteGroup)
					groupOwner.DELETE("/groups/:id/members/:userId", handler.RemoveGroupMember)
					// 踢出设备
					groupOwner.DELETE("/groups/:id/devices/:deviceId", handler.KickDevice)
					groupOwner.PUT("/groups/:id/devices/:deviceId/comm-control", handler.UpdateGroupDeviceCommControl)
				}
				// 兼容旧接口没有 :id 路径参数，处理器从 JSON/query 读取 ID 并自行执行同等权限校验。
				approved.POST("/group/update", handler.UpdateGroup)
				approved.POST("/group/delete", handler.DeleteGroup)
			}

			// 虚拟互联组管理（需要管理员权限）
			admin.POST("/group-links", handler.CreateVirtualGroup)
			admin.GET("/group-links", handler.GetVirtualGroups)
			admin.GET("/group-links/available-targets", handler.GetAvailableTargetGroups)
			admin.GET("/group-links/:id", handler.GetVirtualGroup)
			admin.PUT("/group-links/:id", handler.UpdateVirtualGroup)
			admin.DELETE("/group-links/:id", handler.DeleteVirtualGroup)
			admin.GET("/group-links/:id/targets", handler.GetGroupLinkTargets)
			admin.POST("/group-links/:id/targets", handler.AddGroupLinkTarget)
			admin.DELETE("/group-links/:id/targets/:targetId", handler.RemoveGroupLinkTarget)
			admin.PUT("/group-links/:id/broadcast-policy", handler.UpdateVirtualGroupBroadcastPolicy)

			// 中继台和服务器（需要管理员权限）
			admin.GET("/relays", handler.GetRelays)
			admin.GET("/relay/list", handler.GetRelays) // 兼容旧接口
			admin.POST("/relay/create", handler.CreateRelay)
			admin.POST("/relay/update", handler.UpdateRelay)
			admin.POST("/relay/delete", handler.DeleteRelay)
			// 中心到中心群组互联：只保存显式群组映射，不同步用户和设备。
			admin.GET("/inter-center-links", handler.ListInterCenterLinks)
			admin.POST("/inter-center-links", handler.CreateInterCenterLink)
			admin.POST("/inter-center-links/invites", handler.CreateCenterPeerInvite)
			admin.POST("/inter-center-links/import", handler.ImportCenterPeerInvite)
			admin.PUT("/inter-center-links/:id", handler.UpdateInterCenterLink)
			admin.DELETE("/inter-center-links/:id", handler.DeleteInterCenterLink)

			// 设备配置管理（管理员权限，可操作任意设备）
			admin.GET("/admin/devices/:id/config", handler.AdminGetDeviceConfig)
			admin.PUT("/admin/devices/:id/config", handler.AdminUpdateDeviceConfig)
			admin.POST("/admin/devices/:id/config/sync", handler.AdminSyncDeviceConfig)

			// 操作日志（需要管理员权限）
			admin.GET("/operatorlog/list", handler.GetOperatorLogs)
			admin.GET("/operatorlog/stats", handler.GetOperatorLogStats)

			// 通信记录（需要登录，管理员可查看所有记录，普通用户只能查看自己设备的记录）
			// 注意：具体路径必须在 :id 路由之前定义，否则会被 :id 匹配
			protected.GET("/comm-records", handler.GetCommRecords)
			protected.GET("/comm-records/user-stats", handler.GetUserCommStats)
			protected.GET("/comm-records/user-trend", handler.GetUserCommTrend)
			protected.GET("/comm-records/:id", handler.GetCommRecord)
			// 通信记录管理（需要管理员权限）
			admin.DELETE("/comm-records/:id", handler.DeleteCommRecord)
			admin.GET("/comm-records/stats", handler.GetCommRecorderStats)
			admin.GET("/comm-records/system-stats", handler.GetSystemCommStats)
			admin.GET("/comm-records/system-trend", handler.GetSystemCommTrend)

			// 通信设置（管理员权限）
			admin.GET("/config/comm-settings", handler.GetCommSettings)
			admin.PUT("/config/comm-settings", handler.UpdateCommSettings)

			// 缓存监控（需要管理员权限）
			cacheHandler := handler.NewCacheMetricsHandler()
			admin.GET("/cache/metrics", cacheHandler.GetCacheMetrics)
			admin.POST("/cache/metrics/reset", cacheHandler.ResetCacheMetrics)
			admin.POST("/cache/clear", cacheHandler.ClearAllCache)
			admin.GET("/udp/metrics", handler.GetUDPMetrics)
			admin.GET("/broadcast/metrics", handler.GetBroadcastMetrics)
			admin.GET("/system/overview", handler.GetSystemOverview)
			admin.GET("/broadcast/health", handler.GetBroadcastHealth)
			admin.PUT("/broadcast/runtime", handler.UpdateBroadcastOperationalState)
			admin.POST("/broadcast/emergency-stop", handler.EmergencyStopBroadcasts)

			// 站点配置管理（读取需要登录，修改需要管理员权限）
			// 【S3 安全修复】站点配置含密钥（SMTP 授权码等），分类读取收敛为管理员 + 脱敏
			admin.GET("/config/category/:category", siteConfigHandler.GetConfigsByCategory)
			// 修改路由（需要管理员权限）
			admin.PUT("/config", siteConfigHandler.UpdateConfig)
			admin.PUT("/config/icp", siteConfigHandler.UpdateICPConfig)
			admin.PUT("/config/system", siteConfigHandler.UpdateSystemInfoConfig)
			admin.PUT("/config/aprs", siteConfigHandler.UpdateAPRSConfig)
			admin.GET("/config/access-discovery", siteConfigHandler.GetAccessDiscoveryConfig)
			admin.PUT("/config/access-discovery", siteConfigHandler.UpdateAccessDiscoveryConfig)
			admin.GET("/config/registration", siteConfigHandler.GetRegistrationConfig)
			admin.PUT("/config/registration", siteConfigHandler.UpdateRegistrationConfig)
			admin.GET("/config/captcha", siteConfigHandler.GetCaptchaConfig)
			admin.PUT("/config/captcha", siteConfigHandler.UpdateCaptchaConfig)
			admin.GET("/config/all", siteConfigHandler.GetAllConfigs)
			admin.GET("/config/system", siteConfigHandler.GetSystemInfoConfig)
			admin.GET("/config/aprs", siteConfigHandler.GetAPRSConfig)
			admin.GET("/config/aprs/logs", siteConfigHandler.GetAPRSLogs)
			// SMTP 配置（需要管理员权限）
			admin.GET("/config/smtp", siteConfigHandler.GetSMTPConfig)
			admin.PUT("/config/smtp", siteConfigHandler.UpdateSMTPConfig)
			// 公共实时监听大屏配置（需要管理员权限）
			admin.GET("/config/public-monitor", siteConfigHandler.GetPublicMonitorConfig)
			admin.PUT("/config/public-monitor", siteConfigHandler.UpdatePublicMonitorConfig)
			admin.PUT("/admin/groups/:id/public-monitor", siteConfigHandler.UpdateGroupPublicMonitor)

			// 资源管理（需要管理员权限）
			assetHandler := handler.NewAssetHandler()
			admin.GET("/assets", assetHandler.GetAssets)                // 获取资源列表
			admin.POST("/assets/folder", assetHandler.CreateFolder)     // 创建文件夹
			admin.POST("/assets/upload", assetHandler.UploadFile)       // 上传文件（multipart 兼容）
			admin.POST("/assets/complete", assetHandler.CompleteUpload) // 直传完成后落库
			admin.PUT("/assets/:id", assetHandler.UpdateAsset)          // 更新资源（重命名、备注）
			admin.PUT("/assets/:id/move", assetHandler.MoveAsset)       // 移动资源
			admin.POST("/assets/:id/replace", assetHandler.ReplaceFile) // 覆盖文件
			admin.DELETE("/assets/:id", assetHandler.DeleteAsset)       // 删除资源

			// 固件管理（管理员权限）
			admin.GET("/firmware", handler.ListFirmware)
			admin.POST("/firmware", handler.UploadFirmware)
			admin.POST("/firmware/complete", handler.CompleteFirmwareUpload)
			admin.DELETE("/firmware/:id", handler.DeleteFirmware)

			// 客户端资源分发（管理员权限）
			admin.GET("/storage/audit", handler.AuditStorage)
			admin.GET("/client-resources/staging", handler.ListClientResourceStaging)
			admin.POST("/client-resources/staging/retry", handler.RetryClientResourceStaging)
			admin.GET("/client-resources", handler.ListClientResources)
			admin.POST("/client-resources", handler.CreateClientResource)
			admin.GET("/client-resources/:resource_id", handler.GetClientResource)
			admin.PATCH("/client-resources/:resource_id", handler.UpdateClientResource)
			admin.DELETE("/client-resources/:resource_id", handler.DeleteClientResource)
			admin.GET("/client-resources/:resource_id/releases", handler.ListClientResourceReleases)
			admin.POST("/client-resources/:resource_id/releases", handler.CreateClientResourceRelease)
			admin.GET("/client-resources/:resource_id/releases/:release_id", handler.GetClientResourceRelease)
			admin.POST("/client-resources/:resource_id/releases/:release_id/artifacts/complete", handler.CompleteClientResourceArtifact)
			admin.POST("/client-resources/:resource_id/releases/:release_id/publish", handler.PublishClientResourceRelease)
			admin.DELETE("/client-resources/:resource_id/releases/:release_id", handler.DeleteClientResourceRelease)

			// 资源公开接口（前台下载中心使用）
			api.GET("/assets/tree", assetHandler.GetAssetTree)           // 获取目录树
			api.GET("/assets/folder/:id", assetHandler.GetFolderFiles)   // 获取文件夹下的文件
			api.GET("/assets/:id/download", assetHandler.GetDownloadURL) // 获取下载链接

			// 在线收发 API（需要审核通过）
			radio := approved.Group("/radio")
			registerRadioRoutes(radio)
		}
	}

	// WebSocket 路由（无需认证）
	s.engine.GET("/ws", func(c *gin.Context) {
		ws.HandleWebSocket(c.Writer, c.Request)
	})
	s.engine.GET("/ws/monitor", func(c *gin.Context) {
		ws.HandleMonitorWebSocket(c.Writer, c.Request, c.ClientIP())
	})
}

func registerRadioRoutes(radio *gin.RouterGroup) {
	radio.GET("/config", handler.GetRadioConfig)
	radio.GET("/status", handler.GetRadioStatus)
	radio.GET("/sessions", handler.GetRadioSessions)
	radio.PUT("/sessions/:session_id/routing", handler.UpdateRadioSessionRouting)
	radio.DELETE("/sessions/:session_id", handler.DeleteRadioSession)
	radio.GET("/groups/stats", handler.GetRadioGroupStats)
	radio.GET("/groups/:id/devices", handler.GetRadioGroupDevices)
}

// initSiteConfigs 初始化站点配置（如果数据库为空则创建默认值）
func initSiteConfigs(cfg *config.Configuration) {
	repo := gormdb.GetSiteConfigRepo()

	// 检查是否已有配置
	configs, err := repo.GetAll()
	if err != nil {
		log.Printf("检查站点配置失败: %v", err)
		return
	}

	// 如果已有配置，跳过初始化
	if len(configs) > 0 {
		log.Println("站点配置已存在，跳过初始化")
		return
	}

	log.Println("站点配置为空的初始化默认值")

	// 初始化默认配置（空值或最小默认值）
	if err := repo.InitDefaultConfigs(
		"",                   // ICP - 空
		common.SiteName,      // 系统名称
		common.SiteShortName, // 系统简称
		"",                   // Logo URL
		"zh",                 // 语言
		"china.aprs2.net",    // APRS 服务器
		"14580",              // APRS 端口
		"",                   // 本机地址
		"60050",              // 本机端口
		"",                   // 呼号
		"10",                 // SSID
		"000000",             // 海拔
		0,                    // 纬度
		0,                    // 经度
	); err != nil {
		log.Printf("初始化站点配置失败: %v", err)
		return
	}

	log.Println("站点配置初始化完成")

	// 初始化默认 SMTP 配置
	smtpConfig := gormdb.SMTPConfig{
		Host:        "smtp.qq.com",
		Port:        465,
		UseSSL:      true,
		SenderName:  "DraARL麟链",
		SenderEmail: "",
		Password:    "",
	}
	if err := repo.SetSMTPConfig(smtpConfig); err != nil {
		log.Printf("初始化 SMTP 配置失败: %v", err)
	} else {
		log.Println("SMTP 配置初始化完成")
	}
}

func (s *Server) Start() error {
	addr := fmt.Sprintf(":%s", s.config.Web.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.StartWithListener(ln)
}

// StartWithListener serves HTTP on an already-bound listener (used for Route B
// hot-reload FD handoff as well as normal Start()).
func (s *Server) StartWithListener(ln net.Listener) error {
	if ln == nil {
		return errors.New("HTTP listener is nil")
	}
	addr := ln.Addr().String()
	wrapped := &onceCloseListener{Listener: ln}
	s.listenerMu.Lock()
	s.acceptStopped.Store(false)
	s.listener = wrapped
	s.server = &http.Server{
		Addr:              addr,
		Handler:           s.engine,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	s.listenerMu.Unlock()

	log.Printf("HTTP 服务器启动在 %s", addr)
	err := s.server.Serve(wrapped)
	if err != nil && !errors.Is(err, http.ErrServerClosed) && !s.acceptStopped.Load() {
		return err
	}
	return nil
}

// StopAccepting closes the listener without terminating active connections so
// in-flight requests drain while a successor worker takes over accepting.
// Keep-alives are disabled so persistent clients reconnect to the new worker.
func (s *Server) StopAccepting() error {
	s.listenerMu.Lock()
	ln := s.listener
	httpSrv := s.server
	s.acceptStopped.Store(true)
	s.listenerMu.Unlock()
	if httpSrv != nil {
		httpSrv.SetKeepAlivesEnabled(false)
	}
	if ln == nil {
		return nil
	}
	if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

// CheckReadiness verifies database and Redis connectivity without listening.
func (s *Server) CheckReadiness(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := gormdb.PingContext(checkCtx); err != nil {
		return fmt.Errorf("database not ready: %w", err)
	}
	if s.health != nil && s.health.redis != nil {
		if err := s.health.redis.Ping(checkCtx).Err(); err != nil {
			return fmt.Errorf("redis not ready: %w", err)
		}
	}
	return nil
}

// Shutdown 优雅关闭 HTTP 服务
func (s *Server) Shutdown(ctx context.Context) error {
	if s.health != nil {
		defer func() { _ = s.health.redis.Close() }()
	}
	s.listenerMu.Lock()
	httpSrv := s.server
	s.acceptStopped.Store(true)
	s.listenerMu.Unlock()
	if httpSrv == nil {
		return nil
	}
	log.Println("正在关闭 HTTP 服务器...")
	if err := httpSrv.Shutdown(ctx); err != nil {
		log.Printf("HTTP 服务器关闭失败: %v", err)
		return err
	}
	log.Println("HTTP 服务器已关闭")
	return nil
}

func (s *Server) GetEngine() *gin.Engine {
	return s.engine
}

func originGuardMiddleware(allowedOriginSet map[string]struct{}) gin.HandlerFunc {
	return func(c *gin.Context) {
		requestOrigin, hasBrowserSource := requestSourceOrigin(c)
		if hasBrowserSource {
			if requestOrigin == "" {
				abortOriginNotAllowed(c)
				return
			}
			if _, allowed := allowedOriginSet[requestOrigin]; !allowed {
				abortOriginNotAllowed(c)
				return
			}

			if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" {
				c.Writer.Header().Set("Vary", "Origin")
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
				c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Requested-With")
				c.Writer.Header().Set("Access-Control-Expose-Headers", "X-Trace-ID, X-Database-Timezone")
				c.Writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			} else {
				c.Writer.Header().Set("Vary", "Origin, Referer")
			}
		}

		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		isLocalStorageTransfer := (c.Request.Method == http.MethodPut && c.Request.URL.Path == "/api/storage/put") ||
			(c.Request.Method == http.MethodGet && c.Request.URL.Path == "/api/storage/get")
		if hasTokenLikeQuery(c.Request.URL.RawQuery) && !isLocalStorageTransfer {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"code":    400,
				"message": "token_query_not_allowed",
			})
			return
		}

		c.Next()
	}
}

func abortOriginNotAllowed(c *gin.Context) {
	if c.Request.Method == http.MethodOptions {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}

	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
		"code":    403,
		"message": "origin_not_allowed",
	})
}

func securityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Writer.Header().Set("X-Content-Type-Options", "nosniff")
		c.Writer.Header().Set("X-Frame-Options", "DENY")
		c.Writer.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Writer.Header().Set("Permissions-Policy", "camera=(), geolocation=(self), microphone=(self)")
		c.Next()
	}
}

func requestSourceOrigin(c *gin.Context) (string, bool) {
	if origin := strings.TrimSpace(c.GetHeader("Origin")); origin != "" {
		return normalizeOrigin(origin), true
	}

	if referer := strings.TrimSpace(c.GetHeader("Referer")); referer != "" {
		return originFromURL(referer), true
	}

	return "", false
}

func originFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}

	return normalizeOrigin(parsed.Scheme + "://" + parsed.Host)
}

func normalizeOrigin(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	trimmed = strings.TrimSuffix(trimmed, "/")
	return trimmed
}
