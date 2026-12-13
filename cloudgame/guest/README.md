# Windows 客户机脚本（guest）

面向 GPU-P 虚拟机 / 本机会话**内部**的 PowerShell 5.1 脚本：会话软重置、agent 安装、黄金镜像准备。
与宿主机侧的 [`host-windows/`](../host-windows/README.md)、[`vm-pool/`](../vm-pool/README.md) 分工明确：

```
宿主机 node-agent
  ├─ vm-pool/Reset-SessionVm.ps1   # 关机、删/建差分盘、等心跳
  └─ PowerShell Direct ──> guest/reset-session.ps1   # 不重启的会话级清理
guest/install-agent.ps1 + guest/prepare-golden.ps1   # 制作镜像时执行一次
```

运行时序与指标见 [`../docs/node-runtime.md`](../docs/node-runtime.md)（软重置 <3s、硬重置 <40s、池命中首帧 <5s），

> 所有脚本都带 `#Requires -RunAsAdministrator`，`-DryRun` 演练同样需要管理员上下文；
> 计划任务/客户机脚本请用「管理员身份运行」的 PowerShell，不要在普通会话里预览完就以为已经验证。
客户机清单见 [`../docs/host-setup.md`](../docs/host-setup.md) 第 4 节。

## 1. 脚本清单

| 文件 | 作用 | 需要管理员 | 会修改系统 | 退出码 |
|---|---|---|---|---|
| `reset-session.ps1` | 软重置：停白名单进程、清临时文件、复位分辨率、重启 cg-agent | 是 | 是（杀进程/删临时文件，必须 `-Confirm` 或 `-DryRun`） | 0/1 |
| `install-agent.ps1` | 复制 agent 到 `C:\cg\agent`、写 `agent.args`、注册登录任务 `CgAgent` | 是 | 是（写文件、建计划任务） | 异常用 `throw`（非 0） |
| `prepare-golden.ps1` | 黄金镜像准备：电源/更新/GameBar/屏保/分辨率/游戏用户/自动登录/装 agent/清临时文件/sysprep 前检查清单（`-CheckOnly`）/可选 sysprep | 是 | 是（注册表、用户、关机） | 0/1（sysprep 会关机） |

所有 `.ps1` 均为 **UTF-8 with BOM + CRLF**，中文注释/日志在 Windows PowerShell 5.1 下才能正确显示。
脚本不安装第三方模块、不访问网络，只用 Windows 自带 cmdlet。

## 2. 执行顺序

### 2.1 制作黄金镜像（每台模板一次）

```powershell
# 管理员 PowerShell（客户机内）
cd C:\cg\guest        # 或从仓库 cloudgame\guest 拷入

# 1) 先演练，确认清单
powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -DryRun

# 2) 正式执行：建游戏用户 + 装 agent（先不启用自动登录）
powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -Profile 1080p60 -CreateUser -AgentSource D:\build\agent\Release -SkipSysprep

# 3) 手工确认自动登录是否真的需要；需要时再加（明文风险见第 6 节）
powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -AutoLogin -AutoLoginPassword 'ChangeMe-2026' -Confirm

# 4) 重启，用游戏账号登录后再跑一次，让 HKCU 项（屏保/GameBar）落到该用户
powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -Profile 1080p60 -SkipAgent

# 5) 发布前自检（只读，失败项退出码 1），全绿再往下
powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -CheckOnly

# 6) 装游戏、首启更新、关机固化；需要发布模板时再执行
powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -Profile 1080p60 -SkipAgent -Sysprep -Confirm
```

> `prepare-golden.ps1` 会以子进程调用同目录的 `install-agent.ps1`；两者必须在同一目录。
> 自动登录在 `sysprep /generalize` 后可能被清理，部署后需要重配或改用无明文方案。

### 2.2 sysprep 前自检清单（-CheckOnly）

`prepare-golden.ps1 -CheckOnly` 只读执行下面这组检查：不写注册表、不建用户、不装 agent、不清理、
不 sysprep、不写报告；有失败项退出码 1。`-Sysprep` 前也会自动跑同一份清单，**有失败项会拦下**。

