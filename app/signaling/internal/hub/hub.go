// Package hub 维护云游戏信令房间。
//
// 一个房间对应一个 sessionId，最多容纳 1 个 agent 与 1 个 player；服务端只做房间内的
// 消息转发与对端进出广播，不解析业务负载，因此 SDP/ICE 等字段会被原样透传。
package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// 角色常量，与 cloudgame/protocol/wire.h 的 kRoleAgent / kRolePlayer 保持一致。
const (
	RoleAgent  = "agent"
	RolePlayer = "player"
)

// 控制消息名，与 cloudgame/protocol/wire.h 的 kMsg* 常量保持一致。
const (
	msgPeerJoined = "peer-joined"
	msgPeerLeft   = "peer-left"
)

// DefaultSendQueue 每个连接的默认写队列长度；队列满说明对端消费不过来，按慢客户端断开。
const DefaultSendQueue = 256

// 断开原因，用于日志与 WebSocket 关闭码映射。
const (
	CloseReasonDisconnected   = "disconnected"    // 客户端自己断开（读循环结束）
	CloseReasonBye            = "bye"             // 客户端主动发送 bye
	CloseReasonDuplicate      = "duplicate-role"  // 同角色重复连接，旧连接被踢掉
	CloseReasonSlow           = "slow-consumer"   // 写队列持续满，判定为慢客户端
	CloseReasonShutdown       = "server-shutdown" // 服务优雅退出
	CloseReasonBadMessage     = "bad-message"     // 收到无法解析的消息
	CloseReasonDuplicateHello = "duplicate-hello" // 重复发送 hello
)

// 转发失败原因。
var (
	// ErrNoPeer 房间内还没有对端（例如 agent 先连、player 未加入）。
	ErrNoPeer = errors.New("房间内没有对端")
	// ErrPeerClosed 对端连接正在关闭。
	ErrPeerClosed = errors.New("对端连接已关闭")
	// ErrSlowPeer 对端写队列已满，已被断开。
	ErrSlowPeer = errors.New("对端写队列已满")
)

// FrameKind 表示 WebSocket 帧类型，转发时保持原样。
type FrameKind uint8

const (
	// FrameText JSON 文本帧：信令、统计、心跳。
	FrameText FrameKind = iota + 1
	// FrameBinary 二进制帧：player → agent 的输入事件（22 字节 InputEvent）。
	FrameBinary
)

// Message 是待转发的一帧数据；Data 为原始字节，服务端不改写内容。
type Message struct {
	Kind FrameKind
	Data []byte
}

// Client 表示一条已通过鉴权的 WebSocket 连接。
// 业务 goroutine 只通过 Enqueue 投递消息，真正写 socket 由 handler 的写协程完成，
// 因此同一个连接不会被并发写。
type Client struct {
	// ID 连接标识，便于日志排查（格式：sessionId-role-序号）。
	ID string
	// SessionID 会话标识，即房间号。
	SessionID string
	// Role agent 或 player。
	Role string
	// Client hello 里上报的客户端描述，例如 "player/win-cpp"。
	Client string
	// JoinedAt 入房时间。
	JoinedAt time.Time

	send      chan Message
	done      chan struct{}
	closeOnce sync.Once
	reason    atomic.Value // string
}

// clientSeq 连接序号，保证 ID 唯一。
var clientSeq atomic.Uint64

// NewClient 创建客户端对象；queueSize <= 0 时使用 DefaultSendQueue。
func NewClient(sessionID, role, clientName string, queueSize int) *Client {
	if queueSize <= 0 {
		queueSize = DefaultSendQueue
	}
	id := fmt.Sprintf("%s-%s-%d", sessionID, role, clientSeq.Add(1))
	return &Client{
		ID:        id,
		SessionID: sessionID,
		Role:      role,
		Client:    clientName,
		JoinedAt:  time.Now(),
		send:      make(chan Message, queueSize),
		done:      make(chan struct{}),
	}
}

// Outbound 返回只读写队列，供写协程消费。
func (c *Client) Outbound() <-chan Message { return c.send }

// Done 在连接被关闭（任一方原因）时关闭。
func (c *Client) Done() <-chan struct{} { return c.done }

// Closed 报告连接是否已关闭。
func (c *Client) Closed() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// Close 关闭连接，reason 记录断开原因；可重复调用，只有第一次生效。
func (c *Client) Close(reason string) {
	c.closeOnce.Do(func() {
		c.reason.Store(reason)
		close(c.done)
	})
}

// Reason 返回断开原因，未关闭时为空字符串。
func (c *Client) Reason() string {
	if v, ok := c.reason.Load().(string); ok {
		return v
	}
	return ""
}

// Enqueue 把消息放入写队列，不阻塞。
// 返回 false 表示连接已关闭或队列已满（此时按慢客户端断开该连接），调用方不应重试。
func (c *Client) Enqueue(m Message) bool {
	select {
	case <-c.done:
		return false
	case c.send <- m:
		return true
	default:
		// 队列满：先断开，避免写协程持续堆积内存。
		c.Close(CloseReasonSlow)
		return false
	}
}

// Room 一个会话房间，按角色索引客户端，因此天然满足“每角色最多一个连接”。
type Room struct {
	// ID 房间号，等于 sessionId。
	ID string
	// byRole 角色 → 连接。
	byRole map[string]*Client
}

// peerOf 返回房间内与 c 角色不同的对端，没有则返回 nil。
func (r *Room) peerOf(c *Client) *Client {
	if c.Role == RoleAgent {
		return r.byRole[RolePlayer]
	}
	return r.byRole[RoleAgent]
}

