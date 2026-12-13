package hyperv

import (
	"context"
	"encoding/base64"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
)

type fakeRunner struct {
	mu      sync.Mutex
	ops     []string
	scripts []string
	outputs []string
	errs    []error
	block   bool
}

func (f *fakeRunner) Run(ctx context.Context, op, script string) (string, error) {
	f.mu.Lock()
	f.ops = append(f.ops, op)
	f.scripts = append(f.scripts, script)
	idx := len(f.ops) - 1
	var out string
	if idx < len(f.outputs) {
		out = f.outputs[idx]
	}
	var err error
	if idx < len(f.errs) {
		err = f.errs[idx]
	}
	block := f.block
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return out, err
}

func (f *fakeRunner) snapshot() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ops...), append([]string(nil), f.scripts...)
}

func newTestClient(f *fakeRunner) *Client {
	return NewWithRunner(f, ClientOptions{
		CommandTimeout:   2 * time.Second,
		BootTimeout:      200 * time.Millisecond,
		BootPollInterval: 10 * time.Millisecond,
	})
}

func TestEncodeCommand(t *testing.T) {
	script := "Write-Output '中文'"
	encoded := encodeCommand(script)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw)%2 != 0 {
		t.Fatalf("UTF-16LE 长度应为偶数: %d", len(raw))
	}
	u := make([]uint16, len(raw)/2)
	for i := range u {
		u[i] = uint16(raw[i*2]) | uint16(raw[i*2+1])<<8
	}
	if got := string(utf16.Decode(u)); got != script {
		t.Fatalf("解码结果不一致: %q", got)
	}
}

func TestCreateScriptGPU(t *testing.T) {
	f := &fakeRunner{outputs: []string{"created cg-1"}}
	c := newTestClient(f)
	spec := VMSpec{
		Name: "cg-1", L0Path: `C:\cg\images\img\system.vhdx`,
		L1Path: `C:\cg\images\img\games\g.vhdx`,
		L2Path: `C:\cg\sessions\cg-1\disk.vhdx`,
		CPUs:   8, MemoryMB: 16384, SwitchName: "Default Switch", EnableGPU: true,
	}
	if err := c.Create(context.Background(), spec); err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	_, scripts := f.snapshot()
	if len(scripts) != 1 {
		t.Fatalf("脚本数错误: %d", len(scripts))
	}
	s := scripts[0]
	for _, want := range []string{
		"New-VHD -Path $l2 -ParentPath $l1 -Differencing",
		"New-VM -Name $vmName -Generation 2",
		"Set-VMProcessor -VMName $vmName -Count $cpuCount",
		"Set-VMMemory -VMName $vmName -DynamicMemoryEnabled $false",
		"Add-VMGpuPartitionAdapter -VMName $vmName",
		"CheckpointType Disabled",
		"Start-VM -Name $vmName",
		"HighMemoryMappedIoSpace 34359738368",
		"Remove-VM -Name $vmName -Force",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("创建脚本缺少 %q\n%s", want, s)
		}
	}

	// 关闭 AllUserTemp 时仍必须带 -Confirm，但不能带 -AllUserTemp。
	f2 := &fakeRunner{outputs: []string{"soft-reset-ok"}}
	c2 := newTestClient(f2)
	if err := c2.SoftReset(context.Background(), SoftResetRequest{
		VMName: "cg-1", ScriptPath: `C:\cg\reset-session.ps1`, SessionID: "s-1",
		GuestUser: "cgadmin", GuestPassword: "secret", AllUserTemp: false,
	}); err != nil {
		t.Fatalf("SoftReset(no AllUserTemp) 失败: %v", err)
	}
	_, scripts2 := f2.snapshot()
	if !strings.Contains(scripts2[0], "$allUserTemp = $false") || strings.Contains(scripts2[0], "$allUserTemp = $true") {
		t.Fatalf("AllUserTemp=false 时脚本变量错误\n%s", scripts2[0])
	}
	if !strings.Contains(scripts2[0], "'-SessionId', $sid, '-Confirm'") {
		t.Fatalf("软重置必须带 -Confirm\n%s", scripts2[0])
	}
}

func TestCreateScriptWithoutGPUAndQuoting(t *testing.T) {
	f := &fakeRunner{outputs: []string{"created"}}
	c := newTestClient(f)
	spec := VMSpec{Name: "cg-1'; Remove-Item -Recurse C:\\", L0Path: "l0", L1Path: "l1", L2Path: "l2", CPUs: 1, MemoryMB: 512, SwitchName: "s", EnableGPU: false}
	if err := c.Create(context.Background(), spec); err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	_, scripts := f.snapshot()
	s := scripts[0]
	if strings.Contains(s, "Add-VMGpuPartitionAdapter") {
		t.Fatalf("关闭 GPU 时不应挂 GPU-P 适配器\n%s", s)
	}
	if !strings.Contains(s, "'cg-1''; Remove-Item -Recurse C:\\'") {
		t.Fatalf("单引号未转义\n%s", s)
	}
}

