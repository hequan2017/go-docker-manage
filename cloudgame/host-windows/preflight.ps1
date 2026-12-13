<#
.SYNOPSIS
    云游戏 Windows 宿主机只读预检：不修改任何系统设置。

.DESCRIPTION
    面向「Windows 宿主机 + NVENC 单实例串流 / Hyper-V GPU-P / Server DDA」的底座验收第一步。
    检查项：管理员权限、Windows 版本与 Build、CPU 虚拟化、内存、磁盘剩余、GPU 型号、
    NVIDIA 驱动版本、显示器与显示模式、PCIe 链路、Hyper-V 与可分区 GPU、电源计划、
    休眠/快速启动、NVENC 可用性与并发会话、网卡链路与调优、巨帧、QoS、长路径、
    Game Bar/Game DVR、Windows 更新重启策略。

    只读：仅调用 WMI/CIM、注册表读取、powercfg 查询、nvidia-smi、Get-NetAdapter、
    ffmpeg -encoders。不写注册表、不改电源计划、不装功能、不重启。

    退出码：
      0  没有 FAIL（允许存在 WARN）
      1  存在 FAIL
      2  脚本自身异常（例如连 WMI 都不可用）

.PARAMETER Profile
    交付档位，决定期望分辨率/刷新率与带宽门槛：
      1080p60  1920x1080@60，目标码率 15Mbps，网卡 ≥ 1Gbps
      2k60     2560x1440@60，目标码率 20-25Mbps，网卡 ≥ 1Gbps
      4k144    3840x2160@144，目标码率 60-100Mbps，网卡 ≥ 2.5Gbps（推荐 10Gbps），
               要求 PCIe 4.0 x16 级别链路

.PARAMETER RootPath
    宿主机工作目录（游戏安装盘 / 构建产物盘），用于检查该盘剩余空间。默认系统盘根目录。

.PARAMETER MinFreeDiskGB
    RootPath 所在卷要求的最小剩余空间，默认 100 GB。

.PARAMETER MinMemoryGB
    物理内存下限，默认 32 GB（单实例 32GB 起步，多开按每路 8-12GB 追加）。

.PARAMETER ExpectedResolution
    手动指定期望分辨率（覆盖 Profile 的默认值），形如 1920x1080。

.PARAMETER ExpectedRefreshRate
    手动指定期望刷新率（覆盖 Profile 的默认值）。

.PARAMETER MinDriverMajor
    NVIDIA 驱动营销版本号下限（整数部分），默认 552。

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\preflight.ps1

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\preflight.ps1 -Profile 4k144 -RootPath 'D:\Games'

.NOTES
    只读脚本，不要求管理员权限；未提权时 Hyper-V 相关查询会标记为 SKIP。
#>
[CmdletBinding()]
param(
    [ValidateSet('1080p60', '2k60', '4k144')]
    [string]$Profile = '1080p60',
    [string]$RootPath = ($env:SystemDrive + '\'),
    [int]$MinFreeDiskGB = 100,
    [int]$MinMemoryGB = 32,
    [string]$ExpectedResolution = '',
    [int]$ExpectedRefreshRate = 0,
    [int]$MinDriverMajor = 552
)

$ErrorActionPreference = 'Continue'
$script:Results = New-Object System.Collections.ArrayList

# 档位默认值：分辨率、刷新率、网卡门槛（Gbps）、是否需要 PCIe 4.0 x16
$profileTable = @{
    '1080p60' = @{ Width = 1920; Height = 1080; Hz = 60; LinkGbps = 1.0; NeedPcie4 = $false; Bitrate = '15 Mbps' }
    '2k60'    = @{ Width = 2560; Height = 1440; Hz = 60; LinkGbps = 1.0; NeedPcie4 = $false; Bitrate = '20-25 Mbps' }
    '4k144'   = @{ Width = 3840; Height = 2160; Hz = 144; LinkGbps = 2.5; NeedPcie4 = $true; Bitrate = '60-100 Mbps' }
}
$target = $profileTable[$Profile]

$expW = $target.Width
$expH = $target.Height
$expHz = $target.Hz
if ($ExpectedResolution -match '^(\d+)\s*[xX\*]\s*(\d+)$') {
    $expW = [int]$Matches[1]
    $expH = [int]$Matches[2]
}
if ($ExpectedRefreshRate -gt 0) { $expHz = $ExpectedRefreshRate }

# ============================================================
# 通用辅助函数（中文表格按显示宽度对齐，中文按 2 列）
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
    $wDetail = 60
    $wFix = 52
    $header = (Format-Cell '检查项' $wItem) + ' ' + (Format-Cell '状态' $wStatus) + ' ' + (Format-Cell '详情' $wDetail) + ' ' + (Format-Cell '修复建议' $wFix)
    Write-Host $header -ForegroundColor Cyan
    Write-Host ('-' * (Get-TextWidth $header)) -ForegroundColor DarkGray
    foreach ($row in $script:Results) {
        $color = 'Gray'
        if ($row.Status -eq 'PASS') { $color = 'Green' }
        if ($row.Status -eq 'WARN') { $color = 'Yellow' }
        if ($row.Status -eq 'FAIL') { $color = 'Red' }
        if ($row.Status -eq 'SKIP') { $color = 'DarkGray' }
        $line = (Format-Cell $row.Item $wItem) + ' ' + (Format-Cell $row.Status $wStatus) + ' ' + (Format-Cell $row.Detail $wDetail) + ' ' + (Format-Cell $row.Fix $wFix)
        Write-Host $line -ForegroundColor $color
    }
}

function ConvertTo-NvidiaMarketingVersion {
    # WMI 驱动版本形如 31.0.15.5222（四段），营销版本取后两段拼接后的后 5 位，再拆成 552.22
    param([string]$DriverVersion)
    if ([string]::IsNullOrWhiteSpace($DriverVersion)) { return '' }
    $parts = $DriverVersion.Trim().Split('.')
    if ($parts.Length -lt 4) { return '' }
    $joined = $parts[2] + $parts[3]
    if ($joined.Length -lt 5) { return '' }
    $tail = $joined.Substring($joined.Length - 5)
    return ($tail.Substring(0, 3) + '.' + $tail.Substring(3, 2))
}

