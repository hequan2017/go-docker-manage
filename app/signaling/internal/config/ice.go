package config

import (
	"encoding/json"
	"fmt"
	"strings"
)

// EnvIceServers 用 JSON 数组注入 STUN/TURN 列表；空字符串表示不覆盖 YAML 默认值。
// ready 消息与 /api/ice 都使用覆盖后的列表。
const EnvIceServers = "CG_ICE_SERVERS"

// ParseIceServersEnv 解析 CG_ICE_SERVERS 的 JSON 数组，供 signaling 启动时覆盖 cfg.IceServers。
// 返回 (nil, nil) 表示未设置（空字符串），调用方应保留 YAML 里的默认值。
//
// 合法值形如：
//
//	[{"urls":["turn:turn.example.com:3478?transport=udp"],"username":"u","credential":"p"}]
//
// 校验规则：每一项的 urls 不能为空；每个 URL 必须是 stun:/turn:/turns: 且带主机地址。
// 非法值返回中文错误，调用方应直接退出进程。
func ParseIceServersEnv(raw string) ([]IceServer, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}

	var servers []IceServer
	if err := json.Unmarshal([]byte(raw), &servers); err != nil {
		return nil, fmt.Errorf(`环境变量 %s 必须是 JSON 数组，示例 [{"urls":["turn:turn.example.com:3478?transport=udp"],"username":"u","credential":"p"}]：%v`, EnvIceServers, err)
	}
	if servers == nil {
		return nil, fmt.Errorf("环境变量 %s 必须是 JSON 数组，不能是 null", EnvIceServers)
	}

	out := make([]IceServer, 0, len(servers))
	for i, s := range servers {
		if len(s.URLs) == 0 {
			return nil, fmt.Errorf("环境变量 %s 第 %d 项的 urls 不能为空", EnvIceServers, i+1)
		}
		urls := make([]string, 0, len(s.URLs))
		for j, rawURL := range s.URLs {
			u := strings.TrimSpace(rawURL)
			if u == "" {
				return nil, fmt.Errorf("环境变量 %s 第 %d 项的 urls[%d] 不能为空", EnvIceServers, i+1, j)
			}
			scheme, rest, ok := strings.Cut(u, ":")
			if !ok || strings.TrimSpace(rest) == "" {
				return nil, fmt.Errorf("环境变量 %s 第 %d 项的 %q 缺少主机地址，应以 stun:/turn:/turns: 开头", EnvIceServers, i+1, u)
			}
			switch strings.ToLower(scheme) {
			case "stun", "turn", "turns":
			default:
				return nil, fmt.Errorf("环境变量 %s 第 %d 项的 %q scheme 非法，只允许 stun/turn/turns", EnvIceServers, i+1, u)
			}
			urls = append(urls, u)
		}
		s.URLs = urls
		out = append(out, s)
	}
	return out, nil
}
