package handler

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"draarl/internal/gormdb"
	oplog "draarl/internal/log"
	"draarl/internal/publicmonitor"
	"draarl/pkg/cache"
	ws "draarl/pkg/websocket"

	"github.com/gin-gonic/gin"
)

var publicMonitorConfigUpdateMu sync.Mutex

func publicMonitorAdminStats() gin.H {
	return gin.H{
		"active_connections":    ws.GlobalManager.GetMonitorCount(),
		"uplink_rejected_total": ws.GetMonitorUplinkRejectedCount(),
	}
}

func isReservedPublicMonitorKey(key string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(key)), "public_monitor.")
}

// GetPublicMonitorConfig 获取公共实时监听大屏配置及可选公开群组列表（管理员）。
func (h *SiteConfigHandler) GetPublicMonitorConfig(c *gin.Context) {
	if _, exists := c.Get("user"); !exists {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "未授权"})
		return
	}

	ctx := c.Request.Context()
	cfg, err := h.loadPublicMonitorConfig(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "获取公共大屏配置失败"})
		return
	}

	availableGroups, eligibleMap, err := publicmonitor.LoadEligiblePublicGroupsFresh(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "获取公开群组列表失败"})
		return
	}

	prunedCfg, prunedGroupIDs := publicmonitor.PruneIneligibleConfig(cfg, eligibleMap)

	c.JSON(http.StatusOK, Response{
		Code:    200,
		Message: "获取成功",
		Data: gin.H{
			"config":           prunedCfg,
			"available_groups": availableGroups,
			"pruned_group_ids": prunedGroupIDs,
			"stats":            publicMonitorAdminStats(),
			"limits": gin.H{
				"max_connections_min":        gormdb.PublicMonitorMinMaxConnections,
				"max_connections_max":        gormdb.PublicMonitorMaxMaxConnections,
				"max_connections_per_ip_min": gormdb.PublicMonitorMinMaxConnectionsPerIP,
				"max_connections_per_ip_max": gormdb.PublicMonitorMaxMaxConnectionsPerIP,
				"max_groups_per_board_min":   gormdb.PublicMonitorMinMaxGroupsPerBoard,
				"max_groups_per_board_max":   gormdb.PublicMonitorHardMaxGroupsPerBoard,
				"max_boards":                 gormdb.PublicMonitorMaxBoards,
			},
		},
	})
}

// UpdatePublicMonitorConfig 校验并更新公共实时监听大屏配置，并立即对在线匿名连接执行裁剪或断开（管理员）。
func (h *SiteConfigHandler) UpdatePublicMonitorConfig(c *gin.Context) {
	user, exists := c.Get("user")
	if !exists {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "未授权"})
		return
	}
	userModel, userValid := user.(*gormdb.User)
	if !userValid || userModel == nil {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"message": "登录状态无效，请重新登录"})
		return
	}

	var req gormdb.PublicMonitorConfig
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "请求参数错误"})
		return
	}

	publicMonitorConfigUpdateMu.Lock()
	defer publicMonitorConfigUpdateMu.Unlock()

	ctx := c.Request.Context()
	availableGroups, eligibleMap, err := publicmonitor.LoadEligiblePublicGroupsFresh(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "加载公开群组失败"})
		return
	}

	normalized, err := publicmonitor.ValidateAndNormalize(req, eligibleMap)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": err.Error()})
		return
	}

	if err := h.repo.WithContext(ctx).SetPublicMonitorConfig(normalized); err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "更新公共大屏配置失败"})
		return
	}

	if configCache := cache.GetConfigCache(); configCache != nil {
		_ = configCache.InvalidatePublicMonitorConfig(ctx)
		_ = configCache.InvalidateCategory(ctx, gormdb.CategoryPublicMonitor)
	}
	publicmonitor.InvalidateCache()

	_, policy := publicmonitor.BuildSnapshot(&normalized, eligibleMap, publicmonitor.DefaultDomainGroupLookup)
	ws.GlobalManager.ReconcileAndNotifyMonitorConnections(policy)

	oplog.AddLog(
		fmt.Sprintf(
			"更新公共实时监听大屏配置: 开关=%t, 白名单群组=%d, 二次分组=%d, 全局上限=%d, 单IP上限=%d, 单分组上限=%d",
			normalized.Enabled,
			len(normalized.AllowedGroupIDs),
			len(normalized.Boards),
			normalized.MaxConnections,
			normalized.MaxConnectionsPerIP,
			normalized.MaxGroupsPerBoard,
		),
		"config_update",
		userModel.ID,
		userModel.Name,
		userModel.CallSign,
		c.ClientIP(),
	)

	c.JSON(http.StatusOK, Response{
		Code:    200,
		Message: "更新成功",
		Data: gin.H{
			"config":           normalized,
			"available_groups": availableGroups,
			"pruned_group_ids": []int{},
			"stats":            publicMonitorAdminStats(),
		},
	})
}

