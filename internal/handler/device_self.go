package handler

import (
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"draarl/internal/gormdb"
	oplog "draarl/internal/log"
	"draarl/internal/middleware"
	"draarl/internal/protocol"
	"draarl/internal/routesync"
	"draarl/internal/udphub"
	"draarl/pkg/cache"
	appjwt "draarl/pkg/jwt"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
)

type deviceSelfTokenRequest struct {
	Username       string `json:"username" binding:"required"`
	DevicePassword string `json:"device_password" binding:"required"`
	SSID           int    `json:"ssid" binding:"required"`
	MAC            string `json:"mac"`
}

type switchDeviceSelfGroupRequest struct {
	GroupID *int `json:"group_id" binding:"required"`
}

// IssueDeviceSelfToken issues a short-lived device-scoped bearer token so a
// handheld PoC radio (e.g. D11 / NetRadio) can view its joined groups and
// switch its OWN group without storing a full user JWT.
// POST /api/device/self/token
func IssueDeviceSelfToken(c *gin.Context) {
	setNoStore(c)
	var req deviceSelfTokenRequest
	if err := c.ShouldBindBodyWith(&req, binding.JSON); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "请求参数错误"})
		return
	}
	if req.SSID < 1 || req.SSID > 255 || !protocol.IsValidNormalSSID(byte(req.SSID)) {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "无效的设备 SSID"})
		return
	}
	username := strings.TrimSpace(req.Username)
	result := udphub.AuthenticateDevice(c.ClientIP(), username, req.DevicePassword)
	if result == nil || !result.Success || result.User == nil {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "设备认证失败"})
		return
	}

	device, err := gormdb.NewDeviceRepository().WithContext(c.Request.Context()).GetDeviceByOwnerSSID(result.User.ID, uint8(req.SSID))
	if err != nil {
		writeErrorResponse(c, http.StatusNotFound, gin.H{"code": 404, "message": "设备尚未上线登记"})
		return
	}
	if device == nil {
		writeErrorResponse(c, http.StatusNotFound, gin.H{"code": 404, "message": "设备尚未上线登记"})
		return
	}

	token, expiresAt, err := appjwt.GenerateDeviceControlToken(
		result.User.ID,
		device.ID,
		int(device.SSID),
		result.User.Name,
		result.User.SessionVersion,
		appjwt.DeviceControlTokenTTL,
	)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "签发设备控制凭证失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "成功",
		"data": gin.H{
			"access_token": token,
			"token_type":   "Bearer",
			"expires_at":   expiresAt,
			"expires_in":   int(time.Until(expiresAt).Seconds()),
			"device_id":    device.ID,
			"callsign":     result.User.CallSign,
			"ssid":         int(device.SSID),
			"group_id":     device.GroupIDValue(),
		},
	})
}

func currentDeviceSelf(c *gin.Context) (*gormdb.User, *gormdb.Device, bool) {
	userVal, ok := c.Get("user")
	if !ok {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "未认证"})
		return nil, nil, false
	}
	user, ok := userVal.(*gormdb.User)
	if !ok || user == nil {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "未认证"})
		return nil, nil, false
	}
	devVal, ok := c.Get(middleware.DeviceControlDeviceContextKey)
	if !ok {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "缺少设备上下文"})
		return nil, nil, false
	}
	device, ok := devVal.(*gormdb.Device)
	if !ok || device == nil {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "缺少设备上下文"})
		return nil, nil, false
	}
	return user, device, true
}

// GetDeviceSelfStatus returns this device's current routing & permission flags.
// GET /api/device/self/status
func GetDeviceSelfStatus(c *gin.Context) {
	setNoStore(c)
	user, device, ok := currentDeviceSelf(c)
	if !ok {
		return
	}
	groupID := device.GroupIDValue()
	groupName := ""
	if groupID > 0 {
		if group, err := gormdb.NewGroupRepository().WithContext(c.Request.Context()).GetGroupByID(groupID); err == nil && group != nil {
			groupName = group.Name
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"code": 200,
		"data": gin.H{
			"device_id":           device.ID,
			"name":                device.Name,
			"callsign":            user.CallSign,
			"ssid":                int(device.SSID),
			"dev_model":           device.DevModel,
			"group_id":            device.GroupIDValue(),
			"group_name":          groupName,
			"disable_send":        device.DisableSend,
			"disable_recv":        device.DisableRecv,
			"disable_self_switch": device.DisableSelfSwitch,
		},
	})
}

