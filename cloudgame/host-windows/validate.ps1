<#
.SYNOPSIS
    云游戏宿主机交付验收：输出 JSON 报告 + 人读表格，退出码 0/1。

.DESCRIPTION
    只读检查，不修改系统。检查项：
      1. agent / player 可执行文件是否存在（可显式指定，也可在构建目录里自动找）
      2. signaling 端口（默认 8443）TCP 可达性，以及本机监听进程
      3. GPU 编码会话（nvidia-smi encoder.stats）
      4. 显示模式（分辨率 / 刷新率，按 -Profile 判定）
      5. PCIe 链路（Gen / 宽度）
      6. 网卡链路带宽（按档位要求）
      7. 电源计划
      8. Hyper-V / GPU-P / DDA 状态（可选 -VmName 校验具体 VM）

    退出码：
      0  所有必检项通过（允许 WARN）
      1  存在 FAIL
      2  脚本自身异常

.PARAMETER Profile
    交付档位：1080p60 / 2k60 / 4k144，决定期望分辨率、刷新率与网卡带宽门槛。

.PARAMETER SignalingHost
    signaling 服务地址，默认 127.0.0.1。

.PARAMETER SignalingPort
    signaling 服务端口，默认 8443。

.PARAMETER AgentPath
    agent 可执行文件完整路径；不填则自动在构建目录中查找。

.PARAMETER PlayerPath
    player 可执行文件完整路径；不填则自动在构建目录中查找。

.PARAMETER SearchRoot
    构建产物搜索根目录；默认从本脚本位置向上推出仓库根。

.PARAMETER VmName
    可选：校验指定 GPU-P / DDA 虚拟机的分区与设备状态。

.PARAMETER OutputPath
    JSON 报告输出路径，默认脚本同目录 validate-report.json。

.PARAMETER TcpTimeoutMs
    TCP 连接超时（毫秒），默认 2000。

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\validate.ps1

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\validate.ps1 -Profile 4k144 -VmName CG-01 -AgentPath 'D:\build\agent\Release\cloudgame-agent.exe'
#>
[CmdletBinding()]
param(
    [ValidateSet('1080p60', '2k60', '4k144')]
    [string]$Profile = '1080p60',
    [string]$SignalingHost = '127.0.0.1',
    [int]$SignalingPort = 8443,
    [string]$AgentPath = '',
    [string]$PlayerPath = '',
    [string]$SearchRoot = '',
    [string]$VmName = '',
    [string]$OutputPath = '',
    [int]$TcpTimeoutMs = 2000
)

$ErrorActionPreference = 'Continue'
$script:Results = New-Object System.Collections.ArrayList

$profileTable = @{
    '1080p60' = @{ Width = 1920; Height = 1080; Hz = 60; LinkGbps = 1.0; NeedPcie4 = $false }
    '2k60'    = @{ Width = 2560; Height = 1440; Hz = 60; LinkGbps = 1.0; NeedPcie4 = $false }
    '4k144'   = @{ Width = 3840; Height = 2160; Hz = 144; LinkGbps = 2.5; NeedPcie4 = $true }
}
$target = $profileTable[$Profile]

# ============================================================
# 辅助函数
# ============================================================

function Test-IsAdmin {
    try {
        $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
        $principal = New-Object Security.Principal.WindowsPrincipal($identity)
        return $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    } catch {
        return $false
    }
}

function Get-TextWidth {
    param([string]$Text)
    if ([string]::IsNullOrEmpty($Text)) { return 0 }
    $width = 0
    foreach ($ch in $Text.ToCharArray()) {
        $code = [int][char]$ch
        if (($code -ge 0x1100 -and $code -le 0x115F) -or
            ($code -ge 0x2E80 -and $code -le 0xA4CF) -or
            ($code -ge 0xAC00 -and $code -le 0xD7A3) -or
            ($code -ge 0xF900 -and $code -le 0xFAFF) -or
            ($code -ge 0xFE30 -and $code -le 0xFE6F) -or
            ($code -ge 0xFF00 -and $code -le 0xFF60) -or
            ($code -ge 0xFFE0 -and $code -le 0xFFE6)) {
            $width += 2
        } else {
            $width += 1
        }
    }
    return $width
}