// TestCreateScriptProtectsExistingVM 创建脚本不能回滚删除非本次创建的虚拟机/磁盘：
// pool.json 丢失或名称冲突时必须报错退出，而不是把同名实例连盘一起删掉。
func TestCreateScriptProtectsExistingVM(t *testing.T) {
	f := &fakeRunner{outputs: []string{"created cg-1"}}
	c := newTestClient(f)
	err := c.Create(context.Background(), VMSpec{
		Name: "cg-1", L0Path: "l0", L1Path: "l1", L2Path: "l2",
		CPUs: 1, MemoryMB: 512, SwitchName: "s", EnableGPU: false,
	})
	if err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	_, scripts := f.snapshot()
	s := scripts[0]
	for _, want := range []string{
		"$createdVm = $false",
		"$createdDisk = $false",
		"VM already exists: ",
		"if ($createdVm) {",
		"if ($createdDisk) {",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("创建脚本缺少 %q\n%s", want, s)
		}
	}
}

func TestStateHeartbeatList(t *testing.T) {
	f := &fakeRunner{outputs: []string{"Running", "OK", "cg-a|Running\r\ncg-b|Off\r\n", "NotOK: No Contact", "NotExist"}}
	c := newTestClient(f)
	state, err := c.State(context.Background(), "cg-a")
	if err != nil || state != "Running" {
		t.Fatalf("State = %q, %v", state, err)
	}
	ok, err := c.Heartbeat(context.Background(), "cg-a")
	if err != nil || !ok {
		t.Fatalf("Heartbeat = %v, %v", ok, err)
	}
	infos, err := c.List(context.Background(), "cg-")
	if err != nil || len(infos) != 2 || infos[0].Name != "cg-a" || infos[1].State != "Off" {
		t.Fatalf("List = %#v, %v", infos, err)
	}
	ok, err = c.Heartbeat(context.Background(), "cg-a")
	if err != nil || ok {
		t.Fatalf("NotOK 应返回 false: %v, %v", ok, err)
	}
	ok, err = c.Heartbeat(context.Background(), "cg-a")
	if err != nil || ok {
		t.Fatalf("NotExist 应返回 false: %v, %v", ok, err)
	}
}

func TestSoftReset(t *testing.T) {
	f := &fakeRunner{outputs: []string{"soft-reset-ok"}}
	c := newTestClient(f)
	if err := c.SoftReset(context.Background(), SoftResetRequest{VMName: "cg-1", ScriptPath: `C:\cg\reset-session.ps1`}); err == nil || !strings.Contains(err.Error(), "guest 凭据") {
		t.Fatalf("缺少凭据应报中文错误，实际 %v", err)
	}
	err := c.SoftReset(context.Background(), SoftResetRequest{
		VMName: "cg-1", ScriptPath: `C:\cg\reset-session.ps1`, SessionID: "s-1",
		GuestUser: "cgadmin", GuestPassword: "p@ss'word", AllUserTemp: true,
	})
	if err != nil {
		t.Fatalf("SoftReset 失败: %v", err)
	}
	_, scripts := f.snapshot()
	s := scripts[0]
	for _, want := range []string{
		"Invoke-Command -VMName $vmName",
		"ConvertTo-SecureString 'p@ss''word'",
		"-SessionId', $sid, '-Confirm'",
		"$guestArgs += '-AllUserTemp'",
		"reset-session.ps1 exit code",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("软重置脚本缺少 %q\n%s", want, s)
		}
	}
}