func parseSelfListOptions(compactRaw, limitRaw, offsetRaw string) (compact bool, limit int, offset int) {
	switch strings.ToLower(strings.TrimSpace(compactRaw)) {
	case "1", "true":
		compact = true
	}
	limit = 200
	if n, err := strconv.Atoi(strings.TrimSpace(limitRaw)); err == nil {
		if n < 1 {
			limit = 1
		} else if n > 200 {
			limit = 200
		} else {
			limit = n
		}
	}
	offset = 0
	if n, err := strconv.Atoi(strings.TrimSpace(offsetRaw)); err == nil && n > 0 {
		offset = n
	}
	return compact, limit, offset
}

// ListDeviceSelfGroups returns only enabled non-virtual public groups plus
// private groups the owner already owns or has joined. Supports compact=1 and
// limit/offset pagination for low-RAM MCU clients.
// GET /api/device/self/groups
func ListDeviceSelfGroups(c *gin.Context) {
	setNoStore(c)
	user, device, ok := currentDeviceSelf(c)
	if !ok {
		return
	}
	compact, limit, offset := parseSelfListOptions(c.Query("compact"), c.Query("limit"), c.Query("offset"))
	currentGroupID := device.GroupIDValue()

	type selfGroupRow struct {
		ID          int    `gorm:"column:id" json:"id"`
		Name        string `gorm:"column:name" json:"name"`
		Type        int    `gorm:"column:type" json:"type"`
		OnlineCount int    `gorm:"column:online_count" json:"online_count"`
		IsCurrent   bool   `gorm:"-" json:"is_current"`
	}

	baseQuery := gormdb.Get().WithContext(c.Request.Context()).Table("public_groups g").
		Joins("LEFT JOIN group_members gm ON gm.group_id = g.id AND gm.user_id = ? AND gm.is_verified = ?", user.ID, true).
		Where("(g.is_virtual = ? OR g.is_virtual IS NULL)", false).
		Where("g.status = ?", 1).
		Where("g.type IN ?", []int{groupTypePublic, groupTypePrivate}).
		Where("(g.type = ? OR g.ower_id = ? OR gm.user_id IS NOT NULL)", groupTypePublic, user.ID)

	var total int64
	if err := baseQuery.Distinct("g.id").Count(&total).Error; err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "查询群组总数失败"})
		return
	}

	rows := make([]selfGroupRow, 0, min(limit, 32))
	err := baseQuery.
		Select("g.id, g.name, g.type").
		Distinct().
		Order("g.id ASC").
		Limit(limit).
		Offset(offset).
		Scan(&rows).Error
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "查询群组列表失败"})
		return
	}

	if len(rows) > 0 {
		groupIDs := make([]int, 0, len(rows))
		for i := range rows {
			rows[i].IsCurrent = rows[i].ID == currentGroupID
			groupIDs = append(groupIDs, rows[i].ID)
		}
		type statRow struct {
			GroupID     int `gorm:"column:group_id"`
			OnlineCount int `gorm:"column:online_count"`
		}
		stats := make([]statRow, 0, len(groupIDs))
		if statErr := gormdb.Get().WithContext(c.Request.Context()).Table("devices").
			Select("group_id, SUM(CASE WHEN is_online = 1 THEN 1 ELSE 0 END) AS online_count").
			Where("group_id IN ?", groupIDs).
			Group("group_id").
			Scan(&stats).Error; statErr == nil {
			onlineByGroup := make(map[int]int, len(stats))
			for _, st := range stats {
				onlineByGroup[st.GroupID] = st.OnlineCount
			}
			for i := range rows {
				rows[i].OnlineCount = onlineByGroup[rows[i].ID]
			}
		}
	}

	hasMore := offset+len(rows) < int(total)
	if compact {
		items := make([]gin.H, 0, len(rows))
		for _, r := range rows {
			items = append(items, gin.H{
				"i": r.ID,
				"n": r.Name,
				"t": r.Type,
				"o": r.OnlineCount,
			})
		}
		c.JSON(http.StatusOK, gin.H{
			"code": 200,
			"data": gin.H{
				"cur":      currentGroupID,
				"dis":      device.DisableSelfSwitch,
				"tot":      total,
				"has_more": hasMore,
				"items":    items,
			},
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code": 200,
		"data": gin.H{
			"current_group_id":    currentGroupID,
			"disable_self_switch": device.DisableSelfSwitch,
			"total":               total,
			"has_more":            hasMore,
			"items":               rows,
		},
	})
}

