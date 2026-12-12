package publicmonitor

import (
	"slices"
	"strings"
	"testing"

	"draarl/internal/gormdb"
	"draarl/internal/models"
)

func testEligibleGroups() map[int]*gormdb.Group {
	_, m := FilterEligiblePublicGroups([]*gormdb.Group{
		{ID: models.GroupIDPublicMin, Name: "公共频道", Type: models.GroupTypeRelay, Status: 1, IsVirtual: false},
		{ID: 1001, Name: "华东应急", Type: models.GroupTypeRelay, Status: 1, IsVirtual: false},
		{ID: 1002, Name: "华南应急", Type: models.GroupTypeRelay, Status: 1, IsVirtual: false},
		{ID: 1003, Name: "私有频道", Type: models.GroupTypeReserved, Status: 1, IsVirtual: false},
		{ID: 1004, Name: "停用公开频道", Type: models.GroupTypeRelay, Status: 0, IsVirtual: false},
		{ID: 1005, Name: "虚拟互联组", Type: models.GroupTypeRelay, Status: 1, IsVirtual: true},
	})
	return m
}

func TestFilterEligiblePublicGroupsExcludesPrivateDisabledAndVirtual(t *testing.T) {
	options, eligible := FilterEligiblePublicGroups([]*gormdb.Group{
		{ID: 1005, Name: "虚拟互联组", Type: models.GroupTypeRelay, Status: 1, IsVirtual: true},
		{ID: 1002, Name: "华南应急", Type: models.GroupTypeRelay, Status: 1, IsVirtual: false},
		{ID: 1003, Name: "私有频道", Type: models.GroupTypeReserved, Status: 1, IsVirtual: false},
		{ID: 1004, Name: "停用公开频道", Type: models.GroupTypeRelay, Status: 0, IsVirtual: false},
		{ID: models.GroupIDPublicMin, Name: "公共频道", Type: models.GroupTypeRelay, Status: 1, IsVirtual: false},
	})

	if len(options) != 2 || options[0].ID != models.GroupIDPublicMin || options[1].ID != 1002 {
		t.Fatalf("unexpected eligible options: %#v", options)
	}
	if _, ok := eligible[1003]; ok {
		t.Fatal("private group must not be eligible")
	}
	if _, ok := eligible[1004]; ok {
		t.Fatal("disabled group must not be eligible")
	}
	if _, ok := eligible[1005]; ok {
		t.Fatal("virtual group must not be eligible")
	}
}

