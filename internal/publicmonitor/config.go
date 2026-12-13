package publicmonitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"draarl/internal/gormdb"
	"draarl/internal/models"
	"draarl/internal/udphub"
	"draarl/pkg/cache"

	"gorm.io/gorm"
)

const eligibleGroupsCacheTTL = 5 * time.Second

type eligibleGroupsSnapshot struct {
	db        *gorm.DB
	expiresAt time.Time
	options   []GroupOption
	groups    map[int]*gormdb.Group
}

var (
	boardIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

	eligibleCacheMu sync.RWMutex
	eligibleCache   eligibleGroupsSnapshot
)

// GroupOption 管理后台可选的公开实体群组。
type GroupOption struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// BoardGroup 公共监听大屏对外暴露的单个频道元数据（零敏感字段）。
type BoardGroup struct {
	ID                   int    `json:"id"`
	Name                 string `json:"name"`
	LinkedSourceGroupIDs []int  `json:"linked_source_group_ids"`
}

// PublicBoard 公共监听大屏对外暴露的二次分组看板。
type PublicBoard struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Groups []BoardGroup `json:"groups"`
}

// PublicConfigView GET /api/public/monitor/config 响应载荷。
type PublicConfigView struct {
	Enabled bool          `json:"enabled"`
	Boards  []PublicBoard `json:"boards"`
}

// RuntimeBoard 供 WebSocket 运行态使用的单个二次分组订阅列表。
type RuntimeBoard struct {
	ID       string
	Name     string
	GroupIDs []int
}

// RuntimePolicy 供 /ws/monitor 准入、切组与实时裁剪使用的运行态策略。
type RuntimePolicy struct {
	Enabled             bool
	MaxConnections      int
	MaxConnectionsPerIP int
	MaxGroupsPerBoard   int
	Boards              []RuntimeBoard
}

// FindBoard 按 board_id 精确查找可用二次分组。
func (p RuntimePolicy) FindBoard(boardID string) (RuntimeBoard, bool) {
	boardID = strings.TrimSpace(boardID)
	if boardID == "" {
		return RuntimeBoard{}, false
	}
	for _, board := range p.Boards {
		if board.ID == boardID {
			return RuntimeBoard{
				ID:       board.ID,
				Name:     board.Name,
				GroupIDs: append([]int(nil), board.GroupIDs...),
			}, true
		}
	}
	return RuntimeBoard{}, false
}

// ResolveInitialBoard 按初始连接参数解析二次分组；未传或无效时回退到第一个可用分组。
func (p RuntimePolicy) ResolveInitialBoard(boardID string) (RuntimeBoard, bool) {
	if len(p.Boards) == 0 {
		return RuntimeBoard{}, false
	}
	if board, ok := p.FindBoard(boardID); ok {
		return board, true
	}
	first := p.Boards[0]
	return RuntimeBoard{
		ID:       first.ID,
		Name:     first.Name,
		GroupIDs: append([]int(nil), first.GroupIDs...),
	}, true
}

// IsEligiblePublicGroup 判断群组是否允许进入公共监听大屏（仅限已启用的公开实体群组）。
func IsEligiblePublicGroup(group *gormdb.Group) bool {
	return group != nil &&
		group.ID > 0 &&
		group.Type == models.GroupTypeRelay &&
		group.Status == 1 &&
		!group.IsVirtual
}

// FilterEligiblePublicGroups 过滤并返回按 ID 升序排列的可选公开群组列表及查找表。
func FilterEligiblePublicGroups(groups []*gormdb.Group) ([]GroupOption, map[int]*gormdb.Group) {
	eligibleMap := make(map[int]*gormdb.Group, len(groups))
	options := make([]GroupOption, 0, len(groups))
	for _, group := range groups {
		if !IsEligiblePublicGroup(group) {
			continue
		}
		if _, exists := eligibleMap[group.ID]; exists {
			continue
		}
		eligibleMap[group.ID] = group
		options = append(options, GroupOption{
			ID:   group.ID,
			Name: group.Name,
		})
	}
	sort.Slice(options, func(i, j int) bool {
		return options[i].ID < options[j].ID
	})
	return options, eligibleMap
}

