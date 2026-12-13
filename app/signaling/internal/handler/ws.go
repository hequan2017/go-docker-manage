package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hequan2017/go-docker-manage/app/signaling/internal/config"
	"github.com/hequan2017/go-docker-manage/app/signaling/internal/hub"
	"github.com/hequan2017/go-docker-manage/app/signaling/internal/token"
	"github.com/zeromicro/go-zero/core/logx"
)

const (
	// writeWait 单条消息的写超时。
	writeWait = 10 * time.Second
	// pongWait 读超时：60 秒内没有收到客户端任何数据（含 pong）就断开。
	pongWait = 60 * time.Second
	// pingPeriod 服务端心跳间隔，必须明显小于 pongWait。
	pingPeriod = 25 * time.Second
	// helloWait 连接建立后等待 hello 的时长。
	helloWait = 10 * time.Second
	// maxMessageSize WS 单条消息上限 1MB；SDP 可能较大，所以比库默认的 4KB 放大。
	maxMessageSize = 1 << 20
	// maxDrainMessages 连接关闭前最多再补发的队列消息数。
	maxDrainMessages = 16
)

// 应用自定义的 WebSocket 关闭码（4000-4999 由应用保留），便于客户端区分原因。
const (
	closeCodeDuplicate = 4001 // 同角色重复连接，旧连接被踢
	closeCodeSlow      = 4002 // 慢客户端 / 写队列满
	closeCodeShutdown  = 4003 // 服务端退出
	closeCodePolicy    = 4004 // hello 校验失败、消息不合法
)

// helloPayload 是连接后的第一条消息。
type helloPayload struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	Role      string `json:"role"`
	Client    string `json:"client"`
}

// readyPayload 是入房成功后服务端下发的第一条消息，带上 ICE 配置。
type readyPayload struct {
	Type       string             `json:"type"`
	SessionID  string             `json:"sessionId"`
	Role       string             `json:"role"`
	PeerCount  int                `json:"peerCount"`
	IceServers []config.IceServer `json:"iceServers"`
}

// handleWS 处理 /ws?token=... 的升级请求。
func (h *Handler) handleWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, errorPayload{Type: "error", Code: "method_not_allowed", Message: "只支持 GET"})
		return
	}

	claims, err := token.Verify(h.cfg.Auth.Secret, r.URL.Query().Get("token"), time.Now())
	if err != nil {
		logx.Infof("[signaling] 令牌校验失败 remote=%s: %v", r.RemoteAddr, err)
		writeJSON(w, http.StatusUnauthorized, errorPayload{Type: "error", Code: "token_invalid", Message: err.Error()})
		return
	}

	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		// Upgrade 失败时内部已经写过 HTTP 响应，这里只记日志。
		logx.Infof("[signaling] WebSocket 升级失败 remote=%s: %v", r.RemoteAddr, err)
		return
	}

	h.serveConn(conn, claims, r.RemoteAddr)
}

// serveConn 完成 hello 校验、入房、ready 下发与读写循环。
// 注意：连接只由写协程关闭，读协程退出后写协程会收到 Done 并负责补发关闭帧。
func (h *Handler) serveConn(conn *websocket.Conn, claims token.Claims, remote string) {
	conn.SetReadLimit(maxMessageSize)
	_ = conn.SetReadDeadline(time.Now().Add(helloWait))
	// 客户端回 pong（或发任何数据）都视为存活，续期读超时。
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	hello, err := h.readHello(conn)
	if err != nil {
		logx.Infof("[signaling] hello 校验失败 remote=%s: %v", remote, err)
		h.writeErrorAndClose(conn, "hello_invalid", err.Error(), closeCodePolicy)
		return
	}
	if hello.SessionID != claims.SessionID {
		logx.Infof("[signaling] hello 会话不匹配 remote=%s token=%s hello=%s", remote, claims.SessionID, hello.SessionID)
		h.writeErrorAndClose(conn, "session_mismatch", "hello.sessionId 与令牌中的 sid 不一致", closeCodePolicy)
		return
	}
	if hello.Role != claims.Role {
		logx.Infof("[signaling] hello 角色不匹配 remote=%s token=%s hello=%s", remote, claims.Role, hello.Role)
		h.writeErrorAndClose(conn, "role_mismatch", "hello.role 与令牌中的 role 不一致", closeCodePolicy)
		return
	}

	c := hub.NewClient(hello.SessionID, hello.Role, hello.Client, hub.DefaultSendQueue)

	// ready 的 peerCount 取决于注册后的房间状态，所以交给 Register 在锁内生成并入队，
	// 这样 ready 一定是这条连接收到的第一条消息。
	result := h.hub.Register(c, func(peerCount int) hub.Message {
		return hub.Message{Kind: hub.FrameText, Data: h.readyMessage(hello, peerCount)}
	})
	if result.Rejected {
		// 服务正在退出：不再入房，直接回 4003，让客户端尽快重连到新实例。
		logx.Infof("[signaling] 服务退出中，拒绝新连接 remote=%s session=%s role=%s", remote, hello.SessionID, hello.Role)
		h.writeErrorAndClose(conn, "server_shutdown", "服务正在退出，请稍后重连", closeCodeShutdown)
		return
	}
	logx.Infof("[signaling] 客户端入房 id=%s session=%s role=%s client=%q peers=%d kicked=%v",
		c.ID, c.SessionID, c.Role, c.Client, result.PeerCount, result.Kicked != nil)

	go h.writePump(c, conn)
	h.readPump(c, conn)
}