function Format-Cell {
    param([string]$Text, [int]$Width)
    if ($null -eq $Text) { $Text = '' }
    $clean = $Text -replace '[\r\n\t]+', ' '
    while ($clean.Length -gt 0 -and (Get-TextWidth $clean) -gt $Width) {
        $clean = $clean.Substring(0, $clean.Length - 1)
    }
    $pad = $Width - (Get-TextWidth $clean)
    if ($pad -lt 0) { $pad = 0 }
    return ($clean + (' ' * $pad))
}

function Add-Result {
    param(
        [Parameter(Mandatory = $true)][string]$Item,
        [Parameter(Mandatory = $true)][ValidateSet('PASS', 'WARN', 'FAIL', 'SKIP')][string]$Status,
        [string]$Detail = '',
        [string]$Fix = ''
    )
    $null = $script:Results.Add([PSCustomObject]@{
        Item   = $Item
        Status = $Status
        Detail = $Detail
        Fix    = $Fix
    })
}

function Write-ResultTable {
    $wItem = 20
    $wStatus = 6
    $wDetail = 70
    $header = (Format-Cell '检查项' $wItem) + ' ' + (Format-Cell '状态' $wStatus) + ' ' + (Format-Cell '详情' $wDetail)
    Write-Host $header -ForegroundColor Cyan
    Write-Host ('-' * (Get-TextWidth $header)) -ForegroundColor DarkGray
    foreach ($row in $script:Results) {
        $color = 'Gray'
        if ($row.Status -eq 'PASS') { $color = 'Green' }
        if ($row.Status -eq 'WARN') { $color = 'Yellow' }
        if ($row.Status -eq 'FAIL') { $color = 'Red' }
        if ($row.Status -eq 'SKIP') { $color = 'DarkGray' }
        $line = (Format-Cell $row.Item $wItem) + ' ' + (Format-Cell $row.Status $wStatus) + ' ' + (Format-Cell $row.Detail $wDetail)
        Write-Host $line -ForegroundColor $color
    }
}

function Get-NvidiaSmiPath {
    $candidates = New-Object System.Collections.ArrayList
    $cmd = Get-Command 'nvidia-smi.exe' -ErrorAction SilentlyContinue
    if ($cmd) { $null = $candidates.Add($cmd.Source) }
    if ($env:ProgramFiles) {
        $null = $candidates.Add((Join-Path $env:ProgramFiles 'NVIDIA Corporation\NVSMI\nvidia-smi.exe'))
    }
    foreach ($path in $candidates) {
        if ($path -and (Test-Path -LiteralPath $path)) { return $path }
    }
    return $null
}

function Test-TcpPort {
    param([string]$TargetHost, [int]$Port, [int]$TimeoutMs = 2000)
    $client = New-Object System.Net.Sockets.TcpClient
    try {
        $async = $client.BeginConnect($TargetHost, $Port, $null, $null)
        if (-not $async.AsyncWaitHandle.WaitOne($TimeoutMs, $false)) { return $false }
        $client.EndConnect($async)
        return $true
    } catch {
        return $false
    } finally {
        try { $client.Close() } catch { }
    }
}

function Find-Executable {
    param(
        [string]$ExplicitPath,
        [string[]]$Names,
        [string[]]$Roots
    )
    if (-not [string]::IsNullOrWhiteSpace($ExplicitPath)) {
        if (Test-Path -LiteralPath $ExplicitPath) { return (Resolve-Path -LiteralPath $ExplicitPath).Path }
        return ''
    }
    foreach ($root in $Roots) {
        if (-not $root) { continue }
        if (-not (Test-Path -LiteralPath $root)) { continue }
        foreach ($name in $Names) {
            try {
                $hit = Get-ChildItem -LiteralPath $root -Filter $name -Recurse -File -Depth 6 -ErrorAction SilentlyContinue | Select-Object -First 1
                if ($hit) { return $hit.FullName }
            } catch {
                continue
            }
        }
    }
    return ''
}