| 检查项 | 通过标准 | 典型修复 |
|---|---|---|
| 系统版本 / 系统盘空间 | 完整安装的 Windows；系统盘 ≥10GB | 清理或扩容 |
| GPU 适配器 | `Win32_VideoController` 里有 NVIDIA 卡且状态 OK | 宿主机跑 `New-GameVm.ps1 -DriverCopyOnly` |
| GPU-P 驱动 DLL | `nvapi64.dll`、`nvcuda.dll`、`nvEncodeAPI64.dll`、`nvml.dll` 齐全 | 重跑驱动复制（关机状态下） |
| nvidia-smi / 驱动版本 | 能读到 `driver_version`，且与宿主机一致 | 重跑驱动复制；客户机不要装官方驱动包 |
| cg-agent | `C:\cg\agent\cg-agent.exe` 存在 | `install-agent.ps1 -Source <构建输出>` |
| 计划任务 | 存在 `CgAgent` 且状态可查 | 重跑 `install-agent.ps1` |
| guest 重置脚本 | `C:\cg\reset-session.ps1` 存在 | 从仓库 `guest\reset-session.ps1` 复制 |
| 显示模式 | 当前分辨率 = 档位；刷新率已锁定 | 显示设置 / NVIDIA 控制面板；HDR 无法脚本化 |
| 挂起的重启 / 更新服务 | 无 RebootRequired / CBS / PendingFileRename 标记 | 先重启完成更新，再 sysprep |
| 游戏账户 / 自动登录 | 本地账号存在；自动登录未启用或已知会被清掉 | `-CreateUser`；部署后重配自动登录 |
| sysprep 历史 | `GeneralizationState` 未到 3 次 generalize 上限 | 用干净快照重做，别在同一台机器反复跑 |

- `-SkipChecks` 可以跳过清单强跑 `-Sysprep`，**不推荐**：问题会拖到发布后才暴露。
- `-DryRun` 下清单照跑（只读）：建议先 `-DryRun` 看要改什么，再 `-CheckOnly` 看环境是否达标。
- `-CheckOnly` 与 `-Sysprep` / `-AutoLogin` 互斥（自检不写系统、不关机）。

### 2.3 会话回收（每局结束）

由宿主机调用，不需要在客户机里手工执行：

```powershell
# 宿主机（node-agent 也是这条路径）
$cred = Get-Credential
powershell -ExecutionPolicy Bypass -File .\vm-pool\Reset-SessionVm.ps1 -VMName CG-01 -Mode Soft -GuestCredential $cred -Confirm
```

等价于在客户机内执行：

```powershell
powershell -ExecutionPolicy Bypass -File C:\cg\reset-session.ps1 -SessionId s-001 -Profile 1080p60 -Confirm
```

> **注意**：`../docs/node-runtime.md` 里的示例 `& 'C:\cg\reset-session.ps1' -SessionId $using:sessionId` 少了 `-Confirm`；
> 本实现把「杀进程/删文件」视为破坏性操作，自动化路径必须补 `-Confirm`（`vm-pool/Reset-SessionVm.ps1` 已经代传）。

## 3. 参数速查

### reset-session.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-SessionId` | 必填 | 会话标识；日志文件名只保留字母数字与 `._-` |
| `-AgentExe` | `C:\cg\agent\cg-agent.exe` | agent 可执行文件（绝对路径） |
| `-Profile` | `1080p60` | `1080p60`=1920x1080、`2k60`=2560x1440、`4k144`=3840x2160 |
| `-PolicyPath` | `C:\cg\reset-policy.json` | 白名单；不存在时用内置默认 |
| `-LogRoot` | `C:\cg\logs` | 结果 JSON 目录 |
| `-SessionRoot` | `C:\cg\sessions\current` | 会话临时目录（只删临时子项） |
| `-TaskName` | `CgAgent` | agent 计划任务名；不存在则直接起进程 |
| `-CloseTimeoutSec` | 2 | CloseMainWindow 后等待自行退出的秒数 |
| `-AgentReadyTimeoutSec` | 10 | agent 重启后等待就绪的秒数 |
| `-AllUserTemp` | 关 | 额外清理 `C:\Users\*\AppData\Local\Temp`（见第 7 节） |
| `-SkipDisplay` | 关 | 不碰分辨率 |
| `-DryRun` | 关 | 只打印计划，不杀/不删/不重启/不写日志 |
| `-Confirm` | 关 | 真正的破坏性执行必须加；否则脚本直接报错 |

