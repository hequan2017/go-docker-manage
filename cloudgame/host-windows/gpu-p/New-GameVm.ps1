#Requires -RunAsAdministrator
<#
.SYNOPSIS
    创建带 GPU 的 Hyper-V 游戏虚拟机：GPU-P 分区（默认）或 Windows Server DDA 独占。

.DESCRIPTION
    GPU-P 路线（Windows 11 Pro/Enterprise 或 Server 2022）：
      新建 Gen2 VM -> 固定内存 -> 关闭动态内存与检查点 -> 挂 GPU 分区适配器
      -> GuestControlledCacheTypes + LowMMIO 1GB + HighMMIO 32GB
      -> 挂载 VHD 并把宿主机 NVIDIA 驱动（DriverStore 下 nv*）与 nvapi64.dll 等复制进客户机。

    DDA 路线（仅 Windows Server + 专业卡/数据中心卡，消费级 GeForce 不支持）：
      卸载宿主机上的整张 GPU（Dismount-VMHostAssignableDevice）后通过
      Add-VMAssignableDevice 独占给 VM；客户机需要自行安装匹配版本的 NVIDIA 驱动。
      注意：DDA 会让宿主机失去这张卡的显示/计算能力，属破坏性操作，必须 -Confirm。

    破坏性操作（重建同名 VM、停止运行中的 VM、DDA 卸载宿主机设备）必须显式加 -Confirm。

    典型流程：
      1) 首次创建（先不复制驱动，因为客户机还没装系统）：
         .\New-GameVm.ps1 -VMName CG-01 -MemoryGB 12 -ProcessorCount 6 -SkipDriverCopy
      2) 在 VM 里装好 Windows 并打齐补丁、关机。
      3) 复制宿主机驱动：
         .\New-GameVm.ps1 -VMName CG-01 -DriverCopyOnly
      4) 启动 VM，进客户机跑 GPU 校验（设备管理器应看到 NVIDIA 适配器）。

.PARAMETER VMName
    虚拟机名称，仅允许字母、数字、点、下划线和连字符。

.PARAMETER GpuIndex
    GPU-P 时选择第几张可分区 GPU（Get-VMHostPartitionableGpu 的下标），默认 0。

.PARAMETER AssignmentMode
    GpuP（默认，分区共享）或 Dda（整卡独占，仅 Windows Server + 专业卡）。

.PARAMETER MemoryGB
    固定内存大小（GB），默认 12。动态内存会被关闭。

.PARAMETER ProcessorCount
    虚拟处理器数量，默认 6。

.PARAMETER VhdPath
    系统盘 VHDX 路径；不填则放在 VmRoot\<VMName>\Virtual Hard Disks\<VMName>.vhdx。

.PARAMETER SwitchName
    虚拟交换机名称，默认 'Default Switch'。

.PARAMETER VmRoot
    VM 配置与磁盘根目录，默认 %ProgramData%\CloudGame\Hyper-V。

.PARAMETER VhdSizeGB
    VHDX 不存在时按此大小新建动态磁盘，默认 80。

.PARAMETER SkipDriverCopy
    跳过宿主机 NVIDIA 驱动复制（客户机尚未安装 Windows 时必须用）。

.PARAMETER DriverCopyOnly
    只做驱动复制，不创建/改动 VM。用于「先装系统，再补驱动」的第二次执行。

.PARAMETER DdaLocationPath
    DDA 时 GPU 的 LocationPath，可从 Get-PnpDevice -Class Display 的 InstanceId 推导；
    不填则脚本列出候选并退出。

.PARAMETER StartAfterCreate
    创建完成后立即启动 VM（客户机已装好系统时使用）。

.PARAMETER Confirm
    确认执行破坏性操作（重建同名 VM、停止运行中的 VM、DDA 卸载宿主机 GPU）。

.EXAMPLE
    .\New-GameVm.ps1 -VMName CG-01 -MemoryGB 12 -ProcessorCount 6 -SkipDriverCopy

.EXAMPLE
    .\New-GameVm.ps1 -VMName CG-01 -DriverCopyOnly

