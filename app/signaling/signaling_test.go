package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/hequan2017/go-docker-manage/app/signaling/internal/config"
)

func TestApplyEnvOverridesIceServers(t *testing.T) {
	t.Setenv("CG_ENV", "")
	t.Setenv(config.EnvIceServers, "[{\"urls\":[\"turn:env.example.com:3478?transport=udp\"],\"username\":\"u\",\"credential\":\"p\"}]")

	c := &config.Config{IceServers: []config.IceServer{{URLs: []string{"stun:yaml.example.com:3478"}}}}
	if err := applyEnvOverrides(c); err != nil {
		t.Fatalf("覆盖 ICE 配置失败: %v", err)
	}
	want := []config.IceServer{{URLs: []string{"turn:env.example.com:3478?transport=udp"}, Username: "u", Credential: "p"}}
	if !reflect.DeepEqual(c.IceServers, want) {
		t.Fatalf("CG_ICE_SERVERS 未生效\n got = %#v\nwant = %#v", c.IceServers, want)
	}
}

func TestApplyEnvOverridesIceServersInvalid(t *testing.T) {
	t.Setenv("CG_ENV", "")
	t.Setenv(config.EnvIceServers, "[{\"urls\":[\"http://env.example.com\"]}]")

	c := &config.Config{}
	err := applyEnvOverrides(c)
	if err == nil {
		t.Fatal("非法 scheme 应返回错误，阻止进程启动")
	}
	if !strings.Contains(err.Error(), config.EnvIceServers) {
		t.Fatalf("错误信息应包含环境变量名 %s，实际为 %q", config.EnvIceServers, err)
	}
}