### install-agent.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-Source` | 必填 | `cg-agent.exe` 或整个构建输出目录（**推荐目录**，带上 DLL） |
| `-Args` | 空 | 默认启动参数，写入 `agent.args`；参数名实际是 `-Arguments`，`-Args` 是别名（`$args` 是 PowerShell 自动变量） |
| `-User` | 当前登录用户 | 计划任务运行账号，必须是可交互登录的本机账号 |
| `-TargetDir` | `C:\cg\agent` | 安装目录 |
| `-TaskName` | `CgAgent` | 计划任务名 |
| `-AgentExeName` | `cg-agent.exe` | 安装后的文件名 |
| `-RunLevel` | `Highest` | `Highest` 要求账号在本机管理员组；失败自动回退 `Limited` |
| `-RestartCount` | 3 | 任务失败后的重启次数（0=不重启） |
| `-RestartIntervalMinutes` | 1 | 重启间隔 |
| `-StartNow` | 关 | 立刻启动并自检进程是否出现 |
| `-DryRun` | 关 | 只打印复制/写入/注册内容 |
| `-Confirm` | 关 | 覆盖安装时允许结束正在运行的旧 agent |

### prepare-golden.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-Profile` | `1080p60` | 目标分辨率档位 |
| `-User` | `cgplayer` | 本地游戏账号名 |
| `-CreateUser` | 关 | 创建无密码、密码永不过期的本地用户并加入 Users |
| `-MakeUserAdmin` | 关 | 配合 `-CreateUser` 加入 Administrators（仅在游戏/agent 需要提权时） |
| `-AutoLogin` | 关 | 控制台自动登录；必须同时给 `-AutoLoginPassword` 和 `-Confirm` |
| `-AutoLoginPassword` | 空 | 明文密码（写入注册表 `DefaultPassword`） |
| `-Sysprep` | 关 | 最后执行 `sysprep /generalize /oobe /shutdown /quiet` 并关机；必须 `-Confirm` |
| `-SkipSysprep` | 关 | 明确不执行 sysprep（与 `-Sysprep` 互斥） |
| `-CheckOnly` | 关 | 只跑 sysprep 前检查清单（只读，不写报告），有失败项退出 1；与 `-Sysprep`/`-AutoLogin` 互斥 |
| `-SkipChecks` | 关 | 跳过 sysprep 前检查清单（不推荐；默认失败项会拦住 `-Sysprep`） |
| `-AgentSource` / `-AgentArgs` | 空 | 透传给 `install-agent.ps1`；不填则跳过 agent 安装 |
| `-SkipAgent` / `-SkipCleanup` / `-SkipDisplay` / `-SkipUpdatePolicy` | 关 | 跳过对应步骤 |
| `-LogRoot` | `C:\cg\logs` | 报告目录 `prepare-golden.json` |
| `-DryRun` | 关 | 只打印，不写注册表/不建用户/不清理/不 sysprep |
| `-Confirm` | 关 | 确认自动登录、sysprep，以及覆盖安装时结束旧 agent |

## 4. 日志与返回码

| 文件 | 何时写 | 内容 |
|---|---|---|
| `C:\cg\logs\reset-<sessionId>.json` | `reset-session.ps1` 非 `-DryRun` | 阶段耗时、结束的进程、清理项、保留/失败项、display 与 agent 状态、失败/警告、总耗时 |
| `C:\cg\logs\prepare-golden.json` | `prepare-golden.ps1` 非 `-DryRun` | 每一步 已设置/已存在/跳过/警告/失败、清理统计、汇总计数、检查清单（`checks` / `checkCounts` / `sysprepChecksSkipped`） |
| `C:\cg\agent\agent.args` | `install-agent.ps1` | agent 默认命令行参数（UTF-8 无 BOM，单行） |

`reset-<sessionId>.json` 结构（字段稳定，node-agent 可直接解析）：

