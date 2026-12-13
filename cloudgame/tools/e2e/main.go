// 控制面 + 信令 + agent/player 房间的端到端冒烟：不依赖 Windows，验证令牌与中继链路。
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

var (
	controlURL = flag.String("control", "http://127.0.0.1:8090", "控制面地址")
	signalURL  = flag.String("signaling", "ws://127.0.0.1:8443/ws", "信令地址")
	user       = flag.String("user", "demo", "普通用户")
	pass       = flag.String("pass", "demo123", "普通用户密码")
	adminUser  = flag.String("admin", "admin", "管理员")
	adminPass  = flag.String("admin-pass", "admin123", "管理员密码")
)

var failed int

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failed++
	fmt.Printf("FAIL  %s  %s\n", name, detail)
}

func call(method, path, token string, body any, out any) error {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequest(method, strings.TrimRight(*controlURL, "/")+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var env map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return fmt.Errorf("%s %s 返回非 JSON: %w", method, path, err)
	}
	code := num(env, "code")
	if code != 0 {
		return fmt.Errorf("%s %s code=%.0f msg=%v", method, path, code, env["msg"])
	}
	if out != nil && env["data"] != nil {
		raw, _ := json.Marshal(env["data"])
		return json.Unmarshal(raw, out)
	}
	return nil
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func num(m map[string]any, k string) float64 {
	f, _ := m[k].(float64)
	return f
}

func obj(m map[string]any, k string) map[string]any {
	o, _ := m[k].(map[string]any)
	return o
}

func login(username, password string) (string, error) {
	var data map[string]any
	if err := call("POST", "/api/auth/login", "", map[string]string{"username": username, "password": password}, &data); err != nil {
		return "", err
	}
	return str(data, "token"), nil
}

type wsClient struct {
	conn *websocket.Conn
}

func dial(token string) (*wsClient, error) {
	url := strings.TrimRight(*signalURL, "/") + "?token=" + token
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		return nil, err
	}
	return &wsClient{conn: conn}, nil
}

func (c *wsClient) sendJSON(v any) error { return c.conn.WriteJSON(v) }

func (c *wsClient) sendBinary(b []byte) error {
	return c.conn.WriteMessage(websocket.BinaryMessage, b)
}

func (c *wsClient) readUntil(want string, timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	for {
		_ = c.conn.SetReadDeadline(deadline)
		mt, data, err := c.conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		if mt != websocket.TextMessage {
			continue
		}
		var env map[string]any
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		if str(env, "type") == want {
			return data, nil
		}
	}
}

func (c *wsClient) readBinary(timeout time.Duration) ([]byte, error) {
	deadline := time.Now().Add(timeout)
	for {
		_ = c.conn.SetReadDeadline(deadline)
		mt, data, err := c.conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		if mt == websocket.BinaryMessage {
			return data, nil
		}
	}
}