function Get-NvidiaSmiPath {
    $candidates = New-Object System.Collections.ArrayList
    $cmd = Get-Command 'nvidia-smi.exe' -ErrorAction SilentlyContinue
    if ($cmd) { $null = $candidates.Add($cmd.Source) }
    if ($env:ProgramFiles) {
        $null = $candidates.Add((Join-Path $env:ProgramFiles 'NVIDIA Corporation\NVSMI\nvidia-smi.exe'))
    }
    if ($env:ProgramW6432) {
        $null = $candidates.Add((Join-Path $env:ProgramW6432 'NVIDIA Corporation\NVSMI\nvidia-smi.exe'))
    }
    foreach ($path in $candidates) {
        if ($path -and (Test-Path -LiteralPath $path)) { return $path }
    }
    return $null
}

function Get-RegValueSafe {
    param([string]$Path, [string]$Name)
    try {
        if (-not (Test-Path -LiteralPath $Path)) { return $null }
        return (Get-ItemProperty -LiteralPath $Path -Name $Name -ErrorAction Stop).$Name
    } catch {
        return $null
    }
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
# 0. 基本信息
# ============================================================

$isAdmin = Test-IsAdmin

Write-Host ''
Write-Host '云游戏 Windows 宿主机预检（只读）' -ForegroundColor White
Write-Host ('主机：{0}    时间：{1}    档位：{2}（{3}x{4}@{5}Hz，目标码率 {6}）' -f $env:COMPUTERNAME, (Get-Date).ToString('yyyy-MM-dd HH:mm:ss'), $Profile, $expW, $expH, $expHz, $target.Bitrate) -ForegroundColor Gray
Write-Host ('磁盘检查目录：{0}' -f $RootPath) -ForegroundColor Gray

$osInfo = $null
$sysInfo = $null
$cpuInfo = $null
$videoControllers = @()
try {
    $osInfo = Get-CimInstance -ClassName Win32_OperatingSystem -ErrorAction Stop
    $sysInfo = Get-CimInstance -ClassName Win32_ComputerSystem -ErrorAction Stop
    $cpuInfo = @(Get-CimInstance -ClassName Win32_Processor -ErrorAction Stop)
    $videoControllers = @(Get-CimInstance -ClassName Win32_VideoController -ErrorAction Stop)
} catch {
    Write-Host ''
    Write-Host ('无法读取基础 WMI 信息：{0}' -f $_.Exception.Message) -ForegroundColor Red
    Write-Host '请确认 WMI 服务（Winmgmt）正常，然后重跑本脚本。' -ForegroundColor Red
    exit 2
}

$isServer = ($osInfo.ProductType -ne 1)
$caption = ($osInfo.Caption -replace 'Microsoft\s+', '').Trim()
$build = [int]$osInfo.BuildNumber

# ============================================================
# 1. 管理员权限
# ============================================================

if ($isAdmin) {
    Add-Result -Item '管理员权限' -Status 'PASS' -Detail '当前进程已提升'
} else {
    Add-Result -Item '管理员权限' -Status 'WARN' -Detail '未提升；Hyper-V/网卡高级属性等查询会跳过' -Fix '右键 PowerShell「以管理员身份运行」后重跑'
}

# ============================================================
# 2. Windows 版本 / Build 与版本类型
# ============================================================

$osDetail = ('{0}（Build {1}）' -f $caption, $build)
if ($isServer) {
    if ($build -ge 20348) {
        Add-Result -Item 'Windows 版本/Build' -Status 'PASS' -Detail $osDetail
    } else {
        Add-Result -Item 'Windows 版本/Build' -Status 'FAIL' -Detail $osDetail -Fix '需要 Windows Server 2022（Build 20348）及以上；旧 Server 的 Hyper-V 不支持 GPU-P/DDA 当前用法'
    }
} elseif ($build -ge 22631) {
    Add-Result -Item 'Windows 版本/Build' -Status 'PASS' -Detail $osDetail
} elseif ($build -ge 22621) {
    Add-Result -Item 'Windows 版本/Build' -Status 'WARN' -Detail ($osDetail + '，22H2') -Fix '升级到 Windows 11 23H2（Build 22631）及以上，GPU-P 与新 NVENC 驱动支持更完整'
} elseif ($build -ge 22000) {
    Add-Result -Item 'Windows 版本/Build' -Status 'WARN' -Detail ($osDetail + '，21H2') -Fix '升级到 Windows 11 23H2 及以上'
} elseif ($build -ge 19041) {
    Add-Result -Item 'Windows 版本/Build' -Status 'WARN' -Detail ($osDetail + '，Windows 10') -Fix 'Win10 可跑单实例；GPU-P/多开建议 Win11 23H2+ 或 Server 2022'
} else {
    Add-Result -Item 'Windows 版本/Build' -Status 'FAIL' -Detail $osDetail -Fix '系统过旧，请升级到 Windows 11 23H2+ 或 Windows Server 2022'
}

if ($caption -match '家庭|Home') {
    Add-Result -Item '系统版本类型' -Status 'WARN' -Detail ($caption + '（家庭版）') -Fix '家庭版无 Hyper-V，无法 GPU-P/DDA；且商业多用户托管不授权，正式运营用 Pro/Enterprise/Server'
} elseif ($caption -match 'Pro|Enterprise|Education|Server|企业|专业|教育') {
    Add-Result -Item '系统版本类型' -Status 'PASS' -Detail $caption
} else {
    Add-Result -Item '系统版本类型' -Status 'WARN' -Detail ($caption + '（无法识别版本类型）') -Fix '确认是 Pro/Enterprise 或 Server 版本'
}

# ============================================================
# 3. CPU 与虚拟化
# ============================================================

$hypervisorPresent = [bool]$sysInfo.HypervisorPresent
if ($cpuInfo.Count -gt 0) {
    $cpu = $cpuInfo[0]
    $cpuName = ($cpu.Name -replace '\s+', ' ').Trim()
    $cpuDetail = ('{0}，{1} 核 {2} 线程' -f $cpuName, $cpu.NumberOfCores, $cpu.NumberOfLogicalProcessors)
    if ($hypervisorPresent) {
        Add-Result -Item 'CPU 虚拟化' -Status 'PASS' -Detail ($cpuDetail + '；Hypervisor 已运行（VT-x/AMD-V 生效）')
    } elseif ($cpu.VirtualizationFirmwareEnabled -eq $true) {
        if ($cpu.SecondLevelAddressTranslationExtensions -eq $false) {
            Add-Result -Item 'CPU 虚拟化' -Status 'WARN' -Detail ($cpuDetail + '；虚拟化已开但无 SLAT/EPT') -Fix 'BIOS 打开 VT-d/AMD-Vi 与 SLAT；老 CPU 不支持时 GPU-P 性能明显下降'
        } else {
            Add-Result -Item 'CPU 虚拟化' -Status 'PASS' -Detail ($cpuDetail + '；VT-x/AMD-V 已开启')
        }
    } elseif ($cpu.VirtualizationFirmwareEnabled -eq $false) {
        Add-Result -Item 'CPU 虚拟化' -Status 'FAIL' -Detail ($cpuDetail + '；固件层虚拟化关闭') -Fix '进 BIOS/UEFI 打开 Intel VT-x 或 AMD-V（SVM），保存重启；再确认「任务管理器 > 性能 > CPU > 虚拟化：已启用」'
    } else {
        Add-Result -Item 'CPU 虚拟化' -Status 'WARN' -Detail ($cpuDetail + '；无法读取虚拟化状态') -Fix '在「任务管理器 > 性能 > CPU」确认「虚拟化：已启用」；若已禁用进 BIOS 打开'
    }

    if ($cpu.NumberOfCores -lt 8) {
        Add-Result -Item 'CPU 核心数' -Status 'WARN' -Detail ('{0} 核' -f $cpu.NumberOfCores) -Fix '建议 8 核 16 线程以上，否则采集+编码会和游戏抢 CPU'
    } else {
        Add-Result -Item 'CPU 核心数' -Status 'PASS' -Detail ('{0} 核 {1} 线程' -f $cpu.NumberOfCores, $cpu.NumberOfLogicalProcessors)
    }
} else {
    Add-Result -Item 'CPU 虚拟化' -Status 'FAIL' -Detail '无法读取 Win32_Processor' -Fix '检查 WMI 服务与主板固件'
}

# ============================================================
# 4. 内存与磁盘
# ============================================================

$totalMemoryGB = [math]::Round($sysInfo.TotalPhysicalMemory / 1GB, 1)
if ($totalMemoryGB -ge $MinMemoryGB) {
    Add-Result -Item '内存' -Status 'PASS' -Detail ('{0} GB（要求 ≥ {1} GB）' -f $totalMemoryGB, $MinMemoryGB)
} elseif ($totalMemoryGB -ge ($MinMemoryGB * 0.75)) {
    Add-Result -Item '内存' -Status 'WARN' -Detail ('{0} GB，低于建议值 {1} GB' -f $totalMemoryGB, $MinMemoryGB) -Fix '单实例建议 32GB 起；GPU-P 每路再按 8-12GB 预留，宿主机留 8GB'
} else {
    Add-Result -Item '内存' -Status 'FAIL' -Detail ('{0} GB，明显不足' -f $totalMemoryGB) -Fix '加到 32GB 以上；内存不足触发换页会直接造成采集/编码抖动'
}

$targetDrive = $env:SystemDrive
$drivePathOk = $true
try {
    if (Test-Path -LiteralPath $RootPath) {
        $resolvedRoot = (Resolve-Path -LiteralPath $RootPath -ErrorAction Stop).Path
        $targetDrive = ([System.IO.Path]::GetPathRoot($resolvedRoot)).TrimEnd('\')
    } else {
        $drivePathOk = $false
        Add-Result -Item '磁盘剩余' -Status 'WARN' -Detail ('目录不存在：{0}，改用系统盘检查' -f $RootPath) -Fix '确认 -RootPath 指向真实存在的游戏/构建目录'
    }
} catch {
    $drivePathOk = $false
    Add-Result -Item '磁盘剩余' -Status 'WARN' -Detail ('路径解析失败：{0}，改用系统盘检查' -f $RootPath) -Fix '用 -RootPath 指定存在的目录'
}

try {
    $filter = 'DeviceID=' + [char]39 + $targetDrive + [char]39
    $logical = Get-CimInstance -ClassName Win32_LogicalDisk -Filter $filter -ErrorAction Stop
    if ($logical) {
        $freeGB = [math]::Round($logical.FreeSpace / 1GB, 1)
        $sizeGB = [math]::Round($logical.Size / 1GB, 1)
        $detail = ('{0} 剩余 {1} GB / 共 {2} GB' -f $targetDrive, $freeGB, $sizeGB)
        if ($freeGB -ge $MinFreeDiskGB) {
            Add-Result -Item '磁盘剩余' -Status 'PASS' -Detail $detail
        } elseif ($freeGB -ge ($MinFreeDiskGB * 0.5)) {
            Add-Result -Item '磁盘剩余' -Status 'WARN' -Detail $detail -Fix ('预留 ≥ {0} GB：单个 3A 游戏 60-150GB，GPU-P 每台 VM 还要 80GB 以上' -f $MinFreeDiskGB)
        } else {
            Add-Result -Item '磁盘剩余' -Status 'FAIL' -Detail $detail -Fix '清理空间或换 NVMe 数据盘；系统盘剩余不足 10% 会拖慢整个 IO 路径'
        }
    } else {
        Add-Result -Item '磁盘剩余' -Status 'SKIP' -Detail ('未找到逻辑盘 {0}' -f $targetDrive)
    }
} catch {
    Add-Result -Item '磁盘剩余' -Status 'WARN' -Detail ('查询失败：{0}' -f $_.Exception.Message) -Fix '手动确认磁盘剩余'
}

# ============================================================
# 5. GPU 型号、驱动、直通路线
# ============================================================

$nvidiaController = $null
foreach ($vc in $videoControllers) {
    if ($vc.Name -and $vc.Name -match 'NVIDIA') { $nvidiaController = $vc; break }
}

$gpuName = ''
if ($null -eq $nvidiaController) {
    $names = @()
    foreach ($vc in $videoControllers) { if ($vc.Name) { $names += $vc.Name } }
    Add-Result -Item 'GPU' -Status 'FAIL' -Detail ('未发现 NVIDIA 显卡；现有适配器：{0}' -f ($names -join '、')) -Fix '云游戏底座依赖 NVENC，必须装 NVIDIA RTX 20 系及以上独显，并确认卡插在直连 CPU 的 PCIe 槽'
} else {
    $gpuName = ($nvidiaController.Name -replace '\s+', ' ').Trim()
    $isGeforce = $gpuName -match 'GeForce|\bGTX\b|\bRTX\s*\d{4}'
    $encodeSeries = $gpuName -match 'RTX\s*(20|30|40|50)\d{2}' -or $gpuName -match 'RTX\s*A\d{4}' -or $gpuName -match 'Quadro RTX' -or $gpuName -match '\b(A10|A16|A40|A100|L4|L40|L40S|H100|T4)\b'
    if ($encodeSeries) {
        Add-Result -Item 'GPU' -Status 'PASS' -Detail $gpuName
    } else {
        Add-Result -Item 'GPU' -Status 'WARN' -Detail ($gpuName + '（未识别为 RTX 20 系及以上）') -Fix 'GTX 10 系只有部分型号支持 NVENC 且并发会话极少；正式运营用 RTX 20 系及以上'
    }

    if ($isGeforce) {
        Add-Result -Item '直通路线' -Status 'WARN' -Detail '消费级 GeForce：只能走 GPU-P，不支持 DDA' -Fix '多开用 Hyper-V GPU-P；需要 DDA 必须换 RTX A/L 系列或数据中心卡，并在 Windows Server 上做'
    } elseif ($isServer) {
        Add-Result -Item '直通路线' -Status 'PASS' -Detail '专业卡/数据中心卡 + Windows Server：可评估 DDA（独占整卡）或 GPU-P（分区）'
    } else {
        Add-Result -Item '直通路线' -Status 'PASS' -Detail '专业卡 + 客户端 Windows：可走 GPU-P'
    }

    $driverRaw = $nvidiaController.DriverVersion
    $driverMarketing = ConvertTo-NvidiaMarketingVersion -DriverVersion $driverRaw
    if ([string]::IsNullOrEmpty($driverMarketing)) {
        Add-Result -Item 'GPU 驱动版本' -Status 'WARN' -Detail ('无法解析驱动版本（{0}）' -f $driverRaw) -Fix '重新安装 NVIDIA 官方驱动后重跑'
    } else {
        $driverMajor = [int]($driverMarketing.Split('.')[0])
        $detail = ('{0}（WMI {1}）' -f $driverMarketing, $driverRaw)
        if ($driverMajor -ge $MinDriverMajor) {
            Add-Result -Item 'GPU 驱动版本' -Status 'PASS' -Detail $detail
        } elseif ($driverMajor -ge 527) {
            Add-Result -Item 'GPU 驱动版本' -Status 'WARN' -Detail ($detail + '，低于建议值 ' + $MinDriverMajor) -Fix '升级到 NVIDIA 552.22 以上；新驱动对 NVENC 并发与 Win11 23H2 支持更好'
        } else {
            Add-Result -Item 'GPU 驱动版本' -Status 'FAIL' -Detail ($detail + '，过旧') -Fix '卸载旧驱动后安装 552.22+ 官方驱动，并确认没有 DCH/标准版混装'
        }
    }
}

# ============================================================
# 6. nvidia-smi / PCIe 链路 / NVENC 会话
# ============================================================

$smiPath = Get-NvidiaSmiPath
if ($null -eq $smiPath) {
    if ($null -ne $nvidiaController) {
        Add-Result -Item 'nvidia-smi' -Status 'FAIL' -Detail '未找到 nvidia-smi.exe（驱动未装全或 PATH 不含）' -Fix '重装 NVIDIA 驱动；nvidia-smi 通常在 %ProgramFiles%\NVIDIA Corporation\NVSMI'
    } else {
        Add-Result -Item 'nvidia-smi' -Status 'SKIP' -Detail '无 NVIDIA 显卡，跳过'
    }
} else {
    try {
        $smiOut = @(& $smiPath --query-gpu=name,driver_version,memory.total,memory.free --format=csv,noheader 2>$null)
        if ($LASTEXITCODE -eq 0 -and $smiOut.Count -gt 0) {
            Add-Result -Item 'nvidia-smi' -Status 'PASS' -Detail ('{0}；{1}' -f $smiPath, ([string]$smiOut[0]).Trim())
            if ($smiOut.Count -gt 1) {
                Add-Result -Item 'GPU 数量' -Status 'PASS' -Detail ('检测到 {0} 张 GPU' -f $smiOut.Count)
            }
        } else {
            Add-Result -Item 'nvidia-smi' -Status 'FAIL' -Detail ('执行无输出（退出码 {0}）' -f $LASTEXITCODE) -Fix '驱动安装不完整或被安全软件拦截；重装驱动并以管理员重试'
        }
    } catch {
        Add-Result -Item 'nvidia-smi' -Status 'FAIL' -Detail ('执行失败：{0}' -f $_.Exception.Message) -Fix '确认 nvidia-smi.exe 可执行；必要时重启后重试'
    }
}

# PCIe 链路：采集当前是 GPU->CPU 回读，4K144 对链路带宽敏感
if ($smiPath) {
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
                $detail = ('当前 Gen{0} x{1}（上限 Gen{2} x{3}）' -f $genCur, $widthCur, $genMax, $widthMax)
                $genNum = 0
                $widthNum = 0
                if ($genCur -match '\d+') { $genNum = [int]$Matches[0] }
                if ($widthCur -match '\d+') { $widthNum = [int]$Matches[0] }
                $pcieOk = $true
                if ($genCur -match 'N/A') {
                    Add-Result -Item 'PCIe 链路' -Status 'WARN' -Detail ('当前链路处于空闲降速状态（Gen{0} x{1}）' -f $genMax, $widthMax) -Fix '跑压缩/编码负载时用 nvidia-smi --query-gpu=pcie.link.gen.current 复测；若上限不是 Gen4 x16 则采集回读带宽吃紧'
                } elseif ($widthNum -lt 8) {
                    Add-Result -Item 'PCIe 链路' -Status 'FAIL' -Detail $detail -Fix '链路宽度不足（插槽共享/转接卡问题）：把卡插到 CPU 直连 x16 槽，检查主板 PCIe 拆分设置'
                } elseif ($target.NeedPcie4 -and ($genNum -lt 4 -or $widthNum -lt 16)) {
                    Add-Result -Item 'PCIe 链路' -Status 'WARN' -Detail ($detail + '，4K144 建议 Gen4 x16') -Fix '4K144 采集回读约 1.8GB/s，Gen3 x16 或 Gen4 x8 会被链路拖累；换槽/换平台或改用 GPU 内 NV12 直送'
                } else {
                    Add-Result -Item 'PCIe 链路' -Status 'PASS' -Detail $detail
                }
            }
        }
    } catch {
        $pcieOk = $false
    }
    if (-not $pcieOk) {
        Add-Result -Item 'PCIe 链路' -Status 'SKIP' -Detail '当前驱动不支持 pcie.link 查询' -Fix '升级驱动；或进 GPU-Z 看 Bus Interface 在负载下是否 x16 Gen4'
    }
}