```json
{
  "schemaVersion": 1,
  "sessionId": "s-001",
  "host": "CG-01",
  "operator": "CG-01\\cgadmin",
  "profile": "1080p60",
  "dryRun": false,
  "policySource": "C:\\cg\\reset-policy.json",
  "agentExe": "C:\\cg\\agent\\cg-agent.exe",
  "agentPid": 4242,
  "display": { "state": "完成", "detail": "已复位到 1920x1080；刷新率 60Hz 需由 NVIDIA 控制面板锁定" },
  "startedAt": "2026-12-13T12:00:00.0000000+08:00",
  "finishedAt": "2026-12-13T12:00:00.5000000+08:00",
  "durationMs": 500,
  "result": "ok",
  "steps": [ { "Name": "清理临时文件", "State": "完成", "Milliseconds": 120, "Note": "..." } ],
  "stoppedProcesses": [ { "Name": "steam", "Id": 1234, "Method": "Stop-Process -Force" } ],
  "skippedProcesses": [ { "Name": "explorer", "Id": 888, "Reason": "受保护进程名单" } ],
  "cleanedItems": [ { "Path": "C:\\Users\\cgplayer\\AppData\\Local\\Temp", "Mode": "临时目录", "RemovedFiles": 12, "RemovedDirs": 3, "Preserved": 0, "Skipped": 1, "State": "完成", "Detail": "1 项删除失败（被占用或权限不足）" } ],
  "skippedItems": [ { "Path": "...", "Reason": "文件被占用" } ],
  "failures": [ { "Step": "启动 cg-agent", "Target": "...", "Reason": "..." } ],
  "warnings": [ "..." ]
}
```

返回码：`reset-session.ps1` 有失败项返回 1、否则 0；`prepare-golden.ps1` 有「失败」项返回 1（两者在 `-DryRun` 下始终返回 0，便于先演练）；
`install-agent.ps1` 与 `vm-pool/Reset-SessionVm.ps1` 用 `throw` 中断（未处理异常 → 退出码 1）。

## 5. 重置白名单 `C:\cg\reset-policy.json`

文件可选。不存在时用脚本内置的常见游戏/启动器/浏览器与受保护名单；存在时**追加**到内置默认（`protectedProcesses` 取并集，内置项不会被移除）。

```json
{
  "killProcesses": ["steam", "steamwebhelper", "MyGame-Win64-Shipping", "chrome"],
  "protectedProcesses": ["cg-agent", "explorer", "MyAntiCheatService"],
  "cleanPaths": ["%TEMP%", "%LOCALAPPDATA%\\Temp", "D:\\GamesCache\\tmp"],
  "sessionTempNames": ["tmp", "cache", "logs"],
  "sessionTempExtensions": [".tmp", ".log", ".dmp"]
}
```

规则：

- 进程名大小写不敏感，可带或不带 `.exe`；同一进程只处理一次。
- 与 `protectedProcesses` 冲突的项会被忽略；`cg-agent` 永远不进入普通杀进程列表。
- `cleanPaths` 支持环境变量；`C:\cg\sessions\current` 由脚本固定加入且始终按「会话临时目录」规则过滤。
- JSON 解析失败会**直接报错中止**（不会悄悄退回内置白名单），避免带病重置；文件为空则警告后使用内置默认。

## 6. 安全边界（重要）

### 6.1 进程

只结束白名单内、且同时满足以下条件的进程：

1. 不在受保护名单（explorer、dwm、lsass、svchost、Hyper-V 集成服务、Defender、cg-agent 等）；
2. 不在会话 0（服务/系统进程）；
3. 可执行文件不在 `%SystemRoot%` 下；
4. 不是当前脚本本身，也不在调用方父进程链上（PowerShell Direct / WinRM 的 `wsmprovhost` 等）。

读不到路径的进程会被跳过并记入 `skippedProcesses`，不会一律强杀。

### 6.2 文件

- 只清 `cleanPaths`、`%TEMP%`、`%LOCALAPPDATA%\Temp`、回收站，以及 `C:\cg\sessions\current` 下**名字/扩展名匹配**的临时项。
- 会话目录里 `.vhdx`/`.vhd`、`state.json`、`meta.json` 永远保留；差分盘不会被本脚本删除（硬重置在宿主机侧做）。
- 删除单个文件失败会记入 `skippedItems` 并给出原因；目录无法枚举才算失败。

