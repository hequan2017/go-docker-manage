#Requires -RunAsAdministrator

<#
.SYNOPSIS
    云游戏 Windows 客户机「黄金镜像」准备：休眠/睡眠/更新重启/GameBar/GameDVR、固定分辨率、
    关锁屏屏保、游戏用户与自动登录、安装 cg-agent、清理临时文件，sysprep 前检查清单（-CheckOnly），可选 sysprep。

.DESCRIPTION
    执行位置：客户机（VM）内，管理员权限；建议在一台干净的 Windows 上装完驱动/运行库后执行一次。
    本脚本只做「客户机层」的准备；宿主机层（电源、GPU-P、网卡）见 host-windows/configure-host.ps1。

    覆盖内容：
      1. 关闭睡眠/休眠/快速启动、显示器与硬盘超时（交流电源）
      2. 阻止 Windows 更新在有登录用户时自动重启（风险见下）
      3. 关闭 Game Bar / Game DVR / 后台录制 / 自动游戏模式
      4. 关闭屏保、锁屏超时与锁屏界面（HKCU，只对执行本脚本的用户生效）
      5. 按档位固定分辨率（Set-DisplayResolution 存在时；刷新率需 NVIDIA 控制面板）
      6. 创建/配置本地游戏用户（无密码、密码永不过期、加入 Users，可选管理员）
      7. 可选自动登录（明文密码写注册表，风险与替代方案见下）
      8. 调用同目录 install-agent.ps1 安装 cg-agent 与登录任务
      9. 清理临时目录与回收站
     10. 可选 -Sysprep：sysprep /generalize /oobe /shutdown（关机，VM 变模板）
     11. sysprep 前检查清单：驱动/DLL、cg-agent、分辨率、更新与挂起重启、账户、sysprep 历史
         （只读；-Sysprep 前有失败项会被拦下，-CheckOnly 可单独跑）

    自动登录的明文风险（必读）：
      * AutoAdminLogon 把密码以明文写进 HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon 的
        DefaultPassword；任何能读该键的管理员、离线挂载磁盘的人、或转储注册表的恶意程序都能拿到。
      * 替代方案：
        1) 不启用自动登录，由 node-agent 通过 PowerShell Direct 或以服务身份拉起会话；
        2) 用 Sysinternals Autologon：密码存 LSA secret（仍是可读凭据，但不在注册表明文）；
        3) 组策略/Intune 首选项统一托管自动登录，密码在凭据系统中轮换；
        4) Windows Server + RDS 会话集合，按用户会话托管，不做控制台自动登录；
        5) 域环境用受限服务账号 + 组策略登录脚本，并限制该账号只能登录到指定机器。
      * 无论哪种方式，都不要用域管理员/运营账号做自动登录；用完立即把 AutoAdminLogon 置 0 并删除 DefaultPassword。

    已知边界：
      * HKCU 项只对执行本脚本的当前用户生效。推荐顺序：建用户 + 自动登录 -> 重启进游戏用户会话 -> 再执行一次本脚本。
      * sysprep /generalize 可能清理自动登录与部分个性化设置；若部署后需要自动登录，请在首次开机后再配置。
      * 分辨率复位依赖 Set-DisplayResolution（客户端 Windows 通常没有）；缺失时只给警告，不静默跳过。
      * 本脚本不修改执行策略、防火墙、UAC 或 Defender 策略。
      * -CheckOnly 是只读自检：不写注册表、不建用户、不装 agent、不清理、不 sysprep、不写报告。

.PARAMETER Profile
    画质档位：1080p60=1920x1080、2k60=2560x1440、4k144=3840x2160；刷新率需 NVIDIA 控制面板固定。

.PARAMETER User
    本地游戏账号名，默认 cgplayer；用于建用户、自动登录与 agent 计划任务。

.PARAMETER CreateUser
    创建该本地用户（无密码、密码永不过期、加入 Users）。

.PARAMETER MakeUserAdmin
    配合 -CreateUser：把游戏用户加入 Administrators。仅当游戏/agent 需要管理员权限（如反作弊或输入注入到提权进程）时使用。

.PARAMETER AutoLogin
    配置控制台自动登录（需要 -AutoLoginPassword，且必须 -Confirm）。明文风险见 .DESCRIPTION。

.PARAMETER AutoLoginPassword
    自动登录密码明文。会写入注册表 DefaultPassword；执行后请从命令历史/脚本中清理。

.PARAMETER Sysprep
    最后执行 sysprep /generalize /oobe /shutdown（关机）。属破坏性操作，必须 -Confirm。

.PARAMETER SkipSysprep
    明确不执行 sysprep（与 -Sysprep 互斥；不指定任何 sysprep 参数时默认跳过）。

.PARAMETER AgentSource
    cg-agent 构建产物（exe 或输出目录）。不填则跳过 agent 安装。

.PARAMETER AgentArgs
    传给 install-agent.ps1 的默认启动参数（写入 agent.args）。

.PARAMETER SkipAgent
    不安装 agent。

.PARAMETER SkipCleanup
    不清理临时文件与回收站。

.PARAMETER SkipDisplay
    不改分辨率。

.PARAMETER SkipUpdatePolicy
    不写 Windows 更新策略（统一走 WSUS/Intune 时使用）。

.PARAMETER CheckOnly
    只读自检：只执行「sysprep 前检查清单」，不写注册表、不建用户、不装 agent、不清理、不 sysprep、不写报告。
    有失败项退出码 1。与 -Sysprep / -AutoLogin 互斥。

.PARAMETER SkipChecks
    跳过 sysprep 前检查清单（不推荐）。不加此参数时，清单里的失败项会阻止 -Sysprep。

.PARAMETER LogRoot
    报告目录，默认 C:\cg\logs；报告文件 prepare-golden.json。

.PARAMETER DryRun
    演练：只打印将要做的事，不写注册表、不建用户、不装 agent、不清理、不 sysprep、不写报告。

.PARAMETER Confirm
    确认执行需要显式确认的动作：自动登录、sysprep（以及覆盖安装时结束运行中的 agent）。

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -DryRun

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -Profile 1080p60 -CreateUser -AutoLogin -AutoLoginPassword 'ChangeMe-2026' -Confirm

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -Profile 2k60 -CreateUser -SkipSysprep -AgentSource D:\build\agent\Release

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\prepare-golden.ps1 -CheckOnly
#>
param(
    [ValidateSet('1080p60', '2k60', '4k144')][string]$Profile = '1080p60',
    [string]$User = 'cgplayer',
    [switch]$CreateUser,
    [switch]$MakeUserAdmin,
    [switch]$AutoLogin,
    [string]$AutoLoginPassword = '',
    [switch]$Sysprep,
    [switch]$SkipSysprep,
    [string]$AgentSource = '',
    [string]$AgentArgs = '',
    [switch]$SkipAgent,
    [switch]$SkipCleanup,
    [switch]$SkipDisplay,
    [switch]$SkipUpdatePolicy,
    [string]$LogRoot = 'C:\cg\logs',
    [switch]$CheckOnly,
    [switch]$SkipChecks,
    [switch]$DryRun,
    [switch]$Confirm
)

$ErrorActionPreference = 'Stop'

$script:Steps = New-Object System.Collections.ArrayList
$script:StartedAt = Get-Date
$script:Failures = 0
$script:CleanupEntries = New-Object System.Collections.ArrayList
$script:Checks = New-Object System.Collections.ArrayList
$script:CheckPassed = 0
$script:CheckWarnings = 0
$script:CheckFailures = 0
$script:ProfileTable = @{
    '1080p60' = @{ Width = 1920; Height = 1080; Hz = 60 }
    '2k60'    = @{ Width = 2560; Height = 1440; Hz = 60 }
    '4k144'   = @{ Width = 3840; Height = 2160; Hz = 144 }
}

