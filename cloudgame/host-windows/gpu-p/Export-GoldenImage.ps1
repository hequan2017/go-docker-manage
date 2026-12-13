#Requires -RunAsAdministrator
<#
.SYNOPSIS
    导出黄金镜像 L0：模板 VM 关机（sysprep 已完成）后，把系统 VHDX 复制到 <ImagesRoot>\<ImageID>\system.vhdx，
    设为只读、计算 SHA-256、写 meta.json；可选 -CreateGameLayer 用差分盘建 L1 游戏层。

.DESCRIPTION
    前置条件（脚本会检查，检查不过直接报错）：
      1) 模板 VM 已关机（sysprep /generalize /oobe /shutdown 之后状态应为 Off）；
      2) 系统盘是独立盘（Dynamic/Fixed），不能是差分盘；
      3) 系统盘里已装好 Windows，且能找到 sysprep 成功标记。

    脚本做的事：
      1) 只读挂载系统盘做预检（找不到 Windows 直接失败；sysprep 标记缺失只告警）；
      2) 复制为 <ImagesRoot>\<ImageID>\system.vhdx（覆盖已存在镜像属破坏性操作，必须 -Confirm）；
      3) 置文件只读 + Set-VHD -ReadOnly，计算 SHA-256；
      4) 写 <ImagesRoot>\<ImageID>\meta.json（版本/驱动/时间/hash/游戏层清单）；
      5) 可选 -CreateGameLayer <GameID>：New-VHD -Differencing 建 games\<GameID>.vhdx（L1，只读）。

    L0 必须是「独立盘」：L1/L2 都是它的差分盘；覆盖 system.vhdx 会让已发布的 L1 链全部失效，
    所以覆盖前要求 -Confirm，并在输出里列出受影响的 L1。

    本脚本不装游戏、不改客户机；L1 建好后需要挂到构建 VM 里装游戏（见脚本末尾的后续步骤）。

.PARAMETER VMName
    模板虚拟机名称（就是 New-GoldenVm.ps1 / New-GameVm.ps1 建的那台）。

.PARAMETER ImageID
    镜像标识，对应 <ImagesRoot>\<ImageID>\，必须与 node-agent 的 ImageID 一致。
    仅允许字母、数字、点、下划线和连字符，且以字母或数字开头（默认 win11-base）。

.PARAMETER ImagesRoot
    镜像根目录，默认 C:\cg\images（node-agent 的 ImagesRoot 默认是 <VMRoot>\images）。

.PARAMETER Version
    镜像版本号，写入 meta.json。默认取当天日期 yyyy.MM.dd；换驱动/补丁后请显式换版本。

.PARAMETER DriverVersion
    NVIDIA 驱动版本。默认从宿主机 nvidia-smi 读取（GPU-P 客户机必须与宿主机同版本）。

.PARAMETER SourceVhdPath
    模板 VM 的系统 VHDX 路径。默认取该 VM 挂载的第一块硬盘。

.PARAMETER CreateGameLayer
    可选：同时创建 L1 游戏层，值为 GameID（如 default、genshin）。
    差分盘父盘指向刚导出的 system.vhdx；已存在同名 L1 时属破坏性操作，必须 -Confirm。

.PARAMETER SkipPrecheck
    跳过只读挂载预检（磁盘被占用、或已确认 sysprep 状态时使用；不推荐）。

.PARAMETER VerifyCopy
    复制后再分别计算源盘与目标盘的 SHA-256 并比对（大镜像会多花一遍全盘读取时间）。

.PARAMETER Confirm
    确认执行破坏性操作：强制停止运行中的模板 VM、覆盖已存在的 system.vhdx 或 L1。

.EXAMPLE
    .\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base

.EXAMPLE
    # 同时建 L1 游戏层（空差分盘，游戏要之后挂进构建 VM 安装）
    .\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base -Version 2026.12.13 -CreateGameLayer default