# NVENC 并发会话：当前占用可从 encoder.stats 读，上限由驱动 license 决定
if ($smiPath) {
    try {
        $encLines = @(& $smiPath --query-gpu=encoder.stats.sessionCount,encoder.stats.averageFps --format=csv,noheader 2>$null)
        if ($LASTEXITCODE -eq 0 -and $encLines.Count -gt 0 -and (([string]$encLines[0]) -notmatch 'not supported|N/A')) {
            $sessionText = ([string]$encLines[0]).Trim()
            $sessionCount = 0
            $firstField = ([string]$sessionText.Split(',')[0]).Trim()
            if ($firstField -match '\d+') { $sessionCount = [int]$Matches[0] }
            $detail = ('当前编码会话：{0}（{1}）' -f $sessionCount, $sessionText)
            if ($sessionCount -gt 0) {
                Add-Result -Item 'NVENC 并发会话' -Status 'PASS' -Detail $detail -Fix '上限由驱动 license 决定：消费级新驱动约 8 路，专业卡按授权；多开前先做满载实测'
            } else {
                Add-Result -Item 'NVENC 并发会话' -Status 'PASS' -Detail ($detail + '，暂无占用') -Fix '上限由驱动 license 决定；4K144 单路已接近单卡 NVENC 吞吐上限，多开请按路数折算'
            }
        } else {
            Add-Result -Item 'NVENC 并发会话' -Status 'SKIP' -Detail '当前驱动不支持 encoder.stats 查询' -Fix '用「任务管理器 > GPU > Video Encode」观测量；或跑 validate.ps1 时同时开一路 agent'
        }
    } catch {
        Add-Result -Item 'NVENC 并发会话' -Status 'SKIP' -Detail ('查询失败：{0}' -f $_.Exception.Message)
    }
}

