package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"gorm.io/gorm"
)

// imageView 镜像对外视图，字段与 docs/pc-farm-api.md 严格一致。
type imageView struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Version   string    `json:"version"`
	ParentID  int64     `json:"parentId"`
	Path      string    `json:"path"`
	SizeGb    int       `json:"sizeGb"`
	Status    string    `json:"status"`
	Notes     string    `json:"notes"`
	CreatedAt time.Time `json:"createdAt"`
}

// imageViewOf 把数据库模型转换为对外视图。
func imageViewOf(img *store.Image) imageView {
	return imageView{
		ID:        img.ID,
		Name:      img.Name,
		Kind:      img.Kind,
		Version:   img.Version,
		ParentID:  img.ParentID,
		Path:      img.Path,
		SizeGb:    img.SizeGb,
		Status:    img.Status,
		Notes:     img.Notes,
		CreatedAt: img.CreatedAt,
	}
}

// imageViews 批量转换。
func imageViews(list []store.Image) []imageView {
	views := make([]imageView, 0, len(list))
	for i := range list {
		views = append(views, imageViewOf(&list[i]))
	}
	return views
}

// imagePayload 镜像创建/更新请求；指针字段用于区分“未传”与“传空”。
type imagePayload struct {
	Name     *string `json:"name"`
	Kind     *string `json:"kind"`
	Version  *string `json:"version"`
	ParentID *int64  `json:"parentId"`
	Path     *string `json:"path"`
	SizeGb   *int    `json:"sizeGb"`
	Status   *string `json:"status"`
	Notes    *string `json:"notes"`
}

// validImageKind 校验镜像类型。
func validImageKind(kind string) bool {
	return kind == store.ImageSystem || kind == store.ImageGame
}

// validImageStatus 校验镜像状态。
func validImageStatus(status string) bool {
	return status == store.ImageBuilding || status == store.ImageReady || status == store.ImageDeprecated
}

// validImageSize 校验镜像占用空间（GB），只允许非负且不超过 100 万 GB。
func validImageSize(sizeGb int) error {
	if sizeGb < 0 || sizeGb > 1000000 {
		return errBadRequest("sizeGb 需在 0-1000000 之间")
	}
	return nil
}

// checkImageParent 校验父镜像：只有 game 层可以指定 parentId，且父镜像必须是存在的 system 镜像。
// selfID 用于更新场景，禁止把父镜像指向自己。
func (s *Server) checkImageParent(kind string, parentID, selfID int64) error {
	if parentID <= 0 {
		return nil
	}
	if kind != store.ImageGame {
		return errBadRequest("只有 game 镜像可以指定 parentId")
	}
	if selfID > 0 && parentID == selfID {
		return errBadRequest("父镜像不能是自身")
	}
	var parent store.Image
	if err := s.db.First(&parent, parentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errNotFound("父镜像不存在: %d", parentID)
		}
		return err
	}
	if parent.Kind != store.ImageSystem {
		return errBadRequest("父镜像必须是 system 镜像")
	}
	return nil
}

// loadImage 按 id 加载镜像，不存在时返回 404 业务错误。
func (s *Server) loadImage(id int64) (*store.Image, error) {
	var img store.Image
	if err := s.db.First(&img, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errNotFound("镜像不存在")
		}
		return nil, err
	}
	return &img, nil
}

// handleAdminListImages 镜像列表，支持 kind / status 过滤与可选 page/pageSize。
func (s *Server) handleAdminListImages(w http.ResponseWriter, r *http.Request) {
	pg, err := parsePagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	q := s.db.Model(&store.Image{})
	if kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind"))); kind != "" {
		if !validImageKind(kind) {
			writeErr(w, CodeBadRequest, "非法的镜像类型: "+kind)
			return
		}
		q = q.Where("kind = ?", kind)
	}
	if status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status"))); status != "" {
		if !validImageStatus(status) {
			writeErr(w, CodeBadRequest, "非法的镜像状态: "+status)
			return
		}
		q = q.Where("status = ?", status)
	}
	list, total, err := pageQuery[store.Image](q, "id ASC", pg, 0)
	if err != nil {
		respondError(w, err)
		return
	}
	views := imageViews(list)
	if !pg.Paged {
		writeOK(w, views)
		return
	}
	writePaged(w, views, total, pg)
}

// handleAdminCreateImage 新建镜像；新登记默认 building，制作完成后再置 ready。
func (s *Server) handleAdminCreateImage(w http.ResponseWriter, r *http.Request) {
	var p imagePayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}
	name := ""
	if p.Name != nil {
		name = strings.TrimSpace(*p.Name)
	}
	if name == "" {
		writeErr(w, CodeBadRequest, "镜像名称不能为空")
		return
	}
	kind := ""
	if p.Kind != nil {
		kind = strings.ToLower(strings.TrimSpace(*p.Kind))
	}
	if !validImageKind(kind) {
		writeErr(w, CodeBadRequest, "kind 只能是 system 或 game")
		return
	}
	status := store.ImageBuilding
	if p.Status != nil {
		status = strings.ToLower(strings.TrimSpace(*p.Status))
		if !validImageStatus(status) {
			writeErr(w, CodeBadRequest, "status 只能是 building / ready / deprecated")
			return
		}
	}
	sizeGb := 0
	if p.SizeGb != nil {
		sizeGb = *p.SizeGb
	}
	if err := validImageSize(sizeGb); err != nil {
		respondError(w, err)
		return
	}
	parentID := int64(0)
	if p.ParentID != nil {
		parentID = *p.ParentID
	}
	if kind == store.ImageGame && parentID <= 0 {
		writeErr(w, CodeBadRequest, "game 镜像必须指定 system 父镜像（parentId）")
		return
	}
	if err := s.checkImageParent(kind, parentID, 0); err != nil {
		respondError(w, err)
		return
	}

	var dup int64
	if err := s.db.Model(&store.Image{}).Where("name = ?", name).Count(&dup).Error; err != nil {
		respondError(w, err)
		return
	}
	if dup > 0 {
		writeErr(w, CodeConflict, "同名镜像已存在")
		return
	}

	img := store.Image{Name: name, Kind: kind, ParentID: parentID, SizeGb: sizeGb, Status: status}
	if p.Version != nil {
		img.Version = strings.TrimSpace(*p.Version)
	}
	if p.Path != nil {
		img.Path = strings.TrimSpace(*p.Path)
	}
	if p.Notes != nil {
		img.Notes = strings.TrimSpace(*p.Notes)
	}
	if err := s.db.Create(&img).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, CodeConflict, "同名镜像已存在")
			return
		}
		respondError(w, err)
		return
	}
	writeOK(w, imageViewOf(&img))
}

