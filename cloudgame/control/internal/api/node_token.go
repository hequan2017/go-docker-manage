package api

// 本文件提供“每节点独立令牌”的公共能力：
//
//   - 令牌只存 SHA-256（hex），数据库与任何响应都不出现明文；
//   - 请求头 X-Node-Token / Authorization: Bearer 先按哈希定位节点，命中后把节点注入 context；
//   - 未命中时仅允许回退全局 NodeAgent.Token（开发兼容），并打 [安全警告]；
//   - 节点视图只额外暴露 hasAgentToken，管理端据此展示“已配置/未配置”。
//
// 契约见 cloudgame/docs/integration.md 与 docs/security.md。

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"github.com/zeromicro/go-zero/core/logx"
	"gorm.io/gorm"
)

// ctxNodeKey 节点代理身份写入 context 的键；只有通过节点令牌鉴权的请求才会带上。
const ctxNodeKey ctxKey = "cloudgame-control-node"

// currentNode 取出节点令牌鉴权后注入的节点；全局令牌回退模式下返回 nil。
func currentNode(r *http.Request) *store.Node {
	n, _ := r.Context().Value(ctxNodeKey).(*store.Node)
	return n
}

// withNode 把节点注入 context，供后续 handler 做资源归属校验。
func withNode(r *http.Request, node *store.Node) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), ctxNodeKey, node))
}

// hashAgentToken 计算节点令牌的 SHA-256 hex；数据库只保存该值。
func hashAgentToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// normalizeAgentToken 规范化 write-only 的 agentToken：空字符串表示不修改，返回空哈希。
func normalizeAgentToken(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	token := strings.TrimSpace(*raw)
	if token == "" {
		return "", nil
	}
	if len(token) > 512 {
		return "", errors.New("agentToken 长度不能超过 512 个字符")
	}
	return hashAgentToken(token), nil
}

// findNodeByAgentToken 按令牌哈希查节点；未匹配任何节点时返回 (nil, nil)。
func (s *Server) findNodeByAgentToken(token string) (*store.Node, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, nil
	}
	var node store.Node
	err := s.db.Where("agent_token_hash = ?", hashAgentToken(token)).First(&node).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &node, nil
}

// agentTokenHashTaken 判断令牌哈希是否已被其他节点占用；空哈希不参与判重。
// 令牌必须能唯一映射到节点，否则 findNodeByAgentToken 只能命中其中一个。
func (s *Server) agentTokenHashTaken(hash string, excludeID int64) (bool, error) {
	if strings.TrimSpace(hash) == "" {
		return false, nil
	}
	var n int64
	if err := s.db.Model(&store.Node{}).Where("agent_token_hash = ? AND id <> ?", hash, excludeID).Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}

// matchesLegacyNodeToken 校验全局 NodeAgent.Token（仅开发兼容），使用常量时间比较。
func (s *Server) matchesLegacyNodeToken(token string) bool {
	want := strings.TrimSpace(s.cfg.NodeAgent.Token)
	token = strings.TrimSpace(token)
	if want == "" || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
}

// warnLegacyNodeToken 全局令牌回退时的安全告警；请求级打印，便于发现漏配节点。
func warnLegacyNodeToken(scope string) {
	logx.Errorf("[安全警告] %s 未匹配任何节点的独立令牌，回退全局 NodeAgent.Token；仅限开发环境，生产必须为每个节点配置 agentToken", scope)
}

// nodeMatchesKey 判断路径里的 nodeKey 是否属于令牌对应节点：数字主键、agentKey、name 任一相等即可。
func nodeMatchesKey(node *store.Node, key string) bool {
	if node == nil {
		return false
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	if key == strconv.FormatInt(node.ID, 10) {
		return true
	}
	if node.AgentKey != "" && key == node.AgentKey {
		return true
	}
	return key == node.Name
}

// nodeAgentAuth 校验节点代理令牌 X-Node-Token：
// 先按 SHA-256 哈希定位节点并注入 context；未命中且令牌等于全局 NodeAgent.Token 时
// 回退旧行为（仅开发，打 WARN），否则 401。
func (s *Server) nodeAgentAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimSpace(r.Header.Get("X-Node-Token"))
		if got == "" {
			writeErr(w, CodeUnauthorized, "缺少或错误的 X-Node-Token")
			return
		}
		node, err := s.findNodeByAgentToken(got)
		if err != nil {
			respondError(w, err)
			return
		}
		if node != nil {
			next(w, withNode(r, node))
			return
		}
		if !s.matchesLegacyNodeToken(got) {
			writeErr(w, CodeUnauthorized, "缺少或错误的 X-Node-Token")
			return
		}
		// 回退告警由具体 handler 带上下文打印（领取/回报），避免同一请求重复两条 WARN。
		next(w, r)
	}
}

// nodeView 节点对外视图：保留原有全部字段，只额外增加 hasAgentToken；
// AgentTokenHash 在模型上标记为 json:"-"，任何响应都不会泄露哈希。
type nodeView struct {
	store.Node
	HasAgentToken bool `json:"hasAgentToken"`
}

// nodeViewOf 把节点模型转换为对外视图。
func nodeViewOf(node store.Node) nodeView {
	return nodeView{Node: node, HasAgentToken: strings.TrimSpace(node.AgentTokenHash) != ""}
}

// nodeViews 批量转换。
func nodeViews(list []store.Node) []nodeView {
	views := make([]nodeView, 0, len(list))
	for i := range list {
		views = append(views, nodeViewOf(list[i]))
	}
	return views
}

// WarnNodesWithoutAgentToken 启动时统计未配置独立令牌的节点并打安全告警。
// 生产要求全部节点配置 agentToken；全局令牌只用于开发兼容。
func WarnNodesWithoutAgentToken(db *gorm.DB) {
	if db == nil {
		return
	}
	var total, missing int64
	if err := db.Model(&store.Node{}).Count(&total).Error; err != nil || total == 0 {
		return
	}
	if err := db.Model(&store.Node{}).Where("agent_token_hash IS NULL OR agent_token_hash = ''").Count(&missing).Error; err != nil {
		return
	}
	if missing > 0 {
		logx.Errorf("[安全警告] %d/%d 个节点未配置独立 agentToken；这些节点会回退全局 NodeAgent.Token（仅限开发），生产环境请为每个节点生成并配置独立令牌", missing, total)
	}
}