// ValidateAndNormalize 校验并规范化管理员提交的公共监听大屏配置。
func ValidateAndNormalize(input gormdb.PublicMonitorConfig, eligibleGroups map[int]*gormdb.Group) (gormdb.PublicMonitorConfig, error) {
	if input.MaxConnections < gormdb.PublicMonitorMinMaxConnections || input.MaxConnections > gormdb.PublicMonitorMaxMaxConnections {
		return gormdb.PublicMonitorConfig{}, fmt.Errorf(
			"全局最大匿名监听连接数必须在 %d 到 %d 之间",
			gormdb.PublicMonitorMinMaxConnections,
			gormdb.PublicMonitorMaxMaxConnections,
		)
	}
	if input.MaxConnectionsPerIP < gormdb.PublicMonitorMinMaxConnectionsPerIP || input.MaxConnectionsPerIP > gormdb.PublicMonitorMaxMaxConnectionsPerIP {
		return gormdb.PublicMonitorConfig{}, fmt.Errorf(
			"单 IP 最大匿名监听连接数必须在 %d 到 %d 之间",
			gormdb.PublicMonitorMinMaxConnectionsPerIP,
			gormdb.PublicMonitorMaxMaxConnectionsPerIP,
		)
	}
	if input.MaxGroupsPerBoard < gormdb.PublicMonitorMinMaxGroupsPerBoard || input.MaxGroupsPerBoard > gormdb.PublicMonitorHardMaxGroupsPerBoard {
		return gormdb.PublicMonitorConfig{}, fmt.Errorf(
			"单个二次分组频道数上限必须在 %d 到 %d 之间",
			gormdb.PublicMonitorMinMaxGroupsPerBoard,
			gormdb.PublicMonitorHardMaxGroupsPerBoard,
		)
	}
	if len(input.Boards) > gormdb.PublicMonitorMaxBoards {
		return gormdb.PublicMonitorConfig{}, fmt.Errorf("二次分组数量不能超过 %d 个", gormdb.PublicMonitorMaxBoards)
	}

	allowedGroupIDs := make([]int, 0, len(input.AllowedGroupIDs))
	allowedSet := make(map[int]struct{}, len(input.AllowedGroupIDs))
	for _, groupID := range input.AllowedGroupIDs {
		if groupID <= 0 {
			return gormdb.PublicMonitorConfig{}, fmt.Errorf("白名单包含无效群组 ID: %d", groupID)
		}
		if _, seen := allowedSet[groupID]; seen {
			continue
		}
		group, exists := eligibleGroups[groupID]
		if !exists || !IsEligiblePublicGroup(group) {
			return gormdb.PublicMonitorConfig{}, fmt.Errorf("群组 #%d 不是已启用的公开实体群组，禁止加入公共监听大屏", groupID)
		}
		allowedSet[groupID] = struct{}{}
		allowedGroupIDs = append(allowedGroupIDs, groupID)
	}

	seenBoardIDs := make(map[string]struct{}, len(input.Boards))
	boards := make([]gormdb.PublicMonitorGroupBoard, 0, len(input.Boards))
	for idx, rawBoard := range input.Boards {
		name := strings.TrimSpace(rawBoard.Name)
		if name == "" {
			return gormdb.PublicMonitorConfig{}, fmt.Errorf("第 %d 个二次分组名称不能为空", idx+1)
		}
		if utf8.RuneCountInString(name) > 64 {
			return gormdb.PublicMonitorConfig{}, fmt.Errorf("二次分组「%s」名称不能超过 64 个字符", name)
		}

		boardID := strings.TrimSpace(rawBoard.ID)
		if boardID == "" {
			boardID = generateBoardID()
		}
		if !boardIDPattern.MatchString(boardID) {
			return gormdb.PublicMonitorConfig{}, fmt.Errorf("二次分组 ID %q 格式无效（仅允许字母、数字、下划线与连字符）", boardID)
		}
		if _, dup := seenBoardIDs[boardID]; dup {
			return gormdb.PublicMonitorConfig{}, fmt.Errorf("二次分组 ID %q 重复", boardID)
		}
		seenBoardIDs[boardID] = struct{}{}

		boardGroupIDs := make([]int, 0, len(rawBoard.GroupIDs))
		seenGroupIDs := make(map[int]struct{}, len(rawBoard.GroupIDs))
		for _, groupID := range rawBoard.GroupIDs {
			if _, seen := seenGroupIDs[groupID]; seen {
				continue
			}
			if _, ok := allowedSet[groupID]; !ok {
				return gormdb.PublicMonitorConfig{}, fmt.Errorf("二次分组「%s」包含未在可监听白名单中的群组 #%d", name, groupID)
			}
			seenGroupIDs[groupID] = struct{}{}
			boardGroupIDs = append(boardGroupIDs, groupID)
		}
		if len(boardGroupIDs) > input.MaxGroupsPerBoard {
			return gormdb.PublicMonitorConfig{}, fmt.Errorf("二次分组「%s」包含 %d 个群组，超过单分组上限 %d", name, len(boardGroupIDs), input.MaxGroupsPerBoard)
		}

		boards = append(boards, gormdb.PublicMonitorGroupBoard{
			ID:       boardID,
			Name:     name,
			GroupIDs: boardGroupIDs,
		})
	}

	hasPopulatedBoard := false
	for _, b := range boards {
		if len(b.GroupIDs) > 0 {
			hasPopulatedBoard = true
			break
		}
	}

	if input.Enabled {
		if len(allowedGroupIDs) == 0 {
			return gormdb.PublicMonitorConfig{}, errors.New("开启公共实时监听大屏前请至少选择一个公开群组")
		}
		if len(boards) == 0 {
			return gormdb.PublicMonitorConfig{}, errors.New("开启公共实时监听大屏前请至少创建一个二次分组看板")
		}
		if !hasPopulatedBoard {
			return gormdb.PublicMonitorConfig{}, errors.New("开启公共实时监听大屏前请至少为其中一个看板分配 1 个公开群组")
		}
	}

	return gormdb.PublicMonitorConfig{
		Enabled:             input.Enabled,
		AllowedGroupIDs:     allowedGroupIDs,
		Boards:              boards,
		MaxConnections:      input.MaxConnections,
		MaxConnectionsPerIP: input.MaxConnectionsPerIP,
		MaxGroupsPerBoard:   input.MaxGroupsPerBoard,
	}, nil
}