.EXAMPLE
    # 覆盖已发布的 L0（会让旧 L1 全部失效，必须 -Confirm）
    .\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base -Confirm -VerifyCopy
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$VMName,
    [Parameter(Mandatory = $true)][string]$ImageID,
    [string]$ImagesRoot = 'C:\cg\images',
    [string]$Version = '',
    [string]$DriverVersion = '',
    [string]$SourceVhdPath = '',
    [string]$CreateGameLayer = '',
    [switch]$SkipPrecheck,
    [switch]$VerifyCopy,
    [switch]$Confirm
)

# 低地址 MMIO 等硬件参数不在这里设置：导出脚本只处理磁盘与元数据。
$ErrorActionPreference = 'Stop'

function Write-Step {
    param([string]$Message, [ValidateSet('完成', '跳过', '失败', '信息', '警告')][string]$State = '信息')
    $color = 'Gray'
    if ($State -eq '完成') { $color = 'Green' }
    if ($State -eq '跳过') { $color = 'DarkGray' }
    if ($State -eq '失败') { $color = 'Red' }
    if ($State -eq '信息') { $color = 'Cyan' }
    if ($State -eq '警告') { $color = 'Yellow' }
    Write-Host ('  [{0}] {1}' -f $State, $Message) -ForegroundColor $color
}

function Assert-Admin {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw '需要管理员权限：请以「管理员身份运行」PowerShell 后重试。'
    }
}

function Get-HostDriverVersion {
    $candidates = @()
    $cmd = Get-Command 'nvidia-smi.exe' -ErrorAction SilentlyContinue
    if ($cmd) { $candidates += [string]$cmd.Source }
    if ($env:ProgramFiles) { $candidates += (Join-Path $env:ProgramFiles 'NVIDIA Corporation\NVSMI\nvidia-smi.exe') }
    foreach ($candidate in $candidates) {
        if ($candidate -and (Test-Path -LiteralPath $candidate)) {
            try {
                $line = @(& $candidate --query-gpu=driver_version --format=csv,noheader 2>$null)
                if ($line.Count -gt 0) { return ([string]$line[0]).Trim() }
            } catch {
                return ''
            }
        }
    }
    return ''
}

function Test-GoldenSystemDisk {
    param([string]$DiskPath)

    $result = [PSCustomObject]@{
        Mounted = $false
        WindowsFound = $false
        GuestRoot = ''
        SysprepPanther = $false
        SysprepTag = $false
    }

    $volumes = @()
    try {
        $mountedDisk = $null
        try {
            $mountedDisk = Mount-VHD -Path $DiskPath -ReadOnly -Passthru -ErrorAction Stop
            $result.Mounted = $true
        } catch {
            throw ('只读挂载系统盘失败：' + $_.Exception.Message + '。确认模板 VM 已关机、磁盘没有被其它进程挂载；排查后仍要用 -SkipPrecheck 跳过。')
        }

        $volumes = @($mountedDisk | Get-Disk | Get-Partition | Get-Volume | Where-Object { $_.DriveLetter })
        foreach ($volume in $volumes) {
            $root = ([string]$volume.DriveLetter) + ':\'
            if (Test-Path -LiteralPath (Join-Path $root 'Windows\System32\config\SYSTEM')) {
                $result.WindowsFound = $true
                $result.GuestRoot = $root
                break
            }
        }
        if ($result.WindowsFound) {
            $sysprepDir = Join-Path $result.GuestRoot 'Windows\System32\Sysprep'
            $result.SysprepPanther = Test-Path -LiteralPath (Join-Path $sysprepDir 'Panther')
            $tagCandidates = @(
                (Join-Path $sysprepDir 'sysprep_succeeded.tag'),
                (Join-Path $sysprepDir 'Sysprep_succeeded.tag')
            )
            foreach ($candidate in $tagCandidates) {
                if (Test-Path -LiteralPath $candidate) { $result.SysprepTag = $true }
            }
        }
    } finally {
        if ($result.Mounted) {
            try {
                Dismount-VHD -Path $DiskPath -ErrorAction Stop
            } catch {
                Write-Warning ('卸载只读挂载失败，请手动 Dismount-VHD -Path ' + $DiskPath + '：' + $_.Exception.Message)
            }
        }
    }
    return $result
}