### 6.3 系统与凭据

- 不修改注册表、防火墙、UAC、Defender、执行策略、驱动。
- 不访问网络，不下载任何东西。
- PowerShell Direct 凭据由调用方传入（`Get-Credential`/DPAPI/凭据管理器），本脚本不落盘任何密码。
- `agent.args` 是明文文件：不要写长期令牌；`install-agent.ps1` 检测到 `token` 会告警。

### 6.4 自动登录的明文风险

`prepare-golden.ps1 -AutoLogin` 会把密码以明文写进：

```
HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon
  AutoAdminLogon   = "1"
  DefaultUserName  = "cgplayer"
  DefaultPassword  = "<明文>"   <-- 任何管理员/离线挂载磁盘/注册表转储都能读到
```

替代方案（脚本头部也有说明）：

1. **推荐**：不启用自动登录，由 node-agent 通过 PowerShell Direct 拉起会话/以服务身份托管；
2. Sysinternals Autologon：密码存 LSA secret（仍可读，但不在注册表明文）；
3. 组策略 / Intune 首选项统一托管自动登录，密码在凭据系统中轮换；
4. Windows Server + RDS 会话集合，按用户会话托管；
5. 域环境用受限服务账号 + 组策略登录脚本，并限制登录到指定机器。

无论如何都不要用域管理员/运营账号做自动登录；用完把 `AutoAdminLogon` 置 0 并删除 `DefaultPassword`。

## 7. 已知限制

| 限制 | 说明 / 规避 |
|---|---|
| 客户端 Windows 没有 `Set-DisplayResolution` | 只写警告并跳过；用 NVIDIA 控制面板/显示设置固定分辨率，并关闭 HDR 与动态刷新率 |
| 刷新率无法脚本化 | `Set-DisplayResolution` 只能改分辨率；60/144Hz 必须在镜像里锁定 |
| PS Direct 账号的 `%TEMP%` 可能不是游戏用户的 | 以游戏用户执行，或加 `-AllUserTemp`，或在镜像里让 agent 以该用户运行 |
| 回收站按执行账号清空 | PS Direct 以哪个账号登录就清哪个账号的回收站；账号不一致时回收站清理可能“没效果”，`-AllUserTemp` 也不覆盖他人回收站 |
| `C:\cg` 目录权限 | 管理员创建的 `C:\cg` 默认只给 Users 读/执行；agent 若要写 `C:\cg\logs`，用 `icacls C:\cg\logs /grant "<用户>:(OI)(CI)M"` 单独授权 |
| HKCU 项只对执行用户生效 | `prepare-golden.ps1` 需在游戏用户会话里再跑一次；README 第 2 节已写 |
| agent 没有本地健康端口 | 就绪判定 = 进程存活（若 `agent.args`/`agent.json` 出现 `--health-port`，会自动做 TCP 探测） |
| 受反作弊保护的进程可能杀不掉 | 记录失败并退出 1，由 node-agent 转硬重置；不要靠加白名单硬杀 |
| `sysprep` 有 3 次 generalize 上限 | 每次发布前用干净快照；失败看 `C:\Windows\System32\Sysprep\Panther\setuperr.log` |
| `sysprep` 可能清理自动登录/个性化 | 部署后重配自动登录，或用 `unattend.xml` 的 AutoLogon 段 |

## 8. 验证状态

**本仓库在 macOS 上开发，没有 Windows PowerShell**，因此：

- 所有脚本已用 PowerShell 7.7.1 的 `[Parser]::ParseFile` 做**真实语法解析**（0 错误）；
- 已用 PowerShell 7.7.1 + mock 的 Windows cmdlet 跑通：`reset-session.ps1 -DryRun` 与临时目录实跑（清理/保留/失败计数、日志 JSON）、
  `install-agent.ps1`（复制、`agent.args`、计划任务参数）、`prepare-golden.ps1 -DryRun`、`vm-pool/Reset-SessionVm.ps1` 的 Soft/Hard 演练与安全拒绝分支；