# ============================================================
# 参数校验
# ============================================================

if (@('1080p60', '2k60', '4k144') -notcontains $Profile) {
    throw ('-Profile 不合法：' + $Profile + '；只支持 1080p60 / 2k60 / 4k144。')
}
if ($Sysprep -and $SkipSysprep) {
    throw '-Sysprep 与 -SkipSysprep 互斥：只能选一个。'
}
if ([string]::IsNullOrWhiteSpace($User)) {
    throw '-User 不能为空。'
}
if ($User -match '[\\/:*?"<>|]') {
    throw ('-User 含非法字符：' + $User + '。')
}
if ($AutoLogin) {
    if ([string]::IsNullOrWhiteSpace($AutoLoginPassword)) {
        throw ('启用自动登录需要 -AutoLoginPassword。注意：密码会以明文写入注册表 DefaultPassword，' + '请使用专用游戏账号，不要用域管理员/运营账号；只做验证可先用 -DryRun 看流程。')
    }
    if (-not $Confirm) {
        throw ('自动登录会把密码明文写进注册表（HKLM\...\Winlogon\DefaultPassword）。确认风险后加 -Confirm 重试。' + '替代方案见脚本头部说明（node-agent 拉起会话 / Sysinternals Autologon / RDS 会话池）。')
    }
}
if (-not [string]::IsNullOrWhiteSpace($AutoLoginPassword) -and -not $AutoLogin) {
    Write-Host '  提示：提供了 -AutoLoginPassword 但没有 -AutoLogin，密码会被忽略。' -ForegroundColor Yellow
}
if ($Sysprep) {
    if (-not $Confirm) {
        throw ('-Sysprep 会执行 sysprep /generalize /oobe /shutdown 并关机，属破坏性操作：确认后加 -Confirm。')
    }
    if (-not (Get-Command 'Get-LocalUser' -ErrorAction SilentlyContinue)) {
        Write-Host '  提示：当前系统没有 LocalAccounts 模块，用户检查会跳过。' -ForegroundColor Yellow
    }
}
if ($CheckOnly -and $Sysprep) {
    throw '-CheckOnly 与 -Sysprep 互斥：自检只读，不会写系统也不会关机。'
}
if ($CheckOnly -and $AutoLogin) {
    throw '-CheckOnly 与 -AutoLogin 互斥：自检不写注册表（自动登录会写明文密码）。'
}
if ($CheckOnly -and $CreateUser) {
    Write-Host '  提示：-CheckOnly 下不会创建用户（-CreateUser 被忽略）。' -ForegroundColor Yellow
}
if ($CheckOnly -and $SkipChecks) {
    Write-Host '  提示：-CheckOnly 必定执行检查清单（-SkipChecks 被忽略）。' -ForegroundColor Yellow
}

$script:LogRootPath = [Environment]::ExpandEnvironmentVariables($LogRoot)
$script:ReportPath = Join-Path $script:LogRootPath 'prepare-golden.json'
$script:CurrentIdentity = [Security.Principal.WindowsIdentity]::GetCurrent().Name

# ============================================================
# 通用辅助
# ============================================================

function Write-Section {
    param([string]$Title)
    Write-Host ''
    Write-Host ('== ' + $Title + ' ==') -ForegroundColor Cyan
}

function Add-Step {
    param(
        [string]$Step,
        [ValidateSet('已设置', '已存在', '跳过', '警告', '失败')][string]$State,
        [string]$Note = ''
    )
    if ($DryRun -and $State -eq '已设置') {
        if ($Note) { $Note = $Note + '（演练，未写入）' } else { $Note = '演练，未写入' }
    }
    if ($State -eq '失败') { $script:Failures++ }
    $null = $script:Steps.Add([PSCustomObject]@{ Step = $Step; State = $State; Note = $Note })
    $color = 'Gray'
    if ($State -eq '已设置') { $color = 'Green' }
    if ($State -eq '已存在') { $color = 'DarkGray' }
    if ($State -eq '跳过') { $color = 'DarkGray' }
    if ($State -eq '警告') { $color = 'Yellow' }
    if ($State -eq '失败') { $color = 'Red' }
    if ($Note) {
        Write-Host ('  [{0}] {1}  — {2}' -f $State, $Step, $Note) -ForegroundColor $color
    } else {
        Write-Host ('  [{0}] {1}' -f $State, $Step) -ForegroundColor $color
    }
}

function Set-RegValue {
    param(
        [string]$Path,
        [string]$Name,
        $Value,
        [ValidateSet('DWord', 'QWord', 'String', 'ExpandString', 'MultiString')][string]$Type = 'DWord'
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
        Write-Host ('    注册表写入失败 {0}\{1}：{2}' -f $Path, $Name, $_.Exception.Message) -ForegroundColor Red
        return '失败'
    }
}

function Set-RegValues {
    param([string]$Label, [object[]]$Items, [string]$Note = '')
    $changed = New-Object System.Collections.ArrayList
    $failed = $false
    foreach ($item in $Items) {
        $type = 'DWord'
        if ($item.ContainsKey('Type')) { $type = [string]$item.Type }
        $state = Set-RegValue -Path $item.Path -Name $item.Name -Value $item.Value -Type $type
        if ($state -eq '已设置') { $null = $changed.Add($item.Name) }
        if ($state -eq '失败') { $failed = $true }
    }
    if ($failed) {
        Add-Step -Step $Label -State '失败' -Note '至少一个值写入失败，详见上方错误'
    } elseif ($changed.Count -eq 0) {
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
        $queryText = ((powercfg /query SCHEME_CURRENT $SubGroup $Setting 2>$null) -join [Environment]::NewLine)
        $match = [regex]::Match($queryText, '0x([0-9a-fA-F]{8})')
        if ($match.Success) { return [Convert]::ToInt64($match.Groups[1].Value, 16) }
    } catch {
        return -1
    }
    return -1
}

function Invoke-PowerCfg {
    param([string[]]$Arguments)
    $null = & powercfg.exe @Arguments 2>&1
    return ($LASTEXITCODE -eq 0)
}

function Clear-DirectoryContent {
    param([string]$Path)
    $result = [PSCustomObject]@{ Path = $Path; Mode = '临时目录'; Removed = 0; Skipped = 0; State = '完成'; Detail = '' }
    if ([string]::IsNullOrWhiteSpace($Path) -or -not (Test-Path -LiteralPath $Path)) {
        $result.State = '跳过'
        $result.Detail = '目录不存在'
        return $result
    }
    $items = @()
    try {
        $items = @(Get-ChildItem -LiteralPath $Path -Force -ErrorAction Stop)
    } catch {
        $result.State = '失败'
        $result.Detail = '无法枚举：' + $_.Exception.Message
        return $result
    }
    foreach ($item in $items) {
        if ($DryRun) { $result.Removed++; continue }
        $removed = $false
        for ($attempt = 1; $attempt -le 2; $attempt++) {
            try {
                Remove-Item -LiteralPath $item.FullName -Recurse -Force -ErrorAction Stop
                $removed = $true
                break
            } catch {
                if ($attempt -ge 2) { $removed = $false } else { Start-Sleep -Milliseconds 150 }
            }
        }
        if ($removed) { $result.Removed++ } else { $result.Skipped++ }
    }
    if ($result.Skipped -gt 0) { $result.Detail = ('{0} 项被占用' -f $result.Skipped) }
    return $result
}

