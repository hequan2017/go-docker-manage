#Requires -RunAsAdministrator

<#
.SYNOPSIS
    宿主机侧薄封装：对指定 GPU-P 客户机执行软重置（PowerShell Direct）或硬重置（重启 + 重建 L2 差分盘）。

.DESCRIPTION
    本脚本只管「单台 VM 的一次重置动作」，不维护预热池状态；pool.json 由 node-agent 单写。
    调用顺序建议：node-agent 把 VM 从 ready/allocated 置 resetting -> 调本脚本 -> 成功后置 ready。

    Soft：不重启客户机，通过 PowerShell Direct 调用 guest 内 C:\cg\reset-session.ps1：
          停游戏/启动器/浏览器 -> 清临时文件 -> 复位分辨率 -> 重启 cg-agent，目标 < 5 秒。

    Hard：Stop-VM -Force -> 等 Off -> 删除会话差分盘 -> New-VHD -Differencing（父盘取 VM 当前硬盘的 ParentPath）
          -> 重新挂载 -> Start-VM -> 等 Integration Services Heartbeat（默认 120 秒）。
          目标 < 40 秒，适合每 20 局、软重置失败、agent 异常、换镜像等场景。

    安全边界：
      * 只允许删除「Differencing 类型且有 ParentPath」的磁盘；基础镜像/系统盘不是差分盘时直接拒绝。
      * 父盘缺失时拒绝重建并给出恢复命令，不会静默把 VM 留在缺盘状态。
      * Hard 模式会强制关机并删文件，必须 -Confirm；Soft 会把 -Confirm 透传给 guest 脚本。
      * 不读写 pool.json，不改 node-agent 配置文件。

    失败排查：
      * 软重置超时：guest 卡死或 PS Direct 通道异常，转 -Mode Hard；
      * Heartbeat 超时：集成服务未装/被禁用、Guest 卡在启动修复、差分盘链断裂、GPU-P 驱动问题；
      * 删盘失败：VM 未完全关闭、差分盘被其他进程占用；
      * 重建失败：父盘路径失效，先恢复黄金镜像再重试。

.PARAMETER VMName
    Hyper-V 虚拟机名（只允许字母、数字、点、下划线、连字符）。

.PARAMETER Mode
    Soft（默认，不重启）或 Hard（关机重建会话差分盘）。

.PARAMETER GuestCredential
    客户机内管理员凭据，Soft 必填（PowerShell Direct 需要）；Hard 可选，仅用于重置后探测 cg-agent。

.PARAMETER SessionId
    会话标识，透传给 guest 脚本并用于 guest 日志文件名；不填则自动生成 manual-<时间戳>。

.PARAMETER Profile
    透传给 guest 脚本的画质档位（决定复位分辨率），默认 1080p60。

.PARAMETER GuestScriptPath
    客户机内 reset-session.ps1 的路径，默认 C:\cg\reset-session.ps1（镜像里由 prepare-golden/install 步骤放置）。

.PARAMETER VhdPath
    可选：显式指定要重建的会话差分盘。VM 挂载多块硬盘时必须指定（硬重置默认拒绝猜测）。

.PARAMETER GuestTimeoutSec
    Soft 等待 guest 脚本返回的秒数，默认 30。

.PARAMETER HeartbeatTimeoutSec
    Hard 等待 Heartbeat=Ok 的秒数，默认 120。

.PARAMETER StopTimeoutSec
    Hard 等待 VM 进入 Off 的秒数，默认 60。

.PARAMETER SkipGuestReady
    Hard 模式下不探测 cg-agent（只等心跳），用于没有 guest 凭据的自动化路径。

.PARAMETER GuestReadyTimeoutSec
    Hard 模式下等待 cg-agent 出现的秒数，默认 20；仅警告，不影响硬重置成功判定。

.PARAMETER DryRun
    演练：打印 Soft 的 PS Direct 命令或 Hard 的完整流程与磁盘信息，不做任何修改。

.PARAMETER Confirm
    确认执行破坏性操作（结束 guest 进程 / 强制关机 / 删除差分盘）。不加且不是 -DryRun 时拒绝执行。

