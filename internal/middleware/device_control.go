package middleware

import (
	"log"
	"net/http"
	"strings"

	"draarl/internal/gormdb"
	appjwt "draarl/pkg/jwt"
	"github.com/gin-gonic/gin"
)

const (
	DeviceControlDeviceContextKey   = "device_control_device"
	DeviceControlDeviceIDContextKey = "device_control_device_id"
)

// DeviceControlAuth validates a short-lived device-scoped bearer token issued
// by /api/device/self/token. It strictly binds the request to one physical
// device owned by an active, approved account matching session_version.
func DeviceControlAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		parts := strings.Fields(c.GetHeader("Authorization"))
		if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "设备控制凭证无效或已过期"})
			return
		}
		claims, err := appjwt.ValidateDeviceControlToken(parts[1])
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "设备控制凭证无效或已过期"})
			return
		}

		user, err := loadUserByID(c.Request.Context(), claims.UserID)
		if err != nil {
			log.Printf("查询设备控制用户失败: %v", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "认证服务暂时不可用"})
			return
		}
		if user == nil || user.Status != 1 || (user.ApprovalStatus != 1 && !user.HasRole("admin")) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": 403, "message": "当前账号不可使用设备控制服务"})
			return
		}
		if claims.SessionVersion != user.SessionVersion {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "设备控制凭证已失效"})
			return
		}

		device, err := gormdb.NewDeviceRepository().WithContext(c.Request.Context()).GetDeviceByID(claims.DeviceID)
		if err != nil {
			log.Printf("查询设备控制目标失败: %v", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "设备服务暂时不可用"})
			return
		}
		if device == nil || device.OwnerID != user.ID || int(device.SSID) != claims.SSID {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "设备已解绑或不存在"})
			return
		}

		c.Set("username", user.Name)
		c.Set("user_id", user.ID)
		c.Set("user", user)
		c.Set(DeviceControlDeviceContextKey, device)
		c.Set(DeviceControlDeviceIDContextKey, device.ID)
		c.Next()
	}
}