function Clear-RecycleContent {
    $result = [PSCustomObject]@{ Path = '回收站'; Mode = '回收站'; Removed = 0; Skipped = 0; State = '完成'; Detail = '' }
    if ($DryRun) {
        $result.State = '跳过'
        $result.Detail = '演练：不清理回收站'
        return $result
    }
    if (-not (Get-Command 'Clear-RecycleBin' -ErrorAction SilentlyContinue)) {
        $result.State = '跳过'
        $result.Detail = '系统没有 Clear-RecycleBin'
        return $result
    }
    try {
        Clear-RecycleBin -Force -Confirm:$false -ErrorAction Stop
        $result.Detail = '已清空'
    } catch {
        $message = $_.Exception.Message
        if ($message -match 'empty|为空|0x8000FFFF') {
            $result.State = '跳过'
            $result.Detail = '回收站本来就是空的'
        } else {
            $result.State = '警告'
            $result.Detail = '清理失败：' + $message
        }
    }
    return $result
}

function Test-LocalUserExists {
    param([string]$Name)
    try {
        $null = Get-LocalUser -Name $Name -ErrorAction Stop
        return $true
    } catch {
        return $false
    }
}

function Test-LocalGroupMember {
    param([string]$GroupSid, [string]$Name)
    try {
        $group = Get-LocalGroup -SID $GroupSid -ErrorAction Stop
        $members = @(Get-LocalGroupMember -Group $group -ErrorAction Stop)
        foreach ($member in $members) {
            if ([string]$member.Name -eq $Name) { return $true }
            if ([string]$member.Name -like ('*\' + $Name)) { return $true }
        }
    } catch {
        return $false
    }
    return $false
}

function Add-Check {
    param(
        [string]$Name,
        [ValidateSet('通过', '警告', '失败')][string]$State,
        [string]$Detail = '',
        [string]$Fix = ''
    )
    if ($State -eq '失败') { $script:CheckFailures++ }
    if ($State -eq '警告') { $script:CheckWarnings++ }
    if ($State -eq '通过') { $script:CheckPassed++ }
    $null = $script:Checks.Add([PSCustomObject]@{ Name = $Name; State = $State; Detail = $Detail; Fix = $Fix })
    $color = 'Gray'
    if ($State -eq '通过') { $color = 'Green' }
    if ($State -eq '警告') { $color = 'Yellow' }
    if ($State -eq '失败') { $color = 'Red' }
    if ($Detail) {
        Write-Host ('  [{0}] {1} — {2}' -f $State, $Name, $Detail) -ForegroundColor $color
    } else {
        Write-Host ('  [{0}] {1}' -f $State, $Name) -ForegroundColor $color
    }
    if ($Fix) {
        Write-Host ('         修复：' + $Fix) -ForegroundColor DarkGray
    }
}

function Get-RegValueSafe {
    param([string]$Path, [string]$Name)
    try {
        if (-not (Test-Path -LiteralPath $Path)) { return $null }
        $item = Get-ItemProperty -LiteralPath $Path -Name $Name -ErrorAction Stop
        return $item.$Name
    } catch {
        return $null
    }
}

function Get-PendingRebootReasons {
    $reasons = New-Object System.Collections.ArrayList
    if (Test-Path -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\WindowsUpdate\Auto Update\RebootRequired') {
        $null = $reasons.Add('Windows Update 已安装补丁等待重启')
    }
    if (Test-Path -LiteralPath 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Component Based Servicing\RebootPending') {
        $null = $reasons.Add('组件安装（CBS）等待重启')
    }
    $pendingRenames = Get-RegValueSafe -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager' -Name 'PendingFileRenameOperations'
    if ($null -ne $pendingRenames -and @($pendingRenames).Count -gt 0) {
        $null = $reasons.Add('存在挂起的文件改名/删除操作')
    }
    return $reasons
}

function Get-DisplayState {
    $state = [PSCustomObject]@{ Width = 0; Height = 0; Hz = 0; Name = '' }
    try {
        foreach ($controller in @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction Stop)) {
            $width = 0
            if ($controller.CurrentHorizontalResolution) { $width = [int]$controller.CurrentHorizontalResolution }
            if ($width -le 0) { continue }
            if ([string]$controller.Name -match 'Basic Display|Remote') { continue }
            $state.Width = $width
            $state.Height = [int]$controller.CurrentVerticalResolution
            $state.Hz = [int]$controller.CurrentRefreshRate
            $state.Name = [string]$controller.Name
            break
        }
    } catch {
        return $state
    }
    return $state
}
function Invoke-SysprepReadinessCheck {
    $script:CheckPassed = 0
    $script:CheckWarnings = 0
    $script:CheckFailures = 0
    $target = $script:ProfileTable[$Profile]

    # ---- 1. 系统版本 ----
    $os = $null
    try { $os = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop } catch { $os = $null }
    if ($os) {
        $caption = ([string]$os.Caption -replace 'Microsoft\s+', '').Trim()
        Add-Check '系统版本' '通过' ($caption + '（Build ' + [string]$os.BuildNumber + '，' + [string]$os.OSArchitecture + '）')
    } else {
        Add-Check '系统版本' '警告' '读取 Win32_OperatingSystem 失败' '手动确认是完整安装的 Windows，不是精简版/PE'
    }

    # ---- 2. 系统盘剩余空间 ----
    $freeGb = -1
    try {
        $driveName = ([string]$env:SystemDrive).TrimEnd(':')
        if (-not [string]::IsNullOrWhiteSpace($driveName)) {
            $freeGb = [math]::Round(((Get-PSDrive -Name $driveName -ErrorAction Stop).Free / 1GB), 1)
        }
    } catch {
        $freeGb = -1
    }
    if ($freeGb -lt 0) {
        Add-Check '系统盘剩余空间' '警告' '读取失败' '手动确认剩余空间 >= 10GB（sysprep 要写 Panther 日志与页面文件）'
    } elseif ($freeGb -lt 10) {
        Add-Check '系统盘剩余空间' '失败' ('当前 ' + $freeGb + ' GB') '清理或扩容到 10GB 以上再 sysprep'
    } else {
        Add-Check '系统盘剩余空间' '通过' ('当前 ' + $freeGb + ' GB')
    }

    # ---- 3. GPU 适配器（GPU-P 必须能看见 NVIDIA 卡）----
    $gpuName = ''
    $gpuStatus = ''
    try {
        foreach ($controller in @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction SilentlyContinue)) {
            if ([string]$controller.Name -match 'NVIDIA') {
                $gpuName = ([string]$controller.Name -replace '\s+', ' ').Trim()
                $gpuStatus = [string]$controller.Status
                break
            }
        }
    } catch {
        $gpuName = ''
    }
    if (-not $gpuName) {
        Add-Check 'GPU 驱动（NVIDIA 适配器）' '失败' '设备管理器里看不到 NVIDIA 适配器' '在宿主机执行 New-GameVm.ps1 -DriverCopyOnly 复制驱动，再启动 VM 确认'
    } elseif ($gpuStatus -and $gpuStatus -ne 'OK') {
        Add-Check 'GPU 驱动（NVIDIA 适配器）' '失败' ('状态 ' + $gpuStatus) '卸载客户机里的官方驱动包，重新复制宿主机驱动（GPU-P 客户机不要装官方驱动）'
    } else {
        Add-Check 'GPU 驱动（NVIDIA 适配器）' '通过' $gpuName
    }

    # ---- 4. GPU-P 关键 DLL ----
    $dllNames = @('nvapi64.dll', 'nvcuda.dll', 'nvEncodeAPI64.dll', 'nvml.dll')
    $missingDlls = @()
    $sys32 = Join-Path $env:SystemRoot 'System32'
    foreach ($dll in $dllNames) {
        if (-not (Test-Path -LiteralPath (Join-Path $sys32 $dll))) { $missingDlls += $dll }
    }
    if ($missingDlls.Count -gt 0) {
        Add-Check 'GPU-P 驱动 DLL' '失败' ('缺少：' + ($missingDlls -join '、')) '宿主机驱动复制不完整：关机后重跑 -DriverCopyOnly'
    } else {
        Add-Check 'GPU-P 驱动 DLL' '通过' ($dllNames -join '、')
    }

    # ---- 5. nvidia-smi / 驱动版本 ----
    $smiPath = ''
    if ($env:ProgramFiles) { $smiPath = Join-Path $env:ProgramFiles 'NVIDIA Corporation\NVSMI\nvidia-smi.exe' }
    if (-not (Test-Path -LiteralPath $smiPath)) {
        $cmd = Get-Command 'nvidia-smi.exe' -ErrorAction SilentlyContinue
        if ($cmd) { $smiPath = [string]$cmd.Source }
    }
    if (Test-Path -LiteralPath $smiPath) {
        try {
            $output = @(& $smiPath --query-gpu=name,driver_version --format=csv,noheader 2>$null)
            if ($output.Count -gt 0 -and -not [string]::IsNullOrWhiteSpace([string]$output[0])) {
                Add-Check 'nvidia-smi / 驱动版本' '通过' (([string]$output[0]).Trim() + '（客户机必须与宿主机同版本）')
            } else {
                Add-Check 'nvidia-smi / 驱动版本' '警告' 'nvidia-smi 没有输出' '在客户机手动执行 nvidia-smi 排查'
            }
        } catch {
            Add-Check 'nvidia-smi / 驱动版本' '警告' ('执行失败：' + $_.Exception.Message) '手动执行 nvidia-smi 确认 GPU-P 驱动已生效'
        }
    } else {
        Add-Check 'nvidia-smi / 驱动版本' '警告' '找不到 nvidia-smi.exe' '从宿主机 NVSMI 目录复制一份，便于验收'
    }

    # ---- 6. cg-agent 与登录任务 ----
    $agentExe = 'C:\cg\agent\cg-agent.exe'
    if (Test-Path -LiteralPath $agentExe) {
        Add-Check 'cg-agent 已安装' '通过' $agentExe
    } else {
        Add-Check 'cg-agent 已安装' '失败' ('找不到 ' + $agentExe) '先跑 install-agent.ps1 -Source <构建输出目录>，或用本脚本 -AgentSource'
    }
    $taskName = 'CgAgent'
    $taskState = ''
    if (Get-Command 'Get-ScheduledTask' -ErrorAction SilentlyContinue) {
        try {
            $task = Get-ScheduledTask -TaskName $taskName -ErrorAction Stop
            $taskState = [string]$task.State
        } catch {
            $taskState = ''
        }
    }
    if ($taskState) {
        Add-Check ('计划任务 ' + $taskName) '通过' ('状态 ' + $taskState)
    } else {
        Add-Check ('计划任务 ' + $taskName) '警告' '查询不到（或系统没有 ScheduledTasks 模块）' '确认 install-agent.ps1 已注册登录任务，否则 node-agent 只能手工拉 agent'
    }
    $resetScript = 'C:\cg\reset-session.ps1'
    if (Test-Path -LiteralPath $resetScript) {
        Add-Check 'guest 重置脚本' '通过' $resetScript
    } elseif (Test-Path -LiteralPath 'C:\cg\guest\reset-session.ps1') {
        Add-Check 'guest 重置脚本' '警告' '只在 C:\cg\guest 下找到' '复制到 C:\cg\reset-session.ps1（node-agent 的 ResetScriptPath 默认值）'
    } else {
        Add-Check 'guest 重置脚本' '警告' '镜像里没有 reset-session.ps1' '把 guest\reset-session.ps1 复制到 C:\cg\reset-session.ps1，否则软重置不可用'
    }

    # ---- 7. 显示模式 ----
    $display = Get-DisplayState
    $expect = ('{0}x{1}@{2}Hz' -f $target.Width, $target.Height, $target.Hz)
    if ($display.Width -le 0) {
        Add-Check '显示模式' '警告' '读不到当前分辨率（无头/虚拟显示器）' ('装虚拟显示器或假负载，手工确认 ' + $expect)
    } elseif ($display.Width -eq [int]$target.Width -and $display.Height -eq [int]$target.Height) {
        if ($display.Hz -gt 0 -and $display.Hz -ne [int]$target.Hz) {
            Add-Check '显示模式' '警告' ('{0}x{1}@{2}Hz（目标 {3}Hz）' -f $display.Width, $display.Height, $display.Hz, $target.Hz) '用 NVIDIA 控制面板锁定刷新率；sysprep 后首次开机要复核'
        } else {
            Add-Check '显示模式' '通过' ('{0}x{1}@{2}Hz' -f $display.Width, $display.Height, $display.Hz)
        }
    } else {
        Add-Check '显示模式' '警告' ('当前 {0}x{1}，目标 {2}' -f $display.Width, $display.Height, $expect) '客户端 Windows 没有 Set-DisplayResolution 时，用显示设置/NVIDIA 控制面板固定，再复核'
    }
    Add-Check 'HDR / 动态刷新率' '警告' '无法脚本化检测' '在显示设置与 NVIDIA 控制面板里关闭 HDR 与动态刷新率（采集会在 8bit/10bit 间跳变）'
    # ---- 8. 更新与挂起重启 ----
    $rebootReasons = @(Get-PendingRebootReasons)
    if ($rebootReasons.Count -gt 0) {
        Add-Check '挂起的重启' '失败' ($rebootReasons -join '；') '先重启一次并确认没有新的更新在装，再执行 sysprep'
    } else {
        Add-Check '挂起的重启' '通过' '没有检测到待重启标记'
    }
    $updateService = $null
    try { $updateService = Get-Service -Name 'wuauserv' -ErrorAction SilentlyContinue } catch { $updateService = $null }
    if ($updateService -and [string]$updateService.Status -eq 'Running') {
        Add-Check 'Windows Update 服务' '警告' 'wuauserv 正在运行，可能继续下载/安装补丁' '在维护窗口先装完补丁并重启，再 sysprep；不要直接停用服务'
    } elseif ($updateService) {
        Add-Check 'Windows Update 服务' '通过' ('wuauserv=' + [string]$updateService.Status)
    } else {
        Add-Check 'Windows Update 服务' '警告' '查询不到 wuauserv' '手动确认补丁状态（更新装到一半 sysprep 会失败）'
    }

    # ---- 9. 游戏账户与自动登录 ----
    $userExists = $false
    if (Get-Command 'Get-LocalUser' -ErrorAction SilentlyContinue) {
        try {
            $null = Get-LocalUser -Name $User -ErrorAction Stop
            $userExists = $true
        } catch {
            $userExists = $false
        }
    }
    if ($userExists) {
        Add-Check ('游戏用户 ' + $User) '通过' '本地账号存在'
    } else {
        Add-Check ('游戏用户 ' + $User) '失败' '本地账号不存在' '加 -CreateUser 创建，或手工建号；镜像发布后 agent 任务要用它登录'
    }
    $winlogon = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
    $autoLogonValue = Get-RegValueSafe -Path $winlogon -Name 'AutoAdminLogon'
    if ([string]$autoLogonValue -eq '1') {
        Add-Check '自动登录' '警告' 'AutoAdminLogon=1（sysprep /generalize 通常会清掉）' '发布后在首次开机里重配，或用 unattend.xml 的 AutoLogon；不要依赖 sysprep 保留'
        $plainPassword = Get-RegValueSafe -Path $winlogon -Name 'DefaultPassword'
        if (-not [string]::IsNullOrWhiteSpace([string]$plainPassword)) {
            Add-Check '自动登录明文密码' '警告' '注册表里有明文 DefaultPassword' 'sysprep 前删除该值，或改用 LSA secret / 组策略'
        }
    } else {
        Add-Check '自动登录' '通过' '未启用（推荐由 node-agent 拉起会话）'
    }

    # ---- 10. sysprep 自身与历史状态 ----
    $sysprepExe = Join-Path $env:SystemRoot 'System32\Sysprep\sysprep.exe'
    if (Test-Path -LiteralPath $sysprepExe) {
        Add-Check 'sysprep.exe' '通过' $sysprepExe
    } else {
        Add-Check 'sysprep.exe' '失败' '找不到 sysprep.exe' '确认系统是完整安装的 Windows（不是精简版/PE）'
    }
    $genState = Get-RegValueSafe -Path 'HKLM:\SYSTEM\Setup\Status\SysprepStatus' -Name 'GeneralizationState'
    $genValue = -1
    if ($null -ne $genState) {
        try { $genValue = [int]$genState } catch { $genValue = -1 }
    }
    if ($genValue -eq 7) {
        Add-Check 'sysprep 历史状态' '警告' 'GeneralizationState=7（本机已 generalize 过）' '同一镜像最多 3 次 generalize：换干净快照重做，别反复在一台机器上跑'
    } elseif ($genValue -ge 0) {
        Add-Check 'sysprep 历史状态' '通过' ('GeneralizationState=' + $genValue)
    } else {
        Add-Check 'sysprep 历史状态' '警告' '读不到 SysprepStatus' '手动确认未到 3 次上限；日志在 C:\Windows\System32\Sysprep\Panther'
    }
    $cleanupState = Get-RegValueSafe -Path 'HKLM:\SYSTEM\Setup\Status\SysprepStatus' -Name 'CleanupState'
    $cleanupValue = -1
    if ($null -ne $cleanupState) {
        try { $cleanupValue = [int]$cleanupState } catch { $cleanupValue = -1 }
    }
    if ($cleanupValue -gt 0 -and $cleanupValue -ne 7) {
        Add-Check 'sysprep 清理状态' '警告' ('CleanupState=' + $cleanupValue) '上次 sysprep 可能未完成，看 Panther\setuperr.log'
    }

    # ---- 11. Hyper-V 集成服务（node-agent 靠心跳判就绪）----
    $ices = $null
    try { $ices = Get-Service -Name 'vmickvpexchange' -ErrorAction SilentlyContinue } catch { $ices = $null }
    if ($ices) {
        Add-Check 'Hyper-V 集成服务（心跳）' '通过' ('vmickvpexchange=' + [string]$ices.Status)
    } else {
        Add-Check 'Hyper-V 集成服务（心跳）' '警告' '未检测到 vmickvpexchange' '确认已装 Hyper-V Integration Services，否则预热池等不到心跳'
    }
}