// UpdateGroupPublicMonitorRequest 单群组公共大屏接入配置请求。
type UpdateGroupPublicMonitorRequest struct {
	Allowed  bool     `json:"allowed"`
	BoardIDs []string `json:"board_ids"`
}

// UpdateGroupPublicMonitor 在群组管理设置中直接配置单个公开群组的公共大屏准入与看板归属（管理员）。
func (h *SiteConfigHandler) UpdateGroupPublicMonitor(c *gin.Context) {
	user, exists := c.Get("user")
	if !exists {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"code": 401, "message": "未授权"})
		return
	}
	userModel, userValid := user.(*gormdb.User)
	if !userValid || userModel == nil {
		writeErrorResponse(c, http.StatusUnauthorized, gin.H{"message": "登录状态无效，请重新登录"})
		return
	}

	groupID, err := strconv.Atoi(c.Param("id"))
	if err != nil || groupID <= 0 {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "无效的群组 ID"})
		return
	}

	var req UpdateGroupPublicMonitorRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "请求参数错误"})
		return
	}

	ctx := c.Request.Context()
	group, err := gormdb.NewGroupRepository().WithContext(ctx).GetGroupByID(groupID)
	if err != nil || group == nil {
		writeErrorResponse(c, http.StatusNotFound, gin.H{"code": 404, "message": "群组不存在"})
		return
	}
	if group.IsVirtual {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": "虚拟互联组不支持接入公共实时监听大屏"})
		return
	}

	publicMonitorConfigUpdateMu.Lock()
	defer publicMonitorConfigUpdateMu.Unlock()

	currentCfg, err := h.loadPublicMonitorConfig(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "加载公共大屏配置失败"})
		return
	}

	_, eligibleMap, err := publicmonitor.LoadEligiblePublicGroupsFresh(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "加载公开群组失败"})
		return
	}

	normalized, selectedBoards, err := publicmonitor.UpdateGroupMonitorMembership(
		currentCfg,
		groupID,
		req.Allowed,
		req.BoardIDs,
		eligibleMap,
	)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": 400, "message": err.Error()})
		return
	}

	if err := h.repo.WithContext(ctx).SetPublicMonitorConfig(normalized); err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "更新群组公共大屏配置失败"})
		return
	}

	if configCache := cache.GetConfigCache(); configCache != nil {
		_ = configCache.InvalidatePublicMonitorConfig(ctx)
		_ = configCache.InvalidateCategory(ctx, gormdb.CategoryPublicMonitor)
	}
	publicmonitor.InvalidateCache()

	_, policy := publicmonitor.BuildSnapshot(&normalized, eligibleMap, publicmonitor.DefaultDomainGroupLookup)
	ws.GlobalManager.ReconcileAndNotifyMonitorConnections(policy)

	oplog.AddLog(
		fmt.Sprintf("更新群组 #%d (%s) 公共大屏接入: 允许=%t, 看板=%d", group.ID, group.Name, req.Allowed, len(selectedBoards)),
		"config_update",
		userModel.ID,
		userModel.Name,
		userModel.CallSign,
		c.ClientIP(),
	)

	c.JSON(http.StatusOK, Response{
		Code:    200,
		Message: "更新成功",
		Data: gin.H{
			"group_id":  group.ID,
			"allowed":   req.Allowed,
			"board_ids": selectedBoards,
			"config":    normalized,
			"stats":     publicMonitorAdminStats(),
		},
	})
}