// UpdateGroupMonitorMembership 更新单个公开群组在公共实时监听大屏中的白名单资格及看板归属。
// 先自动剔除已失效的历史群组，防止其他旧组阻塞本次单组变更；最终仍走 ValidateAndNormalize 确保全量一致。
func UpdateGroupMonitorMembership(
	current *gormdb.PublicMonitorConfig,
	groupID int,
	allowed bool,
	targetBoardIDs []string,
	eligibleGroups map[int]*gormdb.Group,
) (gormdb.PublicMonitorConfig, []string, error) {
	if groupID <= 0 {
		return gormdb.PublicMonitorConfig{}, nil, errors.New("无效的群组 ID")
	}
	base, _ := PruneIneligibleConfig(current, eligibleGroups)

	if !allowed {
		nextAllowed := make([]int, 0, len(base.AllowedGroupIDs))
		for _, id := range base.AllowedGroupIDs {
			if id != groupID {
				nextAllowed = append(nextAllowed, id)
			}
		}
		nextBoards := make([]gormdb.PublicMonitorGroupBoard, 0, len(base.Boards))
		for _, board := range base.Boards {
			nextGroupIDs := make([]int, 0, len(board.GroupIDs))
			for _, id := range board.GroupIDs {
				if id != groupID {
					nextGroupIDs = append(nextGroupIDs, id)
				}
			}
			nextBoards = append(nextBoards, gormdb.PublicMonitorGroupBoard{
				ID:       board.ID,
				Name:     board.Name,
				GroupIDs: nextGroupIDs,
			})
		}
		base.AllowedGroupIDs = nextAllowed
		base.Boards = nextBoards

		if base.Enabled {
			hasPopulated := false
			for _, b := range base.Boards {
				if len(b.GroupIDs) > 0 {
					hasPopulated = true
					break
				}
			}
			if len(base.AllowedGroupIDs) == 0 || !hasPopulated {
				return gormdb.PublicMonitorConfig{}, nil, errors.New("公共实时监听大屏当前已开启，不能移除最后一个可用频道；请先在「站点配置 → 公共大屏」关闭总开关")
			}
		}

		normalized, err := ValidateAndNormalize(base, eligibleGroups)
		return normalized, []string{}, err
	}

	group, ok := eligibleGroups[groupID]
	if !ok || !IsEligiblePublicGroup(group) {
		return gormdb.PublicMonitorConfig{}, nil, fmt.Errorf("群组 #%d 不是已启用的公开实体群组，禁止加入公共监听大屏", groupID)
	}

	if !containsInt(base.AllowedGroupIDs, groupID) {
		base.AllowedGroupIDs = append(base.AllowedGroupIDs, groupID)
	}

	boardMap := make(map[string]gormdb.PublicMonitorGroupBoard, len(base.Boards))
	for _, b := range base.Boards {
		boardMap[b.ID] = b
	}

	selectedSet := make(map[string]struct{}, len(targetBoardIDs))
	selectedOrdered := make([]string, 0, len(targetBoardIDs))
	for _, rawID := range targetBoardIDs {
		bid := strings.TrimSpace(rawID)
		if bid == "" {
			continue
		}
		if _, exists := boardMap[bid]; !exists {
			return gormdb.PublicMonitorConfig{}, nil, fmt.Errorf("目标监听看板 %q 不存在，请刷新后重试", bid)
		}
		if _, dup := selectedSet[bid]; !dup {
			selectedSet[bid] = struct{}{}
			selectedOrdered = append(selectedOrdered, bid)
		}
	}

	nextBoards := make([]gormdb.PublicMonitorGroupBoard, 0, len(base.Boards))
	for _, board := range base.Boards {
		_, wantInBoard := selectedSet[board.ID]
		nextGroupIDs := make([]int, 0, len(board.GroupIDs)+1)
		alreadyInBoard := false
		for _, id := range board.GroupIDs {
			if id == groupID {
				alreadyInBoard = true
				if wantInBoard {
					nextGroupIDs = append(nextGroupIDs, id)
				}
				continue
			}
			nextGroupIDs = append(nextGroupIDs, id)
		}
		if wantInBoard && !alreadyInBoard {
			if len(nextGroupIDs) >= base.MaxGroupsPerBoard {
				return gormdb.PublicMonitorConfig{}, nil, fmt.Errorf("看板「%s」已达到频道数量上限（%d）", board.Name, base.MaxGroupsPerBoard)
			}
			nextGroupIDs = append(nextGroupIDs, groupID)
		}
		nextBoards = append(nextBoards, gormdb.PublicMonitorGroupBoard{
			ID:       board.ID,
			Name:     board.Name,
			GroupIDs: nextGroupIDs,
		})
	}
	base.Boards = nextBoards

	normalized, err := ValidateAndNormalize(base, eligibleGroups)
	if err != nil {
		return gormdb.PublicMonitorConfig{}, nil, err
	}
	return normalized, selectedOrdered, nil
}