# ============================================================
# 7. 显示器与显示模式
# ============================================================

$activeController = $null
foreach ($vc in $videoControllers) {
    if ($vc.CurrentHorizontalResolution -and [int]$vc.CurrentHorizontalResolution -gt 0) {
        if ($vc.Name -and $vc.Name -match 'NVIDIA') { $activeController = $vc; break }
        if ($null -eq $activeController) { $activeController = $vc }
    }
}

$monitorNames = @()
try {
    $monitors = @(Get-CimInstance -Namespace 'root\wmi' -ClassName WmiMonitorID -ErrorAction Stop)
    foreach ($monitor in $monitors) {
        $chars = @()
        if ($monitor.UserFriendlyName) {
            foreach ($codePoint in $monitor.UserFriendlyName) {
                if ($codePoint -ne 0) { $chars += [char]$codePoint }
            }
        }
        if ($chars.Count -gt 0) {
            $name = (-join $chars).Trim()
            if ($name) { $monitorNames += $name }
        }
    }
} catch {
    Write-Verbose ('读取 WmiMonitorID 失败：{0}' -f $_.Exception.Message)
}

if ($null -eq $activeController) {
    Add-Result -Item '显示器/显示模式' -Status 'WARN' -Detail '没有检测到活动显示输出（分辨率 0x0）' -Fix '插 HDMI 假负载（Dummy Plug）或装虚拟显示器驱动；无头机器无输出时 Desktop Duplication 采集会失败'
} else {
    $curW = [int]$activeController.CurrentHorizontalResolution
    $curH = [int]$activeController.CurrentVerticalResolution
    $curHz = [int]$activeController.CurrentRefreshRate
    $monitorText = ''
    if ($monitorNames.Count -gt 0) { $monitorText = '；显示器：' + ($monitorNames -join '、') }
    $detail = ('{0}x{1}@{2}Hz{3}' -f $curW, $curH, $curHz, $monitorText)
    if ($curW -eq $expW -and $curH -eq $expH) {
        if ($curHz -ge $expHz) {
            Add-Result -Item '显示器/显示模式' -Status 'PASS' -Detail $detail
        } else {
            Add-Result -Item '显示器/显示模式' -Status 'WARN' -Detail ($detail + ('，期望 {0}Hz' -f $expHz)) -Fix ('分辨率正确但刷新率不足：NVIDIA 控制面板 > 更改分辨率 手动锁定 {0}Hz；确认线材/接口（DP 1.4 或 HDMI 2.1）支持该模式' -f $expHz)
        }
    } else {
        Add-Result -Item '显示器/显示模式' -Status 'WARN' -Detail ($detail + ('，期望 {0}x{1}@{2}Hz' -f $expW, $expH, $expHz)) -Fix '在「设置 > 系统 > 显示」或 NVIDIA 控制面板固定分辨率与刷新率；关掉 HDR 与「动态刷新率」避免采集格式变化'
    }
}