// Hub 房间集合，所有方法并发安全。
type Hub struct {
	mu    sync.RWMutex
	rooms map[string]*Room
	// closing 标记已进入退出流程：此后的 Register 一律拒绝，避免退出过程中再建房间。
	closing bool
	// activeConns 已入房且写协程仍在运行的连接数，用于优雅退出时等待关闭帧发出。
	activeConns int
}

// New 创建空 Hub。
func New() *Hub {
	return &Hub{rooms: make(map[string]*Room)}
}

// GreetingBuilder 在注册时按房间内实际连接数（含自己）生成 greeting（通常是 ready）。
// 它会在 Hub 锁内被调用并入队，保证 greeting 排在对端转发过来的消息之前。
type GreetingBuilder func(peerCount int) Message

// RegisterResult 注册结果，供 handler 组织日志。
type RegisterResult struct {
	// PeerCount 注册后房间内的连接数（含自己）。
	PeerCount int
	// Kicked 被新连接顶掉的同角色旧连接，可能为 nil。
	Kicked *Client
	// Rejected 为 true 表示服务正在退出，连接未被接收入房。
	Rejected bool
}

// Register 把连接加入房间，并用 build 生成 greeting 下发。
// 同角色已有连接时踢掉旧连接（新连接优先），并给对端广播 peer-joined。
func (h *Hub) Register(c *Client, build GreetingBuilder) RegisterResult {
	h.mu.Lock()
	if h.closing {
		h.mu.Unlock()
		return RegisterResult{Rejected: true}
	}
	room, ok := h.rooms[c.SessionID]
	if !ok {
		room = &Room{ID: c.SessionID, byRole: make(map[string]*Client, 2)}
		h.rooms[c.SessionID] = room
	}

	old := room.byRole[c.Role]
	room.byRole[c.Role] = c
	h.activeConns++
	peer := room.peerOf(c)
	count := len(room.byRole)
	if build != nil {
		if m := build(count); len(m.Data) > 0 {
			c.Enqueue(m)
		}
	}
	h.mu.Unlock()

	if old != nil && old != c {
		// 重复角色：踢掉旧连接。旧连接后续 Unregister 会因身份不匹配而自动忽略。
		old.Close(CloseReasonDuplicate)
	}
	if peer != nil {
		peer.Enqueue(peerEvent(msgPeerJoined, c.Role))
	}

	return RegisterResult{PeerCount: count, Kicked: old}
}

// Unregister 把连接移出房间，并通知对端 peer-left。
// 若该连接已被同角色新连接顶替，则什么也不做，避免误删新连接或误发 peer-left。
func (h *Hub) Unregister(c *Client) {
	h.mu.Lock()
	room, ok := h.rooms[c.SessionID]
	if !ok || room.byRole[c.Role] != c {
		h.mu.Unlock()
		return
	}
	delete(room.byRole, c.Role)
	peer := room.peerOf(c)
	if len(room.byRole) == 0 {
		delete(h.rooms, c.SessionID)
	}
	h.mu.Unlock()

	if peer != nil {
		peer.Enqueue(peerEvent(msgPeerLeft, c.Role))
	}
}

// Relay 把消息转发给房间内的对端；没有对端时返回 ErrNoPeer。
func (h *Hub) Relay(from *Client, m Message) error {
	h.mu.RLock()
	room, ok := h.rooms[from.SessionID]
	var to *Client
	if ok && room.byRole[from.Role] == from {
		to = room.peerOf(from)
	}
	h.mu.RUnlock()

	if to == nil {
		return ErrNoPeer
	}
	if to.Closed() {
		return ErrPeerClosed
	}
	if !to.Enqueue(m) {
		return ErrSlowPeer
	}
	return nil
}

// Stats 返回当前房间数与连接数，供 /healthz 使用。
func (h *Hub) Stats() (rooms int, clients int) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	rooms = len(h.rooms)
	for _, r := range h.rooms {
		clients += len(r.byRole)
	}
	return rooms, clients
}

// ConnFinished 标记一个连接的写协程已结束，与 Register 中的 activeConns 计数配对。
// 由 handler 的写协程在退出时调用；重复调用不会把计数减成负数。
func (h *Hub) ConnFinished() {
	h.mu.Lock()
	if h.activeConns > 0 {
		h.activeConns--
	}
	h.mu.Unlock()
}

// WaitDrained 等待所有已入房连接的写协程退出。
// 返回 false 表示超时（仍有慢客户端阻塞在写上），调用方可直接退出进程。
func (h *Hub) WaitDrained(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		h.mu.RLock()
		n := h.activeConns
		h.mu.RUnlock()
		if n == 0 {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Shutdown 关闭全部连接，用于服务优雅退出。
func (h *Hub) Shutdown(reason string) {
	h.mu.Lock()
	h.closing = true
	clients := make([]*Client, 0, len(h.rooms)*2)
	for _, room := range h.rooms {
		for _, c := range room.byRole {
			clients = append(clients, c)
		}
	}
	h.rooms = make(map[string]*Room)
	h.mu.Unlock()

	for _, c := range clients {
		c.Close(reason)
	}
}

// controlMessage 对端进出广播的负载。
type controlMessage struct {
	Type string `json:"type"`
	Role string `json:"role"`
}

// peerEvent 生成 peer-joined / peer-left 文本帧。
func peerEvent(msgType, role string) Message {
	data, err := json.Marshal(controlMessage{Type: msgType, Role: role})
	if err != nil {
		// 结构固定，理论上不会失败；返回空消息让调用方忽略。
		return Message{}
	}
	return Message{Kind: FrameText, Data: data}
}