.EXAMPLE
    $cred = Get-Credential
    powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Soft -GuestCredential $cred -Confirm

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Hard -Confirm

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Hard -VhdPath 'C:\cg\sessions\CG-01\disk.vhdx' -DryRun
#>
param(
    [string]$VMName = '',
    [ValidateSet('Soft', 'Hard')][string]$Mode = 'Soft',
    [System.Management.Automation.PSCredential]$GuestCredential = $null,
    [string]$SessionId = '',
    [ValidateSet('1080p60', '2k60', '4k144')][string]$Profile = '1080p60',
    [string]$GuestScriptPath = 'C:\cg\reset-session.ps1',
    [string]$VhdPath = '',
    [int]$GuestTimeoutSec = 30,
    [int]$HeartbeatTimeoutSec = 120,
    [int]$StopTimeoutSec = 60,
    [switch]$SkipGuestReady,
    [int]$GuestReadyTimeoutSec = 20,
    [switch]$DryRun,
    [switch]$Confirm
)

$ErrorActionPreference = 'Stop'

# ============================================================
# 参数校验
# ============================================================

if ([string]::IsNullOrWhiteSpace($VMName)) {
    throw '缺少 -VMName：请指定要重置的 Hyper-V 虚拟机名。'
}
if ($VMName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$') {
    throw ('-VMName 不合法：' + $VMName + '（只允许字母、数字、点、下划线、连字符）。')
}
if (@('Soft', 'Hard') -notcontains $Mode) {
    throw ('-Mode 只能是 Soft 或 Hard，当前为 ' + $Mode + '。')
}
if (@('1080p60', '2k60', '4k144') -notcontains $Profile) {
    throw ('-Profile 不合法：' + $Profile + '；只支持 1080p60 / 2k60 / 4k144。')
}
if (-not $DryRun -and -not $Confirm) {
    $modeEffect = '结束客户机内的游戏/浏览器进程并删除临时文件'
    if ($Mode -eq 'Hard') { $modeEffect = '强制关机、删除并重建会话差分盘' }
    throw ('-Mode ' + $Mode + ' 会' + $modeEffect + '（VM=' + $VMName + '）。确认后加 -Confirm；只想看流程请用 -DryRun。')
}
if ($Mode -eq 'Soft' -and $null -eq $GuestCredential) {
    throw '软重置需要 -GuestCredential（客户机内管理员账号）：PowerShell Direct 用它登录 guest 执行 C:\cg\reset-session.ps1。没有凭据请改用 -Mode Hard。'
}
if ($GuestTimeoutSec -lt 5 -or $GuestTimeoutSec -gt 600) {
    throw ('-GuestTimeoutSec 必须在 5-600 秒之间，当前为 ' + $GuestTimeoutSec + '。')
}
if ($HeartbeatTimeoutSec -lt 30 -or $HeartbeatTimeoutSec -gt 900) {
    throw ('-HeartbeatTimeoutSec 必须在 30-900 秒之间，当前为 ' + $HeartbeatTimeoutSec + '。')
}
if ($StopTimeoutSec -lt 10 -or $StopTimeoutSec -gt 600) {
    throw ('-StopTimeoutSec 必须在 10-600 秒之间，当前为 ' + $StopTimeoutSec + '。')
}
if ($GuestReadyTimeoutSec -lt 0 -or $GuestReadyTimeoutSec -gt 300) {
    throw ('-GuestReadyTimeoutSec 必须在 0-300 秒之间，当前为 ' + $GuestReadyTimeoutSec + '。')
}
if ([string]::IsNullOrWhiteSpace($SessionId)) {
    $SessionId = 'manual-' + (Get-Date).ToString('yyyyMMdd-HHmmss')
}
$safeSessionId = ($SessionId -replace '[^A-Za-z0-9._-]', '_')
if ([string]::IsNullOrWhiteSpace($safeSessionId)) { $safeSessionId = 'unknown' }
$guestLogPath = 'C:\cg\logs\reset-' + $safeSessionId + '.json'

# ============================================================
# 运行状态
# ============================================================

$script:Steps = New-Object System.Collections.ArrayList
$script:Overall = [System.Diagnostics.Stopwatch]::StartNew()
$script:StartedAt = Get-Date

