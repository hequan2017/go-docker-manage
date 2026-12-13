#Requires -RunAsAdministrator
<#
.SYNOPSIS
    删除 GPU 游戏虚拟机：先强制关机，再移除 GPU 分区/DDA 设备，最后删 VM；默认保留 VHDX。

.DESCRIPTION
    顺序固定，避免残留挂载状态：
      1. Stop-VM -Force（VM 未关机时）
      2. Remove-VMGpuPartitionAdapter（GPU-P）
      3. Remove-VMAssignableDevice（DDA，可选 -RemountDda 把设备还回宿主机）
      4. Remove-VM -Force
      5. 仅当 -DeleteVhd 时删除磁盘文件

    删除虚拟机属破坏性操作，必须显式 -Confirm。
    默认保留 VHDX：GPU-P 不支持检查点与热迁移，预热池靠「关机模板 + 复制 VHDX」维护，
    误删磁盘等于丢模板。

.PARAMETER VMName
    要删除的虚拟机名称。

.PARAMETER Confirm
    确认执行删除（必填，否则脚本报错退出）。

.PARAMETER DeleteVhd
    同时删除 VM 挂载的 VHDX 文件。共享模板盘不要加这个参数。

.PARAMETER RemountDda
    DDA 模式下把移除的设备重新挂回宿主机（Mount-VMHostAssignableDevice）。

.PARAMETER VmRoot
    仅用于提示哪些文件在受管目录内，不限制删除范围。默认 %ProgramData%\CloudGame\Hyper-V。

.EXAMPLE
    .\Remove-GameVm.ps1 -VMName CG-01 -Confirm

.EXAMPLE
    .\Remove-GameVm.ps1 -VMName CG-01 -Confirm -DeleteVhd
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$VMName,
    [switch]$Confirm,
    [switch]$DeleteVhd,
    [switch]$RemountDda,
    [string]$VmRoot = ''
)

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