# ============================================================
# 0. 前置信息
# ============================================================

$osInfo = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
Write-Host ''
Write-Host '云游戏客户机黄金镜像准备（prepare-golden.ps1）' -ForegroundColor White
Write-Host ('主机 {0}    系统 {1}（Build {2}）' -f $env:COMPUTERNAME, ($osInfo.Caption -replace 'Microsoft\s+', '').Trim(), $osInfo.BuildNumber) -ForegroundColor Gray
Write-Host ('操作者 {0}    档位 {1}    游戏用户 {2}    时间 {3}' -f $script:CurrentIdentity, $Profile, $User, $script:StartedAt.ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray
if ($DryRun) {
    Write-Host '演练模式：不写注册表、不建用户、不装 agent、不清理、不 sysprep、不写报告。' -ForegroundColor Yellow
}
Write-Host '提示：HKCU 项只对当前执行用户生效；建议先建用户+自动登录，重启进游戏用户会话后再执行一次。' -ForegroundColor Yellow
if ($CheckOnly) {
    Write-Section 'sysprep 前检查清单（-CheckOnly，只读）'
    Invoke-SysprepReadinessCheck
    Write-Host ''
    Write-Host '检查汇总' -ForegroundColor White
    Write-Host ('-' * 76) -ForegroundColor DarkGray
    Write-Host ('通过 {0} 项 / 警告 {1} 项 / 失败 {2} 项' -f $script:CheckPassed, $script:CheckWarnings, $script:CheckFailures) -ForegroundColor White
    if ($script:CheckFailures -gt 0) {
        Write-Host '有失败项：按上面的「修复」处理后再 sysprep（sysprep 会把机器变模板，返工成本高）。' -ForegroundColor Red
        exit 1
    }
    Write-Host '自检通过：可以执行 sysprep（会关机，属破坏性操作，记得加 -Confirm）。' -ForegroundColor Green
    exit 0
}

# ============================================================
# 1. 睡眠 / 休眠 / 快速启动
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
    } elseif ($DryRun) {
        Add-Step -Step $item.Label -State '已设置' -Note ('powercfg /change ' + $item.Change + ' 0')
    } else {
        if (Invoke-PowerCfg -Arguments @('/change', $item.Change, '0')) {
            Add-Step -Step $item.Label -State '已设置'
        } else {
            Add-Step -Step $item.Label -State '失败' -Note 'powercfg 返回非 0，确认已提权'
        }
    }
}