function Add-StepResult {
    param([string]$Name, [double]$Seconds, [string]$State = '完成', [string]$Note = '')
    $rounded = [math]::Round($Seconds, 2)
    $null = $script:Steps.Add([PSCustomObject]@{ Name = $Name; Seconds = $rounded; State = $State; Note = $Note })
    $color = 'Gray'
    if ($State -eq '完成') { $color = 'Green' }
    if ($State -eq '跳过') { $color = 'DarkGray' }
    if ($State -eq '警告') { $color = 'Yellow' }
    if ($State -eq '失败') { $color = 'Red' }
    if ([string]::IsNullOrWhiteSpace($Note)) {
        Write-Host ('  [{0}] {1}（{2} 秒）' -f $State, $Name, $rounded) -ForegroundColor $color
    } else {
        Write-Host ('  [{0}] {1}（{2} 秒）：{3}' -f $State, $Name, $rounded, $Note) -ForegroundColor $color
    }
}

function Write-Section {
    param([string]$Title)
    Write-Host ''
    Write-Host ('== ' + $Title + ' ==') -ForegroundColor Cyan
}

function Get-VmStateText {
    param([string]$Name)
    try { return [string](Get-VM -Name $Name -ErrorAction Stop).State } catch { return 'Unknown' }
}

function Wait-VmOff {
    param([string]$Name, [int]$TimeoutSec)
    $watch = [System.Diagnostics.Stopwatch]::StartNew()
    $state = ''
    while ($watch.Elapsed.TotalSeconds -lt $TimeoutSec) {
        $state = Get-VmStateText -Name $Name
        if ($state -eq 'Off') { break }
        Start-Sleep -Milliseconds 500
    }
    return [PSCustomObject]@{ State = $state; Seconds = $watch.Elapsed.TotalSeconds }
}

# ============================================================
# 前置检查
# ============================================================

