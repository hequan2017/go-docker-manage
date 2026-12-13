package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"gorm.io/gorm"
)

// pagedEnvelope 分页响应的通用解码结构。
type pagedEnvelope[T any] struct {
	Items    []T   `json:"items"`
	Total    int64 `json:"total"`
	Page     int64 `json:"page"`
	PageSize int   `json:"pageSize"`
}

// callList 直接调用列表 handler（跳过 JWT 中间件），返回 HTTP 状态与统一响应体。
func callList(t *testing.T, h http.HandlerFunc, target string) (int, testEnvelope) {
	t.Helper()
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, target, nil))
	var env testEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("GET %s 返回非 JSON: %v (%s)", target, err, rec.Body.String())
	}
	return rec.Code, env
}

// decodePage 解码分页响应并返回视图、total、page、pageSize。
func decodePage[T any](t *testing.T, target string, env testEnvelope) ([]T, int64, int64, int) {
	t.Helper()
	var page pagedEnvelope[T]
	if err := json.Unmarshal(env.Data, &page); err != nil {
		t.Fatalf("GET %s 的分页响应无法解码: %v (%s)", target, env.Data, err)
	}
	return page.Items, page.Total, page.Page, page.PageSize
}

// decodeArray 解码旧版数组响应。
func decodeArray[T any](t *testing.T, target string, env testEnvelope) []T {
	t.Helper()
	var list []T
	if err := json.Unmarshal(env.Data, &list); err != nil {
		t.Fatalf("GET %s 应为数组响应: %v (%s)", target, err, env.Data)
	}
	return list
}

func seedPaginationFixture(t *testing.T, db *gorm.DB) {
	t.Helper()
	for i := 1; i <= 25; i++ {
		game := store.Game{
			Name:                fmt.Sprintf("game-%02d", i),
			Category:            "moba",
			PricePerMinuteCents: int64(i),
			Status:              store.GameOn,
			Sort:                i * 10,
		}
		if i%2 == 0 {
			game.Category = "fps"
			game.Status = store.GameOff
		}
		if i <= 5 {
			game.Name = fmt.Sprintf("alpha-%02d", i)
		}
		if err := db.Create(&game).Error; err != nil {
			t.Fatalf("seed game %d: %v", i, err)
		}
	}

	for i := 1; i <= 25; i++ {
		status := store.NodeOnline
		if i%2 == 0 {
			status = store.NodeOffline
		}
		node := store.Node{
			Name:      fmt.Sprintf("node-%02d", i),
			Host:      "127.0.0.1",
			AgentPort: 8000 + i,
			Capacity:  8,
			Status:    status,
			GPUCount:  1,
		}
		if err := db.Create(&node).Error; err != nil {
			t.Fatalf("seed node %d: %v", i, err)
		}
	}

	for i := 1; i <= 25; i++ {
		user := store.User{
			Username:     fmt.Sprintf("user-%02d", i),
			PasswordHash: "x",
			Nickname:     fmt.Sprintf("用户 %02d", i),
			Role:         store.RoleUser,
			Status:       store.UserActive,
		}
		if i == 1 {
			user.Username = "alice"
		}
		if err := db.Create(&user).Error; err != nil {
			t.Fatalf("seed user %d: %v", i, err)
		}
	}

	for i := 1; i <= 25; i++ {
		status := store.SessionRunning
		if i%2 == 0 {
			status = store.SessionClosed
		}
		sess := store.Session{
			SessionNo: fmt.Sprintf("S%04d", i),
			UserID:    int64(i%3 + 1),
			GameID:    int64(i%5 + 1),
			GameName:  fmt.Sprintf("game-%02d", i),
			NodeID:    int64(i%3 + 1),
			NodeName:  fmt.Sprintf("node-%02d", i),
			VMName:    fmt.Sprintf("vm-%02d", i),
			Status:    status,
		}
		if err := db.Create(&sess).Error; err != nil {
			t.Fatalf("seed session %d: %v", i, err)
		}
	}

	for i := 1; i <= 25; i++ {
		remark := fmt.Sprintf("consume-%02d", i)
		if i <= 4 {
			remark = "kw-target"
		}
		tx := store.WalletTransaction{
			UserID:            int64(i%3 + 1),
			Type:              store.TxConsume,
			AmountCents:       -6,
			BalanceAfterCents: 1000,
			SessionID:         int64(i),
			SessionNo:         fmt.Sprintf("S%04d", i),
			Remark:            remark,
		}
		if err := db.Create(&tx).Error; err != nil {
			t.Fatalf("seed wallet transaction %d: %v", i, err)
		}
	}
	for i := 1; i <= 3; i++ {
		tx := store.WalletTransaction{
			UserID:            int64(i),
			Type:              store.TxRecharge,
			AmountCents:       1000,
			BalanceAfterCents: 1000,
			Remark:            "recharge",
		}
		if err := db.Create(&tx).Error; err != nil {
			t.Fatalf("seed recharge %d: %v", i, err)
		}
	}

	for i := 1; i <= 25; i++ {
		kind := store.ImageSystem
		if i%2 == 0 {
			kind = store.ImageGame
		}
		img := store.Image{
			Name:    fmt.Sprintf("image-%02d", i),
			Kind:    kind,
			Version: "2026.12.1",
			Status:  store.ImageReady,
			SizeGb:  40,
		}
		if err := db.Create(&img).Error; err != nil {
			t.Fatalf("seed image %d: %v", i, err)
		}
	}

	for i := 1; i <= 25; i++ {
		status := store.DeployPending
		if i%2 == 0 {
			status = store.DeployFailed
		}
		task := store.DeployTask{
			NodeID:    int64(i%3 + 1),
			NodeName:  fmt.Sprintf("node-%02d", i%3+1),
			ImageID:   int64(i%5 + 1),
			ImageName: fmt.Sprintf("image-%02d", i%5+1),
			Action:    store.DeployActionReset,
			Status:    status,
		}
		if err := db.Create(&task).Error; err != nil {
			t.Fatalf("seed deploy task %d: %v", i, err)
		}
	}
}

