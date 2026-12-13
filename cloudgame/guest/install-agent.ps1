#Requires -RunAsAdministrator

<#
.SYNOPSIS
    安装云游戏客户机 cg-agent：复制到 C:\cg\agent，写 agent.args，注册「登录时运行」的计划任务 CgAgent。

.DESCRIPTION
    执行位置：客户机（VM）内，需要管理员权限。通常在制作黄金镜像时装一次，之后随差分盘继承。

    做的事：
      1. 把 -Source（单个 exe 或整个构建输出目录）复制到 -TargetDir（默认 C:\cg\agent）。
      2. 把 -Args 原样写入 C:\cg\agent\agent.args（UTF-8 无 BOM，单行）。
      3. 注册计划任务 CgAgent：触发器「指定用户登录时」，主体为交互式会话（采集桌面必须有交互会话），
         失败自动重启（RestartCount/RestartInterval），不设执行时长上限。
      4. 可选 -StartNow：立即启动并等待进程出现，用于安装后自检。

    安全边界：
      * 不修改执行策略、防火墙、UAC、Defender 或任何系统安全策略；只写 C:\cg\agent 与一个计划任务。
      * 不访问网络，不安装第三方模块（只用系统自带 ScheduledTasks 模块）。
      * 覆盖安装时若 cg-agent 正在运行，必须先加 -Confirm 才允许结束它，避免悄悄杀掉正在串流的会话。

    注意：
      * 计划任务跑在「指定用户登录后」的交互会话里。若游戏以管理员身份运行，agent 也要有同等权限，
        否则 SendInput 会被 UIPI 拦截；可用 -RunLevel Highest（要求该用户在本机管理员组）。
      * agent.args 是明文文件。不要写入长期有效令牌；令牌应由 node-agent/控制面每次下发。

.PARAMETER Source
    agent 构建产物：cg-agent.exe 的路径，或包含 exe 与依赖 DLL 的整个输出目录。目录方式最稳。

.PARAMETER Arguments
    agent 默认命令行参数，写入 agent.args。通常留空，由 node-agent 启动时下发 --signaling/--session/--token。
    命令行可用别名 -Args（PowerShell 的 $args 是自动变量，不能直接作为参数名，命名绑定会静默失效）。

.PARAMETER User
    计划任务运行账号，默认为当前登录用户。必须是可交互登录的本机账号（不能是 SYSTEM/服务账号）。

.PARAMETER TargetDir
    agent 安装目录，默认 C:\cg\agent。

.PARAMETER TaskName
    计划任务名，默认 CgAgent。

.PARAMETER AgentExeName
    安装后的可执行文件名，默认 cg-agent.exe。

.PARAMETER RunLevel
    Highest（默认）或 Limited。Highest 要求 -User 在本机管理员组；注册失败会自动回退 Limited 并提示。

.PARAMETER RestartCount
    任务失败后的重启次数，默认 3（0 表示不重启）。

.PARAMETER RestartIntervalMinutes
    重启间隔分钟数，默认 1。

.PARAMETER ReadyTimeoutSec
    -StartNow 时等待进程出现的秒数，默认 10。

.PARAMETER DryRun
    演练：只打印将复制/写入/注册的内容，不改文件、不建任务。

.PARAMETER Confirm
    确认结束正在运行的旧 cg-agent（覆盖安装时必需）。

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\install-agent.ps1 -Source D:\build\agent\Release -User DESKTOP-01\cgplayer -DryRun

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\install-agent.ps1 -Source D:\build\agent\Release -User DESKTOP-01\cgplayer -StartNow -Confirm
#>
param(
    [string]$Source = '',
    [Alias('Args')][string]$Arguments = '',
    [string]$User = '',
    [string]$TargetDir = 'C:\cg\agent',
    [string]$TaskName = 'CgAgent',
    [string]$AgentExeName = 'cg-agent.exe',
    [ValidateSet('Highest', 'Limited')][string]$RunLevel = 'Highest',
    [int]$RestartCount = 3,
    [int]$RestartIntervalMinutes = 1,
    [int]$ReadyTimeoutSec = 10,
    [switch]$StartNow,
    [switch]$DryRun,
    [switch]$Confirm
)

$ErrorActionPreference = 'Stop'