// readHello 读取并解析首条 hello 消息。
func (h *Handler) readHello(conn *websocket.Conn) (helloPayload, error) {
	var hello helloPayload

	mt, data, err := conn.ReadMessage()
	if err != nil {
		return hello, fmt.Errorf("读取 hello 失败: %w", err)
	}
	if mt != websocket.TextMessage {
		return hello, errors.New("首条消息必须是 JSON 文本帧 hello")
	}
	if err := json.Unmarshal(data, &hello); err != nil {
		return hello, errors.New("hello 不是合法 JSON")
	}
	if hello.Type != "hello" {
		return hello, fmt.Errorf("首条消息类型必须是 hello，实际为 %q", hello.Type)
	}
	if hello.SessionID == "" {
		return hello, errors.New("hello.sessionId 不能为空")
	}
	if hello.Role != token.RoleAgent && hello.Role != token.RolePlayer {
		return hello, errors.New("hello.role 必须是 agent 或 player")
	}
	return hello, nil
}

// readPump 读循环：校验控制字段后把消息原样转发给对端。
func (h *Handler) readPump(c *hub.Client, conn *websocket.Conn) {
	defer func() {
		h.hub.Unregister(c)
		c.Close(hub.CloseReasonDisconnected)
	}()

	// hello 阶段用的是更短的握手超时，入房后切换为常规读超时。
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))

	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived) {
				logx.Infof("[signaling] 读取消息失败，连接断开 id=%s: %v", c.ID, err)
			}
			return
		}
		// 收到任何数据都刷新读超时，兼容只发 stats、不回 pong 的简易客户端。
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))

		switch mt {
		case websocket.BinaryMessage:
			// 输入事件（player → agent），二进制帧同样原样转发。
			if err := h.hub.Relay(c, hub.Message{Kind: hub.FrameBinary, Data: data}); err != nil {
				h.logRelayError(c, err)
			}

		case websocket.TextMessage:
			// 只解析 type 做极少量控制，payload 一律不碰（SDP/ICE 原样透传）。
			var env struct {
				Type string `json:"type"`
			}
			if err := json.Unmarshal(data, &env); err != nil {
				h.sendError(c, "bad_message", "消息不是合法 JSON")
				c.Close(hub.CloseReasonBadMessage)
				return
			}

			switch env.Type {
			case "hello":
				h.sendError(c, "duplicate_hello", "hello 只能发送一次")
				c.Close(hub.CloseReasonDuplicateHello)
				return
			case "bye":
				// 主动结束：先把 bye 转给对端，再关闭本连接。
				if err := h.hub.Relay(c, hub.Message{Kind: hub.FrameText, Data: data}); err != nil {
					h.logRelayError(c, err)
				}
				c.Close(hub.CloseReasonBye)
				return
			}

			// offer/answer/ice/stats/ping/pong/stream-info/client-ready 等全部直接转发。
			if err := h.hub.Relay(c, hub.Message{Kind: hub.FrameText, Data: data}); err != nil {
				h.logRelayError(c, err)
			}
		}
	}
}

// writePump 写循环：发送队列消息、服务端心跳 ping，并在连接关闭时补发关闭帧。
func (h *Handler) writePump(c *hub.Client, conn *websocket.Conn) {
	// 与 Register 的计数配对：写协程是连接的最终关闭者，退出即代表关闭帧已尽力发出。
	defer h.hub.ConnFinished()
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		// 写协程是连接的唯一关闭者，保证关闭帧能发出去。
		_ = conn.Close()
	}()

	for {
		select {
		case m := <-c.Outbound():
			if err := writeFrame(conn, m); err != nil {
				logx.Infof("[signaling] 写消息失败，连接断开 id=%s: %v", c.ID, err)
				// 写失败可能只是慢客户端临时阻塞；若已进入退出流程，尽量再补一个关闭帧。
				h.flushAndClose(c, conn)
				return
			}
		case <-ticker.C:
			_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				logx.Infof("[signaling] 发送心跳失败，连接断开 id=%s: %v", c.ID, err)
				return
			}
		case <-c.Done():
			h.flushAndClose(c, conn)
			return
		}
	}
}

