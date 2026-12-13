package handler

import (
	"draarl/internal/common"
	gormdb "draarl/internal/gormdb"
	"draarl/internal/publicmonitor"
	"draarl/internal/udphub"
	"draarl/pkg/cache"
	"fmt"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func GetGroups(c *gin.Context) {
	getGroups(c, false)
}

// GetAdminGroups 获取管理员可管理的全部非虚拟群组。

func GetAdminGroups(c *gin.Context) {
	getGroups(c, true)
}

func getGroups(c *gin.Context, adminView bool) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	keyword := c.Query("keyword")
	page, pageSize, offset, err := normalizeGroupPagination(page, pageSize)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "message": err.Error()})
		return
	}

	currentUser, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	if adminView && !isAdminUser(currentUser) {
		writeErrorResponse(c, http.StatusForbidden, gin.H{
			"code":    http.StatusForbidden,
			"message": "需要管理员权限",
		})
		return
	}

	uid := currentUser.ID
	likeKeyword := "%" + keyword + "%"
	// Management lists can retain disabled groups owned by the caller. Other
	// consumers, including device and radio selectors, still see enabled groups.
	includeDisabled := c.Query("include_disabled") == "true"

	countQuery := gormdb.Get().WithContext(c.Request.Context()).Table("public_groups g").
		Joins("LEFT JOIN group_members gm ON gm.group_id = g.id AND gm.user_id = ? AND gm.is_verified = ?", uid, true).
		Where("(g.is_virtual = ? OR g.is_virtual IS NULL)", false).
		Where("g.type IN ?", []int{groupTypePublic, groupTypePrivate})
	if !adminView {
		countQuery = countQuery.Where("(g.status = ? OR (? AND g.ower_id = ?))", 1, includeDisabled, uid).
			Where("(g.type = ? OR g.ower_id = ? OR gm.user_id IS NOT NULL)", groupTypePublic, uid)
	}
	if keyword != "" {
		countQuery = countQuery.Where("CAST(g.id AS CHAR) LIKE ? OR g.name LIKE ?", likeKeyword, likeKeyword)
	}

	var total int64
	if err := countQuery.Distinct("g.id").Count(&total).Error; err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "查询群组总数失败",
		})
		return
	}

	type groupListRow struct {
		ID            int       `gorm:"column:id"`
		Name          string    `gorm:"column:name"`
		Type          int       `gorm:"column:type"`
		OwerID        int       `gorm:"column:ower_id"`
		OwnerCallSign string    `gorm:"column:owner_callsign"`
		Status        int       `gorm:"column:status"`
		Note          string    `gorm:"column:note"`
		CreateTime    time.Time `gorm:"column:create_time"`
		UpdateTime    time.Time `gorm:"column:update_time"`
		OnlineCount   int       `gorm:"column:online_count"`
		TotalCount    int       `gorm:"column:total_count"`
		IsJoined      bool      `gorm:"column:is_joined"`
	}

	rows := make([]groupListRow, 0, pageSize)
	dataQuery := gormdb.Get().WithContext(c.Request.Context()).Table("public_groups g").
		Select(`
			g.id, g.name, g.type, g.ower_id, g.status, g.note, g.create_time, g.update_time,
			COALESCE(u.callsign, '') AS owner_callsign,
			CASE
				WHEN g.type = 1 THEN true
				WHEN g.ower_id = ? THEN true
				WHEN gm.user_id IS NOT NULL THEN true
				ELSE false
			END AS is_joined
		`, uid).
		Joins("LEFT JOIN users u ON u.id = g.ower_id").
		Joins("LEFT JOIN group_members gm ON gm.group_id = g.id AND gm.user_id = ? AND gm.is_verified = ?", uid, true).
		Where("(g.is_virtual = ? OR g.is_virtual IS NULL)", false).
		Where("g.type IN ?", []int{groupTypePublic, groupTypePrivate})
	if !adminView {
		dataQuery = dataQuery.Where("(g.status = ? OR (? AND g.ower_id = ?))", 1, includeDisabled, uid).
			Where("(g.type = ? OR g.ower_id = ? OR gm.user_id IS NOT NULL)", groupTypePublic, uid)
	}
	if keyword != "" {
		dataQuery = dataQuery.Where("CAST(g.id AS CHAR) LIKE ? OR g.name LIKE ?", likeKeyword, likeKeyword)
	}
	if err := dataQuery.
		Distinct().
		Order("g.id DESC").
		Offset(offset).
		Limit(pageSize).
		Scan(&rows).Error; err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "查询群组列表失败",
		})
		return
	}

	// Aggregate device counts only for the page that will be returned. The old
	// derived table grouped every device on every request, making a small page
	// scale with the entire devices table.
	if len(rows) > 0 {
		groupIDs := make([]int, 0, len(rows))
		for _, row := range rows {
			groupIDs = append(groupIDs, row.ID)
		}
		type deviceStats struct {
			GroupID     int `gorm:"column:group_id"`
			OnlineCount int `gorm:"column:online_count"`
			TotalCount  int `gorm:"column:total_count"`
		}
		stats := make([]deviceStats, 0, len(groupIDs))
		if err := gormdb.Get().WithContext(c.Request.Context()).Table("devices").
			Select("group_id, SUM(CASE WHEN is_online = 1 THEN 1 ELSE 0 END) AS online_count, COUNT(1) AS total_count").
			Where("group_id IN ?", groupIDs).
			Group("group_id").
			Scan(&stats).Error; err != nil {
			writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": http.StatusInternalServerError, "message": "查询群组设备统计失败"})
			return
		}
		byGroupID := make(map[int]deviceStats, len(stats))
		for _, stat := range stats {
			byGroupID[stat.GroupID] = stat
		}
		for i := range rows {
			if stat, exists := byGroupID[rows[i].ID]; exists {
				rows[i].OnlineCount = stat.OnlineCount
				rows[i].TotalCount = stat.TotalCount
			}
		}
	}

	uniqueRows := make([]groupListRow, 0, len(rows))
	seenGroupIDs := make(map[int]struct{}, len(rows))
	for _, row := range rows {
		if _, exists := seenGroupIDs[row.ID]; exists {
			continue
		}
		seenGroupIDs[row.ID] = struct{}{}
		uniqueRows = append(uniqueRows, row)
	}

	var monitorAllowedSet map[int]struct{}
	var monitorBoardsByGroup map[int][]gin.H
	if adminView {
		if monCfg, monErr := publicmonitor.LoadStoredConfig(c.Request.Context()); monErr == nil && monCfg != nil {
			monitorAllowedSet = make(map[int]struct{}, len(monCfg.AllowedGroupIDs))
			for _, gid := range monCfg.AllowedGroupIDs {
				monitorAllowedSet[gid] = struct{}{}
			}
			monitorBoardsByGroup = make(map[int][]gin.H)
			for _, b := range monCfg.Boards {
				for _, gid := range b.GroupIDs {
					monitorBoardsByGroup[gid] = append(monitorBoardsByGroup[gid], gin.H{
						"id":   b.ID,
						"name": b.Name,
					})
				}
			}
		}
	}

	resultItems := make([]gin.H, 0, len(uniqueRows))
	for _, row := range uniqueRows {
		// Ghost devices are session-only runtime entities and are therefore not
		// represented by the SQL aggregate over devices. Add the de-duplicated
		// live session count for this group to the physical-device count.
		onlineCount := row.OnlineCount + udphub.GetOnlineGhostCountByGroup(row.ID)
		item := gin.H{
			"id":            row.ID,
			"name":          row.Name,
			"type":          row.Type,
			"ower_id":       row.OwerID,
			"ower_callsign": row.OwnerCallSign,
			"status":        row.Status,
			"note":          row.Note,
			"is_joined":     row.IsJoined,
			"is_owner":      row.OwerID == uid,
			"online_count":  onlineCount,
			"total_count":   row.TotalCount,
			"create_time":   common.FormatAPITime(row.CreateTime),
			"update_time":   common.FormatAPITime(row.UpdateTime),
		}
		if adminView {
			_, isAllowed := monitorAllowedSet[row.ID]
			isEligible := row.Type == groupTypePublic && row.Status == 1
			boards := monitorBoardsByGroup[row.ID]
			if !isEligible || !isAllowed || boards == nil {
				boards = []gin.H{}
			}
			item["public_monitor_allowed"] = isEligible && isAllowed
			item["public_monitor_boards"] = boards
		}
		resultItems = append(resultItems, item)
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "成功",
		"data": gin.H{
			"items":     resultItems,
			"total":     total,
			"page":      page,
			"page_size": pageSize,
		},
	})
}