func TestValidateAndNormalizeRejectsInvalidGroupsAndBounds(t *testing.T) {
	eligible := testEligibleGroups()

	base := gormdb.PublicMonitorConfig{
		Enabled:             true,
		AllowedGroupIDs:     []int{models.GroupIDPublicMin, 1001, 1001},
		Boards:              []gormdb.PublicMonitorGroupBoard{{ID: "main", Name: " 重点值守 ", GroupIDs: []int{models.GroupIDPublicMin, 1001, 1001}}},
		MaxConnections:      100,
		MaxConnectionsPerIP: 3,
		MaxGroupsPerBoard:   12,
	}

	normalized, err := ValidateAndNormalize(base, eligible)
	if err != nil {
		t.Fatalf("expected valid config, got err: %v", err)
	}
	if !slices.Equal(normalized.AllowedGroupIDs, []int{999, 1001}) {
		t.Fatalf("expected deduplicated allowed groups [999 1001], got %v", normalized.AllowedGroupIDs)
	}
	if normalized.Boards[0].Name != "重点值守" || !slices.Equal(normalized.Boards[0].GroupIDs, []int{999, 1001}) {
		t.Fatalf("unexpected normalized board: %#v", normalized.Boards[0])
	}

	cases := []struct {
		name    string
		mutate  func(*gormdb.PublicMonitorConfig)
		wantErr string
	}{
		{
			name: "rejects private group",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.AllowedGroupIDs = []int{999, 1003}
			},
			wantErr: "#1003",
		},
		{
			name: "rejects disabled group",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.AllowedGroupIDs = []int{999, 1004}
			},
			wantErr: "#1004",
		},
		{
			name: "rejects virtual group",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.AllowedGroupIDs = []int{999, 1005}
			},
			wantErr: "#1005",
		},
		{
			name: "rejects nonexistent group",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.AllowedGroupIDs = []int{999, 8888}
			},
			wantErr: "#8888",
		},
		{
			name: "rejects board referencing non-whitelisted group",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.AllowedGroupIDs = []int{999}
				c.Boards = []gormdb.PublicMonitorGroupBoard{{ID: "main", Name: "主屏", GroupIDs: []int{999, 1001}}}
			},
			wantErr: "未在可监听白名单中",
		},
		{
			name: "rejects board exceeding max_groups_per_board",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.MaxGroupsPerBoard = 1
				c.Boards = []gormdb.PublicMonitorGroupBoard{{ID: "main", Name: "主屏", GroupIDs: []int{999, 1001}}}
			},
			wantErr: "超过单分组上限",
		},
		{
			name: "rejects max_groups_per_board above hard cap",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.MaxGroupsPerBoard = 17
			},
			wantErr: "单个二次分组频道数上限",
		},
		{
			name: "rejects max_connections below lower bound",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.MaxConnections = 0
			},
			wantErr: "全局最大匿名监听连接数",
		},
		{
			name: "rejects max_connections above upper bound",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.MaxConnections = 5001
			},
			wantErr: "全局最大匿名监听连接数",
		},
		{
			name: "rejects max_connections_per_ip above upper bound",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.MaxConnectionsPerIP = 21
			},
			wantErr: "单 IP 最大匿名监听连接数",
		},
		{
			name: "rejects enabled with empty boards",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.Boards = nil
			},
			wantErr: "至少创建一个二次分组看板",
		},
		{
			name: "rejects duplicate board id",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.Boards = []gormdb.PublicMonitorGroupBoard{
					{ID: "dup", Name: "看板1", GroupIDs: []int{999}},
					{ID: "dup", Name: "看板2", GroupIDs: []int{1001}},
				}
			},
			wantErr: "重复",
		},
		{
			name: "rejects empty board name",
			mutate: func(c *gormdb.PublicMonitorConfig) {
				c.Boards = []gormdb.PublicMonitorGroupBoard{{ID: "b1", Name: "   ", GroupIDs: []int{999}}}
			},
			wantErr: "名称不能为空",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			cfg.AllowedGroupIDs = append([]int(nil), base.AllowedGroupIDs...)
			cfg.Boards = append([]gormdb.PublicMonitorGroupBoard(nil), base.Boards...)
			tc.mutate(&cfg)
			_, err := ValidateAndNormalize(cfg, eligible)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestValidateAndNormalizeAllowsEmptyListsWhenDisabled(t *testing.T) {
	cfg := gormdb.DefaultPublicMonitorConfig()
	normalized, err := ValidateAndNormalize(*cfg, testEligibleGroups())
	if err != nil {
		t.Fatalf("expected disabled empty config to be valid, got %v", err)
	}
	if normalized.Enabled || len(normalized.AllowedGroupIDs) != 0 || len(normalized.Boards) != 0 {
		t.Fatalf("unexpected disabled config: %#v", normalized)
	}
}

func TestBuildSnapshotFiltersRevokedGroupsAndComputesLinkedSources(t *testing.T) {
	cfg := &gormdb.PublicMonitorConfig{
		Enabled:         true,
		AllowedGroupIDs: []int{999, 1001, 1002},
		Boards: []gormdb.PublicMonitorGroupBoard{
			{ID: "board-1", Name: "值守主屏", GroupIDs: []int{999, 1001}},
			{ID: "board-2", Name: "将被过滤空组", GroupIDs: []int{1002}},
		},
		MaxConnections:      50,
		MaxConnectionsPerIP: 2,
		MaxGroupsPerBoard:   8,
	}
	// Simulate 1002 later becoming private/disabled/deleted by omitting it from eligible.
	_, eligible := FilterEligiblePublicGroups([]*gormdb.Group{
		{ID: 999, Name: "公共频道", Type: models.GroupTypeRelay, Status: 1},
		{ID: 1001, Name: "华东应急", Type: models.GroupTypeRelay, Status: 1},
	})
	lookup := func(groupID int) []int {
		if groupID == 999 {
			return []int{999, 1008, 1005}
		}
		return []int{groupID}
	}

	view, policy := BuildSnapshot(cfg, eligible, lookup)
	if !view.Enabled || !policy.Enabled {
		t.Fatal("expected snapshot to be enabled")
	}
	if len(view.Boards) != 1 || len(policy.Boards) != 1 {
		t.Fatalf("expected empty board-2 to be pruned, got view=%#v policy=%#v", view.Boards, policy.Boards)
	}
	board := view.Boards[0]
	if board.ID != "board-1" || len(board.Groups) != 2 {
		t.Fatalf("unexpected board: %#v", board)
	}
	if !slices.Equal(board.Groups[0].LinkedSourceGroupIDs, []int{1005, 1008}) {
		t.Fatalf("expected sorted linked source groups [1005 1008], got %v", board.Groups[0].LinkedSourceGroupIDs)
	}
	if board.Groups[1].LinkedSourceGroupIDs == nil || len(board.Groups[1].LinkedSourceGroupIDs) != 0 {
		t.Fatalf("expected non-nil empty linked source groups, got %#v", board.Groups[1].LinkedSourceGroupIDs)
	}

	resolved, ok := policy.ResolveInitialBoard("nonexistent")
	if !ok || resolved.ID != "board-1" || !slices.Equal(resolved.GroupIDs, []int{999, 1001}) {
		t.Fatalf("unexpected fallback initial board: %#v ok=%v", resolved, ok)
	}
	if _, ok := policy.FindBoard("nonexistent"); ok {
		t.Fatal("FindBoard must return false for unknown board_id")
	}
}

func TestPruneIneligibleConfigRemovesStaleGroupsAndPreservesEditableBoards(t *testing.T) {
	cfg := &gormdb.PublicMonitorConfig{
		Enabled:         true,
		AllowedGroupIDs: []int{999, 1003, 1001, 8888, 1001},
		Boards: []gormdb.PublicMonitorGroupBoard{
			{ID: "b1", Name: "主屏", GroupIDs: []int{999, 1003, 1001}},
			{ID: "b2", Name: "全失效分组", GroupIDs: []int{8888}},
		},
		MaxConnections:      100,
		MaxConnectionsPerIP: 3,
		MaxGroupsPerBoard:   12,
	}
	eligible := testEligibleGroups()

	pruned, prunedIDs := PruneIneligibleConfig(cfg, eligible)
	if !slices.Equal(pruned.AllowedGroupIDs, []int{999, 1001}) {
		t.Fatalf("expected pruned allowed_group_ids [999 1001], got %v", pruned.AllowedGroupIDs)
	}
	if !slices.Equal(prunedIDs, []int{1003, 8888}) {
		t.Fatalf("expected sorted pruned_group_ids [1003 8888], got %v", prunedIDs)
	}
	if len(pruned.Boards) != 2 {
		t.Fatalf("expected editable boards to be preserved, got %#v", pruned.Boards)
	}
	if !slices.Equal(pruned.Boards[0].GroupIDs, []int{999, 1001}) {
		t.Fatalf("expected board b1 groups [999 1001], got %v", pruned.Boards[0].GroupIDs)
	}
	if len(pruned.Boards[1].GroupIDs) != 0 {
		t.Fatalf("expected board b2 groups to be empty after pruning, got %v", pruned.Boards[1].GroupIDs)
	}

	// Removing the now-empty board b2 lets ValidateAndNormalize succeed cleanly without deadlock.
	pruned.Boards = pruned.Boards[:1]
	if _, err := ValidateAndNormalize(pruned, eligible); err != nil {
		t.Fatalf("expected pruned config to validate after removing empty board, got %v", err)
	}
}
