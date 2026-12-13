package api

import (
	"math"
	"net/http"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// 管理端列表分页约定：
//   - 不传 page：保持旧响应形状（数组或原有 {total,...}），老客户端不受影响；
//   - 传 page：返回 {items,total,page,pageSize}，page 从 1 开始；
//   - pageSize 默认 20、上限 100，page/pageSize 非法时统一 400。
const (
	defaultPageSize = 20
	maxPageSize     = 100
)

// pagination 管理端列表的可选分页参数。
type pagination struct {
	Paged    bool
	Page     int64
	PageSize int
}

// pagedData 分页响应体；items 由各接口传入对应视图切片，字段名与前端约定一致。
type pagedData struct {
	Items    any   `json:"items"`
	Total    int64 `json:"total"`
	Page     int64 `json:"page"`
	PageSize int   `json:"pageSize"`
}

// parsePagination 解析 page/pageSize。
// page 缺省表示不分页（此时忽略 pageSize，保持旧数组响应）；
// page 必须 >=1，pageSize 默认 20、范围 1-100，非法值返回 400。
func parsePagination(r *http.Request) (pagination, error) {
	query := r.URL.Query()
	rawPages, ok := query["page"]
	if !ok {
		return pagination{}, nil
	}
	rawPage := ""
	if len(rawPages) > 0 {
		rawPage = strings.TrimSpace(rawPages[0])
	}
	page, err := strconv.ParseInt(rawPage, 10, 64)
	if err != nil || page < 1 {
		return pagination{}, errBadRequest("page 必须是大于等于 1 的整数: %q", rawPage)
	}
	size := defaultPageSize
	if rawSizes, has := query["pageSize"]; has {
		rawSize := ""
		if len(rawSizes) > 0 {
			rawSize = strings.TrimSpace(rawSizes[0])
		}
		parsed, err := strconv.Atoi(rawSize)
		if err != nil || parsed < 1 || parsed > maxPageSize {
			return pagination{}, errBadRequest("pageSize 必须是 1-%d 的整数: %q", maxPageSize, rawSize)
		}
		size = parsed
	}
	// 防止 (page-1)*pageSize 溢出 int64：SQLite 也不需要这么深的偏移。
	if page > 1 && page-1 > math.MaxInt64/int64(size) {
		return pagination{}, errBadRequest("page 过大: %d", page)
	}
	return pagination{Paged: true, Page: page, PageSize: size}, nil
}

// Offset 返回分页偏移量；未分页或第一页为 0。
func (p pagination) Offset() int64 {
	if !p.Paged || p.Page <= 1 {
		return 0
	}
	return (p.Page - 1) * int64(p.PageSize)
}

// writePaged 输出分页响应。
func writePaged(w http.ResponseWriter, items any, total int64, pg pagination) {
	writeOK(w, pagedData{Items: items, Total: total, Page: pg.Page, PageSize: pg.PageSize})
}

// pageQuery 按 pg 执行列表查询并返回原始模型与总数。
// 未分页时沿用 legacyLimit（<=0 表示不限制）保持旧行为；分页时忽略 legacyLimit。
// Count 在 GORM 的克隆会话上执行，不会污染后续 Find 的 SELECT/ORDER BY。
func pageQuery[T any](q *gorm.DB, order string, pg pagination, legacyLimit int) ([]T, int64, error) {
	list := make([]T, 0)
	if !pg.Paged {
		query := q.Order(order)
		if legacyLimit > 0 {
			query = query.Limit(legacyLimit)
		}
		if err := query.Find(&list).Error; err != nil {
			return nil, 0, err
		}
		return list, 0, nil
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := q.Order(order).Offset(int(pg.Offset())).Limit(pg.PageSize).Find(&list).Error; err != nil {
		return nil, 0, err
	}
	return list, total, nil
}