Write-Host ''
Write-Host ('云游戏会话 VM 重置（' + $Mode + '）') -ForegroundColor White
Write-Host ('VM {0}    会话 {1}    档位 {2}    时间 {3}' -f $VMName, $SessionId, $Profile, $script:StartedAt.ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray
$operatorName = [Security.Principal.WindowsIdentity]::GetCurrent().Name
Write-Host ('操作者 {0}    guest 脚本 {1}' -f $operatorName, $GuestScriptPath) -ForegroundColor Gray
if ($DryRun) {
    Write-Host '演练模式：不结束进程、不关机、不删除/重建差分盘。' -ForegroundColor Yellow
}

if (-not (Get-Command 'Get-VM' -ErrorAction SilentlyContinue)) {
    throw '找不到 Hyper-V PowerShell 模块：请确认已启用 Microsoft-Hyper-V-All 并在宿主机上以管理员运行。'
}

$virtualMachine = Get-VM -Name $VMName -ErrorAction SilentlyContinue
if ($null -eq $virtualMachine) {
    $availableNames = ''
    try { $availableNames = (@(Get-VM -ErrorAction SilentlyContinue | ForEach-Object { $_.Name }) -join '、') } catch { $availableNames = '' }
    throw ('虚拟机不存在：' + $VMName + '。当前主机上的 VM：' + $availableNames + '。')
}
Write-Host ('当前状态：{0}' -f $virtualMachine.State) -ForegroundColor Gray

# ============================================================
# Soft：PowerShell Direct 调 guest 脚本
# ============================================================

function Invoke-SoftReset {
    Write-Section '软重置（PowerShell Direct）'
    $currentState = [string](Get-VM -Name $VMName -ErrorAction Stop).State
    if ($currentState -ne 'Running') {
        throw ('软重置要求虚拟机处于 Running 状态，当前为 ' + $currentState + '（VM=' + $VMName + '）。请先 Start-VM，或改用 -Mode Hard。')
    }
    $credentialUser = ''
    if ($null -ne $GuestCredential) { $credentialUser = $GuestCredential.UserName }
    if ($DryRun) {
        Write-Host ('  将对 VM {0} 执行：' -f $VMName) -ForegroundColor Gray
        Write-Host ('    Invoke-Command -VMName {0} -Credential <{1}> -ScriptBlock {{ & ''{2}'' -SessionId ''{3}'' -Profile {4} -Confirm }}' -f $VMName, $credentialUser, $GuestScriptPath, $SessionId, $Profile) -ForegroundColor DarkGray
        Write-Host ('  guest 日志：' + $guestLogPath) -ForegroundColor Gray
        Write-Host '  演练结束：未连接 guest、未执行任何操作。' -ForegroundColor Yellow
        return
    }

    $remoteBlock = {
        param($ScriptPath, $GuestSessionId, $GuestProfile)
        if (-not (Test-Path -LiteralPath $ScriptPath)) {
            return [PSCustomObject]@{ ExitCode = 127; Output = @(('guest 脚本不存在：' + $ScriptPath)) }
        }
        $powershellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
        $childArguments = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $ScriptPath, '-SessionId', $GuestSessionId, '-Profile', $GuestProfile, '-Confirm')
        $lines = @()
        try {
            $lines = @(& $powershellExe $childArguments 2>&1 | ForEach-Object { [string]$_ })
        } catch {
            $lines = @(('调用 guest 脚本异常：' + $_.Exception.Message))
        }
        $exitCode = 0
        if ($null -ne $LASTEXITCODE) { $exitCode = [int]$LASTEXITCODE }
        return [PSCustomObject]@{ ExitCode = $exitCode; Output = $lines }
    }

    $invokeStarted = [System.Diagnostics.Stopwatch]::StartNew()
    try {
        $job = Invoke-Command -VMName $VMName -Credential $GuestCredential -ScriptBlock $remoteBlock -ArgumentList $GuestScriptPath, $SessionId, $Profile -AsJob -ErrorAction Stop
    } catch {
        throw ('无法通过 PowerShell Direct 连接 guest（VM=' + $VMName + '）：' + $_.Exception.Message + '。检查凭据是否为 guest 管理员、集成服务是否运行、guest 是否已启动。')
    }

    $finishedJob = $null
    try { $finishedJob = Wait-Job -Job $job -Timeout $GuestTimeoutSec } catch { $finishedJob = $null }
    if ($null -eq $finishedJob) {
        Stop-Job -Job $job -ErrorAction SilentlyContinue
        Remove-Job -Job $job -Force -ErrorAction SilentlyContinue
        throw ('软重置超时：guest 脚本在 ' + $GuestTimeoutSec + ' 秒内未返回（VM=' + $VMName + '）。常见原因：guest 卡死、PowerShell Direct 通道异常、脚本里的外部命令挂起。可加大 -GuestTimeoutSec，或改用 -Mode Hard。')
    }

    $received = $null
    $remoteErrors = @()
    try {
        $received = Receive-Job -Job $job -ErrorAction SilentlyContinue -ErrorVariable +remoteErrors
    } catch {
        $received = $null
    }
    Remove-Job -Job $job -Force -ErrorAction SilentlyContinue

    if ($received -is [array]) {
        if ($received.Count -eq 0) { $received = $null } else { $received = $received[$received.Count - 1] }
    }
    if ($null -eq $received) {
        $errorText = ''
        foreach ($remoteError in @($remoteErrors)) { $errorText = $errorText + ' ' + [string]$remoteError }
        throw ('软重置没有拿到 guest 返回值（VM=' + $VMName + '）：' + $errorText.Trim() + '。检查 guest 内 ' + $GuestScriptPath + ' 是否存在、是否为 UTF-8 BOM 编码、执行策略是否允许 Bypass 运行。')
    }

    foreach ($line in @($received.Output)) {
        if ($null -eq $line) { continue }
        Write-Host ('    ' + [string]$line) -ForegroundColor DarkGray
    }

    $exitCode = 0
    if ($null -ne $received.ExitCode) { $exitCode = [int]$received.ExitCode }
    $elapsed = $invokeStarted.Elapsed.TotalSeconds
    if ($exitCode -ne 0) {
        Add-StepResult -Name 'guest 软重置' -Seconds $elapsed -State '失败' -Note ('退出码 ' + $exitCode)
        throw ('guest 软重置失败：退出码 ' + $exitCode + '（VM=' + $VMName + '）。失败项见 guest 日志 ' + $guestLogPath + '；连续失败请转 -Mode Hard。')
    }
    Add-StepResult -Name 'guest 软重置' -Seconds $elapsed -State '完成' -Note ('退出码 0，日志 ' + $guestLogPath)
}