function Write-Step {
    param([string]$Message, [string]$State = '信息')
    $color = 'Gray'
    if ($State -eq '完成') { $color = 'Green' }
    if ($State -eq '跳过') { $color = 'DarkGray' }
    if ($State -eq '警告') { $color = 'Yellow' }
    if ($State -eq '失败') { $color = 'Red' }
    Write-Host ('  [{0}] {1}' -f $State, $Message) -ForegroundColor $color
}

# ============================================================
# 参数校验
# ============================================================

if ([string]::IsNullOrWhiteSpace($Source)) {
    throw '缺少 -Source：请指向 cg-agent.exe，或包含它和依赖 DLL 的整个构建输出目录。'
}
if (@('Highest', 'Limited') -notcontains $RunLevel) {
    throw ('-RunLevel 只能是 Highest 或 Limited，当前为 ' + $RunLevel + '。')
}
if ($RestartCount -lt 0 -or $RestartCount -gt 10) {
    throw ('-RestartCount 必须在 0-10 之间，当前为 ' + $RestartCount + '。')
}
if ($RestartIntervalMinutes -lt 1 -or $RestartIntervalMinutes -gt 1440) {
    throw ('-RestartIntervalMinutes 必须在 1-1440 之间，当前为 ' + $RestartIntervalMinutes + '。')
}
if ($ReadyTimeoutSec -lt 1 -or $ReadyTimeoutSec -gt 120) {
    throw ('-ReadyTimeoutSec 必须在 1-120 秒之间，当前为 ' + $ReadyTimeoutSec + '。')
}

$sourcePath = $null
try {
    $sourcePath = (Resolve-Path -LiteralPath $Source -ErrorAction Stop).Path
} catch {
    throw ('-Source 不存在：' + $Source + '；请指向 cg-agent.exe 或 agent 构建输出目录。')
}
$sourceItem = Get-Item -LiteralPath $sourcePath -ErrorAction Stop
$sourceIsDirectory = [bool]$sourceItem.PSIsContainer
if (-not $sourceIsDirectory -and $sourceItem.Extension.ToLowerInvariant() -ne '.exe') {
    throw ('-Source 是文件但不是 .exe：' + $sourcePath + '。若 agent 依赖 WebRTC/D3D 等 DLL，请把 -Source 指向整个输出目录。')
}

$TargetDir = [System.IO.Path]::GetFullPath($TargetDir)
$AgentExeName = [System.IO.Path]::GetFileName($AgentExeName)
if ([string]::IsNullOrWhiteSpace($AgentExeName)) { $AgentExeName = 'cg-agent.exe' }
if (-not $AgentExeName.ToLowerInvariant().EndsWith('.exe')) { $AgentExeName = $AgentExeName + '.exe' }
$agentExePath = Join-Path $TargetDir $AgentExeName
$agentArgsPath = Join-Path $TargetDir 'agent.args'
$agentArguments = ''
if ($null -ne $Arguments) { $agentArguments = ([string]$Arguments).Trim() }

if ([string]::IsNullOrWhiteSpace($TaskName)) { throw '缺少 -TaskName（计划任务名）。' }
if ($TaskName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$') {
    throw ('-TaskName 不合法：' + $TaskName + '（只允许字母、数字、点、下划线、连字符）。')
}

if ([string]::IsNullOrWhiteSpace($User)) {
    $User = [Security.Principal.WindowsIdentity]::GetCurrent().Name
}
$User = $User.Trim()
$blockedUsers = @('system', 'nt authority\system', 'local service', 'nt authority\local service', 'network service', 'nt authority\network service', 'localservice', 'networkservice')
if ($blockedUsers -contains $User.ToLowerInvariant()) {
    throw ('-User 不能是系统账号（' + $User + '）：agent 必须跑在有交互桌面的用户会话里，否则采集不到画面。')
}
$accountValid = $false
try {
    $null = ([System.Security.Principal.NTAccount]$User).Translate([System.Security.Principal.SecurityIdentifier])
    $accountValid = $true
} catch {
    $accountValid = $false
}
if (-not $accountValid) {
    throw ('-User 不是本机/域上可解析的账号：' + $User + '。请用 whoami 的输出，例如 DESKTOP-01\cgplayer。')
}