// GetPublicMonitorView 公开获取公共实时监听大屏看板元数据（免登录、零敏感字段）。
func (h *SiteConfigHandler) GetPublicMonitorView(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store, max-age=0")

	cfg, err := h.loadPublicMonitorConfig(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "获取监听大屏配置失败"})
		return
	}
	if cfg == nil || !cfg.Enabled {
		writeErrorResponse(c, http.StatusForbidden, gin.H{
			"code":    http.StatusForbidden,
			"error":   "monitor_disabled",
			"message": "公共实时监听大屏未开启",
		})
		return
	}

	_, eligibleMap, err := publicmonitor.LoadEligiblePublicGroups(ctx)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": 500, "message": "加载监听频道信息失败"})
		return
	}

	view, _ := publicmonitor.BuildSnapshot(cfg, eligibleMap, publicmonitor.DefaultDomainGroupLookup)
	c.JSON(http.StatusOK, Response{
		Code:    200,
		Message: "获取成功",
		Data:    view,
	})
}

func (h *SiteConfigHandler) loadPublicMonitorConfig(ctx context.Context) (*gormdb.PublicMonitorConfig, error) {
	if configCache := cache.GetConfigCache(); configCache != nil {
		return configCache.GetPublicMonitorConfig(ctx)
	}
	if h == nil || h.repo == nil {
		return gormdb.DefaultPublicMonitorConfig(), nil
	}
	return h.repo.WithContext(ctx).GetPublicMonitorConfig()
}

// removeDeletedGroupFromPublicMonitor 从持久化公共大屏配置中移除已彻底删除的群组 ID，避免后台残留过期告警。
func removeDeletedGroupFromPublicMonitor(ctx context.Context, groupID int) {
	if groupID <= 0 {
		return
	}
	removeDeletedGroupsFromPublicMonitor(ctx, []int{groupID})
}

func removeDeletedGroupsFromPublicMonitor(ctx context.Context, groupIDs []int) {
	hasPositive := false
	for _, id := range groupIDs {
		if id > 0 {
			hasPositive = true
			break
		}
	}
	if !hasPositive {
		return
	}
	repo := gormdb.GetSiteConfigRepo()
	if repo == nil {
		return
	}

	publicMonitorConfigUpdateMu.Lock()
	defer publicMonitorConfigUpdateMu.Unlock()

	var currentCfg *gormdb.PublicMonitorConfig
	var err error
	if configCache := cache.GetConfigCache(); configCache != nil {
		currentCfg, err = configCache.GetPublicMonitorConfig(ctx)
	} else {
		currentCfg, err = repo.WithContext(ctx).GetPublicMonitorConfig()
	}
	if err != nil || currentCfg == nil {
		return
	}

	cleaned, changed := publicmonitor.RemoveGroupsFromConfig(currentCfg, groupIDs)
	if !changed {
		return
	}
	if err := repo.WithContext(ctx).SetPublicMonitorConfig(cleaned); err != nil {
		log.Printf("[PUBLIC-MONITOR] cleanup deleted groups %v failed: %v", groupIDs, err)
		return
	}
	if configCache := cache.GetConfigCache(); configCache != nil {
		_ = configCache.InvalidatePublicMonitorConfig(ctx)
		_ = configCache.InvalidateCategory(ctx, gormdb.CategoryPublicMonitor)
	}
	publicmonitor.InvalidateCache()
}

// reconcilePublicMonitorConnections 在群组属性/状态/删除变更后立即失效缓存并同步裁剪在线匿名监听连接。
func reconcilePublicMonitorConnections(ctx context.Context) {
	publicmonitor.InvalidateCache()
	ws.GlobalManager.BumpMonitorPolicyEpoch()
	if ws.GlobalManager.GetMonitorCount() == 0 {
		return
	}
	policy, err := publicmonitor.LoadRuntimePolicy(ctx)
	if err != nil {
		log.Printf("[PUBLIC-MONITOR] reconcile after group change failed: %v", err)
		return
	}
	ws.GlobalManager.ReconcileAndNotifyMonitorConnections(policy)
}

// notifyPublicMonitorConfigChanged 在群组互联拓扑或公开群组名称变更后失效缓存并通知在线监听大屏刷新元数据。
func notifyPublicMonitorConfigChanged() {
	publicmonitor.InvalidateCache()
	ws.GlobalManager.NotifyMonitorConfigChanged()
}
