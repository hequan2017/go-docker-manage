#Requires -RunAsAdministrator
<#
.SYNOPSIS
    云游戏 Windows 宿主机幂等调优：电源、休眠、屏保、Game Bar、全屏优化、显示模式、更新重启、长路径、网卡。

.DESCRIPTION
    所有操作幂等：重复执行只会输出「已存在」，不会反复写注册表或改电源方案。
    支持 -DryRun 演练：只打印将要做什么，不修改系统。

    覆盖内容：
      1. 电源计划切「卓越性能」，处理器最小状态 100%
      2. 关闭睡眠 / 休眠 / 显示器与硬盘超时 / 快速启动
      3. 关闭屏保、锁屏超时（可跳过锁屏界面）
      4. 关闭 Game Bar / Game DVR / 后台录制（HKCU + HKLM 策略）
      5. 关闭全屏优化（全局 FSE 键 + 可选 per-app 兼容性标记）
      6. 固定分辨率与刷新率（有 Set-DisplayResolution 才调用，否则给出图形界面指引）
      7. 阻止 Windows 更新在登录用户存在时自动重启（含风险说明）
      8. 开启长路径
      9. 可选创建本地游戏用户 cgplayer
     10. -TuneNetwork：网卡节能/中断节流/RSS/巨帧/QoS DSCP

    重要：HKCU 下的项只对「当前登录并执行本脚本的用户」生效。请用游戏账号登录后再执行；
    若宿主机用 cgplayer 跑游戏，请在该账号的会话里执行本脚本（管理员提权即可）。

.PARAMETER DryRun
    演练模式：不修改系统，只打印每步将要做的事。

.PARAMETER CreatePlayerUser
    创建本地标准用户（默认 cgplayer，无密码、密码永不过期）。

.PARAMETER PlayerUserName
    本地游戏账号名，默认 cgplayer。

.PARAMETER GameExePath
    可选：为指定游戏 exe 写「禁用全屏优化」兼容性标记（HKCU AppCompatFlags\Layers）。

.PARAMETER ResolutionWidth
    目标分辨率宽度，默认 1920。

.PARAMETER ResolutionHeight
    目标分辨率高度，默认 1080。

.PARAMETER RefreshRate
    目标刷新率，默认 60。注意 Set-DisplayResolution 不支持改刷新率。

.PARAMETER SkipUpdatePolicy
    不写 Windows Update 相关策略（合规要求统一走 WSUS/Intune 时使用）。

.PARAMETER TuneNetwork
    执行网卡调优：关节能、关中断节流、开 RSS、可选巨帧与 QoS。

.PARAMETER EnableJumboFrame
    配合 -TuneNetwork：把网卡 Jumbo Packet 设为 9014。要求全链路 MTU 一致。

.PARAMETER QosDscp
    配合 -TuneNetwork：串流 UDP 的 DSCP 值，默认 46（EF）。

.PARAMETER UdpPortStart
    配合 -TuneNetwork 与 -QosDscp：串流 UDP 端口区间起点（0 表示匹配全部 UDP）。

.PARAMETER UdpPortEnd
    串流 UDP 端口区间终点。

.PARAMETER SkipDisplay
    跳过分辨率设置（例如由 NVIDIA 控制面板统一管理时）。

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\configure-host.ps1 -DryRun

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\configure-host.ps1 -TuneNetwork -CreatePlayerUser

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\configure-host.ps1 -GameExePath 'D:\Games\Apex\apex.exe' -ResolutionWidth 2560 -ResolutionHeight 1440
#>
[CmdletBinding()]
param(
    [switch]$DryRun,
    [switch]$CreatePlayerUser,
    [string]$PlayerUserName = 'cgplayer',
    [string]$GameExePath = '',
    [int]$ResolutionWidth = 1920,
    [int]$ResolutionHeight = 1080,
    [int]$RefreshRate = 60,
    [switch]$SkipUpdatePolicy,
    [switch]$TuneNetwork,
    [switch]$EnableJumboFrame,
    [int]$QosDscp = 46,
    [int]$UdpPortStart = 0,
    [int]$UdpPortEnd = 0,
    [switch]$SkipDisplay
)

$ErrorActionPreference = 'Stop'
$script:Steps = New-Object System.Collections.ArrayList

# ============================================================
# 通用辅助
# ============================================================

