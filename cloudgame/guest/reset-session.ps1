#Requires -RunAsAdministrator

<#
.SYNOPSIS
    云游戏 Windows 客户机会话软重置：停游戏/启动器/浏览器、清临时文件、复位显示、重启 cg-agent。

.DESCRIPTION
    执行位置：客户机（VM）内，需要管理员权限。通常由宿主机 node-agent 通过 PowerShell Direct 调用：

        Invoke-Command -VMName CG-01 -Credential $cred -ScriptBlock {
            & 'C:\cg\reset-session.ps1' -SessionId $using:sessionId -Confirm
        }

    也可在 VM 内手工执行：

        powershell -ExecutionPolicy Bypass -File C:\cg\reset-session.ps1 -SessionId s-001 -Confirm

    安全边界（硬编码，策略文件只能收紧不能放宽）：
      1. 只处理白名单里的进程；白名单来自 C:\cg\reset-policy.json，文件缺失时用内置默认。
      2. 永远不结束：当前脚本及其父进程链、会话 0 的进程（服务/系统）、%SystemRoot% 下的进程、
         受保护名单（explorer/dwm/lsass/cg-agent/Hyper-V 集成服务等）。
      3. 只清临时目录与 C:\cg\sessions\current 下的临时子项；绝不删除 .vhdx/.vhd 与 state.json。
      4. 不修改注册表、安全策略、防火墙、驱动；分辨率复位仅在 Set-DisplayResolution 存在时执行。

    执行顺序：停白名单进程 -> 停 cg-agent（避免它占着临时文件）-> 清临时文件 -> 复位显示 -> 起 cg-agent 并等就绪。
    即使清理或显示阶段出错，也会继续把 agent 拉起来，不会把会话留在「无 agent」状态。

    幂等：可反复执行；没有进程可杀、临时目录为空时都记为「跳过」。

    结果：写 C:\cg\logs\reset-<sessionId>.json（耗时、清理项、失败项、agent/display 状态）。
          有失败项退出码 1，否则 0；-DryRun 只打印计划、不落盘、退出码 0。

    破坏性保护：结束进程与删文件属破坏性操作，必须显式 -Confirm（或先用 -DryRun 看计划），
    否则直接报错退出，避免误双击就清掉一桌面程序。

.PARAMETER SessionId
    会话标识，用于日志文件名；控制面/agent 的 sessionId。只保留字母数字与 ._-，其余替换为 _。

.PARAMETER AgentExe
    cg-agent 可执行文件路径，默认 C:\cg\agent\cg-agent.exe。

.PARAMETER Profile
    画质档位，决定复位后的分辨率：1080p60=1920x1080、2k60=2560x1440、4k144=3840x2160。
    刷新率无法用 Set-DisplayResolution 设置，需在镜像里用 NVIDIA 控制面板固定。

.PARAMETER PolicyPath
    重置白名单 JSON 路径，默认 C:\cg\reset-policy.json；文件不存在时使用内置默认白名单。

.PARAMETER LogRoot
    日志根目录，默认 C:\cg\logs。

.PARAMETER SessionRoot
    会话临时目录，默认 C:\cg\sessions\current。

.PARAMETER TaskName
    cg-agent 的计划任务名，默认 CgAgent；不存在时退回直接启动进程。

.PARAMETER CloseTimeoutSec
    CloseMainWindow 之后等待进程自行退出的秒数，默认 2。

.PARAMETER AgentReadyTimeoutSec
    重启 agent 后等待就绪的秒数，默认 10。

.PARAMETER AllUserTemp
    额外清理 C:\Users\<每个用户>\AppData\Local\Temp。PowerShell Direct 以调用方账号运行，
    若该账号不是游戏用户，默认只清到调用方的 %TEMP%；需要清游戏用户的临时目录时加此开关。

.PARAMETER SkipDisplay
    跳过分辨率复位。

.PARAMETER DryRun
    演练：只打印将要做的事，不杀进程、不删文件、不重启 agent、不写日志。

.PARAMETER Confirm
    确认执行破坏性操作；不加此开关（且不是 -DryRun）时脚本拒绝执行。

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\reset-session.ps1 -SessionId s-001 -DryRun

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\reset-session.ps1 -SessionId s-001 -Profile 2k60 -Confirm

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\reset-session.ps1 -SessionId s-002 -AllUserTemp -Confirm
#>
param(
    [string]$SessionId = '',
    [string]$AgentExe = 'C:\cg\agent\cg-agent.exe',
    [ValidateSet('1080p60', '2k60', '4k144')][string]$Profile = '1080p60',
    [string]$PolicyPath = 'C:\cg\reset-policy.json',
    [string]$LogRoot = 'C:\cg\logs',
    [string]$SessionRoot = 'C:\cg\sessions\current',
    [string]$TaskName = 'CgAgent',
    [int]$CloseTimeoutSec = 2,
    [int]$AgentReadyTimeoutSec = 10,
    [switch]$AllUserTemp,
    [switch]$SkipDisplay,
    [switch]$DryRun,
    [switch]$Confirm
)

$ErrorActionPreference = 'Stop'

# ============================================================
# 运行状态
# ============================================================

$script:StartedAt = Get-Date
$script:Stopwatch = [System.Diagnostics.Stopwatch]::StartNew()
$script:Steps = New-Object System.Collections.ArrayList
$script:Failures = New-Object System.Collections.ArrayList
$script:Warnings = New-Object System.Collections.ArrayList
$script:SkippedItems = New-Object System.Collections.ArrayList
$script:StoppedProcesses = New-Object System.Collections.ArrayList
$script:SkippedProcesses = New-Object System.Collections.ArrayList
$script:CleanedItems = New-Object System.Collections.ArrayList
$script:DisplayState = '跳过'
$script:DisplayDetail = ''
$script:AgentPid = 0

# ============================================================
# 参数校验
# ============================================================