Write-Host ''
Write-Host ('删除 GPU 游戏虚拟机：' + $VMName) -ForegroundColor White
Write-Host ('时间：' + (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')) -ForegroundColor Gray

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw '需要管理员权限：请以「管理员身份运行」PowerShell 后重试。'
}
if (-not (Get-Command 'Get-VM' -ErrorAction SilentlyContinue)) {
    throw '找不到 Hyper-V 模块：请先启用 Microsoft-Hyper-V-All 并重启。'
}

if ([string]::IsNullOrWhiteSpace($VmRoot)) {
    $VmRoot = Join-Path $env:ProgramData 'CloudGame\Hyper-V'
}

$vm = Get-VM -Name $VMName -ErrorAction SilentlyContinue
if (-not $vm) {
    Write-Step ('虚拟机不存在，无需处理：' + $VMName) -State '跳过'
    exit 0
}

if (-not $Confirm) {
    throw ('删除虚拟机 ' + $VMName + ' 属破坏性操作：确认后加 -Confirm 重试（默认保留 VHDX，加 -DeleteVhd 才会删磁盘）。')
}

Write-Step ('当前状态：' + [string]$vm.State) -State '信息'

$diskPaths = @()
foreach ($drive in @(Get-VMHardDiskDrive -VMName $VMName -ErrorAction SilentlyContinue)) {
    if ($drive.Path) { $diskPaths += [string]$drive.Path }
}
foreach ($path in $diskPaths) {
    Write-Step ('关联磁盘：' + $path) -State '信息'
}

# ---- 1. 强制关机 ----
if ([string]$vm.State -ne 'Off') {
    Write-Step '强制停止虚拟机' -State '信息'
    Stop-VM -Name $VMName -Force -ErrorAction Stop
    Write-Step '虚拟机已停止' -State '完成'
} else {
    Write-Step '虚拟机已关机' -State '跳过'
}

# ---- 2. GPU-P 分区 ----
$gpuAdapters = @()
try {
    $gpuAdapters = @(Get-VMGpuPartitionAdapter -VMName $VMName -ErrorAction Stop)
} catch {
    $gpuAdapters = @()
}
if ($gpuAdapters.Count -gt 0) {
    foreach ($adapter in $gpuAdapters) {
        $adapterId = [string]$adapter.AdapterId
        if ([string]::IsNullOrWhiteSpace($adapterId)) { $adapterId = [string]$adapter.Id }
        try {
            Remove-VMGpuPartitionAdapter -VMName $VMName -AdapterId $adapterId -ErrorAction Stop
            Write-Step ('已移除 GPU 分区：' + $adapterId) -State '完成'
        } catch {
            # 部分 Hyper-V 版本不支持 -AdapterId，退化为移除该 VM 的全部分区
            try {
                Remove-VMGpuPartitionAdapter -VMName $VMName -ErrorAction Stop
                Write-Step '已移除该 VM 的全部 GPU 分区（按 VM 移除）' -State '完成'
            } catch {
                Write-Step ('移除 GPU 分区失败，将随 VM 一起删除：' + $_.Exception.Message) -State '失败'
            }
        }
    }
    $left = @(Get-VMGpuPartitionAdapter -VMName $VMName -ErrorAction SilentlyContinue)
    if ($left.Count -gt 0) {
        Write-Step ('仍有 {0} 个 GPU 分区未移除，将随 VM 一起删除' -f $left.Count) -State '跳过'
    }
} else {
    Write-Step '没有 GPU-P 分区适配器' -State '跳过'
}

# ---- 3. DDA 设备 ----
$ddaDevices = @()
if (Get-Command 'Get-VMAssignableDevice' -ErrorAction SilentlyContinue) {
    try {
        $ddaDevices = @(Get-VMAssignableDevice -VMName $VMName -ErrorAction Stop)
    } catch {
        $ddaDevices = @()
    }
}
if ($ddaDevices.Count -gt 0) {
    foreach ($device in $ddaDevices) {
        $locationPath = [string]$device.LocationPath
        try {
            Remove-VMAssignableDevice -VMName $VMName -LocationPath $locationPath -ErrorAction Stop
            Write-Step ('已移除 DDA 设备：' + $locationPath) -State '完成'
            if ($RemountDda) {
                try {
                    Mount-VMHostAssignableDevice -LocationPath $locationPath -ErrorAction Stop
                    Write-Step ('已把设备挂回宿主机：' + $locationPath) -State '完成'
                } catch {
                    Write-Step ('挂回宿主机失败，需手动执行 Mount-VMHostAssignableDevice -LocationPath ' + $locationPath + '：' + $_.Exception.Message) -State '失败'
                }
            } else {
                Write-Step ('设备未挂回宿主机；若不再用于 DDA，手动执行 Mount-VMHostAssignableDevice -LocationPath ' + $locationPath) -State '跳过'
            }
        } catch {
            Write-Step ('移除 DDA 设备失败：' + $_.Exception.Message) -State '失败'
        }
    }
} else {
    Write-Step '没有 DDA 独占设备' -State '跳过'
}

# ---- 4. 删除 VM ----
Remove-VM -Name $VMName -Force -ErrorAction Stop
$stillThere = Get-VM -Name $VMName -ErrorAction SilentlyContinue
if ($stillThere) {
    Write-Step '删除后仍能查询到虚拟机，请检查 Hyper-V 管理服务' -State '失败'
    exit 1
}
Write-Step ('虚拟机已删除：' + $VMName) -State '完成'

# ---- 5. 可选的磁盘删除 ----
if ($DeleteVhd) {
    if ($diskPaths.Count -eq 0) {
        Write-Step '没有可删除的磁盘路径' -State '跳过'
    }
    foreach ($path in $diskPaths) {
        if (-not (Test-Path -LiteralPath $path)) {
            Write-Step ('磁盘不存在，跳过：' + $path) -State '跳过'
            continue
        }
        $resolved = (Resolve-Path -LiteralPath $path).Path
        $inManagedRoot = $resolved.StartsWith($VmRoot, [System.StringComparison]::OrdinalIgnoreCase)
        try {
            Remove-Item -LiteralPath $resolved -Force -ErrorAction Stop
            if ($inManagedRoot) {
                Write-Step ('已删除磁盘：' + $resolved) -State '完成'
            } else {
                Write-Step ('已删除磁盘（不在受管目录内）：' + $resolved) -State '完成'
            }
        } catch {
            Write-Step ('删除磁盘失败（可能被占用）：' + $resolved + '：' + $_.Exception.Message) -State '失败'
        }
    }
} else {
    foreach ($path in $diskPaths) {
        Write-Step ('保留磁盘：' + $path) -State '跳过'
    }
    Write-Host '  提示：模板盘请保留；确实要删再加 -DeleteVhd。' -ForegroundColor Gray
}

Write-Host ''
Write-Host '删除完成' -ForegroundColor Green
Write-Host ('  VM   ：{0}（已删除）' -f $VMName) -ForegroundColor Gray
if ($DeleteVhd) {
    Write-Host '  磁盘 ：按上面的清单处理' -ForegroundColor Gray
} else {
    Write-Host '  磁盘 ：已保留' -ForegroundColor Gray
}
Write-Host ''
Write-Host '提醒：' -ForegroundColor White
Write-Host '  - GPU-P/DDA VM 没有检查点与热迁移，重建请用同一份模板 VHDX。' -ForegroundColor Gray
Write-Host '  - 若这台 VM 还占用 NVIDIA 分区，nvidia-smi 的编码会话应随之归零；异常时重启 Hyper-V 主机。' -ForegroundColor Gray
exit 0