func containsInt(items []int, target int) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

// RemoveGroupFromConfig removes a permanently deleted groupID from persisted
// public monitor allowed_group_ids and all boards so deleted IDs do not linger
// as stale warnings.
func RemoveGroupFromConfig(current *gormdb.PublicMonitorConfig, groupID int) (gormdb.PublicMonitorConfig, bool) {
	return RemoveGroupsFromConfig(current, []int{groupID})
}

// RemoveGroupsFromConfig removes permanently deleted groupIDs from persisted
// public monitor allowed_group_ids and all boards in a single pass.
func RemoveGroupsFromConfig(current *gormdb.PublicMonitorConfig, groupIDs []int) (gormdb.PublicMonitorConfig, bool) {
	effective := gormdb.DefaultPublicMonitorConfig()
	if current != nil {
		*effective = *current
	}
	removeSet := make(map[int]struct{}, len(groupIDs))
	for _, id := range groupIDs {
		if id > 0 {
			removeSet[id] = struct{}{}
		}
	}
	if len(removeSet) == 0 {
		return *effective, false
	}

	changed := false
	nextAllowed := make([]int, 0, len(effective.AllowedGroupIDs))
	for _, id := range effective.AllowedGroupIDs {
		if _, remove := removeSet[id]; remove {
			changed = true
			continue
		}
		nextAllowed = append(nextAllowed, id)
	}

	nextBoards := make([]gormdb.PublicMonitorGroupBoard, 0, len(effective.Boards))
	for _, board := range effective.Boards {
		nextGroupIDs := make([]int, 0, len(board.GroupIDs))
		for _, id := range board.GroupIDs {
			if _, remove := removeSet[id]; remove {
				changed = true
				continue
			}
			nextGroupIDs = append(nextGroupIDs, id)
		}
		nextBoards = append(nextBoards, gormdb.PublicMonitorGroupBoard{
			ID:       board.ID,
			Name:     board.Name,
			GroupIDs: nextGroupIDs,
		})
	}

	return gormdb.PublicMonitorConfig{
		Enabled:             effective.Enabled,
		AllowedGroupIDs:     nextAllowed,
		Boards:              nextBoards,
		MaxConnections:      effective.MaxConnections,
		MaxConnectionsPerIP: effective.MaxConnectionsPerIP,
		MaxGroupsPerBoard:   effective.MaxGroupsPerBoard,
	}, changed
}