if ([string]::IsNullOrWhiteSpace($SessionId)) {
    throw '缺少 -SessionId：日志文件名需要会话标识，例如 -SessionId s-001。'
}
if (@('1080p60', '2k60', '4k144') -notcontains $Profile) {
    throw ('-Profile 不合法：' + $Profile + '；只支持 1080p60 / 2k60 / 4k144。')
}
if (-not $DryRun -and -not $Confirm) {
    throw ('软重置会强制结束进程并删除临时文件（SessionId=' + $SessionId + '）。确认执行请加 -Confirm；只想看计划请用 -DryRun。')
}
if ($CloseTimeoutSec -lt 0 -or $CloseTimeoutSec -gt 30) {
    throw ('-CloseTimeoutSec 必须在 0-30 秒之间，当前为 ' + $CloseTimeoutSec + '。')
}
if ($AgentReadyTimeoutSec -lt 1 -or $AgentReadyTimeoutSec -gt 120) {
    throw ('-AgentReadyTimeoutSec 必须在 1-120 秒之间，当前为 ' + $AgentReadyTimeoutSec + '。')
}

$script:SafeSessionId = ($SessionId -replace '[^A-Za-z0-9._-]', '_')
if ([string]::IsNullOrWhiteSpace($script:SafeSessionId)) { $script:SafeSessionId = 'unknown' }
$script:LogRootPath = [Environment]::ExpandEnvironmentVariables($LogRoot)
$script:LogPath = Join-Path $script:LogRootPath ('reset-' + $script:SafeSessionId + '.json')
$script:SessionRoot = [Environment]::ExpandEnvironmentVariables($SessionRoot)

$script:AgentExe = [Environment]::ExpandEnvironmentVariables($AgentExe)
if (-not [System.IO.Path]::IsPathRooted($script:AgentExe)) {
    throw ('-AgentExe 必须是绝对路径：' + $script:AgentExe)
}
$script:AgentDir = Split-Path -Parent $script:AgentExe
$script:AgentArgsPath = Join-Path $script:AgentDir 'agent.args'
$script:AgentKey = [System.IO.Path]::GetFileNameWithoutExtension($script:AgentExe).ToLowerInvariant()
if ([string]::IsNullOrWhiteSpace($script:AgentKey)) { $script:AgentKey = 'cg-agent' }

$script:ProfileTable = @{
    '1080p60' = @{ Width = 1920; Height = 1080; Hz = 60 }
    '2k60'    = @{ Width = 2560; Height = 1440; Hz = 60 }
    '4k144'   = @{ Width = 3840; Height = 2160; Hz = 144 }
}

# ============================================================
# 通用输出与记录
# ============================================================

function Write-Step {
    param(
        [string]$Message,
        [string]$State = '信息',
        [int]$ElapsedMs = -1
    )
    $suffix = ''
    if ($ElapsedMs -ge 0) { $suffix = ('（{0} ms）' -f $ElapsedMs) }
    $color = 'Gray'
    if ($State -eq '完成') { $color = 'Green' }
    if ($State -eq '跳过') { $color = 'DarkGray' }
    if ($State -eq '警告') { $color = 'Yellow' }
    if ($State -eq '失败') { $color = 'Red' }
    Write-Host ('  [{0}] {1}{2}' -f $State, $Message, $suffix) -ForegroundColor $color
}

function Add-Failure {
    param([string]$Step, [string]$Target, [string]$Reason)
    $null = $script:Failures.Add([PSCustomObject]@{ Step = $Step; Target = $Target; Reason = $Reason })
    Write-Step -Message ('{0}：{1}（{2}）' -f $Step, $Reason, $Target) -State '失败'
}

function Add-Warning {
    param([string]$Message)
    $null = $script:Warnings.Add($Message)
    Write-Step -Message $Message -State '警告'
}

function Add-Phase {
    param([string]$Name, [double]$Seconds, [string]$State, [string]$Note = '')
    $ms = [int]([math]::Round($Seconds * 1000))
    $null = $script:Steps.Add([PSCustomObject]@{ Name = $Name; State = $State; Milliseconds = $ms; Note = $Note })
    if ([string]::IsNullOrWhiteSpace($Note)) {
        Write-Step -Message $Name -State $State -ElapsedMs $ms
    } else {
        Write-Step -Message ($Name + '：' + $Note) -State $State -ElapsedMs $ms
    }
}

# ============================================================
# 白名单策略
# ============================================================

function Get-JsonStringArray {
    param($InputObject, [string]$Name)
    $result = New-Object System.Collections.ArrayList
    if ($null -eq $InputObject) { return @() }
    $prop = $null
    foreach ($candidate in $InputObject.PSObject.Properties) {
        if ($candidate.Name -eq $Name) { $prop = $candidate; break }
    }
    if ($null -eq $prop -or $null -eq $prop.Value) { return @() }
    foreach ($value in @($prop.Value)) {
        if ($null -eq $value) { continue }
        $text = [string]$value
        if ([string]::IsNullOrWhiteSpace($text)) { continue }
        $null = $result.Add($text.Trim())
    }
    return @($result)
}

function ConvertTo-ProcessKey {
    param([string]$Name)
    if ($null -eq $Name) { return '' }
    $text = ([string]$Name).Trim().ToLowerInvariant()
    if ($text.EndsWith('.exe')) { $text = $text.Substring(0, $text.Length - 4) }
    return $text
}