.EXAMPLE
    .\New-GameVm.ps1 -VMName CG-DDA-01 -AssignmentMode Dda -DdaLocationPath 'PCIROOT(0)#PCI(0100)#PCI(0000)' -Confirm
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$VMName,
    [int]$GpuIndex = 0,
    [ValidateSet('GpuP', 'Dda')][string]$AssignmentMode = 'GpuP',
    [int]$MemoryGB = 12,
    [int]$ProcessorCount = 6,
    [string]$VhdPath = '',
    [string]$SwitchName = 'Default Switch',
    [string]$VmRoot = '',
    [int]$VhdSizeGB = 80,
    [switch]$SkipDriverCopy,
    [switch]$DriverCopyOnly,
    [string]$DdaLocationPath = '',
    [switch]$StartAfterCreate,
    [switch]$Confirm
)

# 低地址 MMIO 1GB（Set-VM 的该参数是 UInt32）、高地址 MMIO 32GB（UInt64，避免超出 Int32）
$lowMmio = [UInt32]1073741824
$highMmio = [UInt64]34359738368

$ErrorActionPreference = 'Stop'

function Write-Step {
    param([string]$Message, [ValidateSet('完成', '跳过', '失败', '信息')][string]$State = '信息')
    $color = 'Gray'
    if ($State -eq '完成') { $color = 'Green' }
    if ($State -eq '跳过') { $color = 'Yellow' }
    if ($State -eq '失败') { $color = 'Red' }
    if ($State -eq '信息') { $color = 'Cyan' }
    Write-Host ('  [{0}] {1}' -f $State, $Message) -ForegroundColor $color
}

function Assert-Admin {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw '需要管理员权限：请以「管理员身份运行」PowerShell 后重试。'
    }
}

