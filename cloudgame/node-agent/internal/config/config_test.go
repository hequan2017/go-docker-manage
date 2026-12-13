package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeromicro/go-zero/core/conf"
)

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }

func baseConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	return Config{
		NodeID:      " node-1 ",
		VMRoot:      dir,
		GoldenImage: filepath.Join(dir, "golden.vhdx"),
	}
}

func TestNormalizeDefaults(t *testing.T) {
	c := baseConfig(t)
	if err := c.Normalize(); err != nil {
		t.Fatalf("Normalize 失败: %v", err)
	}
	if c.ListenOn != "127.0.0.1:8091" {
		t.Fatalf("ListenOn 默认值错误: %q", c.ListenOn)
	}
	if c.NodeID != "node-1" || c.NodeName != "node-1" {
		t.Fatalf("NodeID/NodeName 错误: %q/%q", c.NodeID, c.NodeName)
	}
	if c.ImageID != "win11-base" || c.GameID != "default" {
		t.Fatalf("默认 image/game 错误: %q/%q", c.ImageID, c.GameID)
	}
	if c.PrewarmCount == nil || *c.PrewarmCount != 2 {
		t.Fatalf("PrewarmCount 默认值错误: %#v", c.PrewarmCount)
	}
	if c.MaxVMs != 8 || c.CPUs != 8 || c.MemoryMB != 16384 {
		t.Fatalf("规格默认值错误: max=%d cpu=%d mem=%d", c.MaxVMs, c.CPUs, c.MemoryMB)
	}
	if c.EnableGpuPartition == nil || !*c.EnableGpuPartition {
		t.Fatalf("EnableGpuPartition 默认应为 true")
	}
	if c.AutoCreateGameDisk == nil || !*c.AutoCreateGameDisk {
		t.Fatalf("AutoCreateGameDisk 默认应为 true")
	}
	if c.SoftResetAllUserTemp == nil || !*c.SoftResetAllUserTemp {
		t.Fatalf("SoftResetAllUserTemp 默认应为 true")
	}
	if c.ImagesRoot != filepath.Join(c.VMRoot, "images") || c.SessionsRoot != filepath.Join(c.VMRoot, "sessions") {
		t.Fatalf("派生目录错误: %q %q", c.ImagesRoot, c.SessionsRoot)
	}
	if c.PoolStatePath != filepath.Join(c.VMRoot, "pool.json") {
		t.Fatalf("pool.json 默认路径错误: %q", c.PoolStatePath)
	}
	if len(c.Pools) != 1 || c.Pools[0].PrewarmCount != 2 {
		t.Fatalf("默认池错误: %#v", c.Pools)
	}
	if c.GuestCredentialConfigured() {
		t.Fatalf("默认不应配置 guest 凭据")
	}
	if c.TaskEnabled == nil || !*c.TaskEnabled {
		t.Fatalf("TaskEnabled 默认应为 true")
	}
	if c.TaskPollSeconds != 5 {
		t.Fatalf("TaskPollSeconds 默认值错误: %d", c.TaskPollSeconds)
	}

	if err := c.Normalize(); err != nil {
		t.Fatalf("重复 Normalize 失败: %v", err)
	}
	if *c.PrewarmCount != 2 || len(c.Pools) != 1 {
		t.Fatalf("重复 Normalize 不应改变默认值: prewarm=%d pools=%d", *c.PrewarmCount, len(c.Pools))
	}
}

func TestNormalizeTaskDisabled(t *testing.T) {
	c := baseConfig(t)
	c.TaskEnabled = boolPtr(false)
	if err := c.Normalize(); err != nil {
		t.Fatalf("Normalize 失败: %v", err)
	}
	if c.TaskEnabled == nil || *c.TaskEnabled {
		t.Fatalf("显式 TaskEnabled=false 应保留: %#v", c.TaskEnabled)
	}
	if c.TaskPollSeconds != 5 {
		t.Fatalf("TaskPollSeconds 默认值错误: %d", c.TaskPollSeconds)
	}
}

func TestNormalizeExplicitZeroPrewarm(t *testing.T) {
	c := baseConfig(t)
	c.PrewarmCount = intPtr(0)
	if err := c.Normalize(); err != nil {
		t.Fatalf("Normalize 失败: %v", err)
	}
	if *c.PrewarmCount != 0 || c.Pools[0].PrewarmCount != 0 {
		t.Fatalf("显式 0 预热应保留: prewarm=%d pool=%d", *c.PrewarmCount, c.Pools[0].PrewarmCount)
	}
}

