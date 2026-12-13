package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseIceServersEnv(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []IceServer
		wantErr bool
	}{
		{
			name: "空字符串表示不覆盖",
			raw:  "   ",
			want: nil,
		},
		{
			name: "合法 TURN 配置并清理 URL 空白",
			raw:  " [{\"urls\":[\" turn:turn.example.com:3478?transport=udp \"],\"username\":\"u\",\"credential\":\"p\"}] ",
			want: []IceServer{{URLs: []string{"turn:turn.example.com:3478?transport=udp"}, Username: "u", Credential: "p"}},
		},
		{
			name: "stun/turn/turns 三种 scheme 均允许",
			raw:  "[{\"urls\":[\"stun:turn.example.com:3478\",\"turn:turn.example.com:3478\",\"turns:turn.example.com:5349\"]}]",
			want: []IceServer{{URLs: []string{"stun:turn.example.com:3478", "turn:turn.example.com:3478", "turns:turn.example.com:5349"}}},
		},
		{
			name: "空数组表示显式清空",
			raw:  "[]",
			want: []IceServer{},
		},
		{name: "非法 JSON", raw: "{", wantErr: true},
		{name: "null 不是数组", raw: "null", wantErr: true},
		{name: "缺少 urls", raw: "[{\"username\":\"u\"}]", wantErr: true},
		{name: "urls 为空数组", raw: "[{\"urls\":[]}]", wantErr: true},
		{name: "url 为空白", raw: "[{\"urls\":[\"  \"]}]", wantErr: true},
		{name: "scheme 非法", raw: "[{\"urls\":[\"http://turn.example.com\"]}]", wantErr: true},
		{name: "缺少 scheme", raw: "[{\"urls\":[\"turn.example.com:3478\"]}]", wantErr: true},
		{name: "缺少主机地址", raw: "[{\"urls\":[\"stun:\"]}]", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseIceServersEnv(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("期望返回错误，实际得到 %#v", got)
				}
				if !strings.Contains(err.Error(), EnvIceServers) {
					t.Fatalf("错误信息应包含环境变量名 %s，实际为 %q", EnvIceServers, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("不期望返回错误: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("解析结果不一致\n got = %#v\nwant = %#v", got, tt.want)
			}
		})
	}
}

func TestApplyEnvOverridesIceServers(t *testing.T) {
	t.Setenv(EnvName, "")
	t.Setenv(EnvIceServers, "[{\"urls\":[\"turn:env.example.com:3478?transport=udp\"],\"username\":\"u\",\"credential\":\"p\"}]")

	c := &Config{IceServers: []IceServer{{URLs: []string{"stun:yaml.example.com:3478"}}}}
	if _, err := c.ApplyEnvOverrides(); err != nil {
		t.Fatalf("覆盖 ICE 配置失败: %v", err)
	}
	want := []IceServer{{URLs: []string{"turn:env.example.com:3478?transport=udp"}, Username: "u", Credential: "p"}}
	if !reflect.DeepEqual(c.IceServers, want) {
		t.Fatalf("CG_ICE_SERVERS 未生效\n got = %#v\nwant = %#v", c.IceServers, want)
	}
}

func TestApplyEnvOverridesIceServersInvalid(t *testing.T) {
	t.Setenv(EnvName, "")
	t.Setenv(EnvIceServers, "[{\"urls\":[\"http://env.example.com\"]}]")

	c := &Config{}
	if _, err := c.ApplyEnvOverrides(); err == nil {
		t.Fatal("非法 scheme 应返回错误，阻止进程启动")
	}
}
