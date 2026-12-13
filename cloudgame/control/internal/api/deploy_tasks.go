package api

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"gorm.io/gorm"
)

// deployTaskView 部署任务对外视图，字段与 docs/pc-farm-api.md 严格一致。
type deployTaskView struct {
	ID         int64      `json:"id"`
	NodeID     int64      `json:"nodeId"`
	NodeName   string     `json:"nodeName"`
	ImageID    int64      `json:"imageId"`
	ImageName  string     `json:"imageName"`
	Action     string     `json:"action"`
	Status     string     `json:"status"`
	Progress   int        `json:"progress"`
	Message    string     `json:"message"`
	CreatedAt  time.Time  `json:"createdAt"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
}

// deployTaskViewOf 把数据库模型转换为对外视图。
func deployTaskViewOf(t *store.DeployTask) deployTaskView {
	return deployTaskView{
		ID:         t.ID,
		NodeID:     t.NodeID,
		NodeName:   t.NodeName,
		ImageID:    t.ImageID,
		ImageName:  t.ImageName,
		Action:     t.Action,
		Status:     t.Status,
		Progress:   t.Progress,
		Message:    t.Message,
		CreatedAt:  t.CreatedAt,
		StartedAt:  t.StartedAt,
		FinishedAt: t.FinishedAt,
	}
}

// deployTaskViews 批量转换。
func deployTaskViews(list []store.DeployTask) []deployTaskView {
	views := make([]deployTaskView, 0, len(list))
	for i := range list {
		views = append(views, deployTaskViewOf(&list[i]))
	}
	return views
}

// validDeployAction 校验部署动作。
func validDeployAction(action string) bool {
	switch action {
	case store.DeployActionReinstall, store.DeployActionUpdate, store.DeployActionReset:
		return true
	default:
		return false
	}
}

// validDeployStatus 校验部署任务状态。
func validDeployStatus(status string) bool {
	switch status {
	case store.DeployPending, store.DeployRunning, store.DeploySuccess, store.DeployFailed:
		return true
	default:
		return false
	}
}

// validateDeployTarget 校验部署任务的目标是否可执行（P1-7）：
//   - 节点必须 online，offline/degraded 节点领不到任务，下发只会以 failed 收场；
//   - 镜像必须 ready，building/deprecated 镜像不允许下发；
//   - action 与镜像类型匹配：reinstall 换 system 母盘、update 升级 game 层、reset 对任意 ready 镜像可用。
//
// 校验失败统一返回 409，让管理端明确知道是状态冲突而不是参数错误。
func validateDeployTarget(node *store.Node, img *store.Image, action string) error {
	if node.Status != store.NodeOnline {
		return errConflict("节点 %s 当前状态为 %s，只有 online 节点可以下发部署任务", node.Name, node.Status)
	}
	if img.Status != store.ImageReady {
		return errConflict("镜像 %s 当前状态为 %s，只有 ready 镜像可以下发部署任务", img.Name, img.Status)
	}
	switch action {
	case store.DeployActionReinstall:
		if img.Kind != store.ImageSystem {
			return errConflict("reinstall 只能用于 system 系统母盘，镜像 %s 的类型为 %s", img.Name, img.Kind)
		}
	case store.DeployActionUpdate:
		if img.Kind != store.ImageGame {
			return errConflict("update 只能用于 game 游戏层镜像，镜像 %s 的类型为 %s", img.Name, img.Kind)
		}
	case store.DeployActionReset:
		// reset 对任意 ready 镜像都可用。
	}
	return nil
}

// deployTaskPayload 管理端创建部署任务请求。
type deployTaskPayload struct {
	NodeID  *int64  `json:"nodeId"`
	ImageID *int64  `json:"imageId"`
	Action  *string `json:"action"`
}

// loadDeployTask 按 id 加载部署任务，不存在时返回 404 业务错误。
func (s *Server) loadDeployTask(id int64) (*store.DeployTask, error) {
	var task store.DeployTask
	if err := s.db.First(&task, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errNotFound("部署任务不存在")
		}
		return nil, err
	}
	return &task, nil
}

// handleAdminListDeployTasks 部署任务列表，支持 status / nodeId 过滤。
// 带 page 时返回 {items,total,page,pageSize}；不带 page 时沿用 limit（默认 50，上限 200）的旧数组响应。
func (s *Server) handleAdminListDeployTasks(w http.ResponseWriter, r *http.Request) {
	pg, err := parsePagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	q := s.db.Model(&store.DeployTask{})
	if status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status"))); status != "" {
		if !validDeployStatus(status) {
			writeErr(w, CodeBadRequest, "非法的部署任务状态: "+status)
			return
		}
		q = q.Where("status = ?", status)
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("nodeId")); raw != "" {
		nodeID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || nodeID <= 0 {
			writeErr(w, CodeBadRequest, "nodeId 必须是正整数: "+raw)
			return
		}
		q = q.Where("node_id = ?", nodeID)
	}
	limit := queryInt(r, "limit", 50, 200)
	list, total, err := pageQuery[store.DeployTask](q, "id DESC", pg, limit)
	if err != nil {
		respondError(w, err)
		return
	}
	views := deployTaskViews(list)
	if !pg.Paged {
		writeOK(w, views)
		return
	}
	writePaged(w, views, total, pg)
}

// handleAdminCreateDeployTask 创建 pending 部署任务；同一节点只允许 1 个未完成任务。
func (s *Server) handleAdminCreateDeployTask(w http.ResponseWriter, r *http.Request) {
	var p deployTaskPayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}
	if p.NodeID == nil || *p.NodeID <= 0 {
		writeErr(w, CodeBadRequest, "nodeId 必须是正整数")
		return
	}
	if p.ImageID == nil || *p.ImageID <= 0 {
		writeErr(w, CodeBadRequest, "imageId 必须是正整数")
		return
	}
	action := store.DeployActionReinstall
	if p.Action != nil {
		action = strings.ToLower(strings.TrimSpace(*p.Action))
	}
	if !validDeployAction(action) {
		writeErr(w, CodeBadRequest, "action 只能是 reinstall / update / reset")
		return
	}

	var task store.DeployTask
	err := s.db.Transaction(func(tx *gorm.DB) error {
		// 节点/镜像读取、可执行性校验、未完成任务检查与插入都放在同一事务：
		// 避免校验与写入之间节点/镜像被删除，或并发下发出两个未完成任务。
		var node store.Node
		if err := tx.First(&node, *p.NodeID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound("节点不存在")
			}
			return err
		}
		var img store.Image
		if err := tx.First(&img, *p.ImageID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound("镜像不存在")
			}
			return err
		}
		if err := validateDeployTarget(&node, &img, action); err != nil {
			return err
		}
		var unfinished int64
		if err := tx.Model(&store.DeployTask{}).
			Where("node_id = ? AND status IN ?", node.ID, []string{store.DeployPending, store.DeployRunning}).
			Count(&unfinished).Error; err != nil {
			return err
		}
		if unfinished > 0 {
			return errConflict("节点 %s 还有未完成的部署任务，请等待完成后再下发", node.Name)
		}
		task = store.DeployTask{
			NodeID:    node.ID,
			NodeName:  node.Name,
			ImageID:   img.ID,
			ImageName: img.Name,
			Action:    action,
			Status:    store.DeployPending,
			Progress:  0,
			Message:   "等待节点执行",
		}
		return tx.Create(&task).Error
	})
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, deployTaskViewOf(&task))
}

// handleAdminGetDeployTask 部署任务详情。
func (s *Server) handleAdminGetDeployTask(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	task, err := s.loadDeployTask(id)
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, deployTaskViewOf(task))
}

// handleAdminRetryDeployTask 把 failed 任务重置为 pending，进度与时间戳一并清空。
func (s *Server) handleAdminRetryDeployTask(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	task, err := s.loadDeployTask(id)
	if err != nil {
		respondError(w, err)
		return
	}
	if task.Status != store.DeployFailed {
		writeErr(w, CodeConflict, fmt.Sprintf("只有 failed 状态的任务可以重试，当前为 %s", task.Status))
		return
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// 节点/镜像读取与可执行性校验放进事务：避免重试期间节点被删除或镜像被删，
		// 也让“检查未完成任务 + 置 pending”成为原子操作。
		var node store.Node
		if err := tx.First(&node, task.NodeID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound("任务对应的节点不存在，无法重试")
			}
			return err
		}
		var img store.Image
		if err := tx.First(&img, task.ImageID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errConflict("任务对应的镜像已不存在，无法重试")
			}
			return err
		}
		if err := validateDeployTarget(&node, &img, task.Action); err != nil {
			return err
		}
		// 重试同样占用该节点的“未完成任务”名额，先确认节点上没有其他 pending / running 任务。
		var others int64
		if err := tx.Model(&store.DeployTask{}).
			Where("node_id = ? AND id <> ? AND status IN ?", task.NodeID, task.ID, []string{store.DeployPending, store.DeployRunning}).
			Count(&others).Error; err != nil {
			return err
		}
		if others > 0 {
			return errConflict("节点 %s 还有未完成的部署任务，请等待完成后再重试", node.Name)
		}
		res := tx.Model(&store.DeployTask{}).
			Where("id = ? AND status = ?", task.ID, store.DeployFailed).
			Updates(map[string]any{
				"status":      store.DeployPending,
				"progress":    0,
				"message":     "等待节点执行",
				"started_at":  nil,
				"finished_at": nil,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errConflict("任务状态已变化，请刷新后重试")
		}
		return nil
	})
	if err != nil {
		respondError(w, err)
		return
	}
	updated, err := s.loadDeployTask(task.ID)
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, deployTaskViewOf(updated))
}
