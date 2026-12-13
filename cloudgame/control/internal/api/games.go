package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"gorm.io/gorm"
)

// gameView 游戏对外视图；cover 允许为空，客户端用渐变色 + 首字兜底。
type gameView struct {
	ID                  int64    `json:"id"`
	Name                string   `json:"name"`
	Category            string   `json:"category"`
	Cover               string   `json:"cover"`
	Description         string   `json:"description"`
	Publisher           string   `json:"publisher"`
	Platform            string   `json:"platform"`
	PricePerMinuteCents int64    `json:"pricePerMinuteCents"`
	Status              string   `json:"status"`
	Sort                int      `json:"sort"`
	Tags                []string `json:"tags"`
}

// gameViewOf 把数据库模型转换为对外视图。
func gameViewOf(g *store.Game) gameView {
	return gameView{
		ID:                  g.ID,
		Name:                g.Name,
		Category:            g.Category,
		Cover:               g.Cover,
		Description:         g.Description,
		Publisher:           g.Publisher,
		Platform:            g.Platform,
		PricePerMinuteCents: g.PricePerMinuteCents,
		Status:              g.Status,
		Sort:                g.Sort,
		Tags:                store.ParseTags(g.Tags),
	}
}

// gameViews 批量转换。
func gameViews(list []store.Game) []gameView {
	views := make([]gameView, 0, len(list))
	for i := range list {
		views = append(views, gameViewOf(&list[i]))
	}
	return views
}

// handleListGames 只返回上架游戏，支持 category 精确过滤与 keyword 模糊搜索。
func (s *Server) handleListGames(w http.ResponseWriter, r *http.Request) {
	q := s.db.Model(&store.Game{}).Where("status = ?", store.GameOn)
	if category := strings.TrimSpace(r.URL.Query().Get("category")); category != "" {
		q = q.Where("category = ?", category)
	}
	if keyword := strings.TrimSpace(r.URL.Query().Get("keyword")); keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where("name LIKE ? OR publisher LIKE ? OR tags LIKE ? OR description LIKE ?", like, like, like, like)
	}
	var list []store.Game
	if err := q.Order("sort DESC, id ASC").Find(&list).Error; err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, gameViews(list))
}

// handleGetGame 返回上架游戏详情；下架游戏对外按不存在处理。
func (s *Server) handleGetGame(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	var game store.Game
	if err := s.db.First(&game, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeErr(w, CodeNotFound, "游戏不存在")
			return
		}
		respondError(w, err)
		return
	}
	if game.Status != store.GameOn {
		writeErr(w, CodeNotFound, "游戏不存在或已下架")
		return
	}
	writeOK(w, gameViewOf(&game))
}
