package pool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zeromicro/go-zero/core/logx"
)

const stateVersion = 1

// persistedState pool.json 的顶层结构。
type persistedState struct {
	Version   int       `json:"version"`
	NodeID    string    `json:"nodeId"`
	UpdatedAt time.Time `json:"updatedAt"`
	VMs       []*VM     `json:"vms"`
}

// sessionState sessions/<vm>/state.json 的分配信息。
type sessionState struct {
	VMName      string     `json:"vmName"`
	SessionID   string     `json:"sessionId,omitempty"`
	ImageID     string     `json:"imageId"`
	GameID      string     `json:"gameId"`
	State       string     `json:"state"`
	CreatedAt   time.Time  `json:"createdAt"`
	AllocatedAt *time.Time `json:"allocatedAt,omitempty"`
	Resets      int        `json:"resets"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

// acquireLock 创建 pool.json.lock，保证同一节点只有一个 node-agent 写者。
// 进程异常退出会留下锁文件；这是有意的 fail-fast，避免两个进程同时改 pool.json。
func (p *Pool) acquireLock() error {
	if err := os.MkdirAll(filepath.Dir(p.lockPath), 0o755); err != nil {
		return fmt.Errorf("创建池状态目录失败：%w", err)
	}
	f, err := os.OpenFile(p.lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("已有 node-agent 实例在运行（锁文件 %s 已存在）；如确认没有实例，请手动删除该锁文件后重试", p.lockPath)
		}
		return fmt.Errorf("创建池状态锁失败（%s）：%w", p.lockPath, err)
	}
	_, writeErr := fmt.Fprintf(f, "pid=%d\ntime=%s\n", os.Getpid(), p.now().Format(time.RFC3339))
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(p.lockPath)
		return fmt.Errorf("写入池状态锁失败：%v %v", writeErr, closeErr)
	}
	p.lockOwned = true
	return nil
}

// releaseLock 删除自己持有的锁文件。
func (p *Pool) releaseLock() {
	if !p.lockOwned {
		return
	}
	if err := os.Remove(p.lockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		logx.Errorf("删除池状态锁失败（%s）：%v", p.lockPath, err)
	}
	p.lockOwned = false
}

// loadState 加载并校验 pool.json；文件不存在视为空池。
func (p *Pool) loadState() error {
	data, err := os.ReadFile(p.opts.StatePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("读取池状态失败（%s）：%w", p.opts.StatePath, err)
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("池状态文件不是合法 JSON（%s）：%w", p.opts.StatePath, err)
	}
	if st.Version > stateVersion {
		return fmt.Errorf("池状态版本 %d 高于当前程序支持的 %d，请升级 node-agent", st.Version, stateVersion)
	}
	if st.NodeID != "" && st.NodeID != p.opts.NodeID {
		return fmt.Errorf("池状态属于节点 %s，与当前 NodeID %s 不一致；请确认配置或先清理 %s", st.NodeID, p.opts.NodeID, p.opts.StatePath)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, vm := range st.VMs {
		if vm == nil {
			continue
		}
		if err := p.validateLoadedVMLocked(vm); err != nil {
			return fmt.Errorf("池状态记录非法（%s）：%w", p.opts.StatePath, err)
		}
		// 上次进程退出时仍在 creating/resetting 的记录没有后台协程承接，
		// 直接转为 failed，由启动巡检销毁重建。
		if vm.State == StateCreating || vm.State == StateResetting {
			vm.State = StateFailed
			vm.LastError = "上次 node-agent 退出时虚拟机仍在创建/重置，启动后销毁重建"
		}
		if _, exists := p.vms[vm.Name]; exists {
			return fmt.Errorf("池状态中存在重复虚拟机：%s", vm.Name)
		}
		p.vms[vm.Name] = vm
	}
	logx.Infof("已加载池状态：%s（%d 台虚拟机）", p.opts.StatePath, len(p.vms))
	return nil
}

func (p *Pool) validateLoadedVMLocked(vm *VM) error {
	if !validID(vm.Name) || strings.ContainsAny(vm.Name, `/\`) {
		return fmt.Errorf("虚拟机名非法：%q", vm.Name)
	}
	if !validID(vm.ImageID) || !validID(vm.GameID) {
		return fmt.Errorf("虚拟机 %s 的 image/game 非法：%q/%q", vm.Name, vm.ImageID, vm.GameID)
	}
	switch vm.State {
	case StateCreating, StateReady, StateAllocated, StateResetting, StateFailed:
	default:
		return fmt.Errorf("虚拟机 %s 的状态未知：%q", vm.Name, vm.State)
	}
	expected := p.diskPath(vm.Name)
	if vm.DiffPath == "" {
		vm.DiffPath = expected
	} else if filepath.Clean(vm.DiffPath) != filepath.Clean(expected) {
		return fmt.Errorf("虚拟机 %s 的 diffPath 不在会话目录下（%q，期望 %q）", vm.Name, vm.DiffPath, expected)
	}
	if vm.CPUs <= 0 {
		vm.CPUs = p.opts.CPUs
	}
	if vm.MemoryMB <= 0 {
		vm.MemoryMB = p.opts.MemoryMB
	}
	return nil
}

// saveLocked 原子写 pool.json；调用方必须持有 p.mu。
func (p *Pool) saveLocked() error {
	if p.opts.StatePath == "" {
		return errors.New("池状态路径为空")
	}
	vms := make([]*VM, 0, len(p.vms))
	for _, vm := range p.vms {
		copyVM := *vm
		vms = append(vms, &copyVM)
	}
	sort.Slice(vms, func(i, j int) bool { return vms[i].Name < vms[j].Name })
	st := persistedState{Version: stateVersion, NodeID: p.opts.NodeID, UpdatedAt: p.now(), VMs: vms}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化池状态失败：%w", err)
	}
	if err := writeFileAtomic(p.opts.StatePath, data); err != nil {
		return fmt.Errorf("写入池状态文件失败（%s）：%w", p.opts.StatePath, err)
	}
	return nil
}

// writeFileAtomic 临时文件 + fsync + rename 原子替换，避免断电/强杀留下半截 JSON。
// 失败时清理临时文件，保证 pool.json 要么是旧内容、要么是新内容。
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	// fsync 后再 rename；否则断电时 rename 可能先落盘、数据仍在页缓存里。
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// persistLocked 落盘并记录错误；调用方必须持有 p.mu。
func (p *Pool) persistLocked() {
	if err := p.saveLocked(); err != nil {
		logx.Errorf("写入池状态失败：%v", err)
	}
}

// writeSessionStateLocked 写 sessions/<vm>/state.json；调用方必须持有 p.mu。
func (p *Pool) writeSessionStateLocked(vm *VM) {
	if vm == nil {
		return
	}
	dir := p.sessionDir(vm.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logx.Errorf("创建会话目录失败（%s）：%v", dir, err)
		return
	}
	data, err := json.MarshalIndent(sessionState{
		VMName:      vm.Name,
		SessionID:   vm.SessionID,
		ImageID:     vm.ImageID,
		GameID:      vm.GameID,
		State:       vm.State,
		CreatedAt:   vm.CreatedAt,
		AllocatedAt: vm.AllocatedAt,
		Resets:      vm.Resets,
		UpdatedAt:   p.now(),
	}, "", "  ")
	if err != nil {
		logx.Errorf("序列化会话状态失败（%s）：%v", vm.Name, err)
		return
	}
	if err := writeFileAtomic(filepath.Join(dir, "state.json"), data); err != nil {
		logx.Errorf("写入会话状态失败（%s）：%v", vm.Name, err)
	}
}

// removeSessionDir 删除会话目录（差分盘已由 Hyper-V 侧删除）。
func (p *Pool) removeSessionDir(vmName string) {
	dir := p.sessionDir(vmName)
	if err := os.RemoveAll(dir); err != nil {
		logx.Errorf("删除会话目录失败（%s）：%v", dir, err)
	}
}