function Add-Step {
    param(
        [Parameter(Mandatory = $true)][string]$Step,
        [Parameter(Mandatory = $true)][ValidateSet('已设置', '已存在', '跳过', '失败')][string]$State,
        [string]$Note = ''
    )
    if ($DryRun -and $State -eq '已设置') {
        if ($Note) { $Note = $Note + '（演练，未写入）' } else { $Note = '演练，未写入' }
    }
    $null = $script:Steps.Add([PSCustomObject]@{
        Step  = $Step
        State = $State
        Note  = $Note
    })
    $color = 'Gray'
    if ($State -eq '已设置') { $color = 'Green' }
    if ($State -eq '已存在') { $color = 'DarkGray' }
    if ($State -eq '跳过') { $color = 'Yellow' }
    if ($State -eq '失败') { $color = 'Red' }
    if ($Note) {
        Write-Host ('  [{0}] {1}  — {2}' -f $State, $Step, $Note) -ForegroundColor $color
    } else {
        Write-Host ('  [{0}] {1}' -f $State, $Step) -ForegroundColor $color
    }
}

function Set-RegValue {
    # 返回「已设置」或「已存在」；DryRun 时只返回「已设置」但不落盘
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $true)]$Value,
        [ValidateSet('DWord', 'QWord', 'String', 'ExpandString', 'MultiString', 'Binary')][string]$Type = 'DWord'
    )
    $exists = $false
    $current = $null
    if (Test-Path -LiteralPath $Path) {
        try {
            $current = (Get-ItemProperty -LiteralPath $Path -Name $Name -ErrorAction Stop).$Name
            $exists = $true
        } catch {
            $exists = $false
        }
    }
    if ($exists) {
        $same = $false
        if ($Type -eq 'DWord' -or $Type -eq 'QWord') {
            $same = ([int64]$current -eq [int64]$Value)
        } else {
            $same = ([string]$current -eq [string]$Value)
        }
        if ($same) { return '已存在' }
    }
    if ($DryRun) { return '已设置' }
    try {
        if (-not (Test-Path -LiteralPath $Path)) {
            $null = New-Item -Path $Path -Force -ErrorAction Stop
        }
        $null = New-ItemProperty -LiteralPath $Path -Name $Name -Value $Value -PropertyType $Type -Force -ErrorAction Stop
        return '已设置'
    } catch {
        Write-Warning ('注册表写入失败 {0}\{1}：{2}' -f $Path, $Name, $_.Exception.Message)
        return '失败'
    }
}

function Set-RegValues {
    # 批量写同一主题的多个值，任一变化就报「已设置」
    param(
        [Parameter(Mandatory = $true)][string]$Label,
        [Parameter(Mandatory = $true)][object[]]$Items,
        [string]$Note = ''
    )
    $changed = @()
    foreach ($item in $Items) {
        $type = 'DWord'
        if ($item.ContainsKey('Type')) { $type = $item.Type }
        $state = Set-RegValue -Path $item.Path -Name $item.Name -Value $item.Value -Type $type
        if ($state -eq '已设置') { $changed += $item.Name }
    }
    if ($changed.Count -eq 0) {
        Add-Step -Step $Label -State '已存在' -Note $Note
    } else {
        $detail = '写入 ' + ($changed -join '、')
        if ($Note) { $detail = $detail + '；' + $Note }
        Add-Step -Step $Label -State '已设置' -Note $detail
    }
}

function Get-PowerAcIndex {
    param([string]$SubGroup, [string]$Setting)
    try {
        $text = ((powercfg /query SCHEME_CURRENT $SubGroup $Setting 2>$null) -join [Environment]::NewLine)
        $match = [regex]::Match($text, '0x([0-9a-fA-F]{8})')
        if ($match.Success) { return [Convert]::ToInt64($match.Groups[1].Value, 16) }
    } catch {
        return -1
    }
    return -1
}

function Invoke-PowerCfg {
    param([string[]]$Arguments)
    $output = & powercfg.exe @Arguments 2>&1
    return ($LASTEXITCODE -eq 0)
}

function Write-Section {
    param([string]$Title)
    Write-Host ''
    Write-Host ('== ' + $Title + ' ==') -ForegroundColor Cyan
}

# ============================================================
# 0. 前置说明
# ============================================================