$hiberFile = ''
if (-not [string]::IsNullOrWhiteSpace($env:SystemDrive)) {
    $hiberFile = Join-Path $env:SystemDrive 'hiberfil.sys'
}
if ([string]::IsNullOrWhiteSpace($hiberFile) -or -not (Test-Path -LiteralPath $hiberFile)) {
    Add-Step -Step '关闭休眠（hiberfil.sys 已不存在）' -State '已存在'
} elseif ($DryRun) {
    Add-Step -Step '关闭休眠（powercfg /hibernate off）' -State '已设置'
} else {
    if (Invoke-PowerCfg -Arguments @('/hibernate', 'off')) {
        Add-Step -Step '关闭休眠（powercfg /hibernate off）' -State '已设置' -Note '同时让快速启动失效'
    } else {
        Add-Step -Step '关闭休眠' -State '失败' -Note 'powercfg /hibernate off 返回非 0'
    }
}

$hiberbootState = Set-RegValue -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Power' -Name 'HiberbootEnabled' -Value 0 -Type DWord
Add-Step -Step '关闭快速启动（HiberbootEnabled=0）' -State $hiberbootState -Note '快速启动会让关机状态与 GPU 驱动/差分盘不一致'

# ============================================================
# 2. Windows 更新自动重启
# ============================================================

Write-Section 'Windows 更新'

