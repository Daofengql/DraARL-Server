package handler

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"

	"draarl/internal/gormdb"
	oplog "draarl/internal/log"
	"draarl/internal/publicmonitor"
	"draarl/pkg/cache"
	ws "draarl/pkg/websocket"

	"github.com/gin-gonic/gin"
)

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
	ws.GlobalManager.ReconcileMonitorConnections(policy)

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
	ws.GlobalManager.ReconcileMonitorConnections(policy)
}

// notifyPublicMonitorConfigChanged 在群组互联拓扑或公开群组名称变更后失效缓存并通知在线监听大屏刷新元数据。
func notifyPublicMonitorConfigChanged() {
	publicmonitor.InvalidateCache()
	ws.GlobalManager.NotifyMonitorConfigChanged()
}