if (-not (Get-Command 'Register-ScheduledTask' -ErrorAction SilentlyContinue)) {
    throw '当前系统缺少 ScheduledTasks 模块（Register-ScheduledTask）。Windows 7/2008 R2 不支持本脚本。'
}

# ============================================================
# 辅助函数
# ============================================================

function Get-RunningAgentProcesses {
    $leaf = [System.IO.Path]::GetFileNameWithoutExtension($AgentExeName)
    $result = New-Object System.Collections.ArrayList
    $candidates = @()
    try { $candidates = @(Get-Process -Name $leaf -ErrorAction SilentlyContinue) } catch { $candidates = @() }
    foreach ($proc in $candidates) {
        $exePath = ''
        try { $exePath = [string]$proc.Path } catch { $exePath = '' }
        if (-not [string]::IsNullOrWhiteSpace($exePath)) {
            if (-not $exePath.Equals($agentExePath, [System.StringComparison]::OrdinalIgnoreCase)) { continue }
        }
        $null = $result.Add($proc)
    }
    return @($result)
}

function Copy-AgentPayload {
    $copied = 0
    if ($sourceIsDirectory) {
        $children = @(Get-ChildItem -LiteralPath $sourcePath -Force -ErrorAction Stop)
        foreach ($child in $children) {
            Copy-Item -LiteralPath $child.FullName -Destination $TargetDir -Recurse -Force -ErrorAction Stop
            $copied++
        }
    } else {
        Copy-Item -LiteralPath $sourcePath -Destination $agentExePath -Force -ErrorAction Stop
        $copied = 1
    }
    return $copied
}

function Register-AgentTask {
    $action = New-ScheduledTaskAction -Execute $agentExePath -Argument $agentArguments -WorkingDirectory $TargetDir
    $trigger = New-ScheduledTaskTrigger -AtLogOn -User $User
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -MultipleInstances IgnoreNew -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount $RestartCount -RestartInterval (New-TimeSpan -Minutes $RestartIntervalMinutes)
    $principal = New-ScheduledTaskPrincipal -UserId $User -LogonType Interactive -RunLevel $RunLevel
    try {
        Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Settings $settings -Principal $principal -Description '云游戏客户机 agent：用户登录时在交互会话启动，用于采集桌面并串流' -Force -ErrorAction Stop | Out-Null
        return $RunLevel
    } catch {
        $firstError = $_.Exception.Message
        if ($RunLevel -ne 'Highest') {
            throw ('注册计划任务失败：' + $firstError + '。常见原因：任务名被占用、账号无「登录」权限、任务计划服务未运行。')
        }
        Write-Step ('以 Highest 注册失败（' + $firstError + '），回退 Limited 重试') -State '警告'
        $limitedPrincipal = New-ScheduledTaskPrincipal -UserId $User -LogonType Interactive -RunLevel Limited
        try {
            Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Settings $settings -Principal $limitedPrincipal -Description '云游戏客户机 agent：用户登录时在交互会话启动，用于采集桌面并串流' -Force -ErrorAction Stop | Out-Null
            return 'Limited'
        } catch {
            throw ('注册计划任务失败（Highest 与 Limited 都失败）：' + $firstError + '；Limited：' + $_.Exception.Message + '。请确认 -User 是本机有交互登录权限的账号。')
        }
    }
}

# ============================================================
# 主流程
# ============================================================