# ============================================================
# Hard：关机 -> 删 L2 -> 重建差分盘 -> 开机 -> 等心跳
# ============================================================

function Get-SessionDiskInfo {
    $disks = @(Get-VMHardDiskDrive -VMName $VMName -ErrorAction Stop)
    if ($disks.Count -eq 0) {
        throw ('虚拟机没有挂载任何硬盘：' + $VMName + '，无法定位会话差分盘。')
    }
    $selected = $null
    if (-not [string]::IsNullOrWhiteSpace($VhdPath)) {
        foreach ($candidate in $disks) {
            if ([string]$candidate.Path -eq $VhdPath) { $selected = $candidate; break }
        }
        if ($null -eq $selected) {
            throw ('-VhdPath 与 VM 实际挂载的磁盘不一致：' + $VhdPath + '。VM 当前磁盘：' + ((@($disks | ForEach-Object { $_.Path })) -join '、') + '。')
        }
    } else {
        if ($disks.Count -gt 1) {
            throw ('虚拟机挂载了 ' + $disks.Count + ' 块硬盘，为避免删错盘，请用 -VhdPath 明确指定会话差分盘。当前磁盘：' + ((@($disks | ForEach-Object { $_.Path })) -join '、') + '。')
        }
        $selected = $disks[0]
    }

    $diskPath = [string]$selected.Path
    if (-not (Test-Path -LiteralPath $diskPath)) {
        throw ('会话差分盘不存在：' + $diskPath + '。VM 已处于缺盘状态，请按 vm-pool/README.md 的「硬重置失败恢复」手工处理。')
    }
    $vhd = Get-VHD -Path $diskPath -ErrorAction Stop
    if ([string]$vhd.VhdType -ne 'Differencing') {
        throw ('目标磁盘不是差分盘（VhdType=' + $vhd.VhdType + '，Path=' + $diskPath + '）。硬重置只删除会话层差分盘，拒绝删除基础镜像/系统盘。')
    }
    $parentPath = [string]$vhd.ParentPath
    if ([string]::IsNullOrWhiteSpace($parentPath)) {
        throw ('差分盘没有 ParentPath：' + $diskPath + '；磁盘链异常，拒绝删除。请先检查黄金镜像与差分链。')
    }
    if ($parentPath -eq $diskPath) {
        throw ('差分盘父盘路径等于自身：' + $diskPath + '；磁盘链异常，拒绝删除。')
    }
    if (-not (Test-Path -LiteralPath $parentPath)) {
        throw ('父盘不存在：' + $parentPath + '（会话盘 ' + $diskPath + '）。删除会话盘后无法重建，已中止。请先恢复黄金镜像（system.vhdx / games 下的游戏盘）或从备份还原 L2。')
    }

    return [PSCustomObject]@{
        DiskPath = $diskPath
        ParentPath = $parentPath
        ControllerType = [string]$selected.ControllerType
        ControllerNumber = [int]$selected.ControllerNumber
        ControllerLocation = [int]$selected.ControllerLocation
    }
}