function Copy-GpuDriversToVhd {
    param([string]$DiskPath, [string]$VmName)

    $sourceRepo = Join-Path $env:SystemRoot 'System32\DriverStore\FileRepository'
    if (-not (Test-Path -LiteralPath $sourceRepo)) {
        throw ('找不到宿主机 DriverStore：' + $sourceRepo)
    }
    $nvDirs = @(Get-ChildItem -LiteralPath $sourceRepo -Directory -Filter 'nv*' -ErrorAction SilentlyContinue)
    if ($nvDirs.Count -eq 0) {
        throw '宿主机 DriverStore 下没有 nv* 驱动目录：确认 NVIDIA 驱动已正确安装（不是仅装了控制面板）。'
    }

    $mounted = $false
    try {
        Write-Step ('挂载 VHD：' + $DiskPath) -State '信息'
        $volumes = @(Mount-VHD -Path $DiskPath -Passthru -ErrorAction Stop | Get-Disk | Get-Partition | Get-Volume | Where-Object { $_.DriveLetter })
        $mounted = $true

        $guestRoot = ''
        foreach ($volume in $volumes) {
            $candidate = ([string]$volume.DriveLetter) + ':\'
            if (Test-Path -LiteralPath (Join-Path $candidate 'Windows\System32')) {
                $guestRoot = $candidate
                break
            }
        }
        if (-not $guestRoot) {
            throw ('VHD 里没有已安装的 Windows（找不到 Windows\System32）。请先在 VM 里装好系统并关机，然后执行：New-GameVm.ps1 -VMName ' + $VmName + ' -DriverCopyOnly')
        }
        Write-Step ('客户机系统盘：' + $guestRoot) -State '信息'

        $targetRepo = Join-Path $guestRoot 'Windows\System32\DriverStore\FileRepository'
        if (-not (Test-Path -LiteralPath $targetRepo)) {
            throw ('客户机 DriverStore 目录不存在：' + $targetRepo + '（系统可能未安装完成）')
        }

        $copiedDirs = 0
        foreach ($dir in $nvDirs) {
            $destination = Join-Path $targetRepo $dir.Name
            Copy-Item -LiteralPath $dir.FullName -Destination $destination -Recurse -Force -ErrorAction Stop
            $copiedDirs++
        }
        Write-Step ('复制 nv* 驱动目录 {0} 个' -f $copiedDirs) -State '完成'

        $dllNames = @('nvapi64.dll', 'nvml.dll', 'nvcuda.dll', 'nvEncodeAPI64.dll', 'nvngx.dll', 'nvofapi64.dll', 'nvoptix.bin')
        $hostSys32 = Join-Path $env:SystemRoot 'System32'
        $guestSys32 = Join-Path $guestRoot 'Windows\System32'
        $copiedDlls = 0
        foreach ($dll in $dllNames) {
            $source = Join-Path $hostSys32 $dll
            if (Test-Path -LiteralPath $source) {
                Copy-Item -LiteralPath $source -Destination (Join-Path $guestSys32 $dll) -Force -ErrorAction Stop
                $copiedDlls++
            }
        }
        Write-Step ('复制 System32 下驱动 DLL {0} 个' -f $copiedDlls) -State '完成'

        $smiSource = Join-Path (Join-Path $env:ProgramFiles 'NVIDIA Corporation\NVSMI') 'nvidia-smi.exe'
        if (Test-Path -LiteralPath $smiSource) {
            $guestNvsmi = Join-Path $guestRoot 'Program Files\NVIDIA Corporation\NVSMI'
            if (-not (Test-Path -LiteralPath $guestNvsmi)) {
                $null = New-Item -ItemType Directory -Path $guestNvsmi -Force -ErrorAction Stop
            }
            Copy-Item -LiteralPath $smiSource -Destination (Join-Path $guestNvsmi 'nvidia-smi.exe') -Force -ErrorAction Stop
            Write-Step '复制 nvidia-smi.exe 到客户机（便于验收）' -State '完成'
        } else {
            Write-Step '宿主机没有 nvidia-smi.exe，跳过（不影响 GPU-P）' -State '跳过'
        }

        return [PSCustomObject]@{ DriverDirs = $copiedDirs; Dlls = $copiedDlls }
    } catch {
        throw ('复制 NVIDIA 驱动失败：' + $_.Exception.Message + ' 常见原因：VM 未关机、VHD 被其他进程占用、宿主机驱动目录权限不足、客户机磁盘空间不足。若客户机尚未安装系统，请先装系统再执行 -DriverCopyOnly。')
    } finally {
        if ($mounted) {
            try {
                Dismount-VHD -Path $DiskPath -ErrorAction Stop
                Write-Step 'VHD 已卸载' -State '信息'
            } catch {
                Write-Warning ('VHD 卸载失败，请手动 Dismount-VHD -Path ' + $DiskPath + '：' + $_.Exception.Message)
            }
        }
    }
}