Write-Host ''
Write-Host '安装云游戏客户机 cg-agent' -ForegroundColor White
Write-Host ('来源 {0}   目标 {1}' -f $sourcePath, $TargetDir) -ForegroundColor Gray
Write-Host ('账号 {0}    任务 {1}    运行级别 {2}    时间 {3}' -f $User, $TaskName, $RunLevel, (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray
if ($DryRun) {
    Write-Host '演练模式：不复制文件、不写 agent.args、不注册计划任务。' -ForegroundColor Yellow
}

# 步骤 1：目标目录
if (-not (Test-Path -LiteralPath $TargetDir)) {
    if ($DryRun) {
        Write-Step ('将创建目录 ' + $TargetDir) -State '跳过'
    } else {
        $null = New-Item -ItemType Directory -Path $TargetDir -Force -ErrorAction Stop
        Write-Step ('已创建目录 ' + $TargetDir) -State '完成'
    }
} else {
    Write-Step ('目标目录已存在 ' + $TargetDir) -State '已存在'
}

# 步骤 2：结束正在运行的旧 agent
$running = @(Get-RunningAgentProcesses)
if ($running.Count -eq 0) {
    Write-Step '没有正在运行的 cg-agent' -State '跳过'
} elseif ($DryRun) {
    Write-Step ('检测到运行中的 cg-agent（PID ' + (($running | ForEach-Object { $_.Id }) -join ', ') + '），演练不结束进程') -State '跳过'
} elseif (-not $Confirm) {
    throw ('cg-agent 正在运行（PID ' + (($running | ForEach-Object { $_.Id }) -join ', ') + '）。覆盖安装需要先停止它：加 -Confirm 由脚本结束进程，或手工关闭后重试。')
} else {
    foreach ($proc in $running) {
        try {
            Stop-Process -Id $proc.Id -Force -ErrorAction Stop
        } catch {
            throw ('结束旧 cg-agent（PID ' + $proc.Id + '）失败：' + $_.Exception.Message + '。请手工结束后再安装。')
        }
    }
    $deadline = (Get-Date).AddSeconds(5)
    while ((Get-Date) -lt $deadline) {
        if (@(Get-RunningAgentProcesses).Count -eq 0) { break }
        Start-Sleep -Milliseconds 200
    }
    if (@(Get-RunningAgentProcesses).Count -gt 0) {
        throw '旧 cg-agent 在 5 秒内未退出，可能被服务保护或正在写崩溃转储；请手工结束后再安装。'
    }
    Write-Step ('已结束 ' + $running.Count + ' 个旧 cg-agent 进程') -State '完成'
}

# 步骤 3：复制文件
if ($DryRun) {
    if ($sourceIsDirectory) {
        $planned = @(Get-ChildItem -LiteralPath $sourcePath -Force -ErrorAction SilentlyContinue)
        Write-Step ('将复制 ' + $planned.Count + ' 个顶层项到 ' + $TargetDir) -State '跳过'
    } else {
        Write-Step ('将复制 ' + $sourcePath + ' 到 ' + $agentExePath) -State '跳过'
    }
} else {
    try {
        $copied = Copy-AgentPayload
        Write-Step ('已复制 ' + $copied + ' 个顶层项到 ' + $TargetDir) -State '完成'
    } catch {
        throw ('复制 agent 文件失败：' + $_.Exception.Message + '。常见原因：目标文件被杀毒软件/正在运行的 agent 占用、磁盘空间不足、无写入权限。')
    }
    if (-not (Test-Path -LiteralPath $agentExePath)) {
        throw ('复制后找不到可执行文件：' + $agentExePath + '。目录方式安装时，请确认源目录里包含 ' + $AgentExeName + '（或用 -AgentExeName 指定实际文件名）。')
    }
}

if (-not $sourceIsDirectory -and -not $DryRun) {
    $dllCount = 0
    try { $dllCount = @(Get-ChildItem -LiteralPath $TargetDir -Filter '*.dll' -File -ErrorAction SilentlyContinue).Count } catch { $dllCount = 0 }
    if ($dllCount -eq 0) {
        Write-Step '单文件安装且目标目录没有 DLL：agent 依赖的 WebRTC/D3D 运行库需已存在，否则启动会报缺 DLL' -State '警告'
    }
}

# 步骤 4：写 agent.args
if ($DryRun) {
    Write-Step ('将写入 ' + $agentArgsPath + '：' + $agentArguments) -State '跳过'
} else {
    try {
        $encoding = New-Object System.Text.UTF8Encoding -ArgumentList $false
        [System.IO.File]::WriteAllText($agentArgsPath, $agentArguments + [Environment]::NewLine, $encoding)
        Write-Step ('已写入 ' + $agentArgsPath) -State '完成'
    } catch {
        throw ('写 agent.args 失败：' + $_.Exception.Message + '（路径 ' + $agentArgsPath + '）。')
    }
}
if ([string]::IsNullOrWhiteSpace($agentArguments)) {
    Write-Step 'agent.args 为空：agent 启动还需 --signaling/--session/--token，通常由 node-agent 每次下发' -State '警告'
} elseif ($agentArguments -match '(?i)token') {
    Write-Step 'agent.args 里含 token：这是明文文件，建议只放固定参数，令牌由控制面每次下发并及时轮换' -State '警告'
}

# 步骤 5：注册计划任务
if ($DryRun) {
    Write-Step ('将注册计划任务 ' + $TaskName + '：登录用户 ' + $User + ' -> ' + $agentExePath + ' ' + $agentArguments) -State '跳过'
    Write-Step ('任务设置：交互式会话，RunLevel=' + $RunLevel + '，失败重启 ' + $RestartCount + ' 次，间隔 ' + $RestartIntervalMinutes + ' 分钟') -State '跳过'
} else {
    try {
        $effectiveRunLevel = Register-AgentTask
    } catch {
        throw $_.Exception.Message
    }
    $registered = Get-ScheduledTask -TaskName $TaskName -ErrorAction Stop
    Write-Step ('已注册计划任务 ' + $TaskName + '（登录触发，交互式会话，RunLevel=' + $effectiveRunLevel + '）') -State '完成'
    if ($null -ne $registered.Settings) {
        $executionLimit = [string]$registered.Settings.ExecutionTimeLimit
        if ($executionLimit -eq '00:00:00' -or $executionLimit -eq 'PT0S') { $executionLimit = '无限制' }
        Write-Step ('任务设置：失败重启 ' + $registered.Settings.RestartCount + ' 次，间隔 ' + $registered.Settings.RestartInterval + '，执行时长上限 ' + $executionLimit) -State '信息'
    }
}

# 步骤 6：可选自检启动
if ($StartNow -and -not $DryRun) {
    try {
        Start-ScheduledTask -TaskName $TaskName -ErrorAction Stop
    } catch {
        throw ('计划任务已注册，但立即启动失败：' + $_.Exception.Message + '。请检查任务历史与 agent.args。')
    }
    $deadline = (Get-Date).AddSeconds($ReadyTimeoutSec)
    $started = $null
    while ((Get-Date) -lt $deadline) {
        $procs = @(Get-RunningAgentProcesses)
        if ($procs.Count -gt 0) {
            Start-Sleep -Milliseconds 500
            $procs = @(Get-RunningAgentProcesses)
            if ($procs.Count -gt 0) { $started = $procs[0]; break }
        }
        Start-Sleep -Milliseconds 200
    }
    if ($null -eq $started) {
        throw ('计划任务已注册，但启动后 ' + $ReadyTimeoutSec + ' 秒内未发现 cg-agent 进程。检查 agent.args 是否正确、依赖 DLL 是否齐全（事件查看器 -> 应用程序日志）。')
    }
    Write-Step ('自检通过：cg-agent 已启动（PID ' + $started.Id + '）') -State '完成'
}

Write-Host ''
Write-Host '安装完成' -ForegroundColor Green
Write-Host ('  可执行文件 ：{0}' -f $agentExePath) -ForegroundColor Gray
Write-Host ('  启动参数   ：{0}' -f $(if ($agentArguments) { $agentArguments } else { '（空）' })) -ForegroundColor Gray
Write-Host ('  计划任务   ：{0}（用户登录时启动，交互式会话）' -f $TaskName) -ForegroundColor Gray
Write-Host ('  运行账号   ：{0}' -f $User) -ForegroundColor Gray
Write-Host ''
Write-Host '说明与边界：' -ForegroundColor White
Write-Host '  1. 本脚本没有修改执行策略、防火墙、UAC、Defender 或任何安全策略；这些需要按现场规范单独处理。' -ForegroundColor Gray
Write-Host '  2. agent 必须在交互式桌面会话里跑；计划任务只在 -User 登录后触发，无登录会话时不会启动。' -ForegroundColor Gray
Write-Host '  3. 若游戏以管理员运行，agent 也需同等权限，否则输入注入会被 UIPI 拦截。' -ForegroundColor Gray
Write-Host '  4. 覆盖安装前先确认没有正在串流的会话；-Confirm 只用于结束旧进程，不影响注册。' -ForegroundColor Gray
Write-Host '  5. C:\cg 由管理员创建，游戏用户默认只有读/执行；agent 若需要写 C:\cg\logs，请用 icacls 单独授权。' -ForegroundColor Gray
exit 0