// TestParsePagination 校验 page/pageSize 的默认值、边界与非法值。
func TestParsePagination(t *testing.T) {
	cases := []struct {
		target   string
		paged    bool
		page     int64
		pageSize int
		bad      bool
	}{
		{"/api/admin/games", false, 0, 0, false},
		{"/api/admin/games?page=1", true, 1, 20, false},
		{"/api/admin/games?page=2&pageSize=50", true, 2, 50, false},
		{"/api/admin/games?page=3&pageSize=100", true, 3, 100, false},
		{"/api/admin/games?page=0", false, 0, 0, true},
		{"/api/admin/games?page=-1", false, 0, 0, true},
		{"/api/admin/games?page=abc", false, 0, 0, true},
		{"/api/admin/games?page=", false, 0, 0, true},
		{"/api/admin/games?page=1&pageSize=0", false, 0, 0, true},
		{"/api/admin/games?page=1&pageSize=101", false, 0, 0, true},
		{"/api/admin/games?page=1&pageSize=abc", false, 0, 0, true},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.target, nil)
		pg, err := parsePagination(req)
		if tc.bad {
			if err == nil {
				t.Fatalf("%s 应返回参数错误", tc.target)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s 解析失败: %v", tc.target, err)
		}
		if pg.Paged != tc.paged || pg.Page != tc.page || pg.PageSize != tc.pageSize {
			t.Fatalf("%s 解析为 %+v，期望 paged=%v page=%d pageSize=%d", tc.target, pg, tc.paged, tc.page, tc.pageSize)
		}
	}
}