function Get-HostDriverVersion {
    $smiCandidates = @()
    $cmd = Get-Command 'nvidia-smi.exe' -ErrorAction SilentlyContinue
    if ($cmd) { $smiCandidates += $cmd.Source }
    if ($env:ProgramFiles) { $smiCandidates += (Join-Path $env:ProgramFiles 'NVIDIA Corporation\NVSMI\nvidia-smi.exe') }
    foreach ($candidate in $smiCandidates) {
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

# ============================================================
# 0. 前置检查
# ============================================================

Write-Host ''
Write-Host '创建 GPU 游戏虚拟机' -ForegroundColor White
Write-Host ('VM：{0}    模式：{1}    内存：{2} GB    vCPU：{3}    时间：{4}' -f $VMName, $AssignmentMode, $MemoryGB, $ProcessorCount, (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray

Assert-Admin

if ($VMName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$') {
    throw ('VMName 不合法：' + $VMName + '（只允许字母、数字、点、下划线、连字符，且以字母或数字开头）')
}
if ($MemoryGB -lt 4) { throw 'MemoryGB 至少 4。' }
if ($ProcessorCount -lt 2) { throw 'ProcessorCount 至少 2。' }

if (-not (Get-Command 'Get-VM' -ErrorAction SilentlyContinue)) {
    throw '找不到 Hyper-V 模块：请启用 Microsoft-Hyper-V-All（Server 用 Install-WindowsFeature Hyper-V）并重启。'
}

$osInfo = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
$isServer = ($osInfo.ProductType -ne 1)

$gpuName = ''
try {
    foreach ($vc in @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction Stop)) {
        if ($vc.Name -and $vc.Name -match 'NVIDIA') { $gpuName = ($vc.Name -replace '\s+', ' ').Trim(); break }
    }
} catch {
    $gpuName = ''
}
$isGeforce = $gpuName -match 'GeForce|GTX'
if ($isGeforce -and $AssignmentMode -eq 'Dda') {
    throw ('消费级显卡不支持 DDA：' + $gpuName + '。请改用 -AssignmentMode GpuP。')
}
if ($AssignmentMode -eq 'Dda' -and -not $isServer) {
    throw 'DDA（离散设备分配）只在 Windows Server 2016+ 上受支持；客户端 Windows 请用 GPU-P。'
}

if ([string]::IsNullOrWhiteSpace($VmRoot)) {
    $VmRoot = Join-Path $env:ProgramData 'CloudGame\Hyper-V'
}
if ([string]::IsNullOrWhiteSpace($VhdPath)) {
    $vmFolder = Join-Path $VmRoot $VMName
    $diskFolder = Join-Path $vmFolder 'Virtual Hard Disks'
    $VhdPath = Join-Path $diskFolder ($VMName + '.vhdx')
}

$vmExists = $null
$existingVm = Get-VM -Name $VMName -ErrorAction SilentlyContinue
if ($existingVm) { $vmExists = $existingVm }

Write-Step ('VM 根目录：' + $VmRoot) -State '信息'
Write-Step ('VHDX：' + $VhdPath) -State '信息'

# ============================================================
# 1. DriverCopyOnly 分支：只补驱动
# ============================================================

if ($DriverCopyOnly) {
    if (-not $vmExists) {
        throw ('虚拟机不存在：' + $VMName + '，无法只复制驱动。先创建 VM。')
    }
    if (-not (Test-Path -LiteralPath $VhdPath)) {
        $attachedDisks = @(Get-VMHardDiskDrive -VMName $VMName -ErrorAction SilentlyContinue)
        if ($attachedDisks.Count -gt 0) {
            $VhdPath = [string]$attachedDisks[0].Path
            Write-Step ('未指定 -VhdPath，自动使用 VM 挂载的第一块磁盘：' + $VhdPath) -State '信息'
        } else {
            throw ('VHDX 不存在：' + $VhdPath + '；请显式指定 -VhdPath。')
        }
    }
    if ([string]$vmExists.State -ne 'Off') {
        if (-not $Confirm) {
            throw ('虚拟机当前状态为 {0}。复制驱动需要关机：加 -Confirm 由脚本执行 Stop-VM -Force，或手动关机后重试。' -f $vmExists.State)
        }
        Write-Step ('停止虚拟机（-Confirm）：' + $VMName) -State '信息'
        Stop-VM -Name $VMName -Force -ErrorAction Stop
    }
    $copyResult = Copy-GpuDriversToVhd -DiskPath $VhdPath -VmName $VMName
    Write-Host ''
    Write-Step ('驱动复制完成：目录 {0} 个，DLL {1} 个' -f $copyResult.DriverDirs, $copyResult.Dlls) -State '完成'
    Write-Host '  下一步：Start-VM 后进客户机，设备管理器应出现 NVIDIA 显卡；版本必须与宿主机一致。' -ForegroundColor Gray
    Write-Host ('  宿主机驱动版本：' + (Get-HostDriverVersion)) -ForegroundColor Gray
    exit 0
}

# ============================================================
# 2. 已存在 VM 的处理（破坏性，需 -Confirm）
# ============================================================

if ($vmExists) {
    if (-not $Confirm) {
        throw ('虚拟机 {0} 已存在。重建属破坏性操作：先运行 Remove-GameVm.ps1 -VMName {0} -Confirm，或加 -Confirm 让本脚本停机并重建（保留 VHDX）。' -f $VMName)
    }
    Write-Step ('重建同名 VM（-Confirm）：先强制停止再删除，保留 VHDX' ) -State '信息'
    Stop-VM -Name $VMName -Force -ErrorAction SilentlyContinue
    Remove-VM -Name $VMName -Force -ErrorAction Stop
    Write-Step '旧 VM 已删除（VHDX 保留，用于复用已装好的系统）' -State '完成'
}

# ============================================================
# 3. 准备目录与 VHDX
# ============================================================

$vmConfigFolder = Join-Path $VmRoot $VMName
if (-not (Test-Path -LiteralPath $vmConfigFolder)) {
    $null = New-Item -ItemType Directory -Path $vmConfigFolder -Force -ErrorAction Stop
    Write-Step ('创建 VM 目录：' + $vmConfigFolder) -State '完成'
} else {
    Write-Step ('VM 目录已存在：' + $vmConfigFolder) -State '跳过'
}

$vhdExists = Test-Path -LiteralPath $VhdPath
if (-not $vhdExists) {
    $diskFolder = Split-Path -Parent $VhdPath
    if (-not (Test-Path -LiteralPath $diskFolder)) {
        $null = New-Item -ItemType Directory -Path $diskFolder -Force -ErrorAction Stop
    }
    $sizeBytes = [int64]$VhdSizeGB * 1GB
    $null = New-VHD -Path $VhdPath -SizeBytes $sizeBytes -Dynamic -ErrorAction Stop
    Write-Step ('创建动态 VHDX（{0} GB）：{1}' -f $VhdSizeGB, $VhdPath) -State '完成'
} else {
    Write-Step ('复用已存在 VHDX：' + $VhdPath) -State '跳过'
}

# ============================================================
# 4. 创建 VM
# ============================================================

$switch = Get-VMSwitch -Name $SwitchName -ErrorAction SilentlyContinue
if (-not $switch) {
    $available = @(Get-VMSwitch -ErrorAction SilentlyContinue | ForEach-Object { $_.Name }) -join '、'
    throw ('虚拟交换机不存在：' + $SwitchName + '；当前可用：' + $available + '。先用交换机管理器或 New-VMSwitch 创建外部交换机。')
}
Write-Step ('虚拟交换机：' + $SwitchName + '（' + $switch.SwitchType + '）') -State '信息'

$memoryBytes = [int64]$MemoryGB * 1GB
$vm = New-VM -Name $VMName -Generation 2 -MemoryStartupBytes $memoryBytes -VHDPath $VhdPath -SwitchName $SwitchName -Path $vmConfigFolder -ErrorAction Stop
Write-Step ('创建 Gen2 VM：' + $VMName) -State '完成'

Set-VMMemory -VMName $VMName -DynamicMemoryEnabled $false -StartupBytes $memoryBytes -MinimumBytes $memoryBytes -MaximumBytes $memoryBytes -ErrorAction Stop
Write-Step ('固定内存 {0} GB（动态内存已关闭）' -f $MemoryGB) -State '完成'

Set-VMProcessor -VMName $VMName -Count $ProcessorCount -ErrorAction Stop
Write-Step ('虚拟处理器 {0} 个' -f $ProcessorCount) -State '完成'

Set-VM -Name $VMName -AutomaticStopAction TurnOff -AutomaticStartAction Nothing -CheckpointType Disabled -ErrorAction Stop
Write-Step '自动停止动作=TurnOff，关闭检查点（GPU 分区不支持快照）' -State '完成'

$nic = Get-VMNetworkAdapter -VMName $VMName -ErrorAction SilentlyContinue | Select-Object -First 1
if ($nic) {
    try {
        Rename-VMNetworkAdapter -VMName $VMName -Name $nic.Name -NewName 'Stream' -ErrorAction Stop
        Write-Step '网卡已重命名为 Stream' -State '完成'
    } catch {
        Write-Step ('网卡重命名失败（可忽略）：' + $_.Exception.Message) -State '跳过'
    }
}

$videoSet = $false
try {
    $null = Set-VMVideo -VMName $VMName -HorizontalResolution 1920 -VerticalResolution 1080 -ResolutionType Single -ErrorAction Stop
    $videoSet = $true
} catch {
    try {
        $null = Set-VMVideo -VMName $VMName -HorizontalResolution 1920 -VerticalResolution 1080 -ErrorAction Stop
        $videoSet = $true
    } catch {
        $videoSet = $false
    }
}
if ($videoSet) {
    Write-Step '客户机默认分辨率 1920x1080（GPU-P 客户机可再调）' -State '完成'
} else {
    Write-Step '当前 Hyper-V 版本不支持 Set-VMVideo，进客户机后手动设置分辨率' -State '跳过'
}

# ============================================================
# 5. GPU 分配：GPU-P 或 DDA
# ============================================================

if ($AssignmentMode -eq 'GpuP') {
    $partitionable = @()
    try {
        $partitionable = @(Get-VMHostPartitionableGpu -ErrorAction Stop)
    } catch {
        throw ('无法获取可分区 GPU：' + $_.Exception.Message + '。确认 Hyper-V 已启用、驱动支持 GPU-P（RTX 20 系以上 + 552+ 驱动）。')
    }
    if ($partitionable.Count -eq 0) {
        throw 'Get-VMHostPartitionableGpu 为空：当前 GPU 不支持 GPU-P，或驱动/Hyper-V 版本过旧。'
    }
    if ($GpuIndex -lt 0 -or $GpuIndex -ge $partitionable.Count) {
        throw ('GpuIndex 越界：只有 {0} 张可分区 GPU（下标 0..{1}）。' -f $partitionable.Count, ($partitionable.Count - 1))
    }
    $gpu = $partitionable[$GpuIndex]
    $instancePath = ''
    if ($gpu.PSObject.Properties.Match('InstancePath').Count -gt 0) { $instancePath = [string]$gpu.InstancePath }
    if ([string]::IsNullOrWhiteSpace($instancePath)) { $instancePath = [string]$gpu.Name }
    if ([string]::IsNullOrWhiteSpace($instancePath)) {
        throw '无法解析 GPU 的 InstancePath，请用 Get-VMHostPartitionableGpu 手动确认。'
    }

    if ($instancePath -match 'PCI|VEN_') {
        $null = Add-VMGpuPartitionAdapter -VMName $VMName -InstancePath $instancePath -ErrorAction Stop
        Write-Step ('挂载 GPU 分区：' + $instancePath) -State '完成'
    } elseif ($GpuIndex -eq 0) {
        $null = Add-VMGpuPartitionAdapter -VMName $VMName -ErrorAction Stop
        Write-Step ('挂载 GPU 分区：使用宿主机默认可分区 GPU（Name=' + $instancePath + '）') -State '完成'
    } else {
        throw ('无法把 GpuIndex=' + $GpuIndex + ' 解析成 InstancePath（当前值：' + $instancePath + '）。请用 Get-VMHostPartitionableGpu | Format-List * 查看实际字段。')
    }

    # 注意：GuestControlledCacheTypes / LowMemoryMappedIoSpace / HighMemoryMappedIoSpace 是 Set-VM 的参数，
    # 不是 Set-VMGpuPartitionAdapter 的参数（后者只有分区 VRAM/编解码/计算权重）。
    Set-VM -Name $VMName -GuestControlledCacheTypes $true -LowMemoryMappedIoSpace $lowMmio -HighMemoryMappedIoSpace $highMmio -ErrorAction Stop
    Write-Step 'GPU 分区参数：GuestControlledCacheTypes=1，LowMMIO=1GB，HighMMIO=32GB' -State '完成'
} else {
    if ([string]::IsNullOrWhiteSpace($DdaLocationPath)) {
        $candidates = @()
        if (Get-Command 'Get-VMHostAssignableDevice' -ErrorAction SilentlyContinue) {
            try {
                $candidates = @(Get-VMHostAssignableDevice -ErrorAction Stop | ForEach-Object { $_.LocationPath })
            } catch {
                $candidates = @()
            }
        }
        throw ('DDA 需要 -DdaLocationPath（形如 PCIROOT(0)#PCI(0100)#PCI(0000)）。请先执行 Get-VMHostAssignableDevice 获取 LocationPath；' + '注意 Get-PnpDevice 的 InstanceId 不能直接用于 DDA。当前候选：' + ($candidates -join '；'))
    }
    if (-not $Confirm) {
        throw ('DDA 会把整张 GPU 从宿主机卸载并独占给 VM，宿主机将失去该卡显示能力，属破坏性操作。确认后加 -Confirm 重试。')
    }
    Write-Step ('DDA 卸载宿主机设备：' + $DdaLocationPath) -State '信息'
    try {
        Dismount-VMHostAssignableDevice -LocationPath $DdaLocationPath -Force -ErrorAction Stop
    } catch {
        throw ('卸载宿主机 GPU 失败：' + $_.Exception.Message + '（设备可能已被占用或已被 DDA 分配给其他 VM）')
    }
    $null = Add-VMAssignableDevice -VMName $VMName -LocationPath $DdaLocationPath -ErrorAction Stop
    Write-Step 'DDA 独占设备已分配给 VM；客户机需要自行安装匹配版本的 NVIDIA 驱动' -State '完成'
    $SkipDriverCopy = $true
    Write-Step 'DDA 模式跳过宿主机驱动复制（DDA 不支持 GPU-P 的驱动共享）' -State '跳过'
}

# ============================================================
# 6. 复制宿主机 NVIDIA 驱动（仅 GPU-P）
# ============================================================

if ($SkipDriverCopy) {
    Write-Step '跳过驱动复制（-SkipDriverCopy）' -State '跳过'
    Write-Host '    提示：客户机装好 Windows 后执行 New-GameVm.ps1 -VMName ' + $VMName + ' -DriverCopyOnly 再复制驱动。' -ForegroundColor Gray
} else {
    $copyResult = Copy-GpuDriversToVhd -DiskPath $VhdPath -VmName $VMName
    Write-Step ('驱动复制完成：目录 {0} 个，DLL {1} 个' -f $copyResult.DriverDirs, $copyResult.Dlls) -State '完成'
    $hostDriver = Get-HostDriverVersion
    if ($hostDriver) {
        Write-Step ('宿主机驱动版本：{0}（客户机必须同版本；升级宿主机驱动后要重新复制）' -f $hostDriver) -State '信息'
    }
}

# ============================================================
# 7. 收尾
# ============================================================

if ($StartAfterCreate) {
    Start-VM -Name $VMName -ErrorAction Stop
    Write-Step 'VM 已启动' -State '完成'
} else {
    Write-Step 'VM 保持关机（客户机装系统/复制驱动期间不要启动）' -State '信息'
}

Write-Host ''
Write-Host '创建完成' -ForegroundColor Green
Write-Host ('  VM        ：{0}' -f $VMName) -ForegroundColor Gray
Write-Host ('  模式      ：{0}' -f $AssignmentMode) -ForegroundColor Gray
Write-Host ('  内存/vCPU ：{0} GB / {1}' -f $MemoryGB, $ProcessorCount) -ForegroundColor Gray
Write-Host ('  VHDX      ：{0}' -f $VhdPath) -ForegroundColor Gray
Write-Host ''
Write-Host '客户机内还需要：' -ForegroundColor White
Write-Host '  1. 安装 Windows（Server 或 Win11 Pro/Ent）并打齐补丁；GPU-P 客户机不要单独装 NVIDIA 驱动包（用宿主机复制的 DLL）。' -ForegroundColor Gray
Write-Host '  2. 确认集成服务正常（网络、心跳、时间同步）；关闭自动更新重启、休眠、屏保。' -ForegroundColor Gray
Write-Host '  3. 在客户机内运行 configure-host.ps1 与 validate.ps1；设备管理器应出现 NVIDIA 适配器。' -ForegroundColor Gray
Write-Host '  4. GPU-P/DDA 都不支持检查点与热迁移；预热池只能靠「关机模板 + 复制 VHDX + 重跑 -DriverCopyOnly」。' -ForegroundColor Gray