func main() {
	flag.Parse()

	fmt.Println("== 1. 登录 ==")
	adminToken, err := login(*adminUser, *adminPass)
	if err != nil {
		fmt.Println("admin 登录失败:", err)
		os.Exit(1)
	}
	userToken, err := login(*user, *pass)
	if err != nil {
		fmt.Println("demo 登录失败:", err)
		os.Exit(1)
	}
	check("admin/demo 登录", true, "")

	var games []map[string]any
	if err := call("GET", "/api/games", userToken, nil, &games); err != nil {
		fmt.Println("拉游戏失败:", err)
		os.Exit(1)
	}
	if len(games) == 0 {
		fmt.Println("没有上架游戏")
		os.Exit(1)
	}
	check("游戏列表", true, str(games[0], "name"))

	fmt.Println("== 2. 创建会话 ==")
	var created map[string]any
	if err := call("POST", "/api/sessions", userToken, map[string]any{
		"gameId": num(games[0], "id"), "quality": "1080p60",
	}, &created); err != nil {
		fmt.Println("创建会话失败:", err)
		os.Exit(1)
	}
	sess := obj(created, "session")
	stream := obj(created, "stream")
	sessionID := int64(num(sess, "id"))
	sessionNo := str(sess, "sessionNo")
	playerToken := str(stream, "token")
	remaining := int64(num(created, "remainingSeconds"))
	check("创建会话", sessionNo != "" && playerToken != "" && remaining > 0, fmt.Sprintf("%v", sess))
	fmt.Printf("      session=%s remaining=%ds ws=%s\n", sessionNo, remaining, str(stream, "wsUrl"))

	var agentCmd map[string]any
	if err := call("GET", fmt.Sprintf("/api/admin/sessions/%d/agent-command", sessionID), adminToken, nil, &agentCmd); err != nil {
		fmt.Println("取 agent 命令失败:", err)
		os.Exit(1)
	}
	agentToken := str(agentCmd, "token")
	check("管理员签发 agent 令牌", agentToken != "", "")

	fmt.Println("== 3. 信令房间 ==")
	agentWS, err := dial(agentToken)
	if err != nil {
		fmt.Println("agent 连接信令失败:", err)
		os.Exit(1)
	}
	defer agentWS.conn.Close()
	if err := agentWS.sendJSON(map[string]any{"type": "hello", "sessionId": sessionNo, "role": "agent", "client": "e2e/agent"}); err != nil {
		fmt.Println("agent hello 失败:", err)
		os.Exit(1)
	}
	if _, err := agentWS.readUntil("ready", 5*time.Second); err != nil {
		fmt.Println("agent 未收到 ready:", err)
		os.Exit(1)
	}
	check("agent 入房 ready", true, "")

	playerWS, err := dial(playerToken)
	if err != nil {
		fmt.Println("player 连接信令失败:", err)
		os.Exit(1)
	}
	defer playerWS.conn.Close()
	if err := playerWS.sendJSON(map[string]any{"type": "hello", "sessionId": sessionNo, "role": "player", "client": "e2e/player"}); err != nil {
		fmt.Println("player hello 失败:", err)
		os.Exit(1)
	}
	if _, err := playerWS.readUntil("ready", 5*time.Second); err != nil {
		fmt.Println("player 未收到 ready:", err)
		os.Exit(1)
	}
	check("player 入房 ready", true, "")

	fmt.Println("== 4. SDP / ICE / 输入透传 ==")
	offerSDP := "v=0\no=- 1 1 IN IP4 127.0.0.1\ns=e2e\nt=0 0\n"
	if err := playerWS.sendJSON(map[string]any{"type": "offer", "sdp": offerSDP}); err != nil {
		fmt.Println("发送 offer 失败:", err)
		os.Exit(1)
	}
	rawOffer, err := agentWS.readUntil("offer", 5*time.Second)
	if err != nil {
		fmt.Println("agent 未收到 offer:", err)
		os.Exit(1)
	}
	var offerMsg map[string]any
	_ = json.Unmarshal(rawOffer, &offerMsg)
	check("offer 原文透传", str(offerMsg, "sdp") == offerSDP, str(offerMsg, "sdp"))

	if err := agentWS.sendJSON(map[string]any{
		"type": "ice", "candidate": map[string]any{
			"candidate": "candidate:1 1 udp 1 127.0.0.1 9000 typ host",
			"sdpMid":    "0", "sdpMLineIndex": 0, "usernameFragment": "ufrag",
		},
	}); err != nil {
		fmt.Println("发送 ice 失败:", err)
		os.Exit(1)
	}
	rawICE, err := playerWS.readUntil("ice", 5*time.Second)
	if err != nil {
		fmt.Println("player 未收到 ice:", err)
		os.Exit(1)
	}
	var iceMsg map[string]any
	_ = json.Unmarshal(rawICE, &iceMsg)
	cand := obj(iceMsg, "candidate")
	check("ice candidate 字段完整", str(cand, "sdpMid") == "0" && num(cand, "sdpMLineIndex") == 0 && str(cand, "usernameFragment") == "ufrag", string(rawICE))

	input := make([]byte, 22)
	input[0] = 1 // 按键
	input[2] = 1 // 按下
	input[4] = 0x41
	if err := playerWS.sendBinary(input); err != nil {
		fmt.Println("发送输入失败:", err)
		os.Exit(1)
	}
	gotInput, err := agentWS.readBinary(5 * time.Second)
	if err != nil {
		fmt.Println("agent 未收到输入:", err)
		os.Exit(1)
	}
	check("22 字节输入帧透传", bytes.Equal(input, gotInput), fmt.Sprintf("%d bytes", len(gotInput)))

	fmt.Println("== 5. 心跳与结算 ==")
	var hb map[string]any
	if err := call("POST", fmt.Sprintf("/api/sessions/%d/heartbeat", sessionID), userToken,
		map[string]any{"rttMs": 8.5, "fps": 59.8, "bitrateKbps": 15000, "packetLoss": 0}, &hb); err != nil {
		fmt.Println("心跳失败:", err)
		os.Exit(1)
	}
	check("心跳计费", hb["shouldStop"] != true && num(hb, "remainingSeconds") > 0, fmt.Sprintf("%v", hb))

	var stopped map[string]any
	if err := call("POST", fmt.Sprintf("/api/sessions/%d/stop", sessionID), userToken, nil, &stopped); err != nil {
		fmt.Println("停止会话失败:", err)
		os.Exit(1)
	}
	stopSess := obj(stopped, "session")
	check("停止并结算", str(stopSess, "status") == "closed", fmt.Sprintf("%v", stopped))

	if failed > 0 {
		fmt.Printf("\n结果：%d 项失败\n", failed)
		os.Exit(1)
	}
	fmt.Println("\n结果：全部通过")
}