func canDeviceSelfSwitchToGroup(user *gormdb.User, group *gormdb.Group, isVerifiedMember bool) bool {
	if user == nil || group == nil {
		return true
	}
	if group.Type == groupTypePublic || isAdminUser(user) || group.OwerID == user.ID {
		return true
	}
	return isVerifiedMember
}

// SwitchDeviceSelfGroup switches ONLY this token's bound device to a group the
// owner is already authorized to enter (unjoined private groups and devices
// with disable_self_switch=true are rejected with 403).
// PUT /api/device/self/group
func SwitchDeviceSelfGroup(c *gin.Context) {
	setNoStore(c)
	user, device, ok := currentDeviceSelf(c)
	if !ok {
		return
	}
	if device.DisableSelfSwitch {
		writeErrorResponse(c, http.StatusForbidden, gin.H{
			"code":       403,
			"error_code": "self_switch_disabled",
			"message":    "该设备已被禁止主动切换群组",
		})
		return
	}
	var req switchDeviceSelfGroupRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.GroupID == nil || *req.GroupID < 0 {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "无效的群组 ID"})
		return
	}
	targetGroupID := *req.GroupID
	groupName := ""

	if targetGroupID > 0 {
		group, err := gormdb.NewGroupRepository().WithContext(c.Request.Context()).GetGroupByID(targetGroupID)
		if err != nil || group == nil {
			writeErrorResponse(c, http.StatusNotFound, gin.H{"code": 404, "message": "群组不存在"})
			return
		}
		if group.IsVirtual || !isSupportedGroupType(group.Type) {
			writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "不能切换到虚拟或不受支持的群组"})
			return
		}
		if group.Status != 1 {
			writeErrorResponse(c, http.StatusForbidden, gin.H{"code": 403, "message": "群组已禁用"})
			return
		}
		isVerified := false
		if group.Type != groupTypePublic && !isAdminUser(user) && group.OwerID != user.ID {
			isVerified = gormdb.NewGroupMemberRepository().WithContext(c.Request.Context()).IsVerifiedMember(targetGroupID, user.ID)
		}
		if !canDeviceSelfSwitchToGroup(user, group, isVerified) {
			writeErrorResponse(c, http.StatusForbidden, gin.H{"code": 403, "message": "请先在手机或网页端加入该群组"})
			return
		}
		groupName = group.Name
	}

	oldGroupID := device.GroupIDValue()
	if err := gormdb.NewDeviceRepository().WithContext(c.Request.Context()).UpdateDeviceFields(device.ID, map[string]interface{}{
		"group_id": targetGroupID,
	}); err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "切换群组失败"})
		return
	}

	ctx := c.Request.Context()
	if deviceCache := cache.GetDeviceCache(); deviceCache != nil {
		_ = deviceCache.InvalidateDevice(ctx, device.ID, device.OwnerID, device.SSID)
		_ = deviceCache.InvalidateDeviceList(ctx)
		if oldGroupID > 0 {
			_ = deviceCache.InvalidateDevicesByGroup(ctx, oldGroupID)
		}
		if targetGroupID > 0 {
			_ = deviceCache.InvalidateDevicesByGroup(ctx, targetGroupID)
		}
	}

	if err := udphub.ChangeDeviceGroupByID(device.ID, targetGroupID); err != nil {
		log.Printf("[WARN] device-self failed to update UDP device group in memory: %v", err)
		udphub.RefreshDeviceCache()
	}
	routesync.PublishDevice(device.ID)

	oplog.AddLog(
		fmt.Sprintf("公网机主动切组: device_id=%d, %s-%d, %d -> %d", device.ID, user.CallSign, device.SSID, oldGroupID, targetGroupID),
		"device_self_group",
		user.ID,
		user.Name,
		user.CallSign,
		c.ClientIP(),
	)

	c.JSON(http.StatusOK, gin.H{
		"code": 200,
		"data": gin.H{
			"device_id":  device.ID,
			"group_id":   targetGroupID,
			"group_name": groupName,
		},
	})
}