func TestNormalizeValidation(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"prewarm>max", func(c *Config) { c.MaxVMs = 2; c.PrewarmCount = intPtr(3) }, "PrewarmCount"},
		{"bad image", func(c *Config) { c.ImageID = "../evil" }, "ImageID"},
		{"bad game", func(c *Config) { c.GameID = "a/b" }, "GameID"},
		{"bad control url", func(c *Config) { c.ControlURL = "ftp://x" }, "ControlURL"},
		{"partial guest cred", func(c *Config) { c.GuestUser = "admin" }, "GuestPassword"},
		{"bad maxvms", func(c *Config) { c.MaxVMs = 999 }, "MaxVMs"},
		{"bad boot timeout", func(c *Config) { c.BootTimeoutSeconds = 5 }, "BootTimeoutSeconds"},
		{"bad listen addr", func(c *Config) { c.ListenOn = "not-a-host-port" }, "ListenOn"},
		{"bad listen port", func(c *Config) { c.ListenOn = "127.0.0.1:0" }, "ListenOn"},
		{"listen port out of range", func(c *Config) { c.ListenOn = "127.0.0.1:70000" }, "ListenOn"},
		{"public listen without token", func(c *Config) { c.ListenOn = "0.0.0.0:18093" }, "APIToken"},
		{"bad task poll seconds", func(c *Config) { c.TaskPollSeconds = 301 }, "TaskPollSeconds"},
		{"negative task poll seconds", func(c *Config) { c.TaskPollSeconds = -1 }, "TaskPollSeconds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := baseConfig(t)
			tt.mutate(&c)
			err := c.Normalize()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("期望错误包含 %q，实际 %v", tt.want, err)
			}
		})
	}
}

func TestNormalizePools(t *testing.T) {
	c := baseConfig(t)
	c.MaxVMs = 4
	c.Pools = []PoolConfig{
		{GameID: "a", PrewarmCount: 1},
		{GameID: "b", PrewarmCount: 1},
	}
	if err := c.Normalize(); err != nil {
		t.Fatalf("Normalize 失败: %v", err)
	}
	if c.Pools[0].ImageID != c.ImageID || c.Pools[1].ImageID != c.ImageID {
		t.Fatalf("池 ImageID 未回填: %#v", c.Pools)
	}

	c = baseConfig(t)
	c.Pools = []PoolConfig{{GameID: "a", PrewarmCount: 1}, {GameID: "a", PrewarmCount: 1}}
	if err := c.Normalize(); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复池应报错，实际 %v", err)
	}

	c = baseConfig(t)
	c.MaxVMs = 2
	c.Pools = []PoolConfig{{GameID: "a", PrewarmCount: 2}, {GameID: "b", PrewarmCount: 2}}
	if err := c.Normalize(); err == nil || !strings.Contains(err.Error(), "PrewarmCount 之和") {
		t.Fatalf("预热水位总和超限应报错，实际 %v", err)
	}
}

func TestGuestCredentialFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cred.json")
	if err := os.WriteFile(path, []byte(`{"username":"cgadmin","password":"s3cret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := baseConfig(t)
	c.GuestCredentialFile = path
	if err := c.Normalize(); err != nil {
		t.Fatalf("Normalize 失败: %v", err)
	}
	user, pass, err := c.GuestCredential()
	if err != nil || user != "cgadmin" || pass != "s3cret" {
		t.Fatalf("读取凭据失败: %q/%q/%v", user, pass, err)
	}

	c = baseConfig(t)
	c.GuestCredentialFile = filepath.Join(dir, "missing.json")
	if err := c.Normalize(); err != nil {
		t.Fatalf("Normalize 失败: %v", err)
	}
	if _, _, err := c.GuestCredential(); err == nil {
		t.Fatal("缺失凭据文件应报错")
	}
}

func TestLoadExampleYAML(t *testing.T) {
	var c Config
	if err := conf.Load("../../etc/node-agent.yaml", &c); err != nil {
		t.Fatalf("加载示例配置失败: %v", err)
	}
	if err := c.Normalize(); err != nil {
		t.Fatalf("示例配置 Normalize 失败: %v", err)
	}
	if c.NodeID != "node-1" || c.MaxVMs != 8 {
		t.Fatalf("示例配置字段错误: %q %d", c.NodeID, c.MaxVMs)
	}
	if c.EnableGpuPartition == nil || !*c.EnableGpuPartition {
		t.Fatalf("示例配置应启用 GPU-P")
	}
}
