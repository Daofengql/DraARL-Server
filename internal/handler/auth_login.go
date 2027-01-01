package handler

import (
	"context"
	"crypto/rand"
	"draarl/internal/common"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"strconv"
	"time"

	"draarl/internal/email"
	gormdb "draarl/internal/gormdb"
	oplog "draarl/internal/log"
	"draarl/internal/protocol"
	"draarl/pkg/cache"
	appcrypto "draarl/pkg/crypto"
	"draarl/pkg/minio"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

// A fixed valid bcrypt hash equalizes the expensive password-check path when
// the username/email lookup returns no account. It is not used for storage or
// authentication and contains no application secret.
// #nosec G101 -- Public dummy bcrypt hash equalizes unknown-user verification cost; never authenticates an account.
const unknownLoginDummyPasswordHash = "$2b$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

func buildLoginUserData(user *gormdb.User) gin.H {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return buildLoginUserDataContext(ctx, user)
}

func buildLoginUserDataContext(ctx context.Context, user *gormdb.User) gin.H {
	roles := user.GetRoles()
	lastGroupID, _ := gormdb.NewUserRepository().WithContext(ctx).GetUserLastGroupID(user.ID, protocol.DraARLDevModelBrowser)

	return gin.H{
		"id":              user.ID,
		"username":        user.Name,
		"nickname":        user.NickName,
		"callsign":        user.CallSign,
		"role":            getRoleName(roles),
		"roles":           roles,
		"status":          user.Status,
		"approval_status": user.ApprovalStatus,
		"avatar":          minio.GetAvatarURL(user.Avatar),
		"avatar_thumb":    minio.GetAvatarThumbURL(user.Avatar),
		"phone":           user.Phone,
		"address":         user.Address,
		"introduction":    user.Introduction,
		"sex":             user.Sex,
		"birthday":        user.Birthday,
		"isAdmin":         hasRoleGORM(user, "admin"),
		"dmrid":           user.DMRID,
		"mdcid":           user.MDCID,
		"alarm_msg":       user.AlarmMsg,
		"last_group_id":   lastGroupID,
		"last_login_time": func() string {
			if user.LastLoginTime != nil {
				return common.FormatAPITime(user.LastLoginTime)
			}
			return ""
		}(),
		"last_login_ip":          user.LastLoginIP,
		"last_login_ip_location": getIPLocation(user.LastLoginIP),
		"login_err_times":        user.LoginErrTimes,
		"created_at":             common.FormatAPITime(user.CreateTime),
		"updated_at":             common.FormatAPITime(user.UpdateTime),
	}
}

// Logout 用户登出

func Register(c *gin.Context) {
	var req RegisterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "请求参数错误",
		})
		return
	}
	if err := validateNewUserPassword(req.Password); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "message": err.Error()})
		return
	}
	// Consume the registration budget before database lookups or password work.
	// This bounds both enumeration and expensive registration attempts per IP.
	if !allowRegistration(c.ClientIP()) {
		writeErrorResponse(c, http.StatusTooManyRequests, gin.H{
			"code":    http.StatusTooManyRequests,
			"message": "注册请求过于频繁，请稍后再试",
		})
		return
	}

	repo := gormdb.NewUserRepository().WithContext(c.Request.Context())
	req.CallSign = gormdb.NormalizeCallSign(req.CallSign)

	// 检查用户名是否已存在
	existing, _ := repo.GetUserByName(req.Username)
	if existing != nil {
		writeErrorResponse(c, http.StatusConflict, gin.H{
			"code":    409,
			"message": "用户名已存在",
		})
		return
	}

	// 检查呼号是否已存在
	if req.CallSign != "" {
		available, err := repo.IsCallSignAvailable(req.CallSign, 0)
		if err != nil {
			writeErrorResponse(c, http.StatusInternalServerError, gin.H{
				"code":    500,
				"message": "校验呼号失败",
			})
			return
		}
		if !available {
			writeErrorResponse(c, http.StatusConflict, gin.H{
				"code":    409,
				"message": "呼号已被使用",
			})
			return
		}
	}

	// 检查手机号是否已存在（手机号可选）
	if req.Phone != "" {
		existingPhone, _ := repo.GetUserByPhone(req.Phone)
		if existingPhone != nil {
			writeErrorResponse(c, http.StatusConflict, gin.H{
				"code":    409,
				"message": "手机号已被注册",
			})
			return
		}
	}

	// 检查邮箱是否已被注册
	existingEmail, _ := repo.GetUserByEmail(req.Email)
	if existingEmail != nil {
		writeErrorResponse(c, http.StatusConflict, gin.H{
			"code":    409,
			"message": "该邮箱已被注册",
		})
		return
	}

	registrationConfig, err := gormdb.GetSiteConfigRepo().GetRegistrationConfig()
	if err != nil {
		log.Printf("获取注册配置失败: %v", err)
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "获取注册配置失败",
		})
		return
	}

	emailVerified := false
	if registrationConfig.RequireEmailVerification {
		if req.SessionID == "" || req.EmailCode == "" {
			writeErrorResponse(c, http.StatusBadRequest, gin.H{
				"code":    400,
				"message": "请完成邮箱验证",
			})
			return
		}

		mgr := email.GetVerificationManager()
		session, err := mgr.Verify(req.SessionID, req.EmailCode)
		if err != nil {
			writeErrorResponse(c, http.StatusBadRequest, gin.H{
				"code":    400,
				"message": "邮箱验证码错误或已过期",
			})
			return
		}
		// 验证用途是否正确
		if session.Purpose != email.PurposeRegister {
			writeErrorResponse(c, http.StatusBadRequest, gin.H{
				"code":    400,
				"message": "验证码用途不正确",
			})
			return
		}
		// 验证邮箱是否匹配
		if session.Email != req.Email {
			writeErrorResponse(c, http.StatusBadRequest, gin.H{
				"code":    400,
				"message": "邮箱地址不匹配",
			})
			return
		}
		mgr.DeleteSession(req.SessionID)
		emailVerified = true
	}

	// 加密密码
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "密码加密失败",
		})
		return
	}

	// 生成设备准入密码
	devicePassword, err := generateDevicePassword()
	if err != nil {
		log.Printf("生成设备密码失败: %v", err)
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    http.StatusInternalServerError,
			"message": "设备密码生成失败",
		})
		return
	}
	encryptedDevicePassword, err := appcrypto.Encrypt(devicePassword)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "设备密码加密失败",
		})
		return
	}

	// 创建用户
	nickname := req.NickName
	if nickname == "" {
		nickname = req.Username
	}

	user := &gormdb.User{
		Name:           req.Username,
		Password:       string(hashedPassword),
		DevicePassword: encryptedDevicePassword,
		NickName:       nickname,
		CallSign:       req.CallSign,
		Phone:          req.Phone,
		Email:          req.Email,
		EmailVerified:  emailVerified,
		Status:         1,
		ApprovalStatus: 0, // 待审核状态
		Roles:          "user",
	}

	if err := repo.CreateUser(user); err != nil {
		if err == gormdb.ErrCallSignConflict {
			writeErrorResponse(c, http.StatusConflict, gin.H{
				"code":    409,
				"message": "呼号已被使用",
			})
			return
		}
		log.Printf("创建用户失败: %v", err)
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "创建用户失败",
		})
		return
	}
	if userCache := cache.GetUserCache(); userCache != nil {
		// 注册前的用户名存在性检查可能已经留下负缓存；创建成功后立即清除，
		// 避免新用户在负缓存 TTL 内被认证中间件误判为不存在。
		_ = userCache.InvalidateUser(c.Request.Context(), user.ID, user.Name)
	}

	// 记录审计日志
	oplog.AddLog(
		fmt.Sprintf("用户注册成功: %s (%s)", user.Name, user.CallSign),
		"register",
		user.ID,
		user.Name,
		user.CallSign,
		c.ClientIP(),
	)

	c.JSON(http.StatusCreated, gin.H{
		"code":    201,
		"message": "注册成功，请等待管理员审核",
		"data": gin.H{
			"id":              user.ID,
			"username":        user.Name,
			"nickname":        user.NickName,
			"approval_status": user.ApprovalStatus,
			"device_password": devicePassword, // 仅显示一次
		},
	})
}