Write-Host ''
Write-Host '云游戏 Windows 宿主机调优（幂等，可重复执行）' -ForegroundColor White
Write-Host ('主机：{0}    用户：{1}    时间：{2}' -f $env:COMPUTERNAME, [Security.Principal.WindowsIdentity]::GetCurrent().Name, (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray
if ($DryRun) {
    Write-Host '演练模式：以下所有「已设置」都不会真正写入系统。' -ForegroundColor Yellow
}

$osInfo = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
$isServer = ($osInfo.ProductType -ne 1)
Write-Host ('系统：{0}（Build {1}）' -f ($osInfo.Caption -replace 'Microsoft\s+', '').Trim(), $osInfo.BuildNumber) -ForegroundColor Gray
Write-Host '提示：HKCU 项只对当前登录用户生效，请用实际跑游戏的账号执行本脚本。' -ForegroundColor Yellow

# ============================================================
# 1. 电源计划
# ============================================================

Write-Section '电源计划'

$ultimateGuid = 'e9a42b02-d5df-448d-aa00-03f14749eb61'
$highPerfGuid = '8c5e7fda-e8bf-4a96-9a85-a6e23a8c635c'

$planListText = ((powercfg /list 2>$null) -join [Environment]::NewLine)
$hasUltimate = $planListText -match [regex]::Escape($ultimateGuid)

if ($hasUltimate) {
    $activeLine = ((powercfg /getactivescheme 2>$null) -join ' ')
    if ($activeLine -match [regex]::Escape($ultimateGuid)) {
        Add-Step -Step '电源计划 = 卓越性能' -State '已存在'
    } else {
        if ($DryRun) {
            Add-Step -Step '切换电源计划到卓越性能' -State '已设置' -Note ('powercfg /setactive ' + $ultimateGuid)
        } else {
            $ok = Invoke-PowerCfg -Arguments @('/setactive', $ultimateGuid)
            if ($ok) {
                Add-Step -Step '切换电源计划到卓越性能' -State '已设置'
            } else {
                Add-Step -Step '切换电源计划到卓越性能' -State '失败' -Note 'powercfg /setactive 返回非 0'
            }
        }
    }
} else {
    if ($DryRun) {
        Add-Step -Step '创建并启用「卓越性能」电源计划' -State '已设置' -Note 'powercfg -duplicatescheme 后再 setactive'
    } else {
        $dupOutput = ((powercfg -duplicatescheme $ultimateGuid 2>&1) -join ' ')
        $guidMatch = [regex]::Match($dupOutput, '[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}')
        if ($guidMatch.Success) {
            $null = Invoke-PowerCfg -Arguments @('/setactive', $guidMatch.Value)
            Add-Step -Step '创建并启用「卓越性能」电源计划' -State '已设置' -Note ('新方案 ' + $guidMatch.Value)
        } else {
            $null = Invoke-PowerCfg -Arguments @('/setactive', $highPerfGuid)
            Add-Step -Step '创建「卓越性能」电源计划' -State '失败' -Note '无法解析新方案 GUID，已回退到「高性能」'
        }
    }
}

$minProcessor = Get-PowerAcIndex -SubGroup 'SUB_PROCESSOR' -Setting 'PROCTHROTTLEMIN'
if ($minProcessor -eq 100) {
    Add-Step -Step '处理器最小状态 = 100%' -State '已存在'
} else {
    if ($DryRun) {
        Add-Step -Step '处理器最小状态 = 100%' -State '已设置' -Note 'powercfg /setacvalueindex SCHEME_CURRENT SUB_PROCESSOR PROCTHROTTLEMIN 100'
    } else {
        $null = Invoke-PowerCfg -Arguments @('/setacvalueindex', 'SCHEME_CURRENT', 'SUB_PROCESSOR', 'PROCTHROTTLEMIN', '100')
        $null = Invoke-PowerCfg -Arguments @('/setacvalueindex', 'SCHEME_CURRENT', 'SUB_PROCESSOR', 'CPMINCORES', '100')
        $null = Invoke-PowerCfg -Arguments @('/setactive', 'SCHEME_CURRENT')
        Add-Step -Step '处理器最小状态 = 100%' -State '已设置' -Note '避免降频导致采集/编码耗时抖动'
    }
}

# ============================================================
# 2. 睡眠 / 休眠 / 超时
# ============================================================

Write-Section '睡眠与休眠'

$timeoutItems = @(
    @{ Label = '睡眠超时（交流）= 从不'; Sub = 'SUB_SLEEP'; Setting = 'STANDBYIDLE'; Change = 'standby-timeout-ac' },
    @{ Label = '休眠超时（交流）= 从不'; Sub = 'SUB_SLEEP'; Setting = 'HIBERNATEIDLE'; Change = 'hibernate-timeout-ac' },
    @{ Label = '显示器关闭超时 = 从不'; Sub = 'SUB_VIDEO'; Setting = 'VIDEOIDLE'; Change = 'monitor-timeout-ac' },
    @{ Label = '硬盘关闭超时 = 从不'; Sub = 'SUB_DISK'; Setting = 'DISKIDLE'; Change = 'disk-timeout-ac' }
)
foreach ($item in $timeoutItems) {
    $currentValue = Get-PowerAcIndex -SubGroup $item.Sub -Setting $item.Setting
    if ($currentValue -eq 0) {
        Add-Step -Step $item.Label -State '已存在'
    } else {
        if ($DryRun) {
            Add-Step -Step $item.Label -State '已设置' -Note ('powercfg /change ' + $item.Change + ' 0')
        } else {
            $null = Invoke-PowerCfg -Arguments @('/change', $item.Change, '0')
            Add-Step -Step $item.Label -State '已设置'
        }
    }
}

$hiberFile = Join-Path $env:SystemDrive 'hiberfil.sys'
if (Test-Path -LiteralPath $hiberFile) {
    if ($DryRun) {
        Add-Step -Step '关闭休眠（删除 hiberfil.sys）' -State '已设置' -Note 'powercfg /hibernate off'
    } else {
        $ok = Invoke-PowerCfg -Arguments @('/hibernate', 'off')
        if ($ok) {
            Add-Step -Step '关闭休眠（删除 hiberfil.sys）' -State '已设置' -Note '同时让快速启动失效'
        } else {
            Add-Step -Step '关闭休眠' -State '失败' -Note 'powercfg /hibernate off 返回非 0，确认已提权'
        }
    }
} else {
    Add-Step -Step '关闭休眠（删除 hiberfil.sys）' -State '已存在'
}

$hiberbootState = Set-RegValue -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Power' -Name 'HiberbootEnabled' -Value 0 -Type DWord
Add-Step -Step '关闭快速启动（HiberbootEnabled=0）' -State $hiberbootState -Note '快速启动会让关机状态与 GPU 驱动/分区不一致'

# ============================================================
# 3. 屏保与锁屏
# ============================================================

Write-Section '屏保与锁屏'

$screensaverItems = @(
    @{ Path = 'HKCU:\Control Panel\Desktop'; Name = 'ScreenSaveActive'; Value = '0'; Type = 'String' },
    @{ Path = 'HKCU:\Control Panel\Desktop'; Name = 'ScreenSaverIsSecure'; Value = '0'; Type = 'String' },
    @{ Path = 'HKCU:\Control Panel\Desktop'; Name = 'ScreenSaveTimeOut'; Value = '0'; Type = 'String' }
)
Set-RegValues -Label '关闭屏保与屏保密码（HKCU）' -Items $screensaverItems

$lockItems = @(
    @{ Path = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System'; Name = 'InactivityTimeoutSecs'; Value = 0; Type = 'DWord' },
    @{ Path = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\Personalization'; Name = 'NoLockScreen'; Value = 1; Type = 'DWord' }
)
Set-RegValues -Label '关闭锁屏超时与锁屏界面' -Items $lockItems -Note '无交互会员话不会被锁屏；RDP/远程桌面策略另算'

# ============================================================
# 4. Game Bar / Game DVR
# ============================================================

Write-Section 'Game Bar 与 Game DVR'

$dvrItems = @(
    @{ Path = 'HKCU:\System\GameConfigStore'; Name = 'GameDVR_Enabled'; Value = 0; Type = 'DWord' },
    @{ Path = 'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\GameDVR'; Name = 'AppCaptureEnabled'; Value = 0; Type = 'DWord' },
    @{ Path = 'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\GameDVR'; Name = 'HistoricalCaptureEnabled'; Value = 0; Type = 'DWord' },
    @{ Path = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\GameDVR'; Name = 'AllowGameDVR'; Value = 0; Type = 'DWord' }
)
Set-RegValues -Label '关闭 Game DVR 与后台录制' -Items $dvrItems -Note '后台录制会额外占用 NVENC 会话与磁盘 IO'

$gameBarItems = @(
    @{ Path = 'HKCU:\Software\Microsoft\GameBar'; Name = 'AutoGameModeEnabled'; Value = 0; Type = 'DWord' },
    @{ Path = 'HKCU:\Software\Microsoft\GameBar'; Name = 'UseNexusForGameBarEnabled'; Value = 0; Type = 'DWord' },
    @{ Path = 'HKCU:\Software\Microsoft\GameBar'; Name = 'ShowStartupPanel'; Value = 0; Type = 'DWord' }
)
Set-RegValues -Label '关闭 Game Bar 与自动游戏模式' -Items $gameBarItems

# ============================================================
# 5. 全屏优化
# ============================================================

Write-Section '全屏优化（FSE）'

$fseItems = @(
    @{ Path = 'HKCU:\System\GameConfigStore'; Name = 'GameDVR_FSEBehavior'; Value = 2; Type = 'DWord' },
    @{ Path = 'HKCU:\System\GameConfigStore'; Name = 'GameDVR_FSEBehaviorMode'; Value = 2; Type = 'DWord' },
    @{ Path = 'HKCU:\System\GameConfigStore'; Name = 'GameDVR_HonorUserFSEBehaviorMode'; Value = 1; Type = 'DWord' },
    @{ Path = 'HKCU:\System\GameConfigStore'; Name = 'GameDVR_DXGIHonorFSEWindowsCompatible'; Value = 1; Type = 'DWord' },
    @{ Path = 'HKCU:\System\GameConfigStore'; Name = 'GameDVR_EFSEFeatureFlags'; Value = 0; Type = 'DWord' }
)
Set-RegValues -Label '全局关闭全屏优化' -Items $fseItems -Note '让游戏走无边框窗口，Desktop Duplication 才采得到'

if ([string]::IsNullOrWhiteSpace($GameExePath)) {
    Add-Step -Step '为指定游戏关闭全屏优化（per-app）' -State '跳过' -Note '未指定 -GameExePath；按需为每个游戏单独加兼容性标记'
} elseif (-not (Test-Path -LiteralPath $GameExePath)) {
    Add-Step -Step '为指定游戏关闭全屏优化（per-app）' -State '失败' -Note ('exe 不存在：' + $GameExePath)
} else {
    $layerPath = 'HKCU:\Software\Microsoft\Windows NT\CurrentVersion\AppCompatFlags\Layers'
    $resolvedExe = (Resolve-Path -LiteralPath $GameExePath).Path
    $flagValue = '~ DISABLEDXMAXIMIZEDWINDOWEDMODE'
    $state = Set-RegValue -Path $layerPath -Name $resolvedExe -Value $flagValue -Type String
    Add-Step -Step '为指定游戏关闭全屏优化（per-app）' -State $state -Note ('Layers[' + $resolvedExe + '] = ' + $flagValue)
}

# ============================================================
# 6. 分辨率与刷新率
# ============================================================

Write-Section '显示模式'

if ($SkipDisplay) {
    Add-Step -Step '固定分辨率与刷新率' -State '跳过' -Note '指定了 -SkipDisplay'
} else {
    $activeController = $null
    foreach ($vc in @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction SilentlyContinue)) {
        if ($vc.CurrentHorizontalResolution -and [int]$vc.CurrentHorizontalResolution -gt 0) {
            if ($vc.Name -and $vc.Name -match 'NVIDIA') { $activeController = $vc; break }
            if ($null -eq $activeController) { $activeController = $vc }
        }
    }
    $currentW = 0
    $currentH = 0
    if ($activeController) {
        $currentW = [int]$activeController.CurrentHorizontalResolution
        $currentH = [int]$activeController.CurrentVerticalResolution
    }
    $setDisplayCmd = Get-Command 'Set-DisplayResolution' -ErrorAction SilentlyContinue
    if ($currentW -eq $ResolutionWidth -and $currentH -eq $ResolutionHeight) {
        Add-Step -Step ('分辨率 = {0}x{1}' -f $ResolutionWidth, $ResolutionHeight) -State '已存在' -Note ('刷新率请用 NVIDIA 控制面板锁定 {0}Hz' -f $RefreshRate)
    } elseif ($null -eq $setDisplayCmd) {
        Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $ResolutionWidth, $ResolutionHeight, $RefreshRate) -State '跳过' -Note '当前系统无 Set-DisplayResolution（客户端 Windows 常见）；用 NVIDIA 控制面板或「设置 > 系统 > 显示」手动固定'
    } elseif ($DryRun) {
        Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $ResolutionWidth, $ResolutionHeight, $RefreshRate) -State '已设置' -Note ('Set-DisplayResolution -Width {0} -Height {1} -Force' -f $ResolutionWidth, $ResolutionHeight)
    } else {
        try {
            $null = Set-DisplayResolution -Width $ResolutionWidth -Height $ResolutionHeight -Force -ErrorAction Stop
            Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $ResolutionWidth, $ResolutionHeight, $RefreshRate) -State '已设置' -Note ('刷新率需另用 NVIDIA 控制面板锁定 {0}Hz' -f $RefreshRate)
        } catch {
            Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $ResolutionWidth, $ResolutionHeight, $RefreshRate) -State '失败' -Note ('Set-DisplayResolution 失败：' + $_.Exception.Message)
        }
    }
    Add-Step -Step '关闭 HDR 与动态刷新率' -State '跳过' -Note '脚本无法可靠切换 HDR；请在「设置 > 系统 > 显示」中关闭，避免采集格式在 8bit/10bit 间跳变'
}