// PruneIneligibleConfig 清理已保存配置中因群组被删除、停用或改为私有而失效的群组 ID，
// 返回可供管理员继续编辑保存的副本以及被自动剔除的群组 ID 列表（升序去重）。
func PruneIneligibleConfig(cfg *gormdb.PublicMonitorConfig, eligibleGroups map[int]*gormdb.Group) (gormdb.PublicMonitorConfig, []int) {
	effective := gormdb.DefaultPublicMonitorConfig()
	if cfg != nil {
		*effective = *cfg
	}

	prunedSet := make(map[int]struct{})
	allowedSet := make(map[int]struct{}, len(effective.AllowedGroupIDs))
	allowed := make([]int, 0, len(effective.AllowedGroupIDs))
	for _, groupID := range effective.AllowedGroupIDs {
		if groupID <= 0 {
			continue
		}
		if group, ok := eligibleGroups[groupID]; ok && IsEligiblePublicGroup(group) {
			if _, seen := allowedSet[groupID]; !seen {
				allowedSet[groupID] = struct{}{}
				allowed = append(allowed, groupID)
			}
			continue
		}
		prunedSet[groupID] = struct{}{}
	}

	boards := make([]gormdb.PublicMonitorGroupBoard, 0, len(effective.Boards))
	for _, board := range effective.Boards {
		filtered := make([]int, 0, len(board.GroupIDs))
		seen := make(map[int]struct{}, len(board.GroupIDs))
		for _, groupID := range board.GroupIDs {
			if groupID <= 0 {
				continue
			}
			if _, ok := allowedSet[groupID]; ok {
				if _, dup := seen[groupID]; !dup {
					seen[groupID] = struct{}{}
					filtered = append(filtered, groupID)
				}
				continue
			}
			if group, ok := eligibleGroups[groupID]; !ok || !IsEligiblePublicGroup(group) {
				prunedSet[groupID] = struct{}{}
			}
		}
		boards = append(boards, gormdb.PublicMonitorGroupBoard{
			ID:       board.ID,
			Name:     board.Name,
			GroupIDs: filtered,
		})
	}

	prunedIDs := make([]int, 0, len(prunedSet))
	for id := range prunedSet {
		prunedIDs = append(prunedIDs, id)
	}
	sort.Ints(prunedIDs)

	return gormdb.PublicMonitorConfig{
		Enabled:             effective.Enabled,
		AllowedGroupIDs:     allowed,
		Boards:              boards,
		MaxConnections:      effective.MaxConnections,
		MaxConnectionsPerIP: effective.MaxConnectionsPerIP,
		MaxGroupsPerBoard:   effective.MaxGroupsPerBoard,
	}, prunedIDs
}