if ($SkipUpdatePolicy) {
    Add-Step -Step '阻止更新自动重启（NoAutoRebootWithLoggedOnUsers）' -State '跳过' -Note '指定了 -SkipUpdatePolicy'
} else {
    $updateState = Set-RegValue -Path 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' -Name 'NoAutoRebootWithLoggedOnUsers' -Value 1 -Type DWord
    Add-Step -Step '阻止更新自动重启（NoAutoRebootWithLoggedOnUsers=1）' -State $updateState
    Write-Host '    风险：只阻止「有登录用户时自动重启」，补丁仍会下载安装；长期不重启会停在「待重启」。' -ForegroundColor Yellow
    Write-Host '          黄金镜像应在维护窗口手动更新并重新固化，不要直接停用 wuauserv。' -ForegroundColor Yellow
}

# ============================================================
# 3. Game Bar / Game DVR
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
# 4. 屏保与锁屏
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
# 5. 显示模式
# ============================================================

Write-Section '显示模式'

$displayTarget = $script:ProfileTable[$Profile]
if ($SkipDisplay) {
    Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $displayTarget.Width, $displayTarget.Height, $displayTarget.Hz) -State '跳过' -Note '指定了 -SkipDisplay'
} else {
    $currentWidth = 0
    $currentHeight = 0
    try {
        foreach ($controller in @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction SilentlyContinue)) {
            if ($controller.CurrentHorizontalResolution -and [int]$controller.CurrentHorizontalResolution -gt 0) {
                $currentWidth = [int]$controller.CurrentHorizontalResolution
                $currentHeight = [int]$controller.CurrentVerticalResolution
                break
            }
        }
    } catch {
        Write-Host ('    读取当前分辨率失败：' + $_.Exception.Message) -ForegroundColor Yellow
    }
    $setDisplayCommand = Get-Command 'Set-DisplayResolution' -ErrorAction SilentlyContinue
    if ($currentWidth -eq [int]$displayTarget.Width -and $currentHeight -eq [int]$displayTarget.Height) {
        Add-Step -Step ('分辨率 = {0}x{1}' -f $displayTarget.Width, $displayTarget.Height) -State '已存在' -Note ('刷新率请用 NVIDIA 控制面板锁定 {0}Hz' -f $displayTarget.Hz)
    } elseif ($null -eq $setDisplayCommand) {
        Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $displayTarget.Width, $displayTarget.Height, $displayTarget.Hz) -State '警告' -Note '当前系统没有 Set-DisplayResolution（客户端 Windows 常见）；请用 NVIDIA 控制面板或「设置 > 系统 > 显示」固定，并关闭 HDR'
    } elseif ($DryRun) {
        Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $displayTarget.Width, $displayTarget.Height, $displayTarget.Hz) -State '已设置' -Note ('Set-DisplayResolution -Width {0} -Height {1} -Force' -f $displayTarget.Width, $displayTarget.Height)
    } else {
        try {
            $null = Set-DisplayResolution -Width $displayTarget.Width -Height $displayTarget.Height -Force -ErrorAction Stop
            Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $displayTarget.Width, $displayTarget.Height, $displayTarget.Hz) -State '已设置' -Note ('刷新率需另用 NVIDIA 控制面板锁定 {0}Hz' -f $displayTarget.Hz)
        } catch {
            Add-Step -Step ('固定分辨率 {0}x{1}@{2}Hz' -f $displayTarget.Width, $displayTarget.Height, $displayTarget.Hz) -State '失败' -Note ('Set-DisplayResolution 失败：' + $_.Exception.Message)
        }
    }
    Add-Step -Step '关闭 HDR 与动态刷新率' -State '跳过' -Note '脚本无法可靠切换；请在显示设置/NVIDIA 控制面板关闭，避免采集在 8bit/10bit 间跳变'
}

# ============================================================
# 6. 游戏用户
# ============================================================

Write-Section '游戏用户'

$userExists = Test-LocalUserExists -Name $User
if ($CreateUser) {
    if ($userExists) {
        Add-Step -Step ('创建本地用户 ' + $User) -State '已存在'
    } elseif ($DryRun) {
        Add-Step -Step ('创建本地用户 ' + $User) -State '已设置' -Note 'New-LocalUser -NoPassword -PasswordNeverExpires'
        $userExists = $true
    } else {
        try {
            $null = New-LocalUser -Name $User -NoPassword -PasswordNeverExpires -Description '云游戏串流专用本地账号' -ErrorAction Stop
            $usersGroup = Get-LocalGroup -SID 'S-1-5-32-545' -ErrorAction Stop
            Add-LocalGroupMember -Group $usersGroup -Member $User -ErrorAction Stop
            $userExists = $true
            Add-Step -Step ('创建本地用户 ' + $User) -State '已设置' -Note '已加入 Users；无密码账号只适合物理隔离、受控的宿主机'
        } catch {
            Add-Step -Step ('创建本地用户 ' + $User) -State '失败' -Note $_.Exception.Message
        }
    }
} elseif ($userExists) {
    Add-Step -Step ('创建本地用户 ' + $User) -State '已存在' -Note '未指定 -CreateUser，沿用已有账号'
} else {
    Add-Step -Step ('创建本地用户 ' + $User) -State '跳过' -Note '未指定 -CreateUser；自动登录与 agent 任务会因账号不存在而失败'
}

if ($userExists -and $MakeUserAdmin) {
    if (Test-LocalGroupMember -GroupSid 'S-1-5-32-544' -Name $User) {
        Add-Step -Step ('把 ' + $User + ' 加入 Administrators') -State '已存在'
    } elseif ($DryRun) {
        Add-Step -Step ('把 ' + $User + ' 加入 Administrators') -State '已设置'
    } else {
        try {
            $adminGroup = Get-LocalGroup -SID 'S-1-5-32-544' -ErrorAction Stop
            Add-LocalGroupMember -Group $adminGroup -Member $User -ErrorAction Stop
            Add-Step -Step ('把 ' + $User + ' 加入 Administrators') -State '已设置' -Note '仅当游戏/agent 需要提权时使用；会扩大账号权限面'
        } catch {
            Add-Step -Step ('把 ' + $User + ' 加入 Administrators') -State '失败' -Note $_.Exception.Message
        }
    }
}

# ============================================================
# 7. 自动登录
# ============================================================

Write-Section '自动登录'

$winlogonPath = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
if (-not $AutoLogin) {
    Add-Step -Step '配置控制台自动登录' -State '跳过' -Note '未指定 -AutoLogin；推荐由 node-agent 拉起会话，见脚本头部替代方案'
} elseif (-not $userExists) {
    Add-Step -Step '配置控制台自动登录' -State '失败' -Note ('账号不存在：' + $User + '；先创建用户或改用 -CreateUser')
} else {
    $autoLogonState = Set-RegValue -Path $winlogonPath -Name 'AutoAdminLogon' -Value '1' -Type String
    $userNameState = Set-RegValue -Path $winlogonPath -Name 'DefaultUserName' -Value $User -Type String
    $passwordState = Set-RegValue -Path $winlogonPath -Name 'DefaultPassword' -Value $AutoLoginPassword -Type String
    $domainState = Set-RegValue -Path $winlogonPath -Name 'DefaultDomainName' -Value $env:COMPUTERNAME -Type String
    $autoLogonStates = @($autoLogonState, $userNameState, $passwordState, $domainState)
    if ($autoLogonStates -contains '失败') {
        Add-Step -Step '配置控制台自动登录' -State '失败' -Note '至少一个注册表值写入失败'
    } elseif ($DryRun) {
        Add-Step -Step '配置控制台自动登录' -State '已设置' -Note ('AutoAdminLogon=1，DefaultUserName=' + $User + '，DefaultPassword=***（演练）')
    } elseif ($autoLogonStates -contains '已设置') {
        Add-Step -Step '配置控制台自动登录' -State '已设置' -Note ('AutoAdminLogon=1，DefaultUserName=' + $User + '，DefaultPassword=***')
    } else {
        Add-Step -Step '配置控制台自动登录' -State '已存在'
    }

    # 清掉历史遗留的 AutoLogonCount，否则自动登录只生效 N 次就失效
    $hasAutoLogonCount = $false
    try {
        $null = (Get-ItemProperty -Path $winlogonPath -Name 'AutoLogonCount' -ErrorAction Stop).AutoLogonCount
        $hasAutoLogonCount = $true
    } catch {
        $hasAutoLogonCount = $false
    }
    if ($hasAutoLogonCount) {
        if ($DryRun) {
            Add-Step -Step '清除历史 AutoLogonCount' -State '已设置' -Note '演练，未删除'
        } else {
            try {
                Remove-ItemProperty -Path $winlogonPath -Name 'AutoLogonCount' -ErrorAction Stop
                Add-Step -Step '清除历史 AutoLogonCount' -State '已设置'
            } catch {
                Add-Step -Step '清除历史 AutoLogonCount' -State '警告' -Note $_.Exception.Message
            }
        }
    }
    Write-Host '    安全提示：DefaultPassword 是明文。请确认该机器只跑游戏、账号是专用低权限账号；' -ForegroundColor Yellow
    Write-Host '              部署完成后把 AutoAdminLogon 置 0 并删除 DefaultPassword，或改用 LSA secret/组策略方案。' -ForegroundColor Yellow
}