// TestAdminListPagination 校验七个管理端列表的分页形状、总数、过滤组合与旧响应兼容。
func TestAdminListPagination(t *testing.T) {
	s, db := newNodeTokenTestServer(t)
	seedPaginationFixture(t, db)

	t.Run("games", func(t *testing.T) {
		code, env := callList(t, s.handleAdminListGames, "/api/admin/games?page=1&pageSize=10")
		if code != http.StatusOK || env.Code != CodeOK {
			t.Fatalf("分页失败: http=%d code=%d msg=%s", code, env.Code, env.Msg)
		}
		items, total, page, size := decodePage[gameView](t, "games", env)
		if total != 25 || page != 1 || size != 10 || len(items) != 10 {
			t.Fatalf("total=%d page=%d size=%d len=%d", total, page, size, len(items))
		}
		if items[0].ID != 25 || items[9].ID != 16 {
			t.Fatalf("游戏应按 sort DESC,id ASC 稳定排序，实际首尾 %d/%d", items[0].ID, items[9].ID)
		}

		_, env = callList(t, s.handleAdminListGames, "/api/admin/games?page=3&pageSize=10")
		items, total, page, size = decodePage[gameView](t, "games-page3", env)
		if total != 25 || page != 3 || size != 10 || len(items) != 5 || items[0].ID != 5 {
			t.Fatalf("尾页错误: total=%d page=%d size=%d len=%d first=%d", total, page, size, len(items), items[0].ID)
		}

		_, env = callList(t, s.handleAdminListGames, "/api/admin/games?page=1")
		items, total, _, size = decodePage[gameView](t, "games-default", env)
		if total != 25 || size != 20 || len(items) != 20 {
			t.Fatalf("默认 pageSize 应为 20: total=%d size=%d len=%d", total, size, len(items))
		}

		_, env = callList(t, s.handleAdminListGames, "/api/admin/games?keyword=alpha&category=moba&page=1&pageSize=2")
		items, total, _, _ = decodePage[gameView](t, "games-filter", env)
		if total != 3 || len(items) != 2 {
			t.Fatalf("过滤+分页应生效: total=%d len=%d", total, len(items))
		}

		_, env = callList(t, s.handleAdminListGames, "/api/admin/games")
		if list := decodeArray[gameView](t, "games-legacy", env); len(list) != 25 {
			t.Fatalf("不带 page 应保持旧数组响应，实际 %d 条", len(list))
		}
		_, env = callList(t, s.handleAdminListGames, "/api/admin/games?pageSize=5")
		if list := decodeArray[gameView](t, "games-pagesize-only", env); len(list) != 25 {
			t.Fatalf("只传 pageSize 应保持旧数组响应，实际 %d 条", len(list))
		}
	})

	t.Run("nodes", func(t *testing.T) {
		_, env := callList(t, s.handleAdminListNodes, "/api/admin/nodes?page=2&pageSize=10")
		items, total, page, size := decodePage[nodeView](t, "nodes", env)
		if total != 25 || page != 2 || size != 10 || len(items) != 10 || items[0].ID != 11 || items[9].ID != 20 {
			t.Fatalf("节点分页错误: total=%d page=%d size=%d len=%d", total, page, size, len(items))
		}
		_, env = callList(t, s.handleAdminListNodes, "/api/admin/nodes?status=online&page=1&pageSize=20")
		items, total, _, _ = decodePage[nodeView](t, "nodes-status", env)
		if total != 13 || len(items) != 13 {
			t.Fatalf("status 过滤应生效: total=%d len=%d", total, len(items))
		}
		_, env = callList(t, s.handleAdminListNodes, "/api/admin/nodes?keyword=node-0&page=1&pageSize=100")
		_, total, _, _ = decodePage[nodeView](t, "nodes-keyword", env)
		if total != 9 {
			t.Fatalf("keyword 过滤应生效: total=%d", total)
		}
	})

	t.Run("sessions", func(t *testing.T) {
		_, env := callList(t, s.handleAdminListSessions, "/api/admin/sessions?page=1&pageSize=5")
		items, total, page, size := decodePage[sessionView](t, "sessions", env)
		if total != 25 || page != 1 || size != 5 || len(items) != 5 || items[0].ID != 25 {
			t.Fatalf("会话分页错误: total=%d page=%d size=%d len=%d", total, page, size, len(items))
		}
		_, env = callList(t, s.handleAdminListSessions, "/api/admin/sessions?status=running&keyword=alice&page=1&pageSize=2")
		items, total, _, _ = decodePage[sessionView](t, "sessions-filter", env)
		if total != 4 || len(items) != 2 {
			t.Fatalf("status+keyword 组合过滤应生效: total=%d len=%d", total, len(items))
		}
		_, env = callList(t, s.handleAdminListSessions, "/api/admin/sessions?limit=5")
		if list := decodeArray[sessionView](t, "sessions-legacy", env); len(list) != 5 {
			t.Fatalf("旧 limit 行为应保留，实际 %d 条", len(list))
		}
	})

	t.Run("users", func(t *testing.T) {
		_, env := callList(t, s.handleAdminListUsers, "/api/admin/users?page=2&pageSize=10")
		items, total, page, size := decodePage[adminUserView](t, "users", env)
		if total != 25 || page != 2 || size != 10 || len(items) != 10 || items[0].ID != 11 {
			t.Fatalf("用户分页错误: total=%d page=%d size=%d len=%d", total, page, size, len(items))
		}
		_, env = callList(t, s.handleAdminListUsers, "/api/admin/users?keyword=user-0&page=1&pageSize=20")
		items, total, _, _ = decodePage[adminUserView](t, "users-keyword", env)
		// user-01 已改名为 alice，因此 user-0 命中 user-02..user-09 共 8 个。
		if total != 8 || len(items) != 8 {
			t.Fatalf("keyword 过滤应生效: total=%d len=%d", total, len(items))
		}
	})

	t.Run("orders", func(t *testing.T) {
		_, env := callList(t, s.handleAdminOrders, "/api/admin/orders?page=1&pageSize=10")
		items, total, page, size := decodePage[orderRow](t, "orders", env)
		if total != 25 || page != 1 || size != 10 || len(items) != 10 || items[0].ID != 25 {
			t.Fatalf("流水分页错误: total=%d page=%d size=%d len=%d first=%d", total, page, size, len(items), items[0].ID)
		}
		_, env = callList(t, s.handleAdminOrders, "/api/admin/orders?keyword=kw-target&page=1&pageSize=2")
		items, total, _, _ = decodePage[orderRow](t, "orders-keyword", env)
		if total != 4 || len(items) != 2 {
			t.Fatalf("keyword 过滤应生效: total=%d len=%d", total, len(items))
		}
		_, env = callList(t, s.handleAdminOrders, "/api/admin/orders?limit=3")
		if list := decodeArray[orderRow](t, "orders-legacy", env); len(list) != 3 {
			t.Fatalf("旧 limit 行为应保留，实际 %d 条", len(list))
		}
	})

	t.Run("images", func(t *testing.T) {
		_, env := callList(t, s.handleAdminListImages, "/api/admin/images?page=3&pageSize=10")
		items, total, page, size := decodePage[imageView](t, "images", env)
		if total != 25 || page != 3 || size != 10 || len(items) != 5 || items[0].ID != 21 {
			t.Fatalf("镜像分页错误: total=%d page=%d size=%d len=%d", total, page, size, len(items))
		}
		_, env = callList(t, s.handleAdminListImages, "/api/admin/images?kind=game&page=1&pageSize=100")
		_, total, _, _ = decodePage[imageView](t, "images-kind", env)
		if total != 12 {
			t.Fatalf("kind 过滤应生效: total=%d", total)
		}
	})

	t.Run("deploy-tasks", func(t *testing.T) {
		_, env := callList(t, s.handleAdminListDeployTasks, "/api/admin/deploy-tasks?page=1&pageSize=10")
		items, total, page, size := decodePage[deployTaskView](t, "deploy-tasks", env)
		if total != 25 || page != 1 || size != 10 || len(items) != 10 || items[0].ID != 25 {
			t.Fatalf("部署任务分页错误: total=%d page=%d size=%d len=%d", total, page, size, len(items))
		}
		_, env = callList(t, s.handleAdminListDeployTasks, "/api/admin/deploy-tasks?nodeId=1&status=failed&page=1&pageSize=10")
		items, total, _, _ = decodePage[deployTaskView](t, "deploy-filter", env)
		if total != 4 || len(items) != 4 {
			t.Fatalf("nodeId+status 组合过滤应生效: total=%d len=%d", total, len(items))
		}
	})

	t.Run("invalid-pagination", func(t *testing.T) {
		endpoints := []struct {
			name string
			h    http.HandlerFunc
		}{
			{"games", s.handleAdminListGames},
			{"nodes", s.handleAdminListNodes},
			{"sessions", s.handleAdminListSessions},
			{"users", s.handleAdminListUsers},
			{"orders", s.handleAdminOrders},
			{"images", s.handleAdminListImages},
			{"deploy-tasks", s.handleAdminListDeployTasks},
		}
		for _, ep := range endpoints {
			for _, query := range []string{"?page=0", "?page=x", "?page=1&pageSize=0", "?page=1&pageSize=101"} {
				code, env := callList(t, ep.h, "/api/admin/"+ep.name+query)
				if code != http.StatusBadRequest || env.Code != CodeBadRequest {
					t.Fatalf("%s%s 应返回 400/40000，实际 http=%d code=%d", ep.name, query, code, env.Code)
				}
			}
		}
	})
}