# ============================================================
# 8. Hyper-V 与可分区 GPU
# ============================================================

if (-not $isAdmin) {
    Add-Result -Item 'Hyper-V 功能' -Status 'SKIP' -Detail '需要管理员权限才能查询可选功能' -Fix '以管理员身份重跑；仅 GPU-P/DDA 多开需要开启'
} else {
    $hvState = ''
    try {
        $feature = Get-WindowsOptionalFeature -Online -FeatureName 'Microsoft-Hyper-V-All' -ErrorAction Stop
        $hvState = [string]$feature.State
    } catch {
        if (Get-Command 'Get-WindowsFeature' -ErrorAction SilentlyContinue) {
            try {
                $wf = Get-WindowsFeature -Name 'Hyper-V' -ErrorAction Stop
                if ($wf.Installed) { $hvState = 'Enabled' } else { $hvState = 'Disabled' }
            } catch {
                $hvState = ''
            }
        }
    }
    if ($hvState -eq 'Enabled') {
        Add-Result -Item 'Hyper-V 功能' -Status 'PASS' -Detail '已启用（GPU-P/DDA 路线的必要前提）'
    } elseif ($hvState -eq 'Disabled') {
        Add-Result -Item 'Hyper-V 功能' -Status 'WARN' -Detail '未启用；单实例不需要，GPU-P/DDA 多开必须开' -Fix 'Enable-WindowsOptionalFeature -Online -FeatureName Microsoft-Hyper-V-All -All（需重启）；Server 用 Install-WindowsFeature Hyper-V'
    } else {
        Add-Result -Item 'Hyper-V 功能' -Status 'SKIP' -Detail '无法查询（可能是精简系统/权限不足）' -Fix '用「启用或关闭 Windows 功能」图形界面确认 Hyper-V 与「虚拟机平台」状态'
    }

    if (Get-Command 'Get-VMHostPartitionableGpu' -ErrorAction SilentlyContinue) {
        try {
            $partitionable = @(Get-VMHostPartitionableGpu -ErrorAction Stop)
            if ($partitionable.Count -gt 0) {
                $names = @()
                foreach ($g in $partitionable) { if ($g.Name) { $names += $g.Name } }
                Add-Result -Item '可分区 GPU' -Status 'PASS' -Detail ('{0} 个分区设备（GPU-P 可用）' -f $partitionable.Count)
            } else {
                Add-Result -Item '可分区 GPU' -Status 'WARN' -Detail '未发现可分区 GPU（Get-VMHostPartitionableGpu 为空）' -Fix '确认驱动支持 GPU-P（RTX 20 系以上 + 552+ 驱动），并已启用 Hyper-V；部分老驱动要重装后重启'
            }
        } catch {
            Add-Result -Item '可分区 GPU' -Status 'SKIP' -Detail ('查询失败：{0}' -f $_.Exception.Message) -Fix ('用 Get-VMHostPartitionableGpu 手动确认；不可分区时只能走 DDA（需 Server + 专业卡）或单实例')
        }
    } else {
        Add-Result -Item '可分区 GPU' -Status 'SKIP' -Detail '当前系统无 Get-VMHostPartitionableGpu（Hyper-V 未装或版本低）'
    }
}

