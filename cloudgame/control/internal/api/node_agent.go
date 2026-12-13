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

// errTaskClaimRace 表示待领取的任务已被其他 node-agent 抢先置为 running，需要重新挑选下一条。
var errTaskClaimRace = errors.New("部署任务已被其他节点代理领取")

// claimAttempts 领取任务的最大重试次数：并发争抢时重新挑选下一条 pending。
const claimAttempts = 3

// queryPositiveInt64 读取必填的正整数查询参数，缺失或非法返回 400。
func queryPositiveInt64(r *http.Request, key string) (int64, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, errBadRequest("%s 必须是正整数", key)
	}
	return v, nil
}

// handleNodeAgentFetchTask 节点代理轮询：原子领取该节点最早的一条 pending 任务并置 running。
// 没有待执行任务时返回 {"task":null}，节点代理据此空闲轮询。
// 每节点独立令牌命中时忽略 query 的 nodeId，只返回令牌对应节点的任务；
// 仅全局令牌回退模式才使用 query nodeId，且拒绝已配置独立令牌的节点。
func (s *Server) handleNodeAgentFetchTask(w http.ResponseWriter, r *http.Request) {
	node := currentNode(r)
	if node == nil {
		nodeID, err := queryPositiveInt64(r, "nodeId")
		if err != nil {
			respondError(w, err)
			return
		}
		var target store.Node
		if err := s.db.First(&target, nodeID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				writeErr(w, CodeNotFound, "节点不存在")
				return
			}
			respondError(w, err)
			return
		}
		if strings.TrimSpace(target.AgentTokenHash) != "" {
			writeErr(w, CodeForbidden, "该节点已配置独立 agentToken，必须使用节点令牌领取任务")
			return
		}
		warnLegacyNodeToken("节点代理领取任务")
		node = &target
	}
	task, err := s.claimPendingTask(node.ID)
	if err != nil {
		respondError(w, err)
		return
	}
	if task == nil {
		writeOK(w, map[string]any{"task": nil})
		return
	}
	writeOK(w, map[string]any{"task": deployTaskViewOf(task)})
}

// claimPendingTask 在一个事务里“读 pending → 条件 UPDATE 置 running”，保证同一任务只被一个节点代理领走。
// 条件更新影响行数为 0 说明任务刚被其他代理领走，回到循环重新挑选下一条。
func (s *Server) claimPendingTask(nodeID int64) (*store.DeployTask, error) {
	for attempt := 0; attempt < claimAttempts; attempt++ {
		var claimed *store.DeployTask
		err := s.db.Transaction(func(tx *gorm.DB) error {
			var task store.DeployTask
			err := tx.Where("node_id = ? AND status = ?", nodeID, store.DeployPending).
				Order("id ASC").First(&task).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			now := time.Now()
			res := tx.Model(&store.DeployTask{}).
				Where("id = ? AND status = ?", task.ID, store.DeployPending).
				Updates(map[string]any{
					"status":     store.DeployRunning,
					"message":    "节点正在执行",
					"started_at": &now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return errTaskClaimRace
			}
			task.Status = store.DeployRunning
			task.Message = "节点正在执行"
			task.StartedAt = &now
			claimed = &task
			return nil
		})
		if errors.Is(err, errTaskClaimRace) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return claimed, nil
	}
	// 连续争抢失败说明队列很热，这一轮先返回空，节点代理下次轮询再取。
	return nil, nil
}

// nodeAgentResultPayload 节点代理回报终态与进度。
type nodeAgentResultPayload struct {
	Status   *string `json:"status"`
	Progress *int    `json:"progress"`
	Message  *string `json:"message"`
}

// handleNodeAgentTaskResult 节点代理回报任务终态：success / failed，并写入 progress / message / 结束时间。
func (s *Server) handleNodeAgentTaskResult(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	var p nodeAgentResultPayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}
	status := ""
	if p.Status != nil {
		status = strings.ToLower(strings.TrimSpace(*p.Status))
	}
	if status != store.DeploySuccess && status != store.DeployFailed {
		writeErr(w, CodeBadRequest, "status 只能是 success 或 failed")
		return
	}

	task, err := s.loadDeployTask(id)
	if err != nil {
		respondError(w, err)
		return
	}
	if node := currentNode(r); node != nil {
		// 每节点独立令牌：只能回报自己节点的任务，跨节点一律 403。
		if task.NodeID != node.ID {
			writeErr(w, CodeForbidden, "不能回报其他节点的部署任务")
			return
		}
	} else {
		// 全局令牌回退模式：目标节点必须尚未配置独立令牌，避免共享令牌越过每节点隔离。
		var target store.Node
		if err := s.db.First(&target, task.NodeID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				writeErr(w, CodeNotFound, "任务所属节点不存在")
				return
			}
			respondError(w, err)
			return
		}
		if strings.TrimSpace(target.AgentTokenHash) != "" {
			writeErr(w, CodeForbidden, "该节点已配置独立 agentToken，必须使用节点令牌回报任务")
			return
		}
		warnLegacyNodeToken("节点代理回报任务")
	}
	if task.Status != store.DeployRunning {
		writeErr(w, CodeConflict, fmt.Sprintf("任务当前状态为 %s，只有 running 状态可以回报结果", task.Status))
		return
	}

	progress := task.Progress
	if p.Progress != nil {
		progress = *p.Progress
	}
	progress = clampProgress(progress)
	if status == store.DeploySuccess {
		// 成功一定是满进度，避免节点代理传错进度导致后台显示未完成。
		progress = 100
	}
	message := task.Message
	if p.Message != nil {
		message = truncateRunes(strings.TrimSpace(*p.Message), 255)
	}
	// 节点代理通常只回报终态、不带 message；此时不能沿用控制面写的“节点正在执行”，
	// 否则后台会把已经结束的任务显示成仍在执行。
	if p.Message == nil || strings.TrimSpace(message) == "" {
		if status == store.DeploySuccess {
			message = "执行成功"
		} else {
			message = "执行失败"
		}
	}
	now := time.Now()
	res := s.db.Model(&store.DeployTask{}).
		Where("id = ? AND status = ?", task.ID, store.DeployRunning).
		Updates(map[string]any{
			"status":      status,
			"progress":    progress,
			"message":     message,
			"finished_at": &now,
		})
	if res.Error != nil {
		respondError(w, res.Error)
		return
	}
	if res.RowsAffected == 0 {
		writeErr(w, CodeConflict, "任务状态已变化，请刷新后重试")
		return
	}
	task.Status = status
	task.Progress = progress
	task.Message = message
	task.FinishedAt = &now
	writeOK(w, map[string]any{"task": deployTaskViewOf(task)})
}

// clampProgress 把进度限制在 0-100。
func clampProgress(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// truncateRunes 按字符（而不是字节）截断，避免把中文消息截成半个字。
func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