# ============================================================
# 7. Windows 更新重启策略
# ============================================================

Write-Section 'Windows 更新'

if ($SkipUpdatePolicy) {
    Add-Step -Step '阻止更新自动重启（NoAutoRebootWithLoggedOnUsers）' -State '跳过' -Note '指定了 -SkipUpdatePolicy'
} else {
    $updateState = Set-RegValue -Path 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' -Name 'NoAutoRebootWithLoggedOnUsers' -Value 1 -Type DWord
    Add-Step -Step '阻止更新自动重启（NoAutoRebootWithLoggedOnUsers=1）' -State $updateState
    Write-Host '    风险：仅阻止「有登录用户时自动重启」，补丁仍会下载并安装，长期不重启可能处于「待重启」状态；' -ForegroundColor Yellow
    Write-Host '          建议固定维护窗口手动更新，或用 WSUS/Intune 统一管控，不要直接停用 wuauserv。' -ForegroundColor Yellow
}

# ============================================================
# 8. 长路径
# ============================================================

Write-Section '文件系统'

$longPathState = Set-RegValue -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem' -Name 'LongPathsEnabled' -Value 1 -Type DWord
Add-Step -Step '开启长路径（LongPathsEnabled=1）' -State $longPathState -Note '需重启生效；游戏/构建目录超过 260 字符时必需'