// BuildSnapshot 基于配置与当前实时有效的公开群组集合构建对外元数据视图和 WS 运行态策略。
// 当群组在后台被改为私有、禁用或删除时，此处会实时过滤掉不符合条件的群组。
func BuildSnapshot(
	cfg *gormdb.PublicMonitorConfig,
	eligibleGroups map[int]*gormdb.Group,
	domainLookup func(groupID int) []int,
) (PublicConfigView, RuntimePolicy) {
	effective := gormdb.DefaultPublicMonitorConfig()
	if cfg != nil {
		*effective = *cfg
	}
	maxConnections := clampInt(effective.MaxConnections, gormdb.PublicMonitorMinMaxConnections, gormdb.PublicMonitorMaxMaxConnections, gormdb.PublicMonitorDefaultMaxConnections)
	maxPerIP := clampInt(effective.MaxConnectionsPerIP, gormdb.PublicMonitorMinMaxConnectionsPerIP, gormdb.PublicMonitorMaxMaxConnectionsPerIP, gormdb.PublicMonitorDefaultMaxConnectionsPerIP)
	maxGroupsPerBoard := clampInt(effective.MaxGroupsPerBoard, gormdb.PublicMonitorMinMaxGroupsPerBoard, gormdb.PublicMonitorHardMaxGroupsPerBoard, gormdb.PublicMonitorDefaultMaxGroupsPerBoard)

	policy := RuntimePolicy{
		Enabled:             effective.Enabled,
		MaxConnections:      maxConnections,
		MaxConnectionsPerIP: maxPerIP,
		MaxGroupsPerBoard:   maxGroupsPerBoard,
		Boards:              []RuntimeBoard{},
	}
	view := PublicConfigView{
		Enabled: effective.Enabled,
		Boards:  []PublicBoard{},
	}
	if !effective.Enabled {
		return view, policy
	}

	allowedSet := make(map[int]struct{}, len(effective.AllowedGroupIDs))
	for _, groupID := range effective.AllowedGroupIDs {
		if group, ok := eligibleGroups[groupID]; ok && IsEligiblePublicGroup(group) {
			allowedSet[groupID] = struct{}{}
		}
	}
	if len(allowedSet) == 0 {
		return view, policy
	}

	seenBoardIDs := make(map[string]struct{}, len(effective.Boards))
	for _, board := range effective.Boards {
		boardID := strings.TrimSpace(board.ID)
		boardName := strings.TrimSpace(board.Name)
		if boardID == "" || boardName == "" {
			continue
		}
		if _, dup := seenBoardIDs[boardID]; dup {
			continue
		}

		seenGroups := make(map[int]struct{}, len(board.GroupIDs))
		groupIDs := make([]int, 0, min(len(board.GroupIDs), maxGroupsPerBoard))
		boardGroups := make([]BoardGroup, 0, min(len(board.GroupIDs), maxGroupsPerBoard))
		for _, groupID := range board.GroupIDs {
			if len(groupIDs) >= maxGroupsPerBoard {
				break
			}
			if _, ok := allowedSet[groupID]; !ok {
				continue
			}
			if _, dup := seenGroups[groupID]; dup {
				continue
			}
			group := eligibleGroups[groupID]
			if !IsEligiblePublicGroup(group) {
				continue
			}
			seenGroups[groupID] = struct{}{}
			groupIDs = append(groupIDs, groupID)
			boardGroups = append(boardGroups, BoardGroup{
				ID:                   group.ID,
				Name:                 group.Name,
				LinkedSourceGroupIDs: resolveLinkedSourceGroupIDs(group.ID, domainLookup),
			})
		}
		if len(groupIDs) == 0 {
			continue
		}

		seenBoardIDs[boardID] = struct{}{}
		policy.Boards = append(policy.Boards, RuntimeBoard{
			ID:       boardID,
			Name:     boardName,
			GroupIDs: groupIDs,
		})
		view.Boards = append(view.Boards, PublicBoard{
			ID:     boardID,
			Name:   boardName,
			Groups: boardGroups,
		})
	}

	return view, policy
}

// LoadStoredConfig 优先从 ConfigCache 读取已保存的公共监听大屏配置。
func LoadStoredConfig(ctx context.Context) (*gormdb.PublicMonitorConfig, error) {
	if configCache := cache.GetConfigCache(); configCache != nil {
		return configCache.GetPublicMonitorConfig(ctx)
	}
	repo := gormdb.GetSiteConfigRepo()
	if repo == nil {
		return gormdb.DefaultPublicMonitorConfig(), nil
	}
	return repo.WithContext(ctx).GetPublicMonitorConfig()
}

// InvalidateCache 立即失效公开实体群组短时内存缓存（在群组/互联/大屏配置变更后调用）。
func InvalidateCache() {
	eligibleCacheMu.Lock()
	eligibleCache = eligibleGroupsSnapshot{}
	eligibleCacheMu.Unlock()
}

func cloneEligibleSnapshot(options []GroupOption, eligibleMap map[int]*gormdb.Group) ([]GroupOption, map[int]*gormdb.Group) {
	clonedOptions := make([]GroupOption, len(options))
	copy(clonedOptions, options)
	clonedMap := make(map[int]*gormdb.Group, len(eligibleMap))
	for id, group := range eligibleMap {
		if group == nil {
			continue
		}
		groupCopy := *group
		clonedMap[id] = &groupCopy
	}
	return clonedOptions, clonedMap
}