function Invoke-HardReset {
    Write-Section '硬重置（关机 + 重建差分盘）'

    try {
        $diskInfo = Get-SessionDiskInfo
    } catch {
        throw ('定位会话差分盘失败：' + $_.Exception.Message)
    }

    Write-Host ('  会话盘：{0}' -f $diskInfo.DiskPath) -ForegroundColor Gray
    Write-Host ('  父盘  ：{0}' -f $diskInfo.ParentPath) -ForegroundColor Gray
    Write-Host ('  挂载  ：{0} {1}:{2}' -f $diskInfo.ControllerType, $diskInfo.ControllerNumber, $diskInfo.ControllerLocation) -ForegroundColor Gray

    if ($DryRun) {
        Write-Host ''
        Write-Host '  演练流程（不会执行）：' -ForegroundColor Yellow
        Write-Host ('    1) Stop-VM -Name {0} -Force，等待 Off（最多 {1} 秒）' -f $VMName, $StopTimeoutSec) -ForegroundColor DarkGray
        Write-Host ('    2) Remove-Item 「{0}」' -f $diskInfo.DiskPath) -ForegroundColor DarkGray
        Write-Host ('    3) New-VHD -Path 「{0}」 -ParentPath 「{1}」 -Differencing' -f $diskInfo.DiskPath, $diskInfo.ParentPath) -ForegroundColor DarkGray
        Write-Host ('    4) 确认挂载（必要时 Add-VMHardDiskDrive）并 Start-VM -Name {0}' -f $VMName) -ForegroundColor DarkGray
        Write-Host ('    5) 等待 Integration Services Heartbeat=Ok（最多 {0} 秒）' -f $HeartbeatTimeoutSec) -ForegroundColor DarkGray
        if (-not $SkipGuestReady -and $null -ne $GuestCredential) {
            Write-Host ('    6) 通过 PowerShell Direct 探测 cg-agent（最多 {0} 秒，仅警告）' -f $GuestReadyTimeoutSec) -ForegroundColor DarkGray
        }
        Write-Host '  演练结束：未关机、未删除、未重建。' -ForegroundColor Yellow
        return
    }

    # 1. 关机
    $stopWatch = [System.Diagnostics.Stopwatch]::StartNew()
    $stateBeforeStop = [string](Get-VM -Name $VMName -ErrorAction Stop).State
    if ($stateBeforeStop -eq 'Off') {
        Add-StepResult -Name '停止虚拟机' -Seconds $stopWatch.Elapsed.TotalSeconds -State '跳过' -Note '当前已是 Off'
    } else {
        try {
            Stop-VM -Name $VMName -Force -ErrorAction Stop
        } catch {
            throw ('停止虚拟机失败：' + $_.Exception.Message + '（VM=' + $VMName + '，当前状态 ' + $stateBeforeStop + '）。检查是否有挂起的保存/迁移任务，或手工 Stop-VM -TurnOff。')
        }
        $offResult = Wait-VmOff -Name $VMName -TimeoutSec $StopTimeoutSec
        if ($offResult.State -ne 'Off') {
            throw ('等待虚拟机进入 Off 超时（' + $StopTimeoutSec + ' 秒，当前状态 ' + $offResult.State + '，VM=' + $VMName + '）。差分盘仍被占用，已中止，未删除任何文件。')
        }
        Add-StepResult -Name '停止虚拟机' -Seconds $stopWatch.Elapsed.TotalSeconds -State '完成' -Note ('原状态 ' + $stateBeforeStop)
    }

    # 2. 删除会话差分盘
    $deleteWatch = [System.Diagnostics.Stopwatch]::StartNew()
    if (Test-Path -LiteralPath $diskInfo.DiskPath) {
        try {
            Remove-Item -LiteralPath $diskInfo.DiskPath -Force -ErrorAction Stop
        } catch {
            throw ('删除会话差分盘失败：' + $diskInfo.DiskPath + '；' + $_.Exception.Message + '。常见原因：VM 未完全关闭、差分盘被其他 VM/防病毒占用、文件只读。修复后重新执行。')
        }
        Add-StepResult -Name '删除会话差分盘' -Seconds $deleteWatch.Elapsed.TotalSeconds -State '完成' -Note $diskInfo.DiskPath
    } else {
        Add-StepResult -Name '删除会话差分盘' -Seconds $deleteWatch.Elapsed.TotalSeconds -State '跳过' -Note '文件已不存在'
    }

    # 3. 重建差分盘（删除后先确认父盘仍在，避免把 VM 留在缺盘状态）
    $createWatch = [System.Diagnostics.Stopwatch]::StartNew()
    if (-not (Test-Path -LiteralPath $diskInfo.ParentPath)) {
        throw ('重建前检查失败：父盘不存在 ' + $diskInfo.ParentPath + '。会话盘已删除，请恢复父盘后手工重建：New-VHD -Path 「' + $diskInfo.DiskPath + '」 -ParentPath 「' + $diskInfo.ParentPath + '」 -Differencing。')
    }
    try {
        $null = New-VHD -Path $diskInfo.DiskPath -ParentPath $diskInfo.ParentPath -Differencing -ErrorAction Stop
    } catch {
        throw ('重建会话差分盘失败：' + $_.Exception.Message + '。目标 ' + $diskInfo.DiskPath + '，父盘 ' + $diskInfo.ParentPath + '。手工恢复：New-VHD -Path 「' + $diskInfo.DiskPath + '」 -ParentPath 「' + $diskInfo.ParentPath + '」 -Differencing。')
    }
    Add-StepResult -Name '重建差分盘' -Seconds $createWatch.Elapsed.TotalSeconds -State '完成' -Note ('父盘 ' + $diskInfo.ParentPath)

    # 4. 确认磁盘仍挂载（Hyper-V 按路径挂载，删除/重建同名文件通常无需重挂）
    $attachWatch = [System.Diagnostics.Stopwatch]::StartNew()
    $attached = $false
    foreach ($attachedDisk in @(Get-VMHardDiskDrive -VMName $VMName -ErrorAction SilentlyContinue)) {
        if ([string]$attachedDisk.Path -eq $diskInfo.DiskPath) { $attached = $true; break }
    }
    if (-not $attached) {
        $controllerType = $diskInfo.ControllerType
        if ([string]::IsNullOrWhiteSpace($controllerType)) { $controllerType = 'SCSI' }
        try {
            Add-VMHardDiskDrive -VMName $VMName -Path $diskInfo.DiskPath -ControllerType $controllerType -ControllerNumber $diskInfo.ControllerNumber -ControllerLocation $diskInfo.ControllerLocation -ErrorAction Stop
            Add-StepResult -Name '重新挂载差分盘' -Seconds $attachWatch.Elapsed.TotalSeconds -State '完成' -Note ('控制器 ' + $controllerType + ' ' + $diskInfo.ControllerNumber + ':' + $diskInfo.ControllerLocation)
        } catch {
            throw ('重新挂载差分盘失败：' + $_.Exception.Message + '。盘已重建在 ' + $diskInfo.DiskPath + '，请手工 Add-VMHardDiskDrive 挂回后 Start-VM。')
        }
    } else {
        Add-StepResult -Name '确认差分盘挂载' -Seconds $attachWatch.Elapsed.TotalSeconds -State '跳过' -Note '路径挂载仍在，无需重挂'
    }

    # 5. 开机
    $startWatch = [System.Diagnostics.Stopwatch]::StartNew()
    try {
        Start-VM -Name $VMName -ErrorAction Stop
    } catch {
        throw ('启动虚拟机失败：' + $_.Exception.Message + '（VM=' + $VMName + '，盘 ' + $diskInfo.DiskPath + '）。检查差分盘链是否完整、VM 配置是否被其他任务占用。')
    }
    Add-StepResult -Name '启动虚拟机' -Seconds $startWatch.Elapsed.TotalSeconds -State '完成'

    # 6. 等 Heartbeat
    $heartbeatWatch = [System.Diagnostics.Stopwatch]::StartNew()
    $heartbeatOk = $false
    $polledState = ''
    while ($heartbeatWatch.Elapsed.TotalSeconds -lt $HeartbeatTimeoutSec) {
        $polledVm = Get-VM -Name $VMName -ErrorAction Stop
        $polledState = [string]$polledVm.State
        if ($polledState -eq 'Off') {
            throw ('虚拟机启动后又进入 Off（VM=' + $VMName + '）。检查：guest 是否在 OOBE/sysprep 后关机、是否蓝屏重启、差分盘链是否与父盘版本匹配、Hyper-V 事件日志。')
        }
        if ([string]$polledVm.Heartbeat -eq 'Ok') { $heartbeatOk = $true; break }
        Start-Sleep -Milliseconds 1000
    }
    if (-not $heartbeatOk) {
        throw ('等待 Integration Services Heartbeat 超时（' + $HeartbeatTimeoutSec + ' 秒，VM=' + $VMName + '，状态 ' + $polledState + '）。常见原因：集成服务未安装/被禁用、Guest 卡在启动修复、差分盘链断裂、GPU-P 驱动异常。VM 保持运行便于排查；确认后可用 -HeartbeatTimeoutSec 放宽。')
    }
    Add-StepResult -Name '等待 Heartbeat' -Seconds $heartbeatWatch.Elapsed.TotalSeconds -State '完成' -Note 'Integration Services 心跳正常'

    # 7. 可选：探测 guest 内 cg-agent（失败只警告）
    if ($SkipGuestReady -or $null -eq $GuestCredential -or $GuestReadyTimeoutSec -le 0) {
        Add-StepResult -Name '探测 cg-agent' -Seconds 0 -State '跳过' -Note '未提供凭据、指定了 -SkipGuestReady 或超时为 0'
        return
    }
    # 用 Job + 远端内部轮询，避免 PS Direct 卡住时把整个硬重置拖死；探测失败只警告。
    $agentWatch = [System.Diagnostics.Stopwatch]::StartNew()
    $agentReady = $false
    $probeJob = $null
    $probeBlock = {
        param($TimeoutSec)
        $watch = [System.Diagnostics.Stopwatch]::StartNew()
        while ($watch.Elapsed.TotalSeconds -lt $TimeoutSec) {
            if (@(Get-Process -Name 'cg-agent' -ErrorAction SilentlyContinue).Count -gt 0) { return $true }
            Start-Sleep -Milliseconds 500
        }
        return $false
    }
    try {
        $probeJob = Invoke-Command -VMName $VMName -Credential $GuestCredential -ScriptBlock $probeBlock -ArgumentList $GuestReadyTimeoutSec -AsJob -ErrorAction Stop
        $null = Wait-Job -Job $probeJob -Timeout ($GuestReadyTimeoutSec + 10)
        if ($probeJob.State -eq 'Completed') {
            $probeResult = Receive-Job -Job $probeJob -ErrorAction SilentlyContinue
            if ($probeResult -eq $true) { $agentReady = $true }
        }
    } catch {
        $agentReady = $false
    } finally {
        if ($null -ne $probeJob) {
            Stop-Job -Job $probeJob -ErrorAction SilentlyContinue
            Remove-Job -Job $probeJob -Force -ErrorAction SilentlyContinue
        }
    }
    if ($agentReady) {
        Add-StepResult -Name '探测 cg-agent' -Seconds $agentWatch.Elapsed.TotalSeconds -State '完成' -Note 'guest 内 cg-agent 已运行'
    } else {
        Add-StepResult -Name '探测 cg-agent' -Seconds $agentWatch.Elapsed.TotalSeconds -State '警告' -Note 'guest 内未探测到 cg-agent；登录任务可能未触发或 agent 启动失败，检查 guest 日志与 C:\cg\logs'
    }
}