function Get-LinkSpeedGbps {
    param([string]$LinkSpeed)
    if ([string]::IsNullOrWhiteSpace($LinkSpeed)) { return 0 }
    $g = [regex]::Match($LinkSpeed, '([\d\.]+)\s*Gbps')
    if ($g.Success) { return [double]$g.Groups[1].Value }
    $m = [regex]::Match($LinkSpeed, '([\d\.]+)\s*Mbps')
    if ($m.Success) { return [double]$m.Groups[1].Value / 1000 }
    return 0
}

# ============================================================
# 0. 环境准备
# ============================================================

$isAdmin = Test-IsAdmin

if ([string]::IsNullOrWhiteSpace($OutputPath)) {
    $OutputPath = Join-Path $PSScriptRoot 'validate-report.json'
}

$repoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$roots = @()
if (-not [string]::IsNullOrWhiteSpace($SearchRoot)) {
    $roots += $SearchRoot
} else {
    $roots += (Join-Path $repoRoot 'cloudgame')
    $roots += (Join-Path $repoRoot 'build-agent\Release')
    $roots += (Join-Path $repoRoot 'cloudgame\build-agent\Release')
    $roots += (Join-Path $repoRoot 'build\agent\Release')
    $roots += (Join-Path $repoRoot 'build\player\Release')
    $roots += $repoRoot
}