// ListDeviceSelfGroupMembers returns online stations currently in this device's group.
// Supports compact=1 and limit/offset pagination for low-RAM MCU clients.
// GET /api/device/self/group/members
func ListDeviceSelfGroupMembers(c *gin.Context) {
	setNoStore(c)
	_, device, ok := currentDeviceSelf(c)
	if !ok {
		return
	}
	compact, limit, offset := parseSelfListOptions(c.Query("compact"), c.Query("limit"), c.Query("offset"))
	groupID := device.GroupIDValue()
	if groupID <= 0 {
		if compact {
			c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{"gid": 0, "tot": 0, "has_more": false, "items": []gin.H{}}})
		} else {
			c.JSON(http.StatusOK, gin.H{"code": 200, "data": gin.H{"group_id": 0, "total": 0, "has_more": false, "items": []gin.H{}}})
		}
		return
	}

	type memberRow struct {
		ID       int    `gorm:"column:id"`
		Name     string `gorm:"column:name"`
		SSID     int    `gorm:"column:ssid"`
		DevModel int    `gorm:"column:dev_model"`
		CallSign string `gorm:"column:callsign"`
	}
	baseQuery := gormdb.Get().WithContext(c.Request.Context()).Table("devices d").
		Joins("LEFT JOIN users u ON u.id = d.owner_id").
		Where("d.group_id = ? AND d.is_online = 1", groupID)

	var total int64
	if err := baseQuery.Count(&total).Error; err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "查询在线台站总数失败"})
		return
	}

	rows := make([]memberRow, 0, min(limit, 32))
	if err := baseQuery.
		Select("d.id, d.name, d.ssid, d.dev_model, COALESCE(u.callsign, '') AS callsign").
		Order("u.callsign ASC, d.ssid ASC").
		Limit(limit).
		Offset(offset).
		Scan(&rows).Error; err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "查询在线台站失败"})
		return
	}

	hasMore := offset+len(rows) < int(total)
	if compact {
		items := make([]gin.H, 0, len(rows))
		for _, row := range rows {
			items = append(items, gin.H{
				"c":  row.CallSign,
				"s":  row.SSID,
				"me": row.ID == device.ID,
			})
		}
		c.JSON(http.StatusOK, gin.H{
			"code": 200,
			"data": gin.H{
				"gid":      groupID,
				"tot":      total,
				"has_more": hasMore,
				"items":    items,
			},
		})
		return
	}

	items := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		items = append(items, gin.H{
			"callsign":  row.CallSign,
			"ssid":      row.SSID,
			"name":      row.Name,
			"dev_model": row.DevModel,
			"is_self":   row.ID == device.ID,
		})
	}
	c.JSON(http.StatusOK, gin.H{
		"code": 200,
		"data": gin.H{
			"group_id": groupID,
			"total":    total,
			"has_more": hasMore,
			"items":    items,
		},
	})
}
