package hyperv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Runner 执行一段 PowerShell 脚本并返回 stdout；测试用假实现替换真实进程。
type Runner interface {
	// Run 执行脚本；op 仅用于错误信息。
	Run(ctx context.Context, op, script string) (string, error)
}

// PowerShell 调用 powershell.exe 执行 EncodedCommand。
type PowerShell struct {
	// Path powershell.exe 的可执行文件路径，默认 powershell.exe。
	Path string
}

// Run 实现 Runner。
func (p *PowerShell) Run(ctx context.Context, op, script string) (string, error) {
	path := strings.TrimSpace(p.Path)
	if path == "" {
		path = "powershell.exe"
	}
	args := []string{
		"-NoLogo",
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodeCommand(script),
	}
	cmd := exec.CommandContext(ctx, path, args...)
	stdout := &limitedBuffer{limit: 64 * 1024}
	stderr := &limitedBuffer{limit: 32 * 1024}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			detail := strings.TrimSpace(stderr.String())
			if detail == "" {
				detail = strings.TrimSpace(stdout.String())
			}
			if detail == "" {
				detail = "无错误输出"
			}
			return strings.TrimSpace(stdout.String()), fmt.Errorf("powershell 退出码 %d：%s", exitErr.ExitCode(), truncateRunes(detail, 2000))
		}
		return strings.TrimSpace(stdout.String()), fmt.Errorf("启动 PowerShell 失败（%s）：%w", path, err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// limitedBuffer 限制进程输出体积，避免虚拟机列表/错误输出撑爆内存。
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	s := b.buf.String()
	if b.truncated {
		s += "…（输出已截断）"
	}
	return s
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}