# ============================================================
# 8. 安装 cg-agent
# ============================================================

Write-Section '安装 cg-agent'

$installScript = Join-Path $PSScriptRoot 'install-agent.ps1'
if ($SkipAgent) {
    Add-Step -Step '安装 cg-agent 与登录任务' -State '跳过' -Note '指定了 -SkipAgent'
} elseif ([string]::IsNullOrWhiteSpace($AgentSource)) {
    Add-Step -Step '安装 cg-agent 与登录任务' -State '跳过' -Note '未指定 -AgentSource；可稍后单独运行 install-agent.ps1'
} elseif (-not (Test-Path -LiteralPath $installScript)) {
    Add-Step -Step '安装 cg-agent 与登录任务' -State '失败' -Note ('同目录找不到 install-agent.ps1：' + $installScript)
} else {
    try {
        $powershellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
        $childArgs = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $installScript, '-Source', $AgentSource, '-User', $User)
        if (-not [string]::IsNullOrWhiteSpace($AgentArgs)) {
            $childArgs += '-Args'
            $childArgs += $AgentArgs
        }
        if ($DryRun) { $childArgs += '-DryRun' }
        if ($Confirm) { $childArgs += '-Confirm' }
        Write-Host ('    调用：install-agent.ps1 -Source "' + $AgentSource + '" -User ' + $User) -ForegroundColor DarkGray
        $childOutput = @(& $powershellExe $childArgs 2>&1 | ForEach-Object { [string]$_ })
        $childExitCode = $LASTEXITCODE
        foreach ($line in $childOutput) { Write-Host ('    ' + $line) -ForegroundColor DarkGray }
        if ($childExitCode -ne 0) {
            Add-Step -Step '安装 cg-agent 与登录任务' -State '失败' -Note ('install-agent.ps1 退出码 ' + $childExitCode + '，详见上方输出')
        } elseif ($DryRun) {
            Add-Step -Step '安装 cg-agent 与登录任务' -State '已设置' -Note '演练：install-agent.ps1 -DryRun 已通过'
        } else {
            Add-Step -Step '安装 cg-agent 与登录任务' -State '已设置' -Note ('已注册计划任务 CgAgent，运行账号 ' + $User)
        }
    } catch {
        Add-Step -Step '安装 cg-agent 与登录任务' -State '失败' -Note $_.Exception.Message
    }
}

# ============================================================
# 9. 清理临时文件
# ============================================================

Write-Section '清理临时文件'

if ($SkipCleanup) {
    Add-Step -Step '清理临时文件与回收站' -State '跳过' -Note '指定了 -SkipCleanup'
} else {
    # 以 SYSTEM 运行时 %LOCALAPPDATA% 可能为空，Join-Path 会直接抛错，逐个判断。
    $cleanPaths = New-Object System.Collections.ArrayList
    if (-not [string]::IsNullOrWhiteSpace($env:TEMP)) { $null = $cleanPaths.Add($env:TEMP) }
    if (-not [string]::IsNullOrWhiteSpace($env:LOCALAPPDATA)) { $null = $cleanPaths.Add((Join-Path $env:LOCALAPPDATA 'Temp')) }
    if (-not [string]::IsNullOrWhiteSpace($env:SystemRoot)) { $null = $cleanPaths.Add((Join-Path $env:SystemRoot 'Temp')) }
    $totalRemoved = 0
    $totalSkipped = 0
    foreach ($cleanPath in $cleanPaths) {
        if ([string]::IsNullOrWhiteSpace($cleanPath)) { continue }
        $entry = Clear-DirectoryContent -Path $cleanPath
        $null = $script:CleanupEntries.Add($entry)
        $totalRemoved += [int]$entry.Removed
        $totalSkipped += [int]$entry.Skipped
        $state = '完成'
        if ($entry.State -eq '跳过') { $state = '跳过' }
        if ($entry.State -eq '警告') { $state = '警告' }
        if ($entry.State -eq '失败') { $state = '失败' }
        if ($entry.State -eq '完成') {
            $cleanNote = '删除 ' + $entry.Removed + ' 项'
            if (-not [string]::IsNullOrWhiteSpace($entry.Detail)) { $cleanNote = $cleanNote + '，' + $entry.Detail }
            Add-Step -Step ('清理 ' + $entry.Path) -State '已设置' -Note $cleanNote
        } else {
            Add-Step -Step ('清理 ' + $entry.Path) -State $state -Note $entry.Detail
        }
    }
    $recycleEntry = Clear-RecycleContent
    $null = $script:CleanupEntries.Add($recycleEntry)
    if ($recycleEntry.State -eq '完成') {
        Add-Step -Step '清空回收站' -State '已设置' -Note $recycleEntry.Detail
    } elseif ($recycleEntry.State -eq '跳过') {
        Add-Step -Step '清空回收站' -State '跳过' -Note $recycleEntry.Detail
    } else {
        Add-Step -Step '清空回收站' -State '警告' -Note $recycleEntry.Detail
    }
    if ($totalSkipped -gt 0) {
        Write-Host ('    注意：' + $totalSkipped + ' 个临时项被占用未删除，属正常现象（服务/杀软正在写）。') -ForegroundColor Yellow
    }
}

# ============================================================
# 9.5 sysprep 前检查清单（只读）
# ============================================================

if ($SkipChecks) {
    Write-Section 'sysprep 前检查清单'
    Add-Step -Step 'sysprep 前检查清单' -State '跳过' -Note '指定了 -SkipChecks（不推荐：问题会拖到发布后才暴露）'
} else {
    Write-Section 'sysprep 前检查清单（只读）'
    Invoke-SysprepReadinessCheck
    Write-Host ('  汇总：通过 {0} 项 / 警告 {1} 项 / 失败 {2} 项' -f $script:CheckPassed, $script:CheckWarnings, $script:CheckFailures) -ForegroundColor Gray
    if ($script:CheckFailures -gt 0) {
        Write-Host '  有失败项：-Sysprep 会被拦下；按上面的「修复」处理，或加 -SkipChecks 强制（不推荐）。' -ForegroundColor Yellow
    }
}

# ============================================================
# 10. 可选 sysprep
# ============================================================