# ============================================================
# 主流程
# ============================================================

try {
    if ($Mode -eq 'Soft') {
        Invoke-SoftReset
    } else {
        Invoke-HardReset
    }
} catch {
    Write-Host ''
    Write-Host ('失败：' + $_.Exception.Message) -ForegroundColor Red
    Write-Host ('已用时 {0} 秒' -f [math]::Round($script:Overall.Elapsed.TotalSeconds, 2)) -ForegroundColor Gray
    if ($script:Steps.Count -gt 0) {
        Write-Host '已完成步骤：' -ForegroundColor Gray
        foreach ($step in $script:Steps) {
            Write-Host ('  [{0}] {1}（{2} 秒）' -f $step.State, $step.Name, $step.Seconds) -ForegroundColor DarkGray
        }
    }
    throw
}

Write-Host ''
Write-Host '重置完成' -ForegroundColor Green
Write-Host ('-' * 72) -ForegroundColor DarkGray
foreach ($step in $script:Steps) {
    Write-Host ('  [{0}] {1,-22} {2,7} 秒' -f $step.State, $step.Name, $step.Seconds) -ForegroundColor Gray
}
Write-Host ('-' * 72) -ForegroundColor DarkGray
Write-Host ('总耗时 {0} 秒（VM={1}，模式 {2}）' -f [math]::Round($script:Overall.Elapsed.TotalSeconds, 2), $VMName, $Mode) -ForegroundColor White
if ($Mode -eq 'Soft') {
    Write-Host ('guest 日志：' + $guestLogPath + '（在 guest 内查看；可用 Invoke-Command -VMName ' + $VMName + ' -Credential ... { Get-Content ... }）') -ForegroundColor Gray
    Write-Host '下一步：node-agent 校验成功后把该 VM 状态从 resetting 改回 ready，并清零本会话计数。' -ForegroundColor Gray
} else {
    Write-Host '下一步：node-agent 把该 VM 状态改回 ready；连续 Hard 失败 3 次应销毁重建并升级节点告警。' -ForegroundColor Gray
}
exit 0