- 已用静态检查确认没有 PS7 专有语法（`??`、`?.`、三元、`-AsHashtable`、`&&`、`||` 等），`.ps1` 为 UTF-8 BOM + CRLF。

- 本次新增的 `-CheckOnly` / sysprep 前检查清单部分：已做括号与引号平衡检查、UTF-8 BOM + CRLF 复核，
  但**尚未在 Windows PowerShell 5.1 实跑**；上线前按下面第 9 条验证。

**仍需在 Windows PowerShell 5.1 实测**（在 Windows 10/11 或 Server 2022 的客户机里）：

1. `reset-session.ps1 -SessionId test -DryRun` → 计划正确、无报错；
2. 打开一个记事本 + 一个白名单游戏 → `-Confirm` 实跑 → 进程被结束、`explorer`/`cg-agent` 不受影响；
3. 在 `%TEMP%` 与 `C:\cg\sessions\current` 放临时文件与假 `disk.vhdx` → 只删临时项；
4. 计划任务存在/不存在两种情况下各跑一次，确认 agent 10 秒内就绪；
5. 故意改坏 `reset-policy.json` → 确认直接报错而不是继续；
6. `install-agent.ps1 -Source <目录> -User <账号> -StartNow` → 登录任务生成、进程起来、重启后仍自动启动；
7. `prepare-golden.ps1` 全流程后重启，确认无屏保/锁屏/GameBar、分辨率正确；
8. 若启用自动登录，确认 `AutoAdminLogon=1` 且能用该账号进入桌面（仅测试机）；
9. `prepare-golden.ps1 -CheckOnly`：未装 agent 时应报「cg-agent 已安装」失败并退出 1；装好后应全绿退出 0，且不写 `C:\cg\logs\prepare-golden.json`；
10. 清单有失败项时 `-Sysprep -Confirm` 应被拦下（汇总里 sysprep 步骤为失败），`-SkipChecks` 才会强跑。

## 9. 与 node-agent 的接口

```
guest 脚本路径（镜像内）：C:\cg\reset-session.ps1
调用方式：PowerShell Direct（Invoke-Command -VMName <vm> -Credential <guest admin>）
参数：-SessionId <id> -Profile <1080p60|2k60|4k144> -Confirm [-DryRun]
成功：退出码 0，日志 result=ok
失败：退出码 1，日志 result=failed，failures[] 给出 Step/Target/Reason
```

`vm-pool/Reset-SessionVm.ps1` 已经把「调 guest 脚本 + 解析退出码 + 打印耗时」封装好；node-agent 只需调用封装脚本并维护池状态。

## 10. 故障排查

| 现象 | 排查 |
|---|---|
| 软重置退出码 1，失败项是「启动 cg-agent」 | 看 `C:\cg\agent\agent.args`、agent 自身日志、DLL 是否齐全；第一次部署先跑 `install-agent.ps1 -StartNow` |
| agent 起不来但计划任务存在 | `Get-ScheduledTaskInfo CgAgent` 看 LastTaskResult；确认 `-User` 已登录（任务只在登录后触发） |
| 分辨率没复位 | 客户机是客户端 Windows，没有 `Set-DisplayResolution`；手工锁定，或换 Server 系统 |
| 临时文件删不掉 | 正常（服务/杀软占用）；看日志 `skippedItems`，不要为此放宽白名单 |
| 日志没生成 | 检查 `-LogRoot` 权限与磁盘空间；`-DryRun` 不写日志是设计行为 |
| JSON 解析失败 | 用 `Get-Content C:\cg\reset-policy.json` 确认是合法 JSON、UTF-8；修好或删除文件用内置默认 |

## 11. 相关文档

- [`../docs/node-runtime.md`](../docs/node-runtime.md)：池状态机、软/硬重置指标、差分盘布局
- [`../docs/host-setup.md`](../docs/host-setup.md)：宿主机与客户机清单、档位与验收
- [`../host-windows/README.md`](../host-windows/README.md)：宿主机预检/调优/建 VM
- [`../vm-pool/README.md`](../vm-pool/README.md)：主机侧重置封装与手工验证