// LoadEligiblePublicGroupsFresh 绕过短时缓存直接从数据库加载最新已启用的公开实体群组并刷新缓存。
func LoadEligiblePublicGroupsFresh(ctx context.Context) ([]GroupOption, map[int]*gormdb.Group, error) {
	db := gormdb.Get()
	if db == nil {
		return []GroupOption{}, map[int]*gormdb.Group{}, nil
	}
	groups, err := gormdb.NewGroupRepository().WithContext(ctx).ListPublicGroupsExcludeVirtual()
	if err != nil {
		return nil, nil, err
	}
	options, eligibleMap := FilterEligiblePublicGroups(groups)
	storedOptions, storedMap := cloneEligibleSnapshot(options, eligibleMap)
	eligibleCacheMu.Lock()
	eligibleCache = eligibleGroupsSnapshot{
		db:        db,
		expiresAt: time.Now().Add(eligibleGroupsCacheTTL),
		options:   storedOptions,
		groups:    storedMap,
	}
	eligibleCacheMu.Unlock()
	return options, eligibleMap, nil
}

// LoadEligiblePublicGroups 优先命中 5 秒短时内存缓存返回已启用的公开实体群组，
// 降低高并发匿名大屏刷新与切组时的数据库查询压力；群组或配置变更会立即触发 InvalidateCache。
func LoadEligiblePublicGroups(ctx context.Context) ([]GroupOption, map[int]*gormdb.Group, error) {
	db := gormdb.Get()
	if db == nil {
		return []GroupOption{}, map[int]*gormdb.Group{}, nil
	}
	now := time.Now()
	eligibleCacheMu.RLock()
	if eligibleCache.db == db && now.Before(eligibleCache.expiresAt) {
		options, eligibleMap := cloneEligibleSnapshot(eligibleCache.options, eligibleCache.groups)
		eligibleCacheMu.RUnlock()
		return options, eligibleMap, nil
	}
	eligibleCacheMu.RUnlock()
	return LoadEligiblePublicGroupsFresh(ctx)
}

// LoadSnapshot 从存储与当前群组/互联拓扑计算公共视图与运行态策略。
func LoadSnapshot(ctx context.Context) (PublicConfigView, RuntimePolicy, error) {
	cfg, err := LoadStoredConfig(ctx)
	if err != nil {
		return PublicConfigView{}, RuntimePolicy{}, err
	}
	if cfg == nil || !cfg.Enabled {
		view, policy := BuildSnapshot(cfg, nil, nil)
		return view, policy, nil
	}
	_, eligibleMap, err := LoadEligiblePublicGroups(ctx)
	if err != nil {
		return PublicConfigView{}, RuntimePolicy{}, err
	}
	view, policy := BuildSnapshot(cfg, eligibleMap, DefaultDomainGroupLookup)
	return view, policy, nil
}

// LoadRuntimePolicy 供 WebSocket 握手与运行态切换直接读取实时策略。
func LoadRuntimePolicy(ctx context.Context) (RuntimePolicy, error) {
	_, policy, err := LoadSnapshot(ctx)
	return policy, err
}

// DefaultDomainGroupLookup 基于 udphub 半双工互联连通域返回可转发语音的群组集合。
func DefaultDomainGroupLookup(groupID int) []int {
	domainIDs := udphub.GetHalfDuplexDomainGroupIDs(groupID)
	if len(domainIDs) == 0 {
		return nil
	}
	active := make([]int, 0, len(domainIDs))
	for _, id := range domainIDs {
		if group, ok := udphub.GetGroupFromCache(id); ok && group != nil && group.Status != 1 {
			continue
		}
		active = append(active, id)
	}
	return active
}

func resolveLinkedSourceGroupIDs(groupID int, domainLookup func(groupID int) []int) []int {
	if domainLookup == nil {
		return []int{}
	}
	raw := domainLookup(groupID)
	if len(raw) == 0 {
		return []int{}
	}
	seen := make(map[int]struct{}, len(raw))
	linked := make([]int, 0, len(raw))
	for _, id := range raw {
		if id <= 0 || id == groupID {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		linked = append(linked, id)
	}
	sort.Ints(linked)
	return linked
}

func clampInt(val, minVal, maxVal, fallback int) int {
	if val <= 0 {
		return fallback
	}
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

func generateBoardID() string {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "board-default"
	}
	return "board-" + hex.EncodeToString(raw[:])
}