function Get-ResetPolicy {
    param([string]$Path)
    $policy = [PSCustomObject]@{
        Source = '内置默认'
        KillProcesses = @(
            'steam', 'steamwebhelper', 'steamservice',
            'EpicGamesLauncher', 'EpicWebHelper',
            'Battle.net', 'RiotClientServices', 'RiotClientUx', 'LeagueClient', 'LeagueClientUx',
            'VALORANT', 'VALORANT-Win64-Shipping', 'UbisoftConnect', 'upc', 'GalaxyClient',
            'WeGame', 'QQGame', 'HYP',
            'GenshinImpact', 'YuanShen', 'StarRail', 'ZenlessZoneZero',
            'cs2', 'csgo', 'dota2', 'TslGame', 'r5apex', 'RainbowSix', 'Overwatch',
            'GTA5', 'RDR2', 'eldenring', 'Cyberpunk2077', 'witcher3', 'Palworld-Win64-Shipping',
            'chrome', 'msedge', 'firefox', 'opera', 'brave', 'QQBrowser', '360chrome', 'SogouExplorer'
        )
        ProtectedProcesses = @(
            'System', 'Idle', 'Registry', 'MemCompression',
            'smss', 'csrss', 'wininit', 'winlogon', 'services', 'lsass', 'svchost', 'spoolsv',
            'dwm', 'explorer', 'sihost', 'ctfmon', 'taskhostw', 'fontdrvhost', 'conhost',
            'ShellExperienceHost', 'StartMenuExperienceHost', 'SearchHost', 'SearchApp',
            'TextInputHost', 'RuntimeBroker', 'dllhost', 'LockApp', 'LogonUI', 'UserOOBEBroker',
            'ApplicationFrameHost', 'SystemSettings', 'backgroundTaskHost', 'smartscreen',
            'powershell', 'pwsh', 'wsmprovhost', 'WmiPrvSE', 'wmiprvse',
            'MsMpEng', 'NisSrv', 'MpDefenderCoreService', 'SecurityHealthService', 'SecurityHealthHost',
            'SecurityHealthSystray', 'TrustedInstaller', 'TiWorker', 'MoUsoCoreWorker', 'SgrmBroker',
            'audiodg', 'WUDFHost', 'dasHost', 'vmcompute', 'vmms',
            'vmicheartbeat', 'vmickvpexchange', 'vmicrdv', 'vmicshutdown', 'vmictimesync', 'vmicvss',
            'cg-agent', 'nvcontainer', 'NVDisplay.Container', 'nvidia-smi'
        )
        CleanPaths = @('%TEMP%', '%LOCALAPPDATA%\Temp')
        SessionTempNames = @('tmp', 'temp', 'cache', 'caches', 'crashes', 'crashdumps', 'logs', 'downloads')
        SessionTempExtensions = @('.tmp', '.temp', '.log', '.dmp', '.etl', '.bak', '.old')
    }

    if (-not (Test-Path -LiteralPath $Path)) { return $policy }

    $raw = ''
    try {
        $raw = Get-Content -LiteralPath $Path -Raw -Encoding UTF8 -ErrorAction Stop
    } catch {
        throw ('读取重置白名单失败：' + $Path + '；' + $_.Exception.Message + '。请修正权限或编码，或删除该文件改用内置默认。')
    }
    if ([string]::IsNullOrWhiteSpace($raw)) {
        Add-Warning ('白名单文件为空，已回退内置默认：' + $Path)
        return $policy
    }
    $json = $null
    try {
        $json = $raw | ConvertFrom-Json -ErrorAction Stop
    } catch {
        throw ('解析重置白名单 JSON 失败：' + $Path + '；' + $_.Exception.Message + '。为避免带病运行，本次重置中止（内置白名单不会被悄悄启用）。')
    }

    $policy.Source = $Path
    $extraKill = @(Get-JsonStringArray -InputObject $json -Name 'killProcesses')
    if ($extraKill.Count -gt 0) { $policy.KillProcesses = @($policy.KillProcesses) + $extraKill }
    $extraProtected = @(Get-JsonStringArray -InputObject $json -Name 'protectedProcesses')
    if ($extraProtected.Count -gt 0) { $policy.ProtectedProcesses = @($policy.ProtectedProcesses) + $extraProtected }
    $extraClean = @(Get-JsonStringArray -InputObject $json -Name 'cleanPaths')
    if ($extraClean.Count -gt 0) { $policy.CleanPaths = @($policy.CleanPaths) + $extraClean }
    $extraNames = @(Get-JsonStringArray -InputObject $json -Name 'sessionTempNames')
    if ($extraNames.Count -gt 0) { $policy.SessionTempNames = @($policy.SessionTempNames) + $extraNames }
    $extraExt = @(Get-JsonStringArray -InputObject $json -Name 'sessionTempExtensions')
    if ($extraExt.Count -gt 0) { $policy.SessionTempExtensions = @($policy.SessionTempExtensions) + $extraExt }
    return $policy
}

$script:Policy = Get-ResetPolicy -Path $PolicyPath
$script:PolicySource = [string]$script:Policy.Source

$script:ProtectedKeys = @{}
foreach ($name in @($script:Policy.ProtectedProcesses)) {
    $key = ConvertTo-ProcessKey -Name $name
    if (-not [string]::IsNullOrWhiteSpace($key)) { $script:ProtectedKeys[$key] = $true }
}

$script:KillKeys = New-Object System.Collections.ArrayList
$seenKill = @{}
foreach ($name in @($script:Policy.KillProcesses)) {
    $key = ConvertTo-ProcessKey -Name $name
    if ([string]::IsNullOrWhiteSpace($key)) { continue }
    if ($script:ProtectedKeys.ContainsKey($key)) { continue }
    if ($key -eq $script:AgentKey) { continue }
    if ($seenKill.ContainsKey($key)) { continue }
    $seenKill[$key] = $true
    $null = $script:KillKeys.Add($key)
}

# 父进程链：PowerShell Direct / WinRM 会以 wsmprovhost/powershell 为父，绝不能误杀
$script:ParentIds = @{}
try {
    $cursor = $PID
    for ($depth = 0; $depth -lt 8; $depth++) {
        $wmi = Get-CimInstance -ClassName Win32_Process -Filter ('ProcessId=' + $cursor) -ErrorAction SilentlyContinue
        if ($null -eq $wmi) { break }
        $parent = [int]$wmi.ParentProcessId
        if ($parent -le 4) { break }
        if ($script:ParentIds.ContainsKey($parent)) { break }
        $script:ParentIds[$parent] = $true
        $cursor = $parent
    }
} catch {
    Add-Warning ('读取父进程链失败（将只依赖受保护名单）：' + $_.Exception.Message)
}

# ============================================================
# 进程判定
# ============================================================