function Set-DiskReadOnly {
    param([string]$Path)

    $vhdFlag = $false
    try {
        Set-VHD -Path $Path -ReadOnly -ErrorAction Stop
        $vhdFlag = $true
    } catch {
        $vhdFlag = $false
    }
    $item = Get-Item -LiteralPath $Path -Force
    if (-not $item.IsReadOnly) { $item.IsReadOnly = $true }
    $final = Get-Item -LiteralPath $Path -Force
    return [PSCustomObject]@{ FileReadOnly = [bool]$final.IsReadOnly; VhdReadOnly = $vhdFlag }
}

function Get-GameLayers {
    param([string]$ImageDir)

    $entries = @()
    $gamesDir = Join-Path $ImageDir 'games'
    if (-not (Test-Path -LiteralPath $gamesDir)) { return $entries }
    foreach ($file in @(Get-ChildItem -LiteralPath $gamesDir -Filter '*.vhdx' -File -ErrorAction SilentlyContinue)) {
        $entries += [ordered]@{
            gameId = [System.IO.Path]::GetFileNameWithoutExtension($file.Name)
            file = ('games\' + $file.Name)
            sizeBytes = [int64]$file.Length
            modifiedAt = $file.LastWriteTime.ToString('o')
        }
    }
    return $entries
}

# ============================================================
# 0. 前置检查
# ============================================================

Write-Host ''
Write-Host '导出黄金镜像（L0）' -ForegroundColor White
Write-Host ('模板 VM：{0}    镜像：{1}    时间：{2}' -f $VMName, $ImageID, (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray

Assert-Admin

if (-not (Get-Command 'Get-VM' -ErrorAction SilentlyContinue)) {
    throw '找不到 Hyper-V 模块：请启用 Microsoft-Hyper-V-All（Server 用 Install-WindowsFeature Hyper-V）并重启。'
}
if ($VMName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$') {
    throw ('VMName 不合法：' + $VMName)
}
if ($ImageID -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$') {
    throw ('ImageID 不合法：' + $ImageID + '（只允许字母、数字、点、下划线、连字符，且以字母或数字开头；必须与 node-agent 的 ImageID 一致）')
}
if ([string]::IsNullOrWhiteSpace($Version)) {
    $Version = (Get-Date).ToString('yyyy.MM.dd')
}
if ($Version -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$') {
    throw ('Version 不合法：' + $Version + '（只允许字母、数字、点、下划线、连字符）')
}

$gameIdForLayer = $CreateGameLayer.Trim()
if (-not [string]::IsNullOrWhiteSpace($gameIdForLayer) -and $gameIdForLayer -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$') {
    throw ('-CreateGameLayer 的 GameID 不合法：' + $gameIdForLayer)
}
if (-not [System.IO.Path]::IsPathRooted($ImagesRoot)) {
    $ImagesRoot = Join-Path (Get-Location).Path $ImagesRoot
}

Write-Step ('ImagesRoot：' + $ImagesRoot) -State '信息'
Write-Step ('版本：' + $Version) -State '信息'

# ============================================================
# 1. 定位模板 VM 与系统盘
# ============================================================

$vm = Get-VM -Name $VMName -ErrorAction SilentlyContinue
if (-not $vm) {
    throw ('虚拟机不存在：' + $VMName + '。先确认模板 VM 名称（Get-VM）。')
}

$vmState = [string]$vm.State
if ($vmState -ne 'Off') {
    if (-not $Confirm) {
        throw ('模板 VM 当前状态为 {0}：导出前必须关机（sysprep /shutdown 完成后应为 Off）。确认要强制关机请加 -Confirm。' -f $vmState)
    }
    Write-Step ('强制停止模板 VM（-Confirm）：' + $VMName) -State '信息'
    Stop-VM -Name $VMName -Force -ErrorAction Stop
    Write-Step '模板 VM 已停止' -State '完成'
} else {
    Write-Step '模板 VM 已关机' -State '跳过'
}

$sourceVhd = $SourceVhdPath
if ([string]::IsNullOrWhiteSpace($sourceVhd)) {
    $disks = @(Get-VMHardDiskDrive -VMName $VMName -ErrorAction SilentlyContinue)
    if ($disks.Count -eq 0) { throw ('模板 VM 没有挂载任何硬盘：' + $VMName) }
    $sourceVhd = [string]$disks[0].Path
    Write-Step ('未指定 -SourceVhdPath，使用 VM 挂载的第一块硬盘：' + $sourceVhd) -State '信息'
}
if (-not (Test-Path -LiteralPath $sourceVhd)) {
    throw ('系统盘不存在：' + $sourceVhd)
}
$sourceItem = Get-Item -LiteralPath $sourceVhd -Force

$vhdInfo = $null
try { $vhdInfo = Get-VHD -Path $sourceVhd -ErrorAction Stop } catch { $vhdInfo = $null }
if ($vhdInfo -and [string]$vhdInfo.DiskType -eq 'Differencing') {
    throw ('系统盘是差分盘（DiskType=Differencing）：' + $sourceVhd + '。L0 必须是独立盘；请先把模板 VM 的系统盘合并为 Dynamic 独立盘再导出。')
}
Write-Step ('系统盘：' + $sourceVhd + '（' + [math]::Round($sourceItem.Length / 1GB, 1) + ' GB）') -State '信息'

# ============================================================
# 2. 系统盘预检（只读挂载）
# ============================================================

$precheck = [PSCustomObject]@{ Mounted = $false; WindowsFound = $false; GuestRoot = ''; SysprepPanther = $false; SysprepTag = $false }
if ($SkipPrecheck) {
    Write-Step '跳过只读挂载预检（-SkipPrecheck）' -State '跳过'
} else {
    Write-Step '只读挂载系统盘做预检（大镜像挂载可能要几十秒）' -State '信息'
    $precheck = Test-GoldenSystemDisk -DiskPath $sourceVhd
    if (-not $precheck.WindowsFound) {
        throw '系统盘里没有已安装的 Windows（找不到 Windows\System32\config\SYSTEM）。确认选对磁盘，或先在模板 VM 里装完系统。'
    }
    Write-Step ('客户机系统盘：' + $precheck.GuestRoot) -State '完成'
    if ($precheck.SysprepTag) {
        Write-Step '检测到 sysprep 成功标记（/generalize 已完成）' -State '完成'
    } else {
        Write-Step '没有找到 sysprep 成功标记：确认已在客户机内执行 sysprep /generalize /oobe /shutdown；继续导出，但镜像可能还带着旧 SID/旧驱动状态' -State '警告'
    }
}

# ============================================================
# 3. 复制到 ImagesRoot（覆盖需 -Confirm）
# ============================================================

$imageDir = Join-Path $ImagesRoot $ImageID
$targetVhd = Join-Path $imageDir 'system.vhdx'
$gamesDir = Join-Path $imageDir 'games'

if (-not (Test-Path -LiteralPath $imageDir)) {
    $null = New-Item -ItemType Directory -Path $imageDir -Force -ErrorAction Stop
    Write-Step ('创建镜像目录：' + $imageDir) -State '完成'
}

if (Test-Path -LiteralPath $targetVhd) {
    $oldLayers = @(Get-GameLayers -ImageDir $imageDir)
    if (-not $Confirm) {
        throw ('目标镜像已存在：' + $targetVhd + '（当前有 ' + $oldLayers.Count + ' 个 L1 引用它）。覆盖会让 L1 差分链全部失效，属破坏性操作：确认后加 -Confirm。')
    }
    $existingTarget = Get-Item -LiteralPath $targetVhd -Force
    if ($existingTarget.IsReadOnly) { $existingTarget.IsReadOnly = $false }
    try {
        Remove-Item -LiteralPath $targetVhd -Force -ErrorAction Stop
    } catch {
        throw ('删除旧 system.vhdx 失败（可能被挂载/占用）：' + $_.Exception.Message)
    }
    Write-Step ('已删除旧 system.vhdx（-Confirm）：' + $targetVhd) -State '完成'
    if ($oldLayers.Count -gt 0) {
        $layerNames = @($oldLayers | ForEach-Object { $_.gameId }) -join '、'
        Write-Step ('旧 L1 必须重建（脚本不自动删 games 目录）：' + $layerNames) -State '警告'
    }
}

$driveRoot = [System.IO.Path]::GetPathRoot($imageDir)
$freeBytes = -1
try {
    $driveInfo = Get-PSDrive -Name $driveRoot.Substring(0, 1) -ErrorAction Stop
    if ($null -ne $driveInfo.Free) { $freeBytes = [int64]$driveInfo.Free }
} catch {
    $freeBytes = -1
}
$needBytes = [int64]($sourceItem.Length * 1.1)
if ($freeBytes -ge 0 -and $freeBytes -lt $needBytes) {
    throw ('目标盘剩余空间不足：需要约 {0} GB（含 10% 余量），当前 {1} GB。' -f ([math]::Round($needBytes / 1GB, 1)), ([math]::Round($freeBytes / 1GB, 1)))
}
if ($freeBytes -ge 0) {
    Write-Step ('目标盘剩余 {0} GB，本次需要约 {1} GB' -f ([math]::Round($freeBytes / 1GB, 1)), ([math]::Round($needBytes / 1GB, 1))) -State '信息'
}

$copyWatch = [System.Diagnostics.Stopwatch]::StartNew()
Write-Step '开始复制（大镜像可能几分钟，期间不要动模板 VM）' -State '信息'
Copy-Item -LiteralPath $sourceVhd -Destination $targetVhd -Force -ErrorAction Stop
$copyWatch.Stop()

$targetItem = Get-Item -LiteralPath $targetVhd -Force
if ([int64]$targetItem.Length -ne [int64]$sourceItem.Length) {
    throw ('复制后大小不一致：源 {0} 字节，目标 {1} 字节。检查磁盘空间与复制是否被中断。' -f $sourceItem.Length, $targetItem.Length)
}
Write-Step ('复制完成：{0} GB，用时 {1:N1} 秒' -f ([math]::Round($targetItem.Length / 1GB, 1)), $copyWatch.Elapsed.TotalSeconds) -State '完成'

# ============================================================
# 4. SHA-256 与只读
# ============================================================

Write-Step '计算 SHA-256（全盘读取，进度取决于磁盘）' -State '信息'
$hash = (Get-FileHash -LiteralPath $targetVhd -Algorithm SHA256 -ErrorAction Stop).Hash
Write-Step ('SHA-256：' + $hash) -State '完成'

if ($VerifyCopy) {
    Write-Step '校验复制：再算一遍源盘 SHA-256' -State '信息'
    $sourceHash = (Get-FileHash -LiteralPath $sourceVhd -Algorithm SHA256 -ErrorAction Stop).Hash
    if ($sourceHash -ne $hash) {
        throw ('复制校验失败：源盘与目标盘 SHA-256 不一致（源 ' + $sourceHash + '，目标 ' + $hash + '）。目标文件不可信，请重新导出。')
    }
    Write-Step '源盘与目标盘 SHA-256 一致' -State '完成'
}

$readOnlyState = Set-DiskReadOnly -Path $targetVhd
if ($readOnlyState.FileReadOnly) {
    Write-Step '已设为只读（文件属性）：后续 -DriverCopyOnly / 挂载需要先取消只读' -State '完成'
} else {
    Write-Step '文件只读属性设置失败：请手动执行 attrib +R' -State '失败'
}
if ($readOnlyState.VhdReadOnly) {
    Write-Step 'Set-VHD -ReadOnly 成功（L0 作为差分盘父盘只读）' -State '完成'
} else {
    Write-Step 'Set-VHD -ReadOnly 不可用（不影响用只读文件做父盘）' -State '跳过'
}

# ============================================================
# 5. 可选：创建 L1 游戏层（差分盘）
# ============================================================

$gameVhd = ''
if ([string]::IsNullOrWhiteSpace($gameIdForLayer)) {
    Write-Step '未指定 -CreateGameLayer，跳过 L1 游戏层' -State '跳过'
} else {
    if (-not (Test-Path -LiteralPath $gamesDir)) {
        $null = New-Item -ItemType Directory -Path $gamesDir -Force -ErrorAction Stop
    }
    $gameVhd = Join-Path $gamesDir ($gameIdForLayer + '.vhdx')
    if (Test-Path -LiteralPath $gameVhd) {
        if (-not $Confirm) {
            throw ('L1 已存在：' + $gameVhd + '。重建会清掉已装的游戏，属破坏性操作：确认后加 -Confirm。')
        }
        $oldLayer = Get-Item -LiteralPath $gameVhd -Force
        if ($oldLayer.IsReadOnly) { $oldLayer.IsReadOnly = $false }
        Remove-Item -LiteralPath $gameVhd -Force -ErrorAction Stop
        Write-Step ('已删除旧 L1（-Confirm）：' + $gameVhd) -State '完成'
    }

    $null = New-VHD -Path $gameVhd -ParentPath $targetVhd -Differencing -ErrorAction Stop
    $layerInfo = Get-VHD -Path $gameVhd -ErrorAction Stop
    if ([string]$layerInfo.DiskType -ne 'Differencing') {
        throw ('L1 创建后 DiskType 不是 Differencing：' + [string]$layerInfo.DiskType)
    }
    if ([string]$layerInfo.ParentPath -ne $targetVhd) {
        throw ('L1 父盘不是刚导出的 system.vhdx：' + [string]$layerInfo.ParentPath)
    }
    $layerReadOnly = Set-DiskReadOnly -Path $gameVhd
    if (-not $layerReadOnly.FileReadOnly) {
        Write-Step ('L1 只读属性设置失败，请手动 attrib +R：' + $gameVhd) -State '警告'
    }
    Write-Step ('已创建 L1 差分盘：' + $gameVhd + '（父盘 system.vhdx，只读）') -State '完成'
    Write-Step 'L1 是空盘：游戏/平台/反作弊要之后挂进构建 VM 安装' -State '信息'
}

# ============================================================
# 6. 写 meta.json
# ============================================================

if ([string]::IsNullOrWhiteSpace($DriverVersion)) {
    $driverValue = Get-HostDriverVersion
    if ([string]::IsNullOrWhiteSpace($driverValue)) { $driverValue = 'unknown' }
    $driverSource = 'host-nvidia-smi'
} else {
    $driverValue = $DriverVersion
    $driverSource = 'parameter'
}

$gameEntries = @(Get-GameLayers -ImageDir $imageDir)
$currentIdentity = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$meta = [ordered]@{
    schemaVersion = 1
    kind = 'L0'
    imageId = $ImageID
    version = $Version
    vmName = $VMName
    systemVhd = 'system.vhdx'
    sizeBytes = [int64]$targetItem.Length
    sha256 = $hash
    sha256Algorithm = 'SHA-256'
    readOnly = [bool]$readOnlyState.FileReadOnly
    driver = [ordered]@{ nvidiaVersion = $driverValue; source = $driverSource }
    guest = [ordered]@{
        windowsInstalled = [bool]$precheck.WindowsFound
        sysprepTagFound = [bool]$precheck.SysprepTag
        readOnlyMountPrecheck = (-not [bool]$SkipPrecheck)
    }
    games = $gameEntries
    createdAt = (Get-Date).ToString('o')
    createdBy = $currentIdentity
    exportedBy = 'Export-GoldenImage.ps1'
}

$metaPath = Join-Path $imageDir 'meta.json'
try {
    $json = $meta | ConvertTo-Json -Depth 6
    $encoding = New-Object System.Text.UTF8Encoding -ArgumentList $false
    [System.IO.File]::WriteAllText($metaPath, $json, $encoding)
    Write-Step ('已写 meta.json：' + $metaPath) -State '完成'
} catch {
    throw ('写 meta.json 失败：' + $metaPath + '；' + $_.Exception.Message)
}

# ============================================================
# 7. 汇总与后续步骤
# ============================================================

Write-Host ''
Write-Host '黄金镜像导出完成' -ForegroundColor Green
Write-Host ('  镜像 ID   ：{0}（版本 {1}）' -f $ImageID, $Version) -ForegroundColor Gray
Write-Host ('  L0 系统盘 ：{0}' -f $targetVhd) -ForegroundColor Gray
Write-Host ('  大小      ：{0:N1} GB' -f ([math]::Round($targetItem.Length / 1GB, 1))) -ForegroundColor Gray
Write-Host ('  SHA-256   ：{0}' -f $hash) -ForegroundColor Gray
Write-Host ('  只读      ：{0}' -f $readOnlyState.FileReadOnly) -ForegroundColor Gray
Write-Host ('  驱动版本  ：{0}（{1}）' -f $driverValue, $driverSource) -ForegroundColor Gray
Write-Host ('  元数据    ：{0}' -f $metaPath) -ForegroundColor Gray
if ($gameEntries.Count -gt 0) {
    Write-Host ('  L1 游戏层 ：{0}' -f (($gameEntries | ForEach-Object { $_.gameId }) -join '、')) -ForegroundColor Gray
} else {
    Write-Host '  L1 游戏层 ：无' -ForegroundColor Gray
}

$layerExample = $gameVhd
if ([string]::IsNullOrWhiteSpace($layerExample)) {
    $layerExample = Join-Path $gamesDir '<GameID>.vhdx'
}
$gameValue = $gameIdForLayer
if ([string]::IsNullOrWhiteSpace($gameValue)) { $gameValue = 'default' }

Write-Host ''
Write-Host '后续步骤：' -ForegroundColor White
Write-Host '  1. 装游戏到 L1（不要往 L0 里装），关机状态下先取消只读再挂到构建 VM：' -ForegroundColor Gray
Write-Host ('     $vhd = ' + $layerExample) -ForegroundColor Gray
Write-Host '     $item = Get-Item -LiteralPath $vhd -Force; $item.IsReadOnly = $false' -ForegroundColor Gray
Write-Host '     Add-VMHardDiskDrive -VMName <构建VM> -Path $vhd' -ForegroundColor Gray
Write-Host '     进客户机装游戏/平台/反作弊 -> 关机 -> 重新把 $vhd 设为只读' -ForegroundColor Gray
Write-Host '  2. 不要用 -CreateGameLayer 重跑覆盖已有 L1：会清掉已装的游戏。' -ForegroundColor Gray
Write-Host '  3. 换驱动/打补丁后导出新版本（换 -Version），不要原地覆盖线上镜像。' -ForegroundColor Gray
Write-Host '  4. node-agent（etc/node-agent.yaml）按下面配置，然后重启 agent 或 POST /api/pool/replenish：' -ForegroundColor Gray
Write-Host ('     ImageID: ' + $ImageID) -ForegroundColor Gray
Write-Host ('     GameID: ' + $gameValue) -ForegroundColor Gray
Write-Host '     AutoCreateGameDisk: false' -ForegroundColor Gray
Write-Host '     Pools:' -ForegroundColor Gray
Write-Host ('       - ImageID: ' + $ImageID) -ForegroundColor Gray
Write-Host ('         GameID: ' + $gameValue) -ForegroundColor Gray
Write-Host '         PrewarmCount: 2' -ForegroundColor Gray
Write-Host '  5. GET /api/pool 确认 ready 数量；GET /api/vms 确认实例挂的是正确镜像。' -ForegroundColor Gray
Write-Host '  6. 回滚：旧 ImageID 目录保留即可切回；删除镜像前先确认没有 VM 引用。' -ForegroundColor Gray
Write-Host ''
Write-Host '提醒：' -ForegroundColor White
Write-Host '  - L0 只读是硬约束：谁要往系统盘写东西（-DriverCopyOnly、打补丁）都先取消只读，做完再恢复。' -ForegroundColor Gray
Write-Host '  - GPU-P 不支持检查点/快照；镜像版本就是唯一回滚点。' -ForegroundColor Gray
Write-Host '  - meta.json 只记录信息，node-agent 只读不解析；排障时先看 sha256 与 driver.nvidiaVersion。' -ForegroundColor Gray