// GetCurrentUser 获取当前用户信息

func Login(c *gin.Context) {
	var req LoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		log.Printf("登录请求参数错误: %v", err)
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "请求参数错误",
		})
		return
	}

	log.Printf("登录请求: username=%s", req.Username)

	if !VerifyCaptchaCodeWithIP(c.Request.Context(), req.CaptchaID, req.CaptchaCode, c.ClientIP()) {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "验证码错误或已过期",
		})
		return
	}
	// 使用 GORM 查询用户（支持用户名或邮箱）
	repo := gormdb.NewUserRepository().WithContext(c.Request.Context())
	user, err := repo.GetUserByNameOrEmail(req.Username)
	if err != nil {
		// A backend failure is not evidence of an unknown account. Do not charge
		// the source-IP guard or lock out legitimate users during a DB outage.
		log.Printf("查询用户失败: %v", err)
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{
			"code":    401,
			"message": "用户名或密码错误",
		})
		return
	}
	if user == nil {
		if locked, retryAfter := unknownLoginIPGuardCheck(c.ClientIP()); locked {
			retrySeconds := int(retryAfter / time.Second)
			if retryAfter%time.Second != 0 {
				retrySeconds++
			}
			if retrySeconds < 1 {
				retrySeconds = 1
			}
			c.Header("Retry-After", strconv.Itoa(retrySeconds))
			writeErrorResponse(c, http.StatusTooManyRequests, gin.H{
				"code":    http.StatusTooManyRequests,
				"message": "登录请求过于频繁，请稍后再试",
			})
			return
		}
		// Keep unknown-account attempts bounded by source IP and perform a
		// dummy bcrypt check so account enumeration is not timing-trivial.
		_ = bcrypt.CompareHashAndPassword([]byte(unknownLoginDummyPasswordHash), []byte(req.Password))
		if !unknownLoginIPGuardRecordFailure(c.ClientIP()) {
			log.Printf("未知账号登录保护状态表已满，拒绝来源: %s", c.ClientIP())
			writeErrorResponse(c, http.StatusTooManyRequests, gin.H{
				"code":    http.StatusTooManyRequests,
				"message": "登录请求过于频繁，请稍后再试",
			})
			return
		}
		log.Printf("用户不存在: %s", req.Username)
		// 记录登录失败审计日志（用户不存在）
		oplog.AddLog(
			fmt.Sprintf("登录失败: 用户名 %s 不存在, IP: %s", req.Username, c.ClientIP()),
			"login_failed",
			0,
			req.Username,
			"",
			c.ClientIP(),
		)
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{
			"code":    401,
			"message": "用户名或密码错误",
		})
		return
	}
	// 【暴力破解防护】连续失败锁定检查（验证码已通过，消耗成本高）
	if locked, retryAfter := loginGuardCheck(user.Name); locked {
		log.Printf("登录失败次数过多，账号 %s 已临时锁定", user.Name)
		retrySeconds := int(retryAfter / time.Second)
		if retryAfter%time.Second != 0 {
			retrySeconds++
		}
		if retrySeconds < 1 {
			retrySeconds = 1
		}
		c.Header("Retry-After", strconv.Itoa(retrySeconds))
		writeErrorResponse(c, http.StatusTooManyRequests, gin.H{
			"code":    429,
			"message": "登录失败次数过多，账号已临时锁定，请稍后再试",
		})
		return
	}

	// 验证密码（仅支持 bcrypt）
	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)); err != nil {
		log.Printf("密码验证失败: %v", err)
		if !loginGuardRecordFailure(user.Name) {
			log.Printf("登录失败保护状态表已满，拒绝新账号尝试: %s", user.Name)
			writeErrorResponse(c, http.StatusTooManyRequests, gin.H{
				"code":    http.StatusTooManyRequests,
				"message": "登录请求过于频繁，请稍后再试",
			})
			return
		}
		if err := repo.IncrementLoginError(user.ID); err != nil {
			log.Printf("增加登录错误次数失败: %v", err)
		}
		// 记录登录失败审计日志（密码错误）
		oplog.AddLog(
			fmt.Sprintf("登录失败: 用户 %s (%s) 密码错误, IP: %s", user.Name, user.CallSign, c.ClientIP()),
			"login_failed",
			user.ID,
			user.Name,
			user.CallSign,
			c.ClientIP(),
		)
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{
			"code":    401,
			"message": "用户名或密码错误",
		})
		return
	}

	// 检查用户状态
	if user.Status != 1 {
		writeErrorResponse(c, http.StatusForbidden, gin.H{
			"code":    403,
			"message": "用户已被禁用",
		})
		return
	}
	// A verified password is sufficient to reset the brute-force window. Do not
	// retain a stale lock merely because the best-effort last-login audit write
	// is temporarily unavailable.
	loginGuardClear(user.Name)

	// 更新最后登录时间
	clientIP := c.ClientIP()
	if err := repo.UpdateLastLogin(user.ID, clientIP); err != nil {
		log.Printf("更新最后登录时间失败: %v", err)
	} else {
		now := time.Now()
		user.LastLoginTime = &now
		user.LastLoginIP = clientIP
		user.LoginErrTimes = 0
		if userCache := cache.GetUserCache(); userCache != nil {
			_ = userCache.InvalidateUser(c.Request.Context(), user.ID, user.Name)
		}
	}

	// 生成 JWT token
	issued, err := issueAuthTokens(c, user)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "生成令牌失败",
		})
		return
	}

	log.Printf("用户 %s 登录成功", user.Name)

	// 记录登录审计日志
	oplog.AddLog(
		fmt.Sprintf("用户 %s (%s) 登录成功，IP: %s", user.Name, user.CallSign, c.ClientIP()),
		"login",
		user.ID,
		user.Name,
		user.CallSign,
		c.ClientIP(),
	)

	userData := buildLoginUserDataContext(c.Request.Context(), user)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "登录成功",
		"data": gin.H{
			"token":              issued.AccessToken,
			"refresh_token":      issued.RefreshToken,
			"expires_in":         issued.AccessExpiresIn,
			"refresh_expires_in": issued.RefreshExpiresIn,
			"user":               userData,
		},
	})
}