// GetGroup 获取单个群组

func GetGroup(c *gin.Context) {
	idStr := c.Param("id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "无效的群组ID",
		})
		return
	}

	ctx := c.Request.Context()
	groupCache := cache.GetGroupCache()

	var group *gormdb.Group
	if groupCache != nil {
		group, err = groupCache.GetGroupByID(ctx, id)
	} else {
		repo := gormdb.NewGroupRepository().WithContext(c.Request.Context())
		group, err = repo.GetGroupByID(id)
	}
	if err != nil || group == nil {
		writeErrorResponse(c, http.StatusNotFound, gin.H{
			"code":    404,
			"message": "群组不存在",
		})
		return
	}
	currentUser, ok := requireGroupViewAccess(c, group)
	if !ok {
		return
	}

	isOwner := group.OwerID == currentUser.ID

	// Get owner callsign from user table
	var ownerCallSign string
	if group.OwerID > 0 {
		userRepo := gormdb.NewUserRepository().WithContext(c.Request.Context())
		if owner, err := userRepo.GetUserByID(group.OwerID); err == nil && owner != nil {
			ownerCallSign = owner.CallSign
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "成功",
		"data": gin.H{
			"id":            group.ID,
			"name":          group.Name,
			"type":          group.Type,
			"ower_id":       group.OwerID,
			"ower_callsign": ownerCallSign,
			"status":        group.Status,
			"note":          group.Note,
			"is_owner":      isOwner,
			"create_time":   common.FormatAPITime(group.CreateTime),
			"update_time":   common.FormatAPITime(group.UpdateTime),
		},
	})
}