// handleAdminUpdateImage 更新镜像，未传字段保持不变。
func (s *Server) handleAdminUpdateImage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	img, err := s.loadImage(id)
	if err != nil {
		respondError(w, err)
		return
	}
	var p imagePayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}

	// 先在副本上合并，全部校验通过后再落库，避免校验失败留下半更新状态。
	updated := *img
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if name == "" {
			writeErr(w, CodeBadRequest, "镜像名称不能为空")
			return
		}
		if name != updated.Name {
			var dup int64
			if err := s.db.Model(&store.Image{}).Where("name = ? AND id <> ?", name, updated.ID).Count(&dup).Error; err != nil {
				respondError(w, err)
				return
			}
			if dup > 0 {
				writeErr(w, CodeConflict, "同名镜像已存在")
				return
			}
		}
		updated.Name = name
	}
	if p.Kind != nil {
		kind := strings.ToLower(strings.TrimSpace(*p.Kind))
		if !validImageKind(kind) {
			writeErr(w, CodeBadRequest, "kind 只能是 system 或 game")
			return
		}
		updated.Kind = kind
	}
	if p.Version != nil {
		updated.Version = strings.TrimSpace(*p.Version)
	}
	if p.ParentID != nil {
		updated.ParentID = *p.ParentID
	}
	if p.Path != nil {
		updated.Path = strings.TrimSpace(*p.Path)
	}
	if p.SizeGb != nil {
		updated.SizeGb = *p.SizeGb
	}
	if p.Status != nil {
		status := strings.ToLower(strings.TrimSpace(*p.Status))
		if !validImageStatus(status) {
			writeErr(w, CodeBadRequest, "status 只能是 building / ready / deprecated")
			return
		}
		updated.Status = status
	}
	if p.Notes != nil {
		updated.Notes = strings.TrimSpace(*p.Notes)
	}
	if err := validImageSize(updated.SizeGb); err != nil {
		respondError(w, err)
		return
	}
	// 只有显式改 kind/parentId 时才强制 game 必须挂父盘，避免历史无父盘镜像无法编辑备注。
	if (p.Kind != nil || p.ParentID != nil) && updated.Kind == store.ImageGame && updated.ParentID <= 0 {
		writeErr(w, CodeBadRequest, "game 镜像必须指定 system 父镜像（parentId）")
		return
	}
	if err := s.checkImageParent(updated.Kind, updated.ParentID, updated.ID); err != nil {
		respondError(w, err)
		return
	}

	if err := s.db.Save(&updated).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, CodeConflict, "同名镜像已存在")
			return
		}
		respondError(w, err)
		return
	}
	writeOK(w, imageViewOf(&updated))
}

// handleAdminDeleteImage 删除镜像；被 game 层引用或仍有未完成部署任务时返回 409。
func (s *Server) handleAdminDeleteImage(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	// 存在性、子镜像、未完成任务三项检查与删除放在同一事务：避免检查通过后并发
	// 创建子镜像/部署任务，删掉仍被引用的镜像。
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var img store.Image
		if err := tx.First(&img, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound("镜像不存在")
			}
			return err
		}
		var children int64
		if err := tx.Model(&store.Image{}).Where("parent_id = ?", id).Count(&children).Error; err != nil {
			return err
		}
		if children > 0 {
			return errConflict("仍有 %d 个 game 镜像引用该镜像，无法删除", children)
		}
		var unfinished int64
		if err := tx.Model(&store.DeployTask{}).
			Where("image_id = ? AND status IN ?", id, []string{store.DeployPending, store.DeployRunning}).
			Count(&unfinished).Error; err != nil {
			return err
		}
		if unfinished > 0 {
			return errConflict("该镜像仍有 %d 个未完成的部署任务，无法删除", unfinished)
		}
		return tx.Delete(&store.Image{}, id).Error
	})
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, map[string]any{"id": id, "deleted": true})
}

// handleAdminSetImageStatus 只更新镜像状态（building → ready → deprecated）。
func (s *Server) handleAdminSetImageStatus(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	img, err := s.loadImage(id)
	if err != nil {
		respondError(w, err)
		return
	}
	var p struct {
		Status *string `json:"status"`
	}
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}
	status := ""
	if p.Status != nil {
		status = strings.ToLower(strings.TrimSpace(*p.Status))
	}
	if !validImageStatus(status) {
		writeErr(w, CodeBadRequest, "status 只能是 building / ready / deprecated")
		return
	}
	if err := s.db.Model(&store.Image{}).Where("id = ?", img.ID).Update("status", status).Error; err != nil {
		respondError(w, err)
		return
	}
	img.Status = status
	writeOK(w, imageViewOf(img))
}