// getRoleName 从角色列表中获取主要角色名称

func generateDevicePassword() (string, error) {
	return generateDevicePasswordFromReader(rand.Reader)
}

func generateDevicePasswordFromReader(reader io.Reader) (string, error) {
	// crypto/rand.Int uses rejection sampling, so every character is uniform.
	// Credential generation fails closed if the OS CSPRNG is unavailable.
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	const length = 8
	max := big.NewInt(int64(len(charset)))
	b := make([]byte, length)
	for i := range b {
		n, err := rand.Int(reader, max)
		if err != nil {
			return "", fmt.Errorf("read cryptographic random source: %w", err)
		}
		b[i] = charset[n.Int64()]
	}
	return string(b), nil
}

// LoginRequest 登录请求

func Logout(c *gin.Context) {
	// 获取当前用户信息用于审计日志
	if username, exists := c.Get("username"); exists {
		repo := gormdb.NewUserRepository().WithContext(c.Request.Context())
		if user, err := repo.GetUserByName(username.(string)); err == nil && user != nil {
			oplog.AddLog(
				fmt.Sprintf("用户 %s (%s) 登出，IP: %s", user.Name, user.CallSign, c.ClientIP()),
				"logout",
				user.ID,
				user.Name,
				user.CallSign,
				c.ClientIP(),
			)
		}
	}

	// JWT 是无状态的，客户端删除 token 即可
	revokeCurrentRefreshToken(c, "logout")
	clearRefreshTokenCookie(c)
	clearWSTokenCookie(c)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "登出成功",
	})
}

// Register 用户注册
