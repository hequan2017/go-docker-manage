#Requires -RunAsAdministrator
<#
.SYNOPSIS
    创建云游戏「黄金镜像」模板虚拟机：Gen2、固定内存、可选 GPU-P、挂 Windows ISO 虚拟光驱、建空白系统 VHDX。

.DESCRIPTION
    用途：造一台只用来「装系统 + 装驱动 + 装 agent」的模板 VM。
    系统装好后由 guest/prepare-golden.ps1 自检并 sysprep，再由 Export-GoldenImage.ps1
    导出为只读 L0（<ImagesRoot>\<ImageID>\system.vhdx）。

    本脚本只建硬件，不自动装系统：
      1) 创建 Gen2 VM + 固定内存 + 关闭动态内存与检查点
      2) 建空白系统 VHDX（默认 80GB 动态）
      3) 把 Windows ISO 挂到虚拟光驱，并设为第一启动项
      4) 可选挂 GPU-P 分区（GuestControlledCacheTypes + LowMMIO 1GB + HighMMIO 32GB）
      5) 启用 vTPM（Windows 11 安装程序要求 TPM 2.0），Secure Boot 用 MicrosoftWindows 模板
      6) 打印后续步骤（装系统 -> 复制驱动 -> 自检 -> sysprep -> 导出）

    破坏性操作必须显式 -Confirm：
      * 同名 VM 会被强制关机并删除（VHDX 默认保留）；
      * 已存在的系统盘只有加 -RecreateVhd -Confirm 才会删除重建，否则原样复用。

    与 New-GameVm.ps1 的分工：
      New-GameVm.ps1   造「会话用」VM：挂 GPU-P 分区，并把宿主机 NVIDIA 驱动复制进客户机。
      New-GoldenVm.ps1 造「母盘用」VM：先挂 ISO 装系统；装完后仍用
                       New-GameVm.ps1 -VMName <名称> -DriverCopyOnly 复制驱动。
      两者硬件规格一致（Gen2 / 固定内存 / 关检查点 / 同样的 GPU-P 参数），VM 可以互换复用。

.PARAMETER VMName
    虚拟机名称，仅允许字母、数字、点、下划线和连字符，且以字母或数字开头。

.PARAMETER ISO
    Windows 安装 ISO 的路径（.iso）。脚本只把它挂到虚拟光驱，不会自动安装。

.PARAMETER VhdPath
    系统盘 VHDX 路径。默认 <VmRoot>\<VMName>\Virtual Hard Disks\<VMName>-system.vhdx。

.PARAMETER VhdSizeGB
    VHDX 不存在时按此大小新建动态磁盘，默认 80（Windows 11 建议 80 起）。

.PARAMETER MemoryGB
    固定内存（GB），默认 16，最少 8；GPU-P 要求关闭动态内存。

.PARAMETER CPUs
    虚拟处理器数量，默认 8；与 New-GameVm.ps1 的 -ProcessorCount 等价（接受该别名）。

.PARAMETER SwitchName
    虚拟交换机名称，默认 'Default Switch'（必须已存在）。

.PARAMETER GpuIndex
    GPU-P 时选择第几张可分区 GPU（Get-VMHostPartitionableGpu 的下标），默认 0。

.PARAMETER SkipGpuPartition
    不挂 GPU-P 分区（纯 CPU 镜像，或宿主机没有可分区 GPU 时使用）。

.PARAMETER VmRoot
    VM 配置与磁盘根目录，默认 %ProgramData%\CloudGame\Hyper-V。

.PARAMETER RecreateVhd
    删除已存在的系统盘后重建；属破坏性操作，必须同时加 -Confirm。

.PARAMETER StartAfterCreate
    创建完成后立即启动（接着在 Hyper-V 控制台里装系统）。

.PARAMETER Confirm
    确认执行破坏性操作（重建同名 VM、删除已存在的系统盘）。