Write-Section 'sysprep'

$runSysprep = $false
$sysprepPath = ''
if (-not [string]::IsNullOrWhiteSpace($env:SystemRoot)) {
    $sysprepPath = Join-Path $env:SystemRoot 'System32\Sysprep\sysprep.exe'
}
if ($SkipSysprep) {
    Add-Step -Step '执行 sysprep /generalize' -State '跳过' -Note '指定了 -SkipSysprep'
} elseif (-not $Sysprep) {
    Add-Step -Step '执行 sysprep /generalize' -State '跳过' -Note '未指定 -Sysprep（黄金镜像通常在发布前再 sysprep）'
} elseif (-not $SkipChecks -and $script:CheckFailures -gt 0) {
    Add-Step -Step '执行 sysprep /generalize' -State '失败' -Note ('sysprep 前检查有 ' + $script:CheckFailures + ' 项失败：按清单修复后重跑；确认要跳过检查加 -SkipChecks（不推荐）')
} elseif ($DryRun) {
    Add-Step -Step '执行 sysprep /generalize' -State '跳过' -Note '演练：不会真的关机'
} elseif ([string]::IsNullOrWhiteSpace($sysprepPath) -or -not (Test-Path -LiteralPath $sysprepPath)) {
    Add-Step -Step '执行 sysprep /generalize' -State '失败' -Note ('找不到 sysprep.exe：' + $sysprepPath)
} else {
    $runSysprep = $true
    Add-Step -Step '执行 sysprep /generalize' -State '已设置' -Note '汇总后执行 sysprep /generalize /oobe /shutdown，完成后自动关机'
    Write-Host '    注意：sysprep 可能清理自动登录与部分个性化设置；单镜像最多 3 次 generalize。' -ForegroundColor Yellow
    Write-Host '         完成后系统关机，VM 即成为模板；再次开机走 OOBE。' -ForegroundColor Yellow
}

# ============================================================
# 汇总与报告
# ============================================================

$setCount = 0
$existCount = 0
$skipCount = 0
$warnCount = 0
$failCount = 0
foreach ($row in $script:Steps) {
    if ($row.State -eq '已设置') { $setCount++ }
    if ($row.State -eq '已存在') { $existCount++ }
    if ($row.State -eq '跳过') { $skipCount++ }
    if ($row.State -eq '警告') { $warnCount++ }
    if ($row.State -eq '失败') { $failCount++ }
}

Write-Host ''
Write-Host '执行汇总' -ForegroundColor White
Write-Host ('-' * 76) -ForegroundColor DarkGray
foreach ($row in $script:Steps) {
    $color = 'Gray'
    if ($row.State -eq '已设置') { $color = 'Green' }
    if ($row.State -eq '已存在') { $color = 'DarkGray' }
    if ($row.State -eq '跳过') { $color = 'DarkGray' }
    if ($row.State -eq '警告') { $color = 'Yellow' }
    if ($row.State -eq '失败') { $color = 'Red' }
    Write-Host ('  {0,-6} {1}' -f $row.State, $row.Step) -ForegroundColor $color
    if ($row.Note) { Write-Host ('         ' + $row.Note) -ForegroundColor Gray }
}
Write-Host ('-' * 76) -ForegroundColor DarkGray
Write-Host ('已设置 {0} 项 / 已存在 {1} 项 / 跳过 {2} 项 / 警告 {3} 项 / 失败 {4} 项' -f $setCount, $existCount, $skipCount, $warnCount, $failCount) -ForegroundColor White

$resultText = 'ok'
if ($failCount -gt 0) { $resultText = 'failed' }

$report = [ordered]@{
    schemaVersion = 1
    host = $env:COMPUTERNAME
    operator = $script:CurrentIdentity
    profile = $Profile
    user = $User
    createUser = [bool]$CreateUser
    makeUserAdmin = [bool]$MakeUserAdmin
    autoLogin = [bool]$AutoLogin
    sysprepRequested = [bool]$Sysprep
    dryRun = [bool]$DryRun
    startedAt = $script:StartedAt.ToString('o')
    finishedAt = (Get-Date).ToString('o')
    result = $resultText
    counts = [ordered]@{ set = $setCount; exists = $existCount; skipped = $skipCount; warned = $warnCount; failed = $failCount }
    checkCounts = [ordered]@{ passed = $script:CheckPassed; warned = $script:CheckWarnings; failed = $script:CheckFailures }
    sysprepChecksSkipped = [bool]$SkipChecks
    checks = @($script:Checks)
    steps = @($script:Steps)
    cleanup = @($script:CleanupEntries)
}

if ($DryRun) {
    Write-Host ''
    Write-Host '演练完成：去掉 -DryRun 才会真正写入。' -ForegroundColor Yellow
    exit 0
}

try {
    if (-not (Test-Path -LiteralPath $script:LogRootPath)) {
        $null = New-Item -ItemType Directory -Path $script:LogRootPath -Force -ErrorAction Stop
    }
    $json = $report | ConvertTo-Json -Depth 6
    $encoding = New-Object System.Text.UTF8Encoding -ArgumentList $false
    [System.IO.File]::WriteAllText($script:ReportPath, $json, $encoding)
    Write-Host ''
    Write-Host ('报告：' + $script:ReportPath) -ForegroundColor Gray
} catch {
    Write-Host ('写报告失败：' + $_.Exception.Message) -ForegroundColor Red
    throw ('写准备报告失败：' + $script:ReportPath + '；' + $_.Exception.Message)
}

if ($failCount -gt 0) {
    Write-Host ''
    Write-Host ('有 ' + $failCount + ' 项失败，请逐条处理后重跑；其余步骤已生效。') -ForegroundColor Red
    exit 1
}

Write-Host ''
Write-Host '后续动作：' -ForegroundColor White
Write-Host '  1. 重启一次，确认没有屏保/锁屏/Game Bar 弹窗，分辨率与刷新率正确。' -ForegroundColor Gray
Write-Host '  2. 用游戏用户登录后再执行一次本脚本（HKCU 项只对当前用户生效）。' -ForegroundColor Gray
Write-Host '  3. 装游戏、登录一次完成首启更新，再关机固化镜像。' -ForegroundColor Gray
Write-Host '  4. 若启用了自动登录：部署后把 AutoAdminLogon 置 0 并删除 DefaultPassword，或改用无明文方案。' -ForegroundColor Yellow
Write-Host '  5. 发布前先跑 -CheckOnly 自检（驱动/agent/分辨率/更新/账户），全绿再加 -Sysprep -Confirm；sysprep 日志在 C:\Windows\System32\Sysprep\Panther。' -ForegroundColor Gray

if ($runSysprep) {
    Write-Host ''
    Write-Host '正在启动 sysprep /generalize /oobe /shutdown ...' -ForegroundColor Yellow
    try {
        $sysprepProcess = Start-Process -FilePath $sysprepPath -ArgumentList '/generalize /oobe /shutdown /quiet' -PassThru -ErrorAction Stop
        Start-Sleep -Seconds 8
        if ($sysprepProcess.HasExited -and $sysprepProcess.ExitCode -ne 0) {
            throw ('sysprep 启动后立即退出，ExitCode=' + $sysprepProcess.ExitCode + '；查看 C:\Windows\System32\Sysprep\Panther\setuperr.log。')
        }
        Write-Host 'sysprep 已启动，系统会在完成后自动关机；再次开机将进入 OOBE。' -ForegroundColor Yellow
    } catch {
        throw ('执行 sysprep 失败：' + $_.Exception.Message)
    }
}

exit 0