# ============================================================
# 9. 可选：本地游戏用户
# ============================================================

Write-Section '本地游戏用户'

if (-not $CreatePlayerUser) {
    Add-Step -Step ('创建本地游戏用户 ' + $PlayerUserName) -State '跳过' -Note '未指定 -CreatePlayerUser'
} else {
    $existingUser = $null
    try {
        $existingUser = Get-LocalUser -Name $PlayerUserName -ErrorAction Stop
    } catch {
        $existingUser = $null
    }
    if ($existingUser) {
        Add-Step -Step ('创建本地游戏用户 ' + $PlayerUserName) -State '已存在'
    } elseif ($DryRun) {
        Add-Step -Step ('创建本地游戏用户 ' + $PlayerUserName) -State '已设置' -Note 'New-LocalUser -NoPassword -PasswordNeverExpires'
    } else {
        try {
            $securePassword = $null
            $null = New-LocalUser -Name $PlayerUserName -NoPassword -PasswordNeverExpires -Description '云游戏串流专用本地账号' -ErrorAction Stop
            $usersGroup = Get-LocalGroup -SID 'S-1-5-32-545' -ErrorAction Stop
            Add-LocalGroupMember -Group $usersGroup -Member $PlayerUserName -ErrorAction Stop
            Add-Step -Step ('创建本地游戏用户 ' + $PlayerUserName) -State '已设置' -Note '已加入 Users 组；无密码账号仅限物理隔离的宿主机'
        } catch {
            Add-Step -Step ('创建本地游戏用户 ' + $PlayerUserName) -State '失败' -Note $_.Exception.Message
        }
    }
    Write-Host '    风险：无密码本地账号只适合锁在机房里、物理访问受控的宿主机；不要开自动登录到公网可及的机器。' -ForegroundColor Yellow
}