.EXAMPLE
    .\New-GoldenVm.ps1 -VMName CG-GOLDEN-01 -ISO 'D:\ISO\Win11_23H2.iso' -MemoryGB 16 -CPUs 8

.EXAMPLE
    .\New-GoldenVm.ps1 -VMName CG-GOLDEN-01 -ISO 'D:\ISO\Win11_23H2.iso' -VhdPath 'D:\VHD\golden.vhdx' -SkipGpuPartition -StartAfterCreate

.EXAMPLE
    # 重建同名 VM 与系统盘（客户机里已装的内容会丢，确认后再执行）
    .\New-GoldenVm.ps1 -VMName CG-GOLDEN-01 -ISO 'D:\ISO\Win11_23H2.iso' -RecreateVhd -Confirm
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$VMName,
    [Parameter(Mandatory = $true)][string]$ISO,
    [string]$VhdPath = '',
    [int]$VhdSizeGB = 80,
    [int]$MemoryGB = 16,
    [Alias('ProcessorCount')][int]$CPUs = 8,
    [string]$SwitchName = 'Default Switch',
    [int]$GpuIndex = 0,
    [switch]$SkipGpuPartition,
    [string]$VmRoot = '',
    [switch]$RecreateVhd,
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

# ============================================================
# 0. 前置检查
# ============================================================