# ============================================================
# 9. 电源计划、休眠与快速启动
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

    $sleepSeconds = -1
    $queryText = ((powercfg /query SCHEME_CURRENT SUB_SLEEP STANDBYIDLE 2>$null) -join [Environment]::NewLine)
    $sleepMatch = [regex]::Match($queryText, '0x([0-9a-fA-F]{8})')
    if ($sleepMatch.Success) { $sleepSeconds = [Convert]::ToInt32($sleepMatch.Groups[1].Value, 16) }

    $sleepText = '未知'
    if ($sleepSeconds -eq 0) { $sleepText = '从不' }
    elseif ($sleepSeconds -gt 0) { $sleepText = ('{0} 分钟' -f [int]($sleepSeconds / 60)) }

    if ($planName -eq '高性能' -or $planName -eq '卓越性能') {
        if ($sleepSeconds -eq 0) {
            Add-Result -Item '电源计划' -Status 'PASS' -Detail ('{0}；交流睡眠：从不' -f $planName)
        } else {
            Add-Result -Item '电源计划' -Status 'WARN' -Detail ('{0}；交流睡眠：{1}' -f $planName, $sleepText) -Fix '运行 configure-host.ps1，或执行 powercfg /change standby-timeout-ac 0'
        }
    } else {
        Add-Result -Item '电源计划' -Status 'WARN' -Detail ('{0}；交流睡眠：{1}' -f $planName, $sleepText) -Fix '运行 configure-host.ps1 切到「卓越性能」；平衡/节能会降频，直接抬高编码耗时'
    }
} catch {
    Add-Result -Item '电源计划' -Status 'SKIP' -Detail ('查询失败：{0}' -f $_.Exception.Message) -Fix '手动执行 powercfg /getactivescheme 确认'
}

$hiberboot = Get-RegValueSafe -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\Session Manager\Power' -Name 'HiberbootEnabled'
$hiberFile = Join-Path $env:SystemDrive 'hiberfil.sys'
$hiberFileExists = Test-Path -LiteralPath $hiberFile
if ($hiberboot -eq 1) {
    Add-Result -Item '休眠/快速启动' -Status 'WARN' -Detail '快速启动开启（HiberbootEnabled=1）' -Fix '关闭：powercfg /hibernate off + HiberbootEnabled=0；快速启动会让关机状态与驱动/GPU 分区不一致'
} elseif ($hiberFileExists) {
    Add-Result -Item '休眠/快速启动' -Status 'WARN' -Detail 'hiberfil.sys 存在，休眠仍启用' -Fix 'powercfg /hibernate off 释放磁盘并禁用休眠'
} else {
    Add-Result -Item '休眠/快速启动' -Status 'PASS' -Detail '快速启动与休眠均已关闭'
}

# ============================================================
# 10. NVENC 可用性（ffmpeg）
# ============================================================