// CreateGroupRequest 创建群组请求

func GetRelays(c *gin.Context) {
	location := c.Query("location")

	repo := gormdb.NewRelayRepository().WithContext(c.Request.Context())
	var relays []*gormdb.Relay
	var err error

	if location != "" {
		// 管理员搜索不限制状态
		relays, err = repo.SearchRelaysByLocationAdmin(location)
	} else {
		relays, err = repo.ListRelays()
	}

	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "查询中继台列表失败",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "成功",
		"data": gin.H{
			"items": relays,
		},
	})
}

// GetServers 获取服务器列表

// SearchGroupsRequest 搜索群组请求

func SearchGroups(c *gin.Context) {
	var req SearchGroupsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{
			"code":    400,
			"message": "请求参数错误",
		})
		return
	}
	currentUser, ok := requireCurrentUser(c)
	if !ok {
		return
	}
	keyword := strings.TrimSpace(req.Keyword)
	if keyword == "" {
		keyword = strings.TrimSpace(req.Query)
	}
	if keyword == "" {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "message": "请输入搜索关键词"})
		return
	}
	page, pageSize, _, err := normalizeGroupPagination(req.Page, req.PageSize)
	if err != nil {
		writeErrorResponse(c, http.StatusBadRequest, gin.H{"code": http.StatusBadRequest, "message": err.Error()})
		return
	}

	// 搜索、计数和分页在同一个 SQL 可见性条件中完成，避免先加载所有
	// 匹配群组再在 Go 内存中过滤私有群组。
	repo := gormdb.NewGroupRepository().WithContext(c.Request.Context())
	groups, total, err := repo.SearchGroupsPaginatedVisible(keyword, currentUser.ID, isAdminUser(currentUser), pageSize, page)
	if err != nil {
		writeErrorResponse(c, http.StatusInternalServerError, gin.H{
			"code":    500,
			"message": "搜索群组失败",
		})
		return
	}

	verifiedGroupIDs := make(map[int]bool)
	if candidates := searchMembershipCandidateIDs(groups, currentUser.ID); len(candidates) > 0 && !isAdminUser(currentUser) {
		ids, err := gormdb.NewGroupMemberRepository().WithContext(c.Request.Context()).ListVerifiedGroupIDsByUser(currentUser.ID, candidates)
		if err != nil {
			writeErrorResponse(c, http.StatusInternalServerError, gin.H{"code": http.StatusInternalServerError, "message": "查询群组成员关系失败"})
			return
		}
		for _, groupID := range ids {
			verifiedGroupIDs[groupID] = true
		}
	}

	// 批量获取所有者呼号（解决 N+1 查询问题）
	userRepo := gormdb.NewUserRepository().WithContext(c.Request.Context())
	ownerIDs := make([]int, 0, len(groups))
	for _, g := range groups {
		if g.OwerID > 0 {
			ownerIDs = append(ownerIDs, g.OwerID)
		}
	}
	// 去重
	ownerIDSet := make(map[int]bool)
	uniqueOwnerIDs := make([]int, 0, len(ownerIDs))
	for _, id := range ownerIDs {
		if !ownerIDSet[id] {
			ownerIDSet[id] = true
			uniqueOwnerIDs = append(uniqueOwnerIDs, id)
		}
	}
	ownerCallSigns, _ := userRepo.GetUserBriefByIDs(uniqueOwnerIDs)

	// Reassemble response data with user status
	resultItems := make([]gin.H, 0, len(groups))
	for _, g := range groups {
		isJoined := g.Type == groupTypePublic || g.OwerID == currentUser.ID || verifiedGroupIDs[g.ID]

		// Get owner callsign
		var ownerCallSign string
		if brief, ok := ownerCallSigns[g.OwerID]; ok {
			ownerCallSign = brief.CallSign
		}

		resultItems = append(resultItems, gin.H{
			"id":               g.ID,
			"name":             g.Name,
			"type":             g.Type,
			"ower_id":          g.OwerID,
			"ower_callsign":    ownerCallSign,
			"status":           g.Status,
			"note":             g.Note,
			"require_password": false,
			"is_joined":        isJoined,
			"create_time":      common.FormatAPITime(g.CreateTime),
			"update_time":      common.FormatAPITime(g.UpdateTime),
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "成功",
		"data": gin.H{
			"items":     resultItems,
			"total":     total,
			"page":      page,
			"page_size": pageSize,
		},
	})
}

func searchMembershipCandidateIDs(groups []*gormdb.Group, userID int) []int {
	seen := make(map[int]struct{}, len(groups))
	result := make([]int, 0, len(groups))
	for _, group := range groups {
		if group == nil || group.ID <= 0 || group.Type != groupTypePrivate || group.OwerID == userID {
			continue
		}
		if _, exists := seen[group.ID]; exists {
			continue
		}
		seen[group.ID] = struct{}{}
		result = append(result, group.ID)
	}
	return result
}

const maxGroupPageSize = gormdb.MaxPageSize

func normalizeGroupPagination(page, pageSize int) (int, int, int, error) {
	if pageSize > maxGroupPageSize {
		pageSize = maxGroupPageSize
	}
	pageSize, page, offset, err := gormdb.NormalizePageOffset(pageSize, page)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("分页页码过大")
	}
	return page, pageSize, offset, nil
}

// JoinGroupRequest 加入群组请求