function Get-ProcessSkipReason {
    param([System.Diagnostics.Process]$Process)
    if ($Process.Id -eq $PID) { return '当前重置脚本自身' }
    if ($script:ParentIds.ContainsKey([int]$Process.Id)) { return '调用方父进程链（PowerShell/WinRM）' }

    $key = ConvertTo-ProcessKey -Name $Process.ProcessName
    if ($script:ProtectedKeys.ContainsKey($key)) { return '受保护进程名单' }
    if ($key -eq $script:AgentKey) { return 'cg-agent 由脚本单独重启控制' }

    $sessionId = -1
    try { $sessionId = [int]$Process.SessionId } catch { $sessionId = -1 }
    if ($sessionId -eq 0) { return '会话 0（系统/服务）' }

    $exePath = ''
    try { $exePath = [string]$Process.Path } catch { $exePath = '' }
    if ([string]::IsNullOrWhiteSpace($exePath)) { return '无法读取进程路径（可能已退出或权限不足）' }
    if ($exePath.Equals($script:AgentExe, [System.StringComparison]::OrdinalIgnoreCase)) { return 'cg-agent 本体' }
    if ($exePath.StartsWith($env:SystemRoot + '\', [System.StringComparison]::OrdinalIgnoreCase)) { return '系统目录下的进程' }
    return ''
}

function Get-KillTargets {
    $targets = New-Object System.Collections.ArrayList
    $seenPid = @{}
    foreach ($key in $script:KillKeys) {
        $procs = @()
        try { $procs = @(Get-Process -Name $key -ErrorAction SilentlyContinue) } catch { $procs = @() }
        foreach ($proc in $procs) {
            if ($seenPid.ContainsKey([int]$proc.Id)) { continue }
            $reason = Get-ProcessSkipReason -Process $proc
            if (-not [string]::IsNullOrWhiteSpace($reason)) {
                $null = $script:SkippedProcesses.Add([PSCustomObject]@{ Name = $proc.ProcessName; Id = $proc.Id; Reason = $reason })
                continue
            }
            $seenPid[[int]$proc.Id] = $true
            $null = $targets.Add($proc)
        }
    }
    return @($targets)
}

function Invoke-ProcessPhase {
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $targets = @(Get-KillTargets)
    if ($targets.Count -eq 0) {
        Add-Phase -Name '停止游戏/启动器/浏览器' -Seconds $sw.Elapsed.TotalSeconds -State '跳过' -Note '白名单进程未在运行'
        return
    }
    if ($DryRun) {
        foreach ($target in $targets) {
            $null = $script:StoppedProcesses.Add([PSCustomObject]@{ Name = $target.ProcessName; Id = $target.Id; Method = '演练（未执行）' })
        }
        Add-Phase -Name '停止游戏/启动器/浏览器' -Seconds $sw.Elapsed.TotalSeconds -State '跳过' -Note ('演练：将结束 ' + $targets.Count + ' 个进程')
        return
    }

    $closeRequested = 0
    foreach ($target in $targets) {
        try {
            if ($target.MainWindowHandle -ne 0) {
                if ($target.CloseMainWindow()) { $closeRequested++ }
            }
        } catch {
            # CloseMainWindow 失败不影响后续强制结束
        }
    }

    if ($closeRequested -gt 0) {
        $deadline = (Get-Date).AddSeconds($CloseTimeoutSec)
        while ((Get-Date) -lt $deadline) {
            $alive = 0
            foreach ($target in $targets) {
                try { if (-not $target.HasExited) { $alive++ } } catch { }
            }
            if ($alive -eq 0) { break }
            Start-Sleep -Milliseconds 200
        }
    }

    $forced = 0
    $failed = 0
    foreach ($target in $targets) {
        $alive = $false
        try { $alive = -not $target.HasExited } catch { $alive = $false }
        if (-not $alive) {
            $null = $script:StoppedProcesses.Add([PSCustomObject]@{ Name = $target.ProcessName; Id = $target.Id; Method = 'CloseMainWindow' })
            continue
        }
        try {
            Stop-Process -Id $target.Id -Force -ErrorAction Stop
            $forced++
            $exited = $false
            try { $exited = $target.WaitForExit(2000) } catch { $exited = $false }
            if (-not $exited) {
                Add-Failure -Step '强制结束进程' -Target ($target.ProcessName + ' (PID ' + $target.Id + ')') -Reason '2 秒内未退出，可能受反作弊或系统保护'
                $failed++
            } else {
                $null = $script:StoppedProcesses.Add([PSCustomObject]@{ Name = $target.ProcessName; Id = $target.Id; Method = 'Stop-Process -Force' })
            }
        } catch {
            Add-Failure -Step '强制结束进程' -Target ($target.ProcessName + ' (PID ' + $target.Id + ')') -Reason $_.Exception.Message
            $failed++
        }
    }

    $state = '完成'
    if ($failed -gt 0) { $state = '失败' }
    $note = ('正常关闭 {0} 个，强制结束 {1} 个，受保护跳过 {2} 个' -f $closeRequested, $forced, $script:SkippedProcesses.Count)
    Add-Phase -Name '停止游戏/启动器/浏览器' -Seconds $sw.Elapsed.TotalSeconds -State $state -Note $note
}

# ============================================================
# cg-agent 停/起
# ============================================================

function Get-AgentProcesses {
    $found = New-Object System.Collections.ArrayList
    $candidates = @()
    try { $candidates = @(Get-Process -Name $script:AgentKey -ErrorAction SilentlyContinue) } catch { $candidates = @() }
    foreach ($proc in $candidates) {
        $exePath = ''
        try { $exePath = [string]$proc.Path } catch { $exePath = '' }
        if (-not [string]::IsNullOrWhiteSpace($exePath)) {
            if (-not $exePath.Equals($script:AgentExe, [System.StringComparison]::OrdinalIgnoreCase)) { continue }
        }
        $null = $found.Add($proc)
    }
    return @($found)
}

function Get-AgentHealthPort {
    # 当前 agent 没有本地监听端口；若 agent.args/agent.json 里出现健康端口，则用 TCP 探测判定就绪。
    $port = 0
    $candidates = @()
    if (Test-Path -LiteralPath $script:AgentArgsPath) { $candidates += $script:AgentArgsPath }
    $jsonPath = Join-Path $script:AgentDir 'agent.json'
    if (Test-Path -LiteralPath $jsonPath) { $candidates += $jsonPath }
    foreach ($file in $candidates) {
        $text = ''
        try { $text = Get-Content -LiteralPath $file -Raw -Encoding UTF8 -ErrorAction Stop } catch { continue }
        if ([string]::IsNullOrWhiteSpace($text)) { continue }
        $match = [regex]::Match($text, '--(health-port|control-port|listen-port)[\s=]+"?([0-9]{1,5})')
        if ($match.Success) {
            $candidate = [int]$match.Groups[2].Value
            if ($candidate -gt 0 -and $candidate -le 65535) { $port = $candidate; break }
        }
    }
    return $port
}

function Test-TcpPort {
    param([int]$Port, [int]$TimeoutMs = 500)
    if ($Port -le 0) { return $false }
    $client = New-Object System.Net.Sockets.TcpClient
    try {
        $async = $client.BeginConnect('127.0.0.1', $Port, $null, $null)
        if (-not $async.AsyncWaitHandle.WaitOne($TimeoutMs)) { return $false }
        $client.EndConnect($async)
        return $true
    } catch {
        return $false
    } finally {
        try { $client.Close() } catch { }
    }
}

function Get-ScheduledAgentTask {
    try {
        if (-not (Get-Command 'Get-ScheduledTask' -ErrorAction SilentlyContinue)) { return $null }
        return Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    } catch {
        return $null
    }
}

function Invoke-AgentStopPhase {
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    if ($DryRun) {
        Add-Phase -Name '停止 cg-agent' -Seconds $sw.Elapsed.TotalSeconds -State '跳过' -Note ('演练：将停止计划任务 ' + $TaskName + ' 与 cg-agent 进程')
        return
    }
    $notes = New-Object System.Collections.ArrayList
    $task = Get-ScheduledAgentTask
    if ($null -ne $task) {
        try {
            Stop-ScheduledTask -TaskName $TaskName -ErrorAction Stop
            $null = $notes.Add('已停止计划任务 ' + $TaskName)
        } catch {
            $null = $notes.Add('停止计划任务失败：' + $_.Exception.Message)
            Add-Warning ('停止计划任务 ' + $TaskName + ' 失败：' + $_.Exception.Message)
        }
    } else {
        $null = $notes.Add('计划任务 ' + $TaskName + ' 不存在，按进程处理')
    }

    $procs = @(Get-AgentProcesses)
    $state = '完成'
    if ($procs.Count -gt 0) {
        foreach ($proc in $procs) {
            try {
                Stop-Process -Id $proc.Id -Force -ErrorAction Stop
            } catch {
                Add-Warning ('结束 cg-agent（PID ' + $proc.Id + '）失败：' + $_.Exception.Message)
            }
        }
        $deadline = (Get-Date).AddSeconds(5)
        while ((Get-Date) -lt $deadline) {
            if (@(Get-AgentProcesses).Count -eq 0) { break }
            Start-Sleep -Milliseconds 200
        }
        $remain = @(Get-AgentProcesses)
        if ($remain.Count -gt 0) {
            $state = '失败'
            Add-Failure -Step '停止 cg-agent' -Target $script:AgentExe -Reason ('仍有 ' + $remain.Count + ' 个进程未退出（可能被服务保护或正在写崩溃转储）')
        } else {
            $null = $notes.Add('已结束 ' + $procs.Count + ' 个 agent 进程')
        }
    } else {
        $null = $notes.Add('未发现 agent 进程')
        if ($null -eq $task) { $state = '跳过' }
    }
    Add-Phase -Name '停止 cg-agent' -Seconds $sw.Elapsed.TotalSeconds -State $state -Note ($notes -join '；')
}

function Invoke-AgentStartPhase {
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    if ($DryRun) {
        Add-Phase -Name '启动 cg-agent' -Seconds $sw.Elapsed.TotalSeconds -State '跳过' -Note ('演练：将启动计划任务 ' + $TaskName + ' 或 ' + $script:AgentExe)
        return
    }
    $method = ''
    $existing = @(Get-AgentProcesses)
    if ($existing.Count -gt 0) {
        # 停止阶段没能清干净（例如计划任务又被拉起）：不要重复启动，直接等就绪。
        Add-Warning ('停止阶段后仍有 ' + $existing.Count + ' 个 cg-agent 进程，跳过启动并直接等待就绪')
        $method = '沿用已存在的进程（PID ' + $existing[0].Id + '）'
    }
    $task = $null
    if ([string]::IsNullOrWhiteSpace($method)) {
        $task = Get-ScheduledAgentTask
    }
    if ($null -ne $task) {
        try {
            Start-ScheduledTask -TaskName $TaskName -ErrorAction Stop
            $method = '计划任务 ' + $TaskName
        } catch {
            Add-Warning ('启动计划任务 ' + $TaskName + ' 失败：' + $_.Exception.Message + '；改为直接启动进程')
            $method = ''
        }
    }

    if ([string]::IsNullOrWhiteSpace($method)) {
        if (-not (Test-Path -LiteralPath $script:AgentExe)) {
            Add-Failure -Step '启动 cg-agent' -Target $script:AgentExe -Reason '可执行文件不存在；先在镜像里运行 install-agent.ps1，或检查 -AgentExe'
            Add-Phase -Name '启动 cg-agent' -Seconds $sw.Elapsed.TotalSeconds -State '失败' -Note '可执行文件缺失'
            return
        }
        $argText = ''
        if (Test-Path -LiteralPath $script:AgentArgsPath) {
            try {
                $argText = (Get-Content -LiteralPath $script:AgentArgsPath -Raw -Encoding UTF8 -ErrorAction Stop).Trim()
            } catch {
                Add-Warning ('读取 agent.args 失败：' + $_.Exception.Message)
            }
        } else {
            Add-Warning ('未找到 agent.args：agent 将不带参数启动，通常需要 --signaling/--session/--token')
        }
        $startArgs = @{ FilePath = $script:AgentExe; WorkingDirectory = $script:AgentDir }
        if (-not [string]::IsNullOrWhiteSpace($argText)) { $startArgs['ArgumentList'] = $argText }
        try {
            $proc = Start-Process @startArgs -PassThru -ErrorAction Stop
            $method = '直接启动进程（PID ' + $proc.Id + '）'
        } catch {
            Add-Failure -Step '启动 cg-agent' -Target $script:AgentExe -Reason $_.Exception.Message
            Add-Phase -Name '启动 cg-agent' -Seconds $sw.Elapsed.TotalSeconds -State '失败' -Note '进程启动失败'
            return
        }
    }

    $healthPort = Get-AgentHealthPort
    $deadline = (Get-Date).AddSeconds($AgentReadyTimeoutSec)
    $readyProc = $null
    while ((Get-Date) -lt $deadline) {
        $procs = @(Get-AgentProcesses)
        if ($procs.Count -gt 0) {
            Start-Sleep -Milliseconds 300
            $procs = @(Get-AgentProcesses)
            if ($procs.Count -gt 0) {
                if ($healthPort -gt 0) {
                    if (Test-TcpPort -Port $healthPort -TimeoutMs 500) { $readyProc = $procs[0]; break }
                } else {
                    $readyProc = $procs[0]
                    break
                }
            }
        }
        Start-Sleep -Milliseconds 200
    }

    if ($null -eq $readyProc) {
        $reason = '等待 ' + $AgentReadyTimeoutSec + ' 秒仍未就绪'
        if ($healthPort -gt 0) { $reason += ('（健康端口 ' + $healthPort + ' 不通）') } else { $reason += '（未发现 cg-agent 进程）' }
        $reason += '；检查 agent 日志与 C:\cg\agent\agent.args（信令地址、令牌是否过期、端口是否被占）'
        Add-Failure -Step '等待 cg-agent 就绪' -Target $script:AgentExe -Reason $reason
        Add-Phase -Name '启动 cg-agent' -Seconds $sw.Elapsed.TotalSeconds -State '失败' -Note $method
        return
    }

    $script:AgentPid = [int]$readyProc.Id
    $doneNote = $method
    if ($healthPort -gt 0) {
        $doneNote += ('，健康端口 ' + $healthPort + ' 已通')
    } else {
        $doneNote += '，按进程存活判定就绪（当前 agent 无本地监听端口）'
    }
    Add-Phase -Name '启动 cg-agent' -Seconds $sw.Elapsed.TotalSeconds -State '完成' -Note $doneNote
}

# ============================================================
# 临时文件清理
# ============================================================

function Test-SessionProtectedName {
    param([string]$Name)
    if ([string]::IsNullOrWhiteSpace($Name)) { return $true }
    $lower = $Name.ToLowerInvariant()
    if ($lower.EndsWith('.vhdx') -or $lower.EndsWith('.vhd')) { return $true }
    if ($lower -eq 'state.json' -or $lower -eq 'pool.json' -or $lower -eq 'meta.json') { return $true }
    return $false
}

function Test-SessionTempMatch {
    param([System.IO.FileSystemInfo]$Item)
    $lower = $Item.Name.ToLowerInvariant()
    foreach ($name in @($script:Policy.SessionTempNames)) {
        if ($lower -eq ([string]$name).ToLowerInvariant()) { return $true }
    }
    if (-not $Item.PSIsContainer) {
        $ext = [System.IO.Path]::GetExtension($lower)
        foreach ($suffix in @($script:Policy.SessionTempExtensions)) {
            if ($ext -eq ([string]$suffix).ToLowerInvariant()) { return $true }
        }
    }
    return $false
}

function Remove-PathElement {
    param([string]$Path)
    for ($attempt = 1; $attempt -le 2; $attempt++) {
        try {
            Remove-Item -LiteralPath $Path -Recurse -Force -ErrorAction Stop
            return ''
        } catch {
            if ($attempt -ge 2) { return $_.Exception.Message }
            Start-Sleep -Milliseconds 150
        }
    }
    return '未知错误'
}

function Invoke-CleanDirectory {
    param([string]$RawPath, [switch]$SessionMode)
    $path = [Environment]::ExpandEnvironmentVariables($RawPath)
    $modeText = '临时目录'
    if ($SessionMode) { $modeText = '会话临时目录' }
    $entry = [PSCustomObject]@{
        Path = $path
        Mode = $modeText
        RemovedFiles = 0
        RemovedDirs = 0
        Preserved = 0
        Skipped = 0
        State = '完成'
        Detail = ''
    }
    if ([string]::IsNullOrWhiteSpace($path) -or -not (Test-Path -LiteralPath $path)) {
        $entry.State = '跳过'
        $entry.Detail = '目录不存在'
        return $entry
    }
    $items = @()
    try {
        $items = @(Get-ChildItem -LiteralPath $path -Force -ErrorAction Stop)
    } catch {
        $entry.State = '失败'
        $entry.Detail = '无法枚举目录：' + $_.Exception.Message
        Add-Failure -Step '枚举临时目录' -Target $path -Reason $_.Exception.Message
        return $entry
    }
    foreach ($item in $items) {
        if ($SessionMode) {
            if (Test-SessionProtectedName -Name $item.Name) { $entry.Preserved++; continue }
            if (-not (Test-SessionTempMatch -Item $item)) { $entry.Preserved++; continue }
        }
        if ($DryRun) {
            if ($item.PSIsContainer) { $entry.RemovedDirs++ } else { $entry.RemovedFiles++ }
            continue
        }
        $errorText = Remove-PathElement -Path $item.FullName
        if (-not [string]::IsNullOrWhiteSpace($errorText)) {
            $entry.Skipped++
            $null = $script:SkippedItems.Add([PSCustomObject]@{ Path = $item.FullName; Reason = $errorText })
        } else {
            if ($item.PSIsContainer) { $entry.RemovedDirs++ } else { $entry.RemovedFiles++ }
        }
    }
    $detailParts = New-Object System.Collections.ArrayList
    if ($entry.Preserved -gt 0) { $null = $detailParts.Add(('保留 {0} 项（差分盘/状态文件/非临时内容）' -f $entry.Preserved)) }
    if ($entry.Skipped -gt 0) { $null = $detailParts.Add(('{0} 项删除失败（被占用或权限不足）' -f $entry.Skipped)) }
    if ($detailParts.Count -gt 0) { $entry.Detail = ($detailParts -join '；') }
    return $entry
}

function Invoke-RecycleBinClean {
    $entry = [PSCustomObject]@{
        Path = '回收站'
        Mode = '回收站'
        RemovedFiles = 0
        RemovedDirs = 0
        Skipped = 0
        State = '完成'
        Detail = ''
    }
    if ($DryRun) {
        $entry.State = '跳过'
        $entry.Detail = '演练：不清理回收站'
        return $entry
    }
    if (-not (Get-Command 'Clear-RecycleBin' -ErrorAction SilentlyContinue)) {
        $entry.State = '跳过'
        $entry.Detail = '系统没有 Clear-RecycleBin（Windows 10 以下）'
        return $entry
    }
    try {
        Clear-RecycleBin -Force -Confirm:$false -ErrorAction Stop
        $entry.Detail = '已清空'
    } catch {
        $message = $_.Exception.Message
        if ($message -match 'empty|为空|0x8000FFFF') {
            $entry.State = '跳过'
            $entry.Detail = '回收站本来就是空的'
        } else {
            $entry.State = '警告'
            $entry.Detail = '清理失败：' + $message
            Add-Warning ('清空回收站失败：' + $message)
        }
    }
    return $entry
}

function Invoke-CleanupPhase {
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $targets = New-Object System.Collections.ArrayList
    foreach ($rawPath in @($script:Policy.CleanPaths)) {
        $null = $targets.Add([PSCustomObject]@{ Raw = [string]$rawPath; Session = $false })
    }
    if (-not [string]::IsNullOrWhiteSpace($script:SessionRoot)) {
        $null = $targets.Add([PSCustomObject]@{ Raw = $script:SessionRoot; Session = $true })
    }
    if ($AllUserTemp -and -not [string]::IsNullOrWhiteSpace($env:SystemDrive)) {
        $usersRoot = Join-Path $env:SystemDrive 'Users'
        if (Test-Path -LiteralPath $usersRoot) {
            foreach ($userDir in @(Get-ChildItem -LiteralPath $usersRoot -Directory -ErrorAction SilentlyContinue)) {
                $candidate = Join-Path $userDir.FullName 'AppData\Local\Temp'
                if (Test-Path -LiteralPath $candidate) {
                    $null = $targets.Add([PSCustomObject]@{ Raw = $candidate; Session = $false })
                }
            }
        }
    }

    $seen = @{}
    $totalFiles = 0
    $totalDirs = 0
    $totalPreserved = 0
    $totalSkipped = 0
    foreach ($target in $targets) {
        $expanded = [Environment]::ExpandEnvironmentVariables($target.Raw)
        if ([string]::IsNullOrWhiteSpace($expanded)) { continue }
        $dedupeKey = $expanded.ToLowerInvariant()
        if ($seen.ContainsKey($dedupeKey)) { continue }
        $seen[$dedupeKey] = $true
        $entry = Invoke-CleanDirectory -RawPath $target.Raw -SessionMode:$target.Session
        if ($null -ne $entry) {
            $null = $script:CleanedItems.Add($entry)
            $totalFiles += [int]$entry.RemovedFiles
            $totalDirs += [int]$entry.RemovedDirs
            $totalPreserved += [int]$entry.Preserved
            $totalSkipped += [int]$entry.Skipped
            if ($entry.State -ne '完成') {
                Write-Step -Message ('{0}：{1}' -f $entry.Path, $entry.Detail) -State $entry.State
            } else {
                Write-Step -Message ('{0}：删除 {1} 个文件 / {2} 个目录，保留 {3} 项，失败 {4} 项' -f $entry.Path, $entry.RemovedFiles, $entry.RemovedDirs, $entry.Preserved, $entry.Skipped) -State '信息'
            }
        }
    }

    $recycleEntry = Invoke-RecycleBinClean
    if ($null -ne $recycleEntry) {
        $null = $script:CleanedItems.Add($recycleEntry)
        $totalSkipped += [int]$recycleEntry.Skipped
        Write-Step -Message ('回收站：{0}' -f $recycleEntry.Detail) -State $recycleEntry.State
    }

    $state = '完成'
    if ($DryRun) { $state = '跳过' }
    $note = ('删除 {0} 个文件 / {1} 个目录，保留 {2} 项，失败 {3} 项' -f $totalFiles, $totalDirs, $totalPreserved, $totalSkipped)
    Add-Phase -Name '清理临时文件' -Seconds $sw.Elapsed.TotalSeconds -State $state -Note $note
}

# ============================================================
# 分辨率复位
# ============================================================

function Invoke-DisplayPhase {
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $target = $script:ProfileTable[$Profile]
    $state = '跳过'
    $detail = ''

    if ($SkipDisplay) {
        $detail = '指定了 -SkipDisplay'
        $script:DisplayState = $state
        $script:DisplayDetail = $detail
        Add-Phase -Name '复位分辨率' -Seconds $sw.Elapsed.TotalSeconds -State $state -Note $detail
        return
    }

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
        Add-Warning ('读取当前分辨率失败：' + $_.Exception.Message)
    }

    $command = Get-Command 'Set-DisplayResolution' -ErrorAction SilentlyContinue
    if ($currentWidth -eq [int]$target.Width -and $currentHeight -eq [int]$target.Height) {
        $state = '已存在'
        $detail = ('当前已是 {0}x{1}@{2}Hz' -f $target.Width, $target.Height, $target.Hz)
    } elseif ($null -eq $command) {
        $state = '跳过'
        $detail = ('系统没有 Set-DisplayResolution（客户端 Windows 常见），无法自动复位到 {0}x{1}；请在镜像里用 NVIDIA 控制面板/显示设置固定并关闭 HDR' -f $target.Width, $target.Height)
        Add-Warning $detail
    } elseif ($DryRun) {
        $state = '跳过'
        $detail = ('演练：将执行 Set-DisplayResolution -Width {0} -Height {1}' -f $target.Width, $target.Height)
    } else {
        try {
            $null = Set-DisplayResolution -Width $target.Width -Height $target.Height -Force -ErrorAction Stop
            $state = '完成'
            $detail = ('已复位到 {0}x{1}；刷新率 {2}Hz 需由 NVIDIA 控制面板锁定' -f $target.Width, $target.Height, $target.Hz)
        } catch {
            $state = '警告'
            $detail = ('Set-DisplayResolution 失败：' + $_.Exception.Message + '；分辨率可能停留在上一局设置')
            Add-Warning $detail
        }
    }
    $script:DisplayState = $state
    $script:DisplayDetail = $detail
    Add-Phase -Name '复位分辨率' -Seconds $sw.Elapsed.TotalSeconds -State $state -Note $detail
}

# ============================================================
# 日志与汇总
# ============================================================

function Write-ResetLog {
    param($Data)
    $directory = Split-Path -Parent $script:LogPath
    if (-not [string]::IsNullOrWhiteSpace($directory) -and -not (Test-Path -LiteralPath $directory)) {
        $null = New-Item -ItemType Directory -Path $directory -Force -ErrorAction Stop
    }
    $json = $Data | ConvertTo-Json -Depth 6
    $encoding = New-Object System.Text.UTF8Encoding -ArgumentList $false
    [System.IO.File]::WriteAllText($script:LogPath, $json, $encoding)
}

function Show-Summary {
    Write-Host ''
    Write-Host '重置汇总' -ForegroundColor White
    Write-Host ('-' * 76) -ForegroundColor DarkGray
    foreach ($step in $script:Steps) {
        $color = 'Gray'
        if ($step.State -eq '完成') { $color = 'Green' }
        if ($step.State -eq '已存在') { $color = 'DarkGray' }
        if ($step.State -eq '跳过') { $color = 'DarkGray' }
        if ($step.State -eq '警告') { $color = 'Yellow' }
        if ($step.State -eq '失败') { $color = 'Red' }
        Write-Host ('  {0,-6} {1,-30} {2,7} ms' -f $step.State, $step.Name, $step.Milliseconds) -ForegroundColor $color
    }
    Write-Host ('-' * 76) -ForegroundColor DarkGray
    Write-Host ('结束进程 {0} 个，受保护跳过 {1} 个，删除失败 {2} 项' -f $script:StoppedProcesses.Count, $script:SkippedProcesses.Count, $script:SkippedItems.Count) -ForegroundColor Gray
    if ($script:Failures.Count -gt 0) {
        Write-Host '失败项：' -ForegroundColor Red
        foreach ($failure in $script:Failures) {
            Write-Host ('  - {0}：{1}（{2}）' -f $failure.Step, $failure.Reason, $failure.Target) -ForegroundColor Red
        }
    }
    if ($script:Warnings.Count -gt 0) {
        Write-Host '警告：' -ForegroundColor Yellow
        foreach ($warning in $script:Warnings) {
            Write-Host ('  - ' + $warning) -ForegroundColor Yellow
        }
    }
}

# ============================================================
# 主流程
# ============================================================

Write-Host ''
Write-Host '云游戏客户机会话软重置（reset-session.ps1）' -ForegroundColor White
Write-Host ('会话 {0}    档位 {1}    agent {2}' -f $SessionId, $Profile, $script:AgentExe) -ForegroundColor Gray
Write-Host ('主机 {0}    操作者 {1}    时间 {2}' -f $env:COMPUTERNAME, [Security.Principal.WindowsIdentity]::GetCurrent().Name, $script:StartedAt.ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray
Write-Host ('白名单：{0}（{1} 个可结束进程 / {2} 个受保护进程）' -f $script:PolicySource, $script:KillKeys.Count, $script:ProtectedKeys.Count) -ForegroundColor Gray
if ($DryRun) {
    Write-Host '演练模式：不杀进程、不删文件、不重启 agent、不写日志。' -ForegroundColor Yellow
}

try {
    Invoke-ProcessPhase
    Invoke-AgentStopPhase
    try {
        Invoke-CleanupPhase
        Invoke-DisplayPhase
    } finally {
        Invoke-AgentStartPhase
    }
} catch {
    Add-Failure -Step '未预期的异常' -Target 'reset-session.ps1' -Reason ($_.Exception.Message + '（行 ' + $_.InvocationInfo.ScriptLineNumber + '）')
}

$script:FinishedAt = Get-Date
$resultText = 'ok'
if ($script:Failures.Count -gt 0) { $resultText = 'failed' }

$logData = [ordered]@{
    schemaVersion = 1
    sessionId = $SessionId
    host = $env:COMPUTERNAME
    operator = [Security.Principal.WindowsIdentity]::GetCurrent().Name
    profile = $Profile
    dryRun = [bool]$DryRun
    policySource = $script:PolicySource
    agentExe = $script:AgentExe
    agentPid = $script:AgentPid
    display = [ordered]@{ state = $script:DisplayState; detail = $script:DisplayDetail }
    startedAt = $script:StartedAt.ToString('o')
    finishedAt = $script:FinishedAt.ToString('o')
    durationMs = [int]$script:Stopwatch.Elapsed.TotalMilliseconds
    result = $resultText
    steps = @($script:Steps)
    stoppedProcesses = @($script:StoppedProcesses)
    skippedProcesses = @($script:SkippedProcesses)
    cleanedItems = @($script:CleanedItems)
    skippedItems = @($script:SkippedItems)
    failures = @($script:Failures)
    warnings = @($script:Warnings)
}

Write-Host ''
Write-Host '阶段耗时' -ForegroundColor White
foreach ($step in $script:Steps) {
    Write-Host ('  {0,-28} {1,7} ms  {2}' -f $step.Name, $step.Milliseconds, $step.State) -ForegroundColor Gray
}
Write-Host ('  合计 {0} ms' -f [int]$script:Stopwatch.Elapsed.TotalMilliseconds) -ForegroundColor Gray

if ($DryRun) {
    Write-Host ''
    Write-Host '演练结果（不落盘）：' -ForegroundColor Yellow
    Write-Host ($logData | ConvertTo-Json -Depth 6) -ForegroundColor DarkGray
    Write-Host '演练完成：去掉 -DryRun 并加 -Confirm 才会真正执行。' -ForegroundColor Yellow
    exit 0
}

try {
    Write-ResetLog -Data $logData
    Write-Step -Message ('日志已写入 ' + $script:LogPath) -State '信息'
} catch {
    $resultText = 'failed'
    Add-Failure -Step '写重置日志' -Target $script:LogPath -Reason $_.Exception.Message
}

Show-Summary

if ($resultText -eq 'failed') {
    Write-Host ''
    Write-Host ('重置失败：{0} 个失败项，详见 {1}' -f $script:Failures.Count, $script:LogPath) -ForegroundColor Red
    Write-Host '建议：排查后重试；同一会话连续失败请转宿主机的硬重置（vm-pool/Reset-SessionVm.ps1 -Mode Hard）。' -ForegroundColor Yellow
    exit 1
}

Write-Host ''
Write-Host ('重置完成，用时 {0} ms，日志：{1}' -f [int]$script:Stopwatch.Elapsed.TotalMilliseconds, $script:LogPath) -ForegroundColor Green
exit 0