$ffmpegCmd = Get-Command 'ffmpeg.exe' -ErrorAction SilentlyContinue
if (-not $ffmpegCmd) {
    Add-Result -Item 'NVENC 可用性' -Status 'WARN' -Detail 'PATH 中没有 ffmpeg.exe，跳过编码器枚举' -Fix '安装含 NVENC 的 ffmpeg（如 gyan.dev 构建）并加入 PATH；也可直接用 validate.ps1 的编码会话检查'
} else {
    $encoderLines = @()
    try {
        $encoderLines = @(cmd /c "ffmpeg -hide_banner -encoders 2>&1 | findstr /i nvenc")
    } catch {
        $encoderLines = @()
    }
    $encoderText = ($encoderLines -join ' ')
    if ($encoderText -notmatch 'nvenc') {
        Add-Result -Item 'NVENC 可用性' -Status 'FAIL' -Detail ('ffmpeg 未列出任何 nvenc 编码器（{0}）' -f $ffmpegCmd.Source) -Fix '升级 NVIDIA 驱动；确认显卡属 RTX 20 系及以上；确认用的是含 nvenc 的 ffmpeg 构建（非系统自带）'
    } else {
        $found = @()
        if ($encoderText -match 'h264_nvenc') { $found += 'h264_nvenc' }
        if ($encoderText -match 'hevc_nvenc') { $found += 'hevc_nvenc' }
        if ($encoderText -match 'av1_nvenc') { $found += 'av1_nvenc' }
        if ($found -notcontains 'h264_nvenc') {
            Add-Result -Item 'NVENC 可用性' -Status 'WARN' -Detail ('仅检测到：{0}，缺少 h264_nvenc' -f ($found -join '、')) -Fix '协议 v1 基线是 H.264 High，需要 h264_nvenc；升级驱动或换支持 H.264 的卡'
        } else {
            Add-Result -Item 'NVENC 可用性' -Status 'PASS' -Detail ('检测到：{0}' -f ($found -join '、'))
        }
    }
}

# ============================================================
# 11. 网卡链路、调优、巨帧、QoS
# ============================================================

$netAdapters = @()
try {
    $netAdapters = @(Get-NetAdapter -Physical -ErrorAction Stop | Where-Object { $_.Status -eq 'Up' })
} catch {
    $netAdapters = @()
}

if ($netAdapters.Count -eq 0) {
    Add-Result -Item '网卡链路' -Status 'SKIP' -Detail '未发现 Up 状态的物理网卡（或 NetAdapter 模块不可用）' -Fix '确认串流网卡已连接；服务器请用 Get-NetAdapter 手动确认'
} else {
    $bestSpeed = 0.0
    $bestName = ''
    foreach ($adapter in $netAdapters) {
        $speed = Get-LinkSpeedGbps -LinkSpeed ([string]$adapter.LinkSpeed)
        if ($speed -gt $bestSpeed) {
            $bestSpeed = $speed
            $bestName = [string]$adapter.Name
        }
    }
    $detail = ('{0}：{1}，共 {2} 个活动网卡' -f $bestName, ('{0} Gbps' -f $bestSpeed), $netAdapters.Count)
    if ($bestSpeed -ge ($target.LinkGbps * 4)) {
        Add-Result -Item '网卡链路' -Status 'PASS' -Detail $detail
    } elseif ($bestSpeed -ge $target.LinkGbps) {
        Add-Result -Item '网卡链路' -Status 'PASS' -Detail ($detail + ('，满足 {0} 档位下限' -f $Profile))
    } else {
        Add-Result -Item '网卡链路' -Status 'FAIL' -Detail ($detail + ('，{0} 档位要求 ≥ {1} Gbps' -f $Profile, $target.LinkGbps)) -Fix '换 2.5G/10G 网卡与交换机；4K144 目标码率 60-100Mbps，但需为多路与突发留 10 倍余量'
    }

    $firstAdapter = $netAdapters[0]
    $rssEnabled = $null
    $interruptModeration = ''
    $powerSavingOff = $null
    try {
        $rss = Get-NetAdapterRss -Name $firstAdapter.Name -ErrorAction Stop
        if ($rss) { $rssEnabled = [bool]$rss.Enabled }
    } catch {
        $rssEnabled = $null
    }
    try {
        $advanced = @(Get-NetAdapterAdvancedProperty -Name $firstAdapter.Name -ErrorAction Stop)
        foreach ($prop in $advanced) {
            if ($prop.DisplayName -match 'Interrupt Moderation|中断节制|中断调节') {
                $interruptModeration = [string]$prop.DisplayValue
            }
        }
    } catch {
        $interruptModeration = ''
    }
    try {
        $pm = Get-NetAdapterPowerManagement -Name $firstAdapter.Name -ErrorAction Stop
        if ($pm) {
            if ($pm.AllowComputerToTurnOffDevice -eq 'Disabled') { $powerSavingOff = $true } else { $powerSavingOff = $false }
        }
    } catch {
        $powerSavingOff = $null
    }

    $tuneParts = @()
    if ($rssEnabled -eq $true) { $tuneParts += 'RSS 已开' } elseif ($rssEnabled -eq $false) { $tuneParts += 'RSS 未开' }
    if ($interruptModeration) { $tuneParts += ('中断节制=' + $interruptModeration) }
    if ($powerSavingOff -eq $true) { $tuneParts += '节能关闭' } elseif ($powerSavingOff -eq $false) { $tuneParts += '节能开启' }
    if ($tuneParts.Count -eq 0) { $tuneParts += '无法读取高级属性（需管理员）' }

    $tuneDetail = ('{0}：{1}' -f $firstAdapter.Name, ($tuneParts -join '，'))
    $tuneBad = ($rssEnabled -eq $false) -or ($interruptModeration -match 'Enabled|已启用|开启') -or ($powerSavingOff -eq $false)
    if ($tuneBad) {
        Add-Result -Item '网卡调优' -Status 'WARN' -Detail $tuneDetail -Fix '运行 configure-host.ps1 -TuneNetwork：开 RSS、关中断节流、关网卡节能；否则小包突发会抬抖动'
    } else {
        Add-Result -Item '网卡调优' -Status 'PASS' -Detail $tuneDetail
    }

    $jumbo = ''
    try {
        $advancedAll = @(Get-NetAdapterAdvancedProperty -Name $firstAdapter.Name -ErrorAction Stop)
        foreach ($prop in $advancedAll) {
            if ($prop.DisplayName -match 'Jumbo|巨帧') { $jumbo = [string]$prop.DisplayValue }
        }
    } catch {
        $jumbo = ''
    }
    if ($jumbo) {
        if ($jumbo -match '9014|9000|9K') {
            Add-Result -Item '巨帧' -Status 'PASS' -Detail ('已启用：{0}' -f $jumbo) -Fix '确认交换机与对端也开了巨帧；混合 MTU 会导致大包被丢'
        } else {
            Add-Result -Item '巨帧' -Status 'PASS' -Detail ('未启用（{0}）' -f $jumbo) -Fix '串流 UDP 包固定 ≤1200 字节，巨帧非必需；整段可控（专线/同交换机）时可开 9014 降低中断频率'
        }
    } else {
        Add-Result -Item '巨帧' -Status 'SKIP' -Detail '网卡未暴露 Jumbo Packet 属性' -Fix '用厂商驱动面板确认；串流包 ≤1200 字节，不开启也不影响正确性'
    }
}