Write-Host ''
Write-Host '创建黄金镜像模板虚拟机' -ForegroundColor White
Write-Host ('VM：{0}    内存：{1} GB    vCPU：{2}    时间：{3}' -f $VMName, $MemoryGB, $CPUs, (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray

Assert-Admin

if ($VMName -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$') {
    throw ('VMName 不合法：' + $VMName + '（只允许字母、数字、点、下划线、连字符，且以字母或数字开头）')
}
if ($MemoryGB -lt 8) { throw 'MemoryGB 至少 8（Windows 安装程序 + 游戏建议 16）。' }
if ($CPUs -lt 2) { throw 'CPUs 至少 2。' }
if ($VhdSizeGB -lt 40) { throw 'VhdSizeGB 至少 40（Windows 11 建议 80）。' }
if ($GpuIndex -lt 0) { throw 'GpuIndex 不能为负数；不挂 GPU-P 请用 -SkipGpuPartition。' }

if (-not (Get-Command 'Get-VM' -ErrorAction SilentlyContinue)) {
    throw '找不到 Hyper-V 模块：请启用 Microsoft-Hyper-V-All（Server 用 Install-WindowsFeature Hyper-V）并重启。'
}

if (-not (Test-Path -LiteralPath $ISO)) {
    throw ('ISO 不存在：' + $ISO)
}
$isoPath = (Resolve-Path -LiteralPath $ISO -ErrorAction Stop).Path
if ([System.IO.Path]::GetExtension($isoPath).ToLowerInvariant() -ne '.iso') {
    throw ('-ISO 只接受 .iso 文件：' + $isoPath)
}

if ([string]::IsNullOrWhiteSpace($VmRoot)) {
    $VmRoot = Join-Path $env:ProgramData 'CloudGame\Hyper-V'
}
if ([string]::IsNullOrWhiteSpace($VhdPath)) {
    $diskFolder = Join-Path (Join-Path $VmRoot $VMName) 'Virtual Hard Disks'
    $VhdPath = Join-Path $diskFolder ($VMName + '-system.vhdx')
} elseif (-not [System.IO.Path]::IsPathRooted($VhdPath)) {
    $VhdPath = Join-Path (Get-Location).Path $VhdPath
}

$switch = Get-VMSwitch -Name $SwitchName -ErrorAction SilentlyContinue
if (-not $switch) {
    $available = @(Get-VMSwitch -ErrorAction SilentlyContinue | ForEach-Object { $_.Name }) -join '、'
    throw ('虚拟交换机不存在：' + $SwitchName + '；当前可用：' + $available + '。先用交换机管理器或 New-VMSwitch 创建外部交换机。')
}

Write-Step ('ISO：' + $isoPath) -State '信息'
Write-Step ('系统盘：' + $VhdPath) -State '信息'
Write-Step ('虚拟交换机：' + $SwitchName + '（' + $switch.SwitchType + '）') -State '信息'

# ============================================================
# 1. 同名 VM 与系统盘（破坏性操作需 -Confirm）
# ============================================================

$existingVm = Get-VM -Name $VMName -ErrorAction SilentlyContinue
if ($existingVm) {
    if (-not $Confirm) {
        throw ('虚拟机 {0} 已存在。重建属破坏性操作：先运行 Remove-GameVm.ps1 -VMName {0} -Confirm，或加 -Confirm 让本脚本强制关机并重建（保留 VHDX）。' -f $VMName)
    }
    Write-Step ('重建同名 VM（-Confirm）：先强制停止再删除，保留 VHDX') -State '信息'
    Stop-VM -Name $VMName -Force -ErrorAction SilentlyContinue
    Remove-VM -Name $VMName -Force -ErrorAction Stop
    Write-Step '旧 VM 已删除（VHDX 保留，用于复用已装好的系统）' -State '完成'
}

$vhdFolder = Split-Path -Parent $VhdPath
if (-not (Test-Path -LiteralPath $vhdFolder)) {
    $null = New-Item -ItemType Directory -Path $vhdFolder -Force -ErrorAction Stop
    Write-Step ('创建磁盘目录：' + $vhdFolder) -State '完成'
}

$vhdExists = Test-Path -LiteralPath $VhdPath
if ($vhdExists -and -not $RecreateVhd) {
    $existingDisk = Get-Item -LiteralPath $VhdPath -Force
    if ($existingDisk.IsReadOnly) {
        throw ('系统盘是只读的：' + $VhdPath + '。这看起来是导出的黄金镜像（L0），不要拿它当模板 VM 的工作盘：换一个 -VhdPath，或确认要重建时加 -RecreateVhd -Confirm。')
    }
}
if ($vhdExists -and $RecreateVhd) {
    if (-not $Confirm) {
        throw ('-RecreateVhd 会删除已存在的系统盘（客户机里已装的内容全部丢失）：' + $VhdPath + '。确认后加 -Confirm 重试。')
    }
    $oldDisk = Get-Item -LiteralPath $VhdPath -Force
    if ($oldDisk.IsReadOnly) {
        $oldDisk.IsReadOnly = $false
        Write-Step '已取消旧系统盘的只读属性' -State '信息'
    }
    try {
        Remove-Item -LiteralPath $VhdPath -Force -ErrorAction Stop
        $vhdExists = $false
        Write-Step ('已删除旧系统盘（-Confirm）：' + $VhdPath) -State '完成'
    } catch {
        throw ('删除旧系统盘失败（可能被挂载或占用）：' + $_.Exception.Message + '。先 Dismount-VHD，并确认 VM 已删除。')
    }
}

if (-not $vhdExists) {
    $sizeBytes = [int64]$VhdSizeGB * 1GB
    $null = New-VHD -Path $VhdPath -SizeBytes $sizeBytes -Dynamic -ErrorAction Stop
    Write-Step ('创建空白动态 VHDX（{0} GB）：{1}' -f $VhdSizeGB, $VhdPath) -State '完成'
} else {
    Write-Step ('复用已存在 VHDX（要重建请加 -RecreateVhd -Confirm）：' + $VhdPath) -State '跳过'
}

# ============================================================
# 2. 创建 Gen2 VM（固定内存、关检查点）
# ============================================================

$vmConfigFolder = Join-Path $VmRoot $VMName
if (-not (Test-Path -LiteralPath $vmConfigFolder)) {
    $null = New-Item -ItemType Directory -Path $vmConfigFolder -Force -ErrorAction Stop
}

$memoryBytes = [int64]$MemoryGB * 1GB
$null = New-VM -Name $VMName -Generation 2 -MemoryStartupBytes $memoryBytes -VHDPath $VhdPath -SwitchName $SwitchName -Path $vmConfigFolder -ErrorAction Stop
Write-Step ('创建 Gen2 VM：' + $VMName) -State '完成'

Set-VMMemory -VMName $VMName -DynamicMemoryEnabled $false -StartupBytes $memoryBytes -MinimumBytes $memoryBytes -MaximumBytes $memoryBytes -ErrorAction Stop
Write-Step ('固定内存 {0} GB（动态内存已关闭）' -f $MemoryGB) -State '完成'

Set-VMProcessor -VMName $VMName -Count $CPUs -ErrorAction Stop
Write-Step ('虚拟处理器 {0} 个' -f $CPUs) -State '完成'

Set-VM -Name $VMName -AutomaticStopAction TurnOff -AutomaticStartAction Nothing -CheckpointType Disabled -ErrorAction Stop
Write-Step '自动停止动作=TurnOff，关闭检查点（GPU-P 不支持快照）' -State '完成'

# ============================================================
# 3. 虚拟光驱 + 启动顺序 + Secure Boot / vTPM
# ============================================================

foreach ($dvd in @(Get-VMDvdDrive -VMName $VMName -ErrorAction SilentlyContinue)) {
    $null = Remove-VMDvdDrive -VMName $VMName -ControllerNumber $dvd.ControllerNumber -ControllerLocation $dvd.ControllerLocation -ErrorAction SilentlyContinue
}
$dvdDrive = Add-VMDvdDrive -VMName $VMName -Path $isoPath -Passthru -ErrorAction Stop
Write-Step ('已挂载 ISO 到虚拟光驱（控制器 {0}:{1}）' -f $dvdDrive.ControllerNumber, $dvdDrive.ControllerLocation) -State '完成'

$null = Set-VMFirmware -VMName $VMName -FirstBootDevice $dvdDrive -EnableSecureBoot On -SecureBootTemplate 'MicrosoftWindows' -ErrorAction Stop
Write-Step '第一启动项=虚拟光驱；Secure Boot 开启（MicrosoftWindows 模板）' -State '完成'

try {
    $null = Set-VMKeyProtector -VMName $VMName -NewLocalKeyProtector -ErrorAction Stop
    $null = Enable-VMTPM -VMName $VMName -ErrorAction Stop
    Write-Step '已启用 vTPM（Windows 11 安装程序要求 TPM 2.0）' -State '完成'
} catch {
    Write-Step ('启用 vTPM 失败（Win10/Server 不受影响，Win11 无法安装）：' + $_.Exception.Message) -State '跳过'
}

# ============================================================
# 4. GPU-P 分区（可选）
# ============================================================

if ($SkipGpuPartition) {
    Write-Step '跳过 GPU-P 分区（-SkipGpuPartition）：这张镜像只能跑纯 CPU 场景' -State '跳过'
} else {
    $partitionable = @()
    try {
        $partitionable = @(Get-VMHostPartitionableGpu -ErrorAction Stop)
    } catch {
        throw ('无法获取可分区 GPU：' + $_.Exception.Message + '。确认 Hyper-V 已启用、驱动支持 GPU-P（RTX 20 系以上 + 552+ 驱动）；纯 CPU 镜像可加 -SkipGpuPartition。')
    }
    if ($partitionable.Count -eq 0) {
        throw 'Get-VMHostPartitionableGpu 为空：当前 GPU 不支持 GPU-P，或驱动/Hyper-V 版本过旧；纯 CPU 镜像可加 -SkipGpuPartition。'
    }
    if ($GpuIndex -ge $partitionable.Count) {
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
    $null = Set-VM -Name $VMName -GuestControlledCacheTypes $true -LowMemoryMappedIoSpace $lowMmio -HighMemoryMappedIoSpace $highMmio -ErrorAction Stop
    Write-Step 'GPU 分区参数：GuestControlledCacheTypes=1，LowMMIO=1GB，HighMMIO=32GB' -State '完成'
}

# ============================================================
# 5. 网卡与默认分辨率
# ============================================================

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
    Write-Step '客户机默认分辨率 1920x1080（装完系统后按档位在客户机内再调）' -State '完成'
} else {
    Write-Step '当前 Hyper-V 版本不支持 Set-VMVideo，进客户机后手动设置分辨率' -State '跳过'
}

# ============================================================
# 6. 收尾与后续步骤
# ============================================================

if ($StartAfterCreate) {
    Start-VM -Name $VMName -ErrorAction Stop
    Write-Step 'VM 已启动：在 Hyper-V 控制台里从 ISO 安装 Windows' -State '完成'
} else {
    Write-Step 'VM 保持关机（ISO 与空的系统盘已就绪，启动后自动进安装程序）' -State '信息'
}

Write-Host ''
Write-Host '模板 VM 创建完成' -ForegroundColor Green
Write-Host ('  VM        ：{0}' -f $VMName) -ForegroundColor Gray
Write-Host ('  系统盘    ：{0}' -f $VhdPath) -ForegroundColor Gray
Write-Host ('  ISO       ：{0}' -f $isoPath) -ForegroundColor Gray
Write-Host ('  内存/vCPU ：{0} GB / {1}' -f $MemoryGB, $CPUs) -ForegroundColor Gray
if ($SkipGpuPartition) {
    Write-Host '  GPU-P     ：未挂载（-SkipGpuPartition）' -ForegroundColor Gray
} else {
    Write-Host '  GPU-P     ：已挂载分区适配器' -ForegroundColor Gray
}
Write-Host ''
Write-Host '后续步骤（本脚本不会自动装系统）：' -ForegroundColor White
Write-Host '  1. 启动并在控制台里安装 Windows（Server 2022 或 Win11 Pro/Ent），装完打齐补丁。' -ForegroundColor Gray
Write-Host ('     Start-VM -Name ' + $VMName) -ForegroundColor Gray
Write-Host '  2. 关机，然后从宿主机复制 NVIDIA 驱动（GPU-P 客户机不要自己装官方驱动包）：' -ForegroundColor Gray
Write-Host ('     .\New-GameVm.ps1 -VMName ' + $VMName + ' -DriverCopyOnly') -ForegroundColor Gray
Write-Host '  3. 装运行库 / 游戏平台 / cg-agent，客户机内先自检：' -ForegroundColor Gray
Write-Host '     .\prepare-golden.ps1 -CheckOnly' -ForegroundColor Gray
Write-Host '  4. 自检全绿后 sysprep（会关机，属破坏性操作）：' -ForegroundColor Gray
Write-Host '     .\prepare-golden.ps1 -Sysprep -Confirm' -ForegroundColor Gray
Write-Host '  5. 关机后回到宿主机导出只读 L0（可选同时建 L1）：' -ForegroundColor Gray
Write-Host ('     .\Export-GoldenImage.ps1 -VMName ' + $VMName + ' -ImageID win11-base -CreateGameLayer default') -ForegroundColor Gray
Write-Host '  6. 在 node-agent 的 etc/node-agent.yaml 里把 ImageID/GameID 指到刚导出的镜像，' -ForegroundColor Gray
Write-Host '     设 AutoCreateGameDisk: false，重启 node-agent 后 POST /api/pool/replenish 补池。' -ForegroundColor Gray
Write-Host ''
Write-Host '提醒：' -ForegroundColor White
Write-Host '  - GPU-P 不支持检查点/快照，模板 VM 也别用 checkpoint 做备份。' -ForegroundColor Gray
Write-Host '  - 模板 VM 只用来装系统；对外跑会话请用预热池里的会话 VM。' -ForegroundColor Gray
Write-Host '  - 系统装完后再 -DriverCopyOnly，宿主机升级驱动后必须重做一次。' -ForegroundColor Gray