# ============================================================
# 10. 网卡调优
# ============================================================

Write-Section '网卡调优'

if (-not $TuneNetwork) {
    Add-Step -Step '网卡调优（节能/中断节流/RSS/巨帧/QoS）' -State '跳过' -Note '未指定 -TuneNetwork'
} else {
    $adapters = @()
    try {
        $adapters = @(Get-NetAdapter -Physical -ErrorAction Stop | Where-Object { $_.Status -eq 'Up' })
    } catch {
        $adapters = @()
    }
    if ($adapters.Count -eq 0) {
        Add-Step -Step '网卡调优' -State '跳过' -Note '未发现 Up 状态的物理网卡'
    }
    foreach ($adapter in $adapters) {
        $adapterName = [string]$adapter.Name
        Write-Host ('  -- 网卡：{0}（{1}）' -f $adapterName, $adapter.LinkSpeed) -ForegroundColor DarkCyan

        try {
            $pm = Get-NetAdapterPowerManagement -Name $adapterName -ErrorAction Stop
            if ($pm.AllowComputerToTurnOffDevice -eq 'Disabled') {
                Add-Step -Step ('关闭网卡节能（{0}）' -f $adapterName) -State '已存在'
            } elseif ($DryRun) {
                Add-Step -Step ('关闭网卡节能（{0}）' -f $adapterName) -State '已设置' -Note 'Set-NetAdapterPowerManagement -AllowComputerToTurnOffDevice Disabled'
            } else {
                Set-NetAdapterPowerManagement -Name $adapterName -AllowComputerToTurnOffDevice 'Disabled' -ErrorAction Stop
                Add-Step -Step ('关闭网卡节能（{0}）' -f $adapterName) -State '已设置'
            }
        } catch {
            Add-Step -Step ('关闭网卡节能（{0}）' -f $adapterName) -State '跳过' -Note ('驱动不支持电源管理 cmdlet：' + $_.Exception.Message)
        }

        $advancedProps = @()
        try {
            $advancedProps = @(Get-NetAdapterAdvancedProperty -Name $adapterName -ErrorAction Stop)
        } catch {
            $advancedProps = @()
        }

        $interruptProp = $null
        foreach ($prop in $advancedProps) {
            if ($prop.DisplayName -match 'Interrupt Moderation|中断节制|中断调节') { $interruptProp = $prop; break }
        }
        if ($null -eq $interruptProp) {
            Add-Step -Step ('关闭中断节流（{0}）' -f $adapterName) -State '跳过' -Note '网卡未暴露中断节制属性'
        } elseif ($interruptProp.DisplayValue -match 'Disabled|已禁用|关闭') {
            Add-Step -Step ('关闭中断节流（{0}）' -f $adapterName) -State '已存在'
        } elseif ($DryRun) {
            Add-Step -Step ('关闭中断节流（{0}）' -f $adapterName) -State '已设置' -Note ('Set-NetAdapterAdvancedProperty -DisplayName ' + $interruptProp.DisplayName + ' -DisplayValue Disabled')
        } else {
            try {
                Set-NetAdapterAdvancedProperty -Name $adapterName -DisplayName $interruptProp.DisplayName -DisplayValue 'Disabled' -NoRestart -ErrorAction Stop
                Add-Step -Step ('关闭中断节流（{0}）' -f $adapterName) -State '已设置' -Note '网卡需重启或重启系统后生效，能降低小包突发时的抖动'
            } catch {
                Add-Step -Step ('关闭中断节流（{0}）' -f $adapterName) -State '失败' -Note $_.Exception.Message
            }
        }

        try {
            $rss = Get-NetAdapterRss -Name $adapterName -ErrorAction Stop
            if ($rss -and $rss.Enabled) {
                Add-Step -Step ('开启 RSS（{0}）' -f $adapterName) -State '已存在'
            } elseif ($DryRun) {
                Add-Step -Step ('开启 RSS（{0}）' -f $adapterName) -State '已设置' -Note 'Enable-NetAdapterRss'
            } else {
                try {
                    Enable-NetAdapterRss -Name $adapterName -NoRestart -ErrorAction Stop
                    Add-Step -Step ('开启 RSS（{0}）' -f $adapterName) -State '已设置'
                } catch {
                    Add-Step -Step ('开启 RSS（{0}）' -f $adapterName) -State '跳过' -Note ('驱动/队列不支持：' + $_.Exception.Message)
                }
            }
        } catch {
            Add-Step -Step ('开启 RSS（{0}）' -f $adapterName) -State '跳过' -Note '网卡不报告 RSS 状态'
        }

        $jumboProp = $null
        foreach ($prop in $advancedProps) {
            if ($prop.DisplayName -match 'Jumbo|巨帧') { $jumboProp = $prop; break }
        }
        if (-not $EnableJumboFrame) {
            Add-Step -Step ('巨帧（{0}）' -f $adapterName) -State '跳过' -Note '未指定 -EnableJumboFrame；串流 UDP 包 ≤1200 字节，非必需'
        } elseif ($null -eq $jumboProp) {
            Add-Step -Step ('巨帧（{0}）' -f $adapterName) -State '跳过' -Note '网卡未暴露 Jumbo Packet 属性'
        } elseif ($jumboProp.DisplayValue -match '9014|9000|9K') {
            Add-Step -Step ('巨帧 9014（{0}）' -f $adapterName) -State '已存在'
        } elseif ($DryRun) {
            Add-Step -Step ('巨帧 9014（{0}）' -f $adapterName) -State '已设置' -Note '需交换机与对端 MTU 一致'
        } else {
            try {
                Set-NetAdapterAdvancedProperty -Name $adapterName -DisplayName $jumboProp.DisplayName -DisplayValue '9014 Bytes' -NoRestart -ErrorAction Stop
                Add-Step -Step ('巨帧 9014（{0}）' -f $adapterName) -State '已设置' -Note '全链路 MTU 必须一致，否则大包被丢，反而更差'
            } catch {
                Add-Step -Step ('巨帧 9014（{0}）' -f $adapterName) -State '失败' -Note $_.Exception.Message
            }
        }
    }

    $existingPolicy = @()
    try {
        $existingPolicy = @(Get-NetQosPolicy -ErrorAction Stop | Where-Object { $_.Name -eq 'CloudGame-Stream' })
    } catch {
        $existingPolicy = @()
    }
    if ($existingPolicy.Count -gt 0) {
        Add-Step -Step ('串流 QoS 策略（DSCP ' + $QosDscp + '）') -State '已存在'
    } elseif ($DryRun) {
        Add-Step -Step ('串流 QoS 策略（DSCP ' + $QosDscp + '）') -State '已设置' -Note 'New-NetQosPolicy -Name CloudGame-Stream'
    } else {
        try {
            if ($UdpPortStart -gt 0 -and $UdpPortEnd -ge $UdpPortStart) {
                $null = New-NetQosPolicy -Name 'CloudGame-Stream' -IPProtocolMatchCondition UDP -IPDstPortStartMatchCondition $UdpPortStart -IPDstPortEndMatchCondition $UdpPortEnd -DSCPAction $QosDscp -Precedence 1 -Confirm:$false -ErrorAction Stop
            } else {
                $null = New-NetQosPolicy -Name 'CloudGame-Stream' -IPProtocolMatchCondition UDP -DSCPAction $QosDscp -Precedence 1 -Confirm:$false -ErrorAction Stop
            }
            Add-Step -Step ('串流 QoS 策略（DSCP ' + $QosDscp + '）') -State '已设置' -Note '仅本机出方向打标；交换机/路由器需信任 DSCP 并按队列调度，公网通常会被清零'
        } catch {
            Add-Step -Step ('串流 QoS 策略（DSCP ' + $QosDscp + '）') -State '跳过' -Note ('创建失败：' + $_.Exception.Message + '；可用组策略 QoS 或交换机侧打标')
        }
    }
}