// flushAndClose 尽量把队列里剩下的消息（通常是 error）发完，再按断开原因发送关闭帧。
// 慢客户端与服务停机不走补发：前者的队列本来就是满的，后者要尽快释放连接。
func (h *Handler) flushAndClose(c *hub.Client, conn *websocket.Conn) {
	reason := c.Reason()
	if reason == hub.CloseReasonBadMessage || reason == hub.CloseReasonDuplicateHello {
	drain:
		for i := 0; i < maxDrainMessages; i++ {
			select {
			case m := <-c.Outbound():
				if err := writeFrame(conn, m); err != nil {
					return
				}
			default:
				break drain
			}
		}
	}

	code := closeCodeOf(reason)
	if len(reason) > 100 {
		reason = reason[:100]
	}
	if err := conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(writeWait)); err != nil {
		// 对端先发起关闭时 gorilla 已自动回过关闭帧，此时再发会得到 ErrCloseSent，属正常情况。
		if !errors.Is(err, websocket.ErrCloseSent) {
			logx.Infof("[signaling] 发送关闭帧失败 id=%s: %v", c.ID, err)
		}
	}
}

// writeFrame 按帧类型写出一条消息。
func writeFrame(conn *websocket.Conn, m hub.Message) error {
	mt := websocket.TextMessage
	if m.Kind == hub.FrameBinary {
		mt = websocket.BinaryMessage
	}
	if err := conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
		return err
	}
	return conn.WriteMessage(mt, m.Data)
}

// closeCodeOf 把断开原因映射为 WebSocket 关闭码。
func closeCodeOf(reason string) int {
	switch reason {
	case hub.CloseReasonDuplicate:
		return closeCodeDuplicate
	case hub.CloseReasonSlow:
		return closeCodeSlow
	case hub.CloseReasonShutdown:
		return closeCodeShutdown
	case hub.CloseReasonBadMessage, hub.CloseReasonDuplicateHello:
		return closeCodePolicy
	default:
		return websocket.CloseNormalClosure
	}
}

// sendError 通过写队列下发 error 消息，保证与业务消息顺序一致。
func (h *Handler) sendError(c *hub.Client, code, message string) {
	data, err := json.Marshal(errorPayload{Type: "error", Code: code, Message: message})
	if err != nil {
		return
	}
	c.Enqueue(hub.Message{Kind: hub.FrameText, Data: data})
}

// logRelayError 记录转发失败：没有对端属于正常状态（对端还没加入），不刷日志。
func (h *Handler) logRelayError(c *hub.Client, err error) {
	switch {
	case errors.Is(err, hub.ErrNoPeer):
		return
	case errors.Is(err, hub.ErrSlowPeer):
		logx.Errorf("[signaling] 对端写队列已满，已断开连接 session=%s from=%s", c.SessionID, c.Role)
	case errors.Is(err, hub.ErrPeerClosed):
		// 对端关闭后发送方可能继续刷消息，这里降到 debug，避免每个包一行 info 日志。
		logx.Debugf("[signaling] 对端正在关闭，消息丢弃 session=%s from=%s", c.SessionID, c.Role)
	default:
		logx.Infof("[signaling] 转发失败 session=%s from=%s: %v", c.SessionID, c.Role, err)
	}
}

// writeErrorAndClose 在写协程启动前使用：直接写 error 消息与关闭帧后关闭连接。
func (h *Handler) writeErrorAndClose(conn *websocket.Conn, code, message string, closeCode int) {
	data, err := json.Marshal(errorPayload{Type: "error", Code: code, Message: message})
	if err == nil {
		_ = conn.SetWriteDeadline(time.Now().Add(writeWait))
		_ = conn.WriteMessage(websocket.TextMessage, data)
	}
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(closeCode, code), time.Now().Add(writeWait))
	_ = conn.Close()
}

// readyMessage 生成 ready 帧；iceServers 始终下发（未配置时为 []）。
func (h *Handler) readyMessage(hello helloPayload, peerCount int) []byte {
	servers := h.cfg.IceServers
	if servers == nil {
		servers = []config.IceServer{}
	}
	data, err := json.Marshal(readyPayload{
		Type:       "ready",
		SessionID:  hello.SessionID,
		Role:       hello.Role,
		PeerCount:  peerCount,
		IceServers: servers,
	})
	if err != nil {
		logx.Errorf("[signaling] 构造 ready 消息失败: %v", err)
		return nil
	}
	return data
}