Write-Host ''
Write-Host '云游戏宿主机交付验收' -ForegroundColor White
Write-Host ('主机：{0}    时间：{1}' -f $env:COMPUTERNAME, (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray
Write-Host ('档位：{0}（期望 {1}x{2}@{3}Hz，网卡 ≥ {4} Gbps）    信令：{5}:{6}' -f $Profile, $target.Width, $target.Height, $target.Hz, $target.LinkGbps, $SignalingHost, $SignalingPort) -ForegroundColor Gray

# ============================================================
# 1. agent / player 可执行文件
# ============================================================

$agentFound = Find-Executable -ExplicitPath $AgentPath -Names @('cloudgame-agent.exe', 'agent.exe', 'cg-agent.exe') -Roots $roots
if ($agentFound) {
    $item = Get-Item -LiteralPath $agentFound -ErrorAction SilentlyContinue
    $sizeMb = 0
    $stamp = ''
    if ($item) { $sizeMb = [math]::Round($item.Length / 1MB, 1); $stamp = $item.LastWriteTime.ToString('yyyy-MM-dd HH:mm') }
    Add-Result -Item 'agent 可执行文件' -Status 'PASS' -Detail ('{0}（{1} MB，{2}）' -f $agentFound, $sizeMb, $stamp)
} else {
    Add-Result -Item 'agent 可执行文件' -Status 'FAIL' -Detail '未找到 cloudgame-agent.exe / agent.exe' -Fix '在仓库根执行 cmake -S cloudgame/agent -B build-agent 后 cmake --build build-agent --config Release，或用 -AgentPath 指定'
}

$playerFound = Find-Executable -ExplicitPath $PlayerPath -Names @('cloudgame-player.exe', 'player.exe', 'cg-player.exe') -Roots $roots
if ($playerFound) {
    $item = Get-Item -LiteralPath $playerFound -ErrorAction SilentlyContinue
    $sizeMb = 0
    $stamp = ''
    if ($item) { $sizeMb = [math]::Round($item.Length / 1MB, 1); $stamp = $item.LastWriteTime.ToString('yyyy-MM-dd HH:mm') }
    Add-Result -Item 'player 可执行文件' -Status 'PASS' -Detail ('{0}（{1} MB，{2}）' -f $playerFound, $sizeMb, $stamp)
} else {
    Add-Result -Item 'player 可执行文件' -Status 'FAIL' -Detail '未找到 cloudgame-player.exe / player.exe' -Fix '同上构建 player，或用 -PlayerPath 指定'
}

# ============================================================
# 2. signaling 端口
# ============================================================

$portOpen = Test-TcpPort -TargetHost $SignalingHost -Port $SignalingPort -TimeoutMs $TcpTimeoutMs
if ($portOpen) {
    $listenerText = ''
    try {
        $listeners = @(Get-NetTCPConnection -LocalPort $SignalingPort -State Listen -ErrorAction Stop)
        if ($listeners.Count -gt 0) {
            $pids = @()
            foreach ($listener in $listeners) { $pids += $listener.OwningProcess }
            $pidTexts = @()
            foreach ($procId in ($pids | Select-Object -Unique)) {
                $proc = Get-Process -Id $procId -ErrorAction SilentlyContinue
                if ($proc) { $pidTexts += ('{0}({1})' -f $proc.ProcessName, $procId) }
            }
            if ($pidTexts.Count -gt 0) { $listenerText = '；监听进程：' + ($pidTexts -join '、') }
        }
    } catch {
        $listenerText = ''
    }
    Add-Result -Item '信令端口' -Status 'PASS' -Detail ('{0}:{1} 可连接{2}' -f $SignalingHost, $SignalingPort, $listenerText)
} else {
    Add-Result -Item '信令端口' -Status 'FAIL' -Detail ('{0}:{1} 连接失败（{2}ms 超时）' -f $SignalingHost, $SignalingPort, $TcpTimeoutMs) -Fix '启动 signaling：cd app/signaling 后 go run . -f etc/signaling.yaml；确认 8443 未被防火墙拦截'
}

# ============================================================
# 3. GPU 编码会话
# ============================================================

$smiPath = Get-NvidiaSmiPath
if ($null -eq $smiPath) {
    Add-Result -Item 'GPU 编码会话' -Status 'FAIL' -Detail '未找到 nvidia-smi.exe' -Fix '安装 NVIDIA 驱动；nvidia-smi 通常在 %ProgramFiles%\NVIDIA Corporation\NVSMI'
} else {
    $sessionCount = -1
    try {
        $encLines = @(& $smiPath --query-gpu=encoder.stats.sessionCount,encoder.stats.averageFps --format=csv,noheader 2>$null)
        if ($LASTEXITCODE -eq 0 -and $encLines.Count -gt 0) {
            $encText = ([string]$encLines[0]).Trim()
            if ($encText -match 'not supported|N/A|Unknown') {
                Add-Result -Item 'GPU 编码会话' -Status 'SKIP' -Detail ('驱动不支持 encoder.stats 查询（{0}）' -f $encText) -Fix '升级到 552+ 驱动；或开一路 agent 后用任务管理器 GPU > Video Encode 观察'
            } else {
                $first = ([string]$encText.Split(',')[0]).Trim()
                if ($first -match '\d+') { $sessionCount = [int]$Matches[0] }
                if ($sessionCount -gt 0) {
                    Add-Result -Item 'GPU 编码会话' -Status 'PASS' -Detail ('当前 {0} 路编码（{1}）' -f $sessionCount, $encText)
                } else {
                    Add-Result -Item 'GPU 编码会话' -Status 'WARN' -Detail ('当前 0 路编码（{0}），agent 未在推流' -f $encText) -Fix '启动 agent 并建立会话后复跑；若已推流仍为 0，说明 agent 没走到 NVENC 分支'
                }
            }
        } else {
            Add-Result -Item 'GPU 编码会话' -Status 'FAIL' -Detail ('nvidia-smi 查询失败（退出码 {0}）' -f $LASTEXITCODE) -Fix '确认驱动正常、nvidia-smi 可执行'
        }
    } catch {
        Add-Result -Item 'GPU 编码会话' -Status 'FAIL' -Detail ('查询异常：{0}' -f $_.Exception.Message) -Fix '重装/升级驱动后重试'
    }

    $pcieOk = $false
    try {
        $pcieLines = @(& $smiPath --query-gpu=pcie.link.gen.current,pcie.link.width.current,pcie.link.gen.max,pcie.link.width.max --format=csv,noheader 2>$null)
        if ($LASTEXITCODE -eq 0 -and $pcieLines.Count -gt 0) {
            $fields = @(([string]$pcieLines[0]).Split(','))
            if ($fields.Count -ge 4) {
                $genCur = ([string]$fields[0]).Trim()
                $widthCur = ([string]$fields[1]).Trim()
                $genMax = ([string]$fields[2]).Trim()
                $widthMax = ([string]$fields[3]).Trim()
                $pcieOk = $true
                $genNum = 0
                $widthNum = 0
                if ($genCur -match '\d+') { $genNum = [int]$Matches[0] }
                if ($widthCur -match '\d+') { $widthNum = [int]$Matches[0] }
                $detail = ('当前 Gen{0} x{1}（上限 Gen{2} x{3}）' -f $genCur, $widthCur, $genMax, $widthMax)
                if ($genCur -match 'N/A') {
                    Add-Result -Item 'PCIe 链路' -Status 'WARN' -Detail ('空闲降速（上限 Gen{0} x{1}）' -f $genMax, $widthMax) -Fix '有负载时复测；上限低于 Gen4 x16 时 4K144 采集回读会受限'
                } elseif ($target.NeedPcie4 -and ($genNum -lt 4 -or $widthNum -lt 16)) {
                    Add-Result -Item 'PCIe 链路' -Status 'WARN' -Detail ($detail + '，4K144 建议 Gen4 x16') -Fix '4K144 NV12 回读约 1.8GB/s；换 CPU 直连 x16 槽，或改用 GPU 内直送避免回读'
                } elseif ($widthNum -lt 8) {
                    Add-Result -Item 'PCIe 链路' -Status 'FAIL' -Detail $detail -Fix '链路宽度不足：检查插槽共享、转接卡、主板 PCIe 拆分设置'
                } else {
                    Add-Result -Item 'PCIe 链路' -Status 'PASS' -Detail $detail
                }
            }
        }
    } catch {
        $pcieOk = $false
    }
    if (-not $pcieOk) {
        Add-Result -Item 'PCIe 链路' -Status 'SKIP' -Detail '当前驱动不支持 pcie.link 查询'
    }
}

# ============================================================
# 4. 显示模式
# ============================================================

$activeController = $null
$videoControllers = @()
try {
    $videoControllers = @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction Stop)
} catch {
    $videoControllers = @()
}
foreach ($vc in $videoControllers) {
    if ($vc.CurrentHorizontalResolution -and [int]$vc.CurrentHorizontalResolution -gt 0) {
        if ($vc.Name -and $vc.Name -match 'NVIDIA') { $activeController = $vc; break }
        if ($null -eq $activeController) { $activeController = $vc }
    }
}
if ($null -eq $activeController) {
    Add-Result -Item '显示模式' -Status 'FAIL' -Detail '没有活动显示输出（分辨率 0x0）' -Fix '插 HDMI 假负载或装虚拟显示器驱动；无输出时 Desktop Duplication 采集直接失败'
} else {
    $curW = [int]$activeController.CurrentHorizontalResolution
    $curH = [int]$activeController.CurrentVerticalResolution
    $curHz = [int]$activeController.CurrentRefreshRate
    $detail = ('{0}x{1}@{2}Hz（{3}）' -f $curW, $curH, $curHz, (($activeController.Name -replace '\s+', ' ').Trim()))
    $sizeOk = ($curW -eq $target.Width -and $curH -eq $target.Height)
    $hzOk = ($curHz -ge $target.Hz)
    if ($sizeOk -and $hzOk) {
        Add-Result -Item '显示模式' -Status 'PASS' -Detail $detail
    } elseif ($sizeOk -and (-not $hzOk)) {
        Add-Result -Item '显示模式' -Status 'WARN' -Detail ($detail + ('，期望 {0}Hz' -f $target.Hz)) -Fix ('NVIDIA 控制面板 > 更改分辨率 锁定 {0}Hz；确认 DP1.4/HDMI2.1 线材与显示器支持该模式' -f $target.Hz)
    } else {
        Add-Result -Item '显示模式' -Status 'FAIL' -Detail ($detail + ('，期望 {0}x{1}@{2}Hz' -f $target.Width, $target.Height, $target.Hz)) -Fix '固定到档位分辨率与刷新率；关 HDR/动态刷新率，避免采集格式变化'
    }
}

# ============================================================
# 5. 网卡链路带宽
# ============================================================

$adapters = @()
try {
    $adapters = @(Get-NetAdapter -Physical -ErrorAction Stop | Where-Object { $_.Status -eq 'Up' })
} catch {
    $adapters = @()
}
if ($adapters.Count -eq 0) {
    Add-Result -Item '网卡链路' -Status 'WARN' -Detail '未发现 Up 状态的物理网卡' -Fix '确认串流网卡已连接；服务器用 Get-NetAdapter 手动确认'
} else {
    $bestSpeed = 0.0
    $bestName = ''
    foreach ($adapter in $adapters) {
        $speed = Get-LinkSpeedGbps -LinkSpeed ([string]$adapter.LinkSpeed)
        if ($speed -gt $bestSpeed) {
            $bestSpeed = $speed
            $bestName = [string]$adapter.Name
        }
    }
    $detail = ('{0}：{1} Gbps（{2} 个活动网卡）' -f $bestName, $bestSpeed, $adapters.Count)
    if ($bestSpeed -ge $target.LinkGbps) {
        Add-Result -Item '网卡链路' -Status 'PASS' -Detail $detail
    } else {
        Add-Result -Item '网卡链路' -Status 'FAIL' -Detail ($detail + ('，{0} 要求 ≥ {1} Gbps' -f $Profile, $target.LinkGbps)) -Fix '换 2.5G/10G 网卡与交换机；为多路和突发留 10 倍余量'
    }
}

# ============================================================
# 6. 电源计划
# ============================================================

try {
    $planLine = ((powercfg /getactivescheme 2>$null) -join ' ').Trim()
    $guidMatch = [regex]::Match($planLine, '[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}')
    $planGuid = ''
    if ($guidMatch.Success) { $planGuid = $guidMatch.Value.ToLower() }
    $planName = '未知方案'
    if ($planGuid -eq '8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c') { $planName = '高性能' }
    if ($planGuid -eq 'e9a42b02-d5df-448d-aa00-03f14749eb61') { $planName = '卓越性能' }
    if ($planGuid -eq '381b4222-f694-41f0-9685-ff5bb260df2e') { $planName = '平衡' }
    if ($planGuid -eq 'a1841308-3541-4fab-bc81-f71556f20b4a') { $planName = '节能' }
    if ($planName -eq '高性能' -or $planName -eq '卓越性能') {
        Add-Result -Item '电源计划' -Status 'PASS' -Detail $planName
    } else {
        Add-Result -Item '电源计划' -Status 'FAIL' -Detail ($planName + '（未切到高性能/卓越性能）') -Fix '运行 configure-host.ps1，或 powercfg /setactive 到卓越性能'
    }
} catch {
    Add-Result -Item '电源计划' -Status 'SKIP' -Detail ('查询失败：{0}' -f $_.Exception.Message)
}

# ============================================================
# 7. Hyper-V / GPU-P / DDA
# ============================================================

$hypervisorPresent = $false
try {
    $cs = Get-CimInstance -ClassName Win32_ComputerSystem -ErrorAction Stop
    $hypervisorPresent = [bool]$cs.HypervisorPresent
} catch {
    $hypervisorPresent = $false
}

$hvModule = $null -ne (Get-Command 'Get-VM' -ErrorAction SilentlyContinue)
if (-not $isAdmin) {
    Add-Result -Item 'Hyper-V/GPU-P' -Status 'SKIP' -Detail '需要管理员权限才能查询虚拟机与 GPU 分区' -Fix '以管理员身份重跑本脚本'
} elseif (-not $hvModule) {
    Add-Result -Item 'Hyper-V/GPU-P' -Status 'WARN' -Detail ('Hyper-V 模块不可用（hypervisor={0}）' -f $hypervisorPresent) -Fix '单实例不需要 Hyper-V；多开需启用 Microsoft-Hyper-V-All 并重启'
} elseif ([string]::IsNullOrWhiteSpace($VmName)) {
    $vmCount = 0
    try { $vmCount = @(Get-VM -ErrorAction Stop).Count } catch { $vmCount = 0 }
    $partitionableCount = 0
    try { $partitionableCount = @(Get-VMHostPartitionableGpu -ErrorAction Stop).Count } catch { $partitionableCount = 0 }
    Add-Result -Item 'Hyper-V/GPU-P' -Status 'PASS' -Detail ('hypervisor 已运行；VM {0} 台；可分区 GPU {1} 个' -f $vmCount, $partitionableCount) -Fix '用 -VmName 校验具体 VM 的 GPU 分区参数'
} else {
    $vm = $null
    try { $vm = Get-VM -Name $VmName -ErrorAction Stop } catch { $vm = $null }
    if ($null -eq $vm) {
        Add-Result -Item 'Hyper-V/GPU-P' -Status 'FAIL' -Detail ('虚拟机不存在：{0}' -f $VmName) -Fix '用 gpu-p/New-GameVm.ps1 创建，或确认 -VmName 拼写'
    } else {
        $stateText = [string]$vm.State
        if ($stateText -eq 'Running') {
            Add-Result -Item 'VM 状态' -Status 'PASS' -Detail ('{0}：{1}' -f $VmName, $stateText)
        } else {
            Add-Result -Item 'VM 状态' -Status 'WARN' -Detail ('{0}：{1}' -f $VmName, $stateText) -Fix ('验收时启动 VM：Start-VM -Name ' + $VmName)
        }

        $gpuAdapters = @()
        try { $gpuAdapters = @(Get-VMGpuPartitionAdapter -VMName $VmName -ErrorAction Stop) } catch { $gpuAdapters = @() }
        $ddaDevices = @()
        if (Get-Command 'Get-VMAssignableDevice' -ErrorAction SilentlyContinue) {
            try { $ddaDevices = @(Get-VMAssignableDevice -VMName $VmName -ErrorAction Stop) } catch { $ddaDevices = @() }
        }

        if ($gpuAdapters.Count -gt 0) {
            Add-Result -Item 'GPU 分区' -Status 'PASS' -Detail ('GPU-P 分区 {0} 个' -f $gpuAdapters.Count)

            # GuestControlledCacheTypes / Low(High)MemoryMappedIoSpace 是 Set-VM 的属性，
            # 部分 Hyper-V 版本不在 VM 对象上暴露，读不到时只提示、不判失败。
            $guestControlled = $null
            $lowBytes = $null
            $highBytes = $null
            if ($vm.PSObject.Properties.Match('GuestControlledCacheTypes').Count -gt 0) { $guestControlled = $vm.GuestControlledCacheTypes }
            if ($vm.PSObject.Properties.Match('LowMemoryMappedIoSpace').Count -gt 0) { $lowBytes = $vm.LowMemoryMappedIoSpace }
            if ($vm.PSObject.Properties.Match('HighMemoryMappedIoSpace').Count -gt 0) { $highBytes = $vm.HighMemoryMappedIoSpace }

            if ($null -ne $lowBytes -and $null -ne $highBytes) {
                $lowGB = [math]::Round([double]$lowBytes / 1GB, 2)
                $highGB = [math]::Round([double]$highBytes / 1GB, 2)
                $detail = ('GuestControlledCacheTypes={0}；LowMMIO={1}GB；HighMMIO={2}GB' -f $guestControlled, $lowGB, $highGB)
                if ($guestControlled -eq $true -and $lowGB -ge 1 -and $highGB -ge 32) {
                    Add-Result -Item 'GPU 分区参数' -Status 'PASS' -Detail $detail
                } else {
                    Add-Result -Item 'GPU 分区参数' -Status 'WARN' -Detail ($detail + '，参数不达标') -Fix 'Set-VM -Name <VM> -GuestControlledCacheTypes $true -LowMemoryMappedIoSpace 1GB -HighMemoryMappedIoSpace 32GB（这组参数属于 Set-VM，不是 Set-VMGpuPartitionAdapter）'
                }
            } else {
                Add-Result -Item 'GPU 分区参数' -Status 'SKIP' -Detail '当前 Hyper-V 模块未在 VM 对象上暴露 MMIO 属性' -Fix '执行 Get-VM <名称> | Format-List *Cache*,*Mapped* 手动确认：应为 True / 1GB / 32GB'
            }
        } elseif ($ddaDevices.Count -gt 0) {
            $detail = ('DDA 独占设备 {0} 个：{1}' -f $ddaDevices.Count, (($ddaDevices | ForEach-Object { $_.LocationPath }) -join '，'))
            Add-Result -Item 'GPU 直通' -Status 'PASS' -Detail $detail
        } else {
            Add-Result -Item 'GPU 直通' -Status 'FAIL' -Detail ('{0} 未挂载 GPU-P 分区或 DDA 设备' -f $VmName) -Fix 'GPU-P：Add-VMGpuPartitionAdapter；DDA：Add-VMAssignableDevice（需 Server + 专业卡）'
        }

        $checkpointType = ''
        try { $checkpointType = [string](Get-VM -Name $VmName -ErrorAction Stop).CheckpointType } catch { $checkpointType = '' }
        if ($checkpointType -eq 'Disabled') {
            Add-Result -Item 'VM 检查点' -Status 'PASS' -Detail '已禁用（GPU-P/DDA 不支持快照）'
        } else {
            Add-Result -Item 'VM 检查点' -Status 'WARN' -Detail ('CheckpointType={0}' -f $checkpointType) -Fix 'Set-VM -Name <VM> -CheckpointType Disabled；GPU 分区不能从检查点恢复'
        }

        $dynamicMemory = $null
        try { $dynamicMemory = (Get-VMMemory -VMName $VmName -ErrorAction Stop).DynamicMemoryEnabled } catch { $dynamicMemory = $null }
        if ($dynamicMemory -eq $false) {
            Add-Result -Item 'VM 内存' -Status 'PASS' -Detail '固定内存（动态内存已关闭）'
        } elseif ($null -ne $dynamicMemory) {
            Add-Result -Item 'VM 内存' -Status 'WARN' -Detail '动态内存开启，编码负载下会抖动' -Fix 'Set-VMMemory -VMName <VM> -DynamicMemoryEnabled $false'
        }
    }
}

# ============================================================
# 汇总 + JSON
# ============================================================

$passCount = 0
$warnCount = 0
$failCount = 0
$skipCount = 0
foreach ($row in $script:Results) {
    if ($row.Status -eq 'PASS') { $passCount++ }
    if ($row.Status -eq 'WARN') { $warnCount++ }
    if ($row.Status -eq 'FAIL') { $failCount++ }
    if ($row.Status -eq 'SKIP') { $skipCount++ }
}

Write-Host ''
Write-ResultTable
Write-Host ''
Write-Host ('汇总：PASS {0} / WARN {1} / FAIL {2} / SKIP {3}' -f $passCount, $warnCount, $failCount, $skipCount) -ForegroundColor White

$resultText = 'PASS'
if ($failCount -gt 0) { $resultText = 'FAIL' }

$checkList = @()
foreach ($row in $script:Results) {
    $checkList += [PSCustomObject]@{
        item   = $row.Item
        status = $row.Status
        detail = $row.Detail
        fix    = $row.Fix
    }
}

$report = [PSCustomObject]@{
    generatedAt = (Get-Date).ToString('s')
    host        = $env:COMPUTERNAME
    profile     = $Profile
    expected    = [PSCustomObject]@{
        width    = $target.Width
        height   = $target.Height
        hz       = $target.Hz
        linkGbps = $target.LinkGbps
    }
    signaling   = [PSCustomObject]@{
        host = $SignalingHost
        port = $SignalingPort
    }
    binaries    = [PSCustomObject]@{
        agent  = $agentFound
        player = $playerFound
    }
    vmName      = $VmName
    checks      = $checkList
    summary     = [PSCustomObject]@{
        pass   = $passCount
        warn   = $warnCount
        fail   = $failCount
        skip   = $skipCount
        result = $resultText
    }
}

try {
    $json = $report | ConvertTo-Json -Depth 6
    $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($OutputPath, $json, $utf8NoBom)
    Write-Host ('JSON 报告：{0}' -f $OutputPath) -ForegroundColor Gray
} catch {
    Write-Host ('写 JSON 报告失败：{0}' -f $_.Exception.Message) -ForegroundColor Yellow
}

$issues = @($script:Results | Where-Object { $_.Status -eq 'FAIL' })
if ($issues.Count -gt 0) {
    Write-Host ''
    Write-Host '必须修复的项：' -ForegroundColor Red
    foreach ($issue in $issues) {
        Write-Host ('  - {0}：{1}' -f $issue.Item, $issue.Fix) -ForegroundColor Red
    }
}

Write-Host ''
if ($failCount -gt 0) {
    Write-Host ('验收结论：不通过（{0} 项 FAIL）' -f $failCount) -ForegroundColor Red
    exit 1
} else {
    Write-Host ('验收结论：通过（WARN {0} 项，按需处理）' -f $warnCount) -ForegroundColor Green
    exit 0
}