func TestHardResetFlow(t *testing.T) {
	f := &fakeRunner{outputs: []string{
		"stopped",                               // stop
		"off",                                   // wait off
		`ok|C:\cg\images\img\games\actual.vhdx`, // validate session disk (actual parent wins)
		"removed",                               // remove disk
		"created",                               // ensure diff
		"started",                               // start
		"OK",                                    // heartbeat for WaitBoot
	}}
	c := newTestClient(f)
	err := c.HardReset(context.Background(), HardResetRequest{VMName: "cg-1", L1Path: "l1", L2Path: "l2"})
	if err != nil {
		t.Fatalf("HardReset 失败: %v", err)
	}
	ops, scripts := f.snapshot()
	want := []string{"停止虚拟机 cg-1", "等待虚拟机 cg-1 关机", "校验会话盘 l2", "删除差分盘 l2", "准备差分盘 l2", "启动虚拟机 cg-1", "探测虚拟机 cg-1 心跳"}
	if len(ops) != len(want) {
		t.Fatalf("操作序列长度错误: %#v", ops)
	}
	for i := range want {
		if ops[i] != want[i] {
			t.Fatalf("操作序列错误，第 %d 个 = %q，期望 %q", i, ops[i], want[i])
		}
	}
	validationScript := scripts[2]
	for _, wantPart := range []string{"VhdType", "ParentPath", "Differencing"} {
		if !strings.Contains(validationScript, wantPart) {
			t.Fatalf("磁盘校验脚本缺少 %q\n%s", wantPart, validationScript)
		}
	}
	if !strings.Contains(scripts[4], `$parent = 'C:\cg\images\img\games\actual.vhdx'`) {
		t.Fatalf("重建差分盘应使用磁盘实际父盘\n%s", scripts[4])
	}
}

func TestHardResetRejectsNonDifferencingDisk(t *testing.T) {
	f := &fakeRunner{
		outputs: []string{"stopped", "off"},
		errs:    []error{nil, nil, errors.New("Refusing to delete disk because VhdType is not Differencing: VhdType=Fixed")},
	}
	c := newTestClient(f)
	err := c.HardReset(context.Background(), HardResetRequest{VMName: "cg-1", L1Path: "l1", L2Path: "l2"})
	if err == nil || !strings.Contains(err.Error(), "校验会话盘") || !strings.Contains(err.Error(), "Differencing") {
		t.Fatalf("非差分盘应拒绝删除并给出清晰错误: %v", err)
	}
	ops, _ := f.snapshot()
	if len(ops) != 3 {
		t.Fatalf("校验失败后不应继续删除磁盘，操作序列: %#v", ops)
	}
}

func TestDestroyKeepsDiskWhenRequested(t *testing.T) {
	f := &fakeRunner{outputs: []string{"stopped", "off", "removed"}}
	c := newTestClient(f)
	if err := c.Destroy(context.Background(), "cg-1", "l2", false); err != nil {
		t.Fatalf("Destroy 失败: %v", err)
	}
	ops, _ := f.snapshot()
	if len(ops) != 3 {
		t.Fatalf("deleteDisk=false 不应删除磁盘，操作序列 %#v", ops)
	}
}

func TestWaitBootTimeout(t *testing.T) {
	f := &fakeRunner{outputs: []string{"NotOK", "NotOK", "NotOK", "NotOK", "NotOK", "NotOK", "NotOK", "NotOK"}}
	c := NewWithRunner(f, ClientOptions{CommandTimeout: time.Second, BootTimeout: 40 * time.Millisecond, BootPollInterval: 10 * time.Millisecond})
	err := c.WaitBoot(context.Background(), "cg-1")
	if err == nil || !strings.Contains(err.Error(), "开机就绪超时") || !strings.Contains(err.Error(), "Heartbeat") {
		t.Fatalf("WaitBoot 超时错误不清晰: %v", err)
	}
}

func TestCommandTimeout(t *testing.T) {
	f := &fakeRunner{block: true}
	c := NewWithRunner(f, ClientOptions{CommandTimeout: 20 * time.Millisecond, BootTimeout: time.Second, BootPollInterval: time.Second})
	start := time.Now()
	err := c.Start(context.Background(), "cg-1")
	if err == nil || !strings.Contains(err.Error(), "超时") {
		t.Fatalf("超时错误不清晰: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("超时未生效，耗时 %s", time.Since(start))
	}
}

func TestErrorWrapping(t *testing.T) {
	f := &fakeRunner{errs: []error{errors.New("Access denied")}}
	c := newTestClient(f)
	err := c.Start(context.Background(), "cg-1")
	if err == nil || !strings.Contains(err.Error(), "Hyper-V 操作失败") || !strings.Contains(err.Error(), "启动虚拟机 cg-1") {
		t.Fatalf("错误信息不清晰: %v", err)
	}
}

func TestPowerShellMissingBinary(t *testing.T) {
	p := &PowerShell{Path: filepath.Join(t.TempDir(), "no-such-powershell")}
	_, err := p.Run(context.Background(), "test", "Write-Output hi")
	if err == nil || !strings.Contains(err.Error(), "启动 PowerShell 失败") {
		t.Fatalf("缺少 powershell 应给出清晰错误: %v", err)
	}
}

func TestPSQuote(t *testing.T) {
	if got := psQuote("C:\\a'b"); got != "'C:\\a''b'" {
		t.Fatalf("psQuote = %q", got)
	}
}