$qosPolicies = @()
try {
    $qosPolicies = @(Get-NetQosPolicy -ErrorAction Stop)
} catch {
    $qosPolicies = @()
}
$streamPolicy = @($qosPolicies | Where-Object { $_.Name -match 'CloudGame|cloudgame' })
if ($qosPolicies.Count -eq 0) {
    Add-Result -Item 'QoS 标记' -Status 'WARN' -Detail '未配置任何 QoS 策略' -Fix '边缘节点可运行 configure-host.ps1 -TuneNetwork 打 DSCP 46；公网链路通常清零，需与运营商/专线确认信任标记'
} elseif ($streamPolicy.Count -gt 0) {
    Add-Result -Item 'QoS 标记' -Status 'PASS' -Detail ('已存在串流 QoS 策略：{0}' -f ($streamPolicy.Name -join '、'))
} else {
    Add-Result -Item 'QoS 标记' -Status 'WARN' -Detail ('已有 {0} 条 QoS 策略，但无串流专用策略' -f $qosPolicies.Count) -Fix '运行 configure-host.ps1 -TuneNetwork 创建 CloudGame-Stream DSCP 46 策略'
}

# ============================================================
# 12. 长路径、Game Bar/Game DVR、更新重启策略
# ============================================================

$longPaths = Get-RegValueSafe -Path 'HKLM:\SYSTEM\CurrentControlSet\Control\FileSystem' -Name 'LongPathsEnabled'
if ($longPaths -eq 1) {
    Add-Result -Item '长路径支持' -Status 'PASS' -Detail 'LongPathsEnabled=1'
} else {
    Add-Result -Item '长路径支持' -Status 'WARN' -Detail '长路径未开启（路径超过 260 字符会失败）' -Fix '运行 configure-host.ps1 设置 LongPathsEnabled=1（需重启）'
}

$dvrEnabled = Get-RegValueSafe -Path 'HKCU:\System\GameConfigStore' -Name 'GameDVR_Enabled'
$appCapture = Get-RegValueSafe -Path 'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\GameDVR' -Name 'AppCaptureEnabled'
$dvrPolicy = Get-RegValueSafe -Path 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\GameDVR' -Name 'AllowGameDVR'
if ($dvrEnabled -eq 0 -and $appCapture -eq 0 -and $dvrPolicy -eq 0) {
    Add-Result -Item 'Game Bar/Game DVR' -Status 'PASS' -Detail '录制与 Game Bar 已关闭'
} else {
    Add-Result -Item 'Game Bar/Game DVR' -Status 'WARN' -Detail ('DVR_Enabled={0}，AppCaptureEnabled={1}，AllowGameDVR={2}' -f $dvrEnabled, $appCapture, $dvrPolicy) -Fix '运行 configure-host.ps1 关闭；后台录制会额外占用 NVENC 会话和磁盘 IO'
}

$noAutoReboot = Get-RegValueSafe -Path 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WindowsUpdate\AU' -Name 'NoAutoRebootWithLoggedOnUsers'
if ($noAutoReboot -eq 1) {
    Add-Result -Item '更新重启策略' -Status 'PASS' -Detail 'NoAutoRebootWithLoggedOnUsers=1（登录用户存在时不自动重启）'
} else {
    Add-Result -Item '更新重启策略' -Status 'WARN' -Detail '未限制自动重启，串流中被重启会直接掉线' -Fix '运行 configure-host.ps1；注意这只阻止自动重启，补丁仍会下载安装，需另排维护窗口'
}

# ============================================================
# 输出表格与总结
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
Write-Host '检查结果' -ForegroundColor White
Write-ResultTable

Write-Host ''
Write-Host ('汇总：PASS {0} 项 / WARN {1} 项 / FAIL {2} 项 / SKIP {3} 项' -f $passCount, $warnCount, $failCount, $skipCount) -ForegroundColor White

$issues = @($script:Results | Where-Object { $_.Status -eq 'WARN' -or $_.Status -eq 'FAIL' })
if ($issues.Count -eq 0) {
    Write-Host '未发现需要修复的项，可以进入 configure-host.ps1 调优。' -ForegroundColor Green
} else {
    Write-Host ''
    Write-Host '修复建议（按列表顺序处理）' -ForegroundColor White
    $index = 0
    foreach ($issue in $issues) {
        $index++
        $color = 'Yellow'
        if ($issue.Status -eq 'FAIL') { $color = 'Red' }
        Write-Host ('  {0}. [{1}] {2}' -f $index, $issue.Status, $issue.Item) -ForegroundColor $color
        Write-Host ('     建议：{0}' -f $issue.Fix) -ForegroundColor Gray
    }
}

Write-Host ''
if ($failCount -gt 0) {
    Write-Host ('结论：存在 {0} 项 FAIL，当前机器还不能作为云游戏宿主机。' -f $failCount) -ForegroundColor Red
    Write-Host '      处理后以管理员身份重跑本脚本。' -ForegroundColor Gray
    exit 1
} else {
    Write-Host '结论：无 FAIL，可以继续 configure-host.ps1 / validate.ps1。' -ForegroundColor Green
    exit 0
}