# ============================================================
# 汇总
# ============================================================

$setCount = 0
$existCount = 0
$skipCount = 0
$failCount = 0
foreach ($row in $script:Steps) {
    if ($row.State -eq '已设置') { $setCount++ }
    if ($row.State -eq '已存在') { $existCount++ }
    if ($row.State -eq '跳过') { $skipCount++ }
    if ($row.State -eq '失败') { $failCount++ }
}

Write-Host ''
Write-Host '执行汇总' -ForegroundColor White
Write-Host ('-' * 72) -ForegroundColor DarkGray
foreach ($row in $script:Steps) {
    $color = 'Gray'
    if ($row.State -eq '已设置') { $color = 'Green' }
    if ($row.State -eq '已存在') { $color = 'DarkGray' }
    if ($row.State -eq '跳过') { $color = 'Yellow' }
    if ($row.State -eq '失败') { $color = 'Red' }
    Write-Host ('  {0,-6} {1}' -f $row.State, $row.Step) -ForegroundColor $color
    if ($row.Note) { Write-Host ('         ' + $row.Note) -ForegroundColor Gray }
}
Write-Host ('-' * 72) -ForegroundColor DarkGray
Write-Host ('已设置 {0} 项 / 已存在 {1} 项 / 跳过 {2} 项 / 失败 {3} 项' -f $setCount, $existCount, $skipCount, $failCount) -ForegroundColor White

if ($failCount -gt 0) {
    Write-Host '有步骤失败，请按提示逐条处理；其余步骤已生效。' -ForegroundColor Red
}
Write-Host ''
Write-Host '后续动作：' -ForegroundColor White
Write-Host '  1. 重启一次（长路径、快速启动、网卡高级属性需要重启生效）。' -ForegroundColor Gray
Write-Host '  2. 运行 validate.ps1 复核；再启动 signaling + agent + player 做端到端串流。' -ForegroundColor Gray
Write-Host '  3. 用游戏账号登录后确认：无屏保、无锁屏、无 Game Bar 弹窗、分辨率与刷新率正确。' -ForegroundColor Gray
if ($DryRun) {
    Write-Host '  4. 本次为演练，去掉 -DryRun 才会真正写入。' -ForegroundColor Yellow
}
