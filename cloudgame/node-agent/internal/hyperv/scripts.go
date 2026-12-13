package hyperv

import (
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf16"
)

// prologue 所有脚本共用的开头：严格错误模式 + UTF-8 输出，避免中文路径/错误乱码。
const prologue = "$ErrorActionPreference = 'Stop'\r\n[Console]::OutputEncoding = [System.Text.Encoding]::UTF8\r\n"

// psQuote 把任意字符串安全地放进 PowerShell 单引号字符串。
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// encodeCommand 把脚本编码为 powershell.exe -EncodedCommand 需要的 UTF-16LE + Base64。
func encodeCommand(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		b[i*2] = byte(v)
		b[i*2+1] = byte(v >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// failBlock 生成 catch 块：把 PowerShell 原始错误写到 stderr 并以退出码 1 结束。
func failBlock(indent string) string {
	return indent + "catch {\r\n" +
		indent + "    [Console]::Error.WriteLine($_.Exception.Message)\r\n" +
		indent + "    exit 1\r\n" +
		indent + "}\r\n"
}

// scriptEnsureDiff 确保差分盘存在且父盘正确；已存在时只校验父盘。
func scriptEnsureDiff(parentPath, diskPath string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$parent = " + psQuote(parentPath) + "\r\n")
	b.WriteString("$disk = " + psQuote(diskPath) + "\r\n")
	b.WriteString("if (-not (Test-Path -LiteralPath $parent)) { throw ('Parent VHDX not found: ' + $parent) }\r\n")
	b.WriteString("$dir = Split-Path -Parent $disk\r\n")
	b.WriteString("if (-not (Test-Path -LiteralPath $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }\r\n")
	b.WriteString("if (Test-Path -LiteralPath $disk) {\r\n")
	b.WriteString("    $vhd = Get-VHD -Path $disk -ErrorAction Stop\r\n")
	b.WriteString("    if ($vhd.ParentPath -ne $parent) { throw ('Existing VHDX parent mismatch: ' + $vhd.ParentPath + ' != ' + $parent) }\r\n")
	b.WriteString("    Write-Output 'exists'\r\n")
	b.WriteString("    exit 0\r\n")
	b.WriteString("}\r\n")
	b.WriteString("New-VHD -Path $disk -ParentPath $parent -Differencing -ErrorAction Stop | Out-Null\r\n")
	b.WriteString("Write-Output 'created'\r\n")
	return b.String()
}

// scriptCreate 创建会话盘 + 虚拟机 + GPU-P，并启动；失败时回滚 VM 与 L2。
func scriptCreate(spec VMSpec) string {
	memoryBytes := int64(spec.MemoryMB) * 1024 * 1024
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vmName = " + psQuote(spec.Name) + "\r\n")
	b.WriteString("$l0 = " + psQuote(spec.L0Path) + "\r\n")
	b.WriteString("$l1 = " + psQuote(spec.L1Path) + "\r\n")
	b.WriteString("$l2 = " + psQuote(spec.L2Path) + "\r\n")
	b.WriteString("$switchName = " + psQuote(spec.SwitchName) + "\r\n")
	b.WriteString(fmt.Sprintf("$cpuCount = %d\r\n", spec.CPUs))
	b.WriteString(fmt.Sprintf("$memoryBytes = %d\r\n", memoryBytes))
	// 回滚标记：只清理本次调用创建的资源。同名虚拟机（例如 pool.json 丢失后的遗留实例）
	// 一旦存在就直接报错，不能被失败回滚误删，否则会连同它的会话盘一起丢失。
	b.WriteString("$createdVm = $false\r\n")
	b.WriteString("$createdDisk = $false\r\n")
	b.WriteString("try {\r\n")
	b.WriteString("    $existing = Get-VM -Name $vmName -ErrorAction SilentlyContinue\r\n")
	b.WriteString("    if ($null -ne $existing) { throw ('VM already exists: ' + $vmName) }\r\n")
	b.WriteString("    if (-not (Test-Path -LiteralPath $l0)) { throw ('L0 image not found: ' + $l0) }\r\n")
	b.WriteString("    if (-not (Test-Path -LiteralPath $l1)) { throw ('L1 game disk not found: ' + $l1) }\r\n")
	b.WriteString("    $dir = Split-Path -Parent $l2\r\n")
	b.WriteString("    if (-not (Test-Path -LiteralPath $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }\r\n")
	b.WriteString("    if (Test-Path -LiteralPath $l2) { Remove-Item -LiteralPath $l2 -Force -ErrorAction Stop }\r\n")
	b.WriteString("    New-VHD -Path $l2 -ParentPath $l1 -Differencing -ErrorAction Stop | Out-Null\r\n")
	b.WriteString("    $createdDisk = $true\r\n")
	b.WriteString("    New-VM -Name $vmName -Generation 2 -MemoryStartupBytes $memoryBytes -VHDPath $l2 -SwitchName $switchName -ErrorAction Stop | Out-Null\r\n")
	b.WriteString("    $createdVm = $true\r\n")
	b.WriteString("    Set-VMProcessor -VMName $vmName -Count $cpuCount -ExposeVirtualizationExtensions $false -ErrorAction Stop\r\n")
	b.WriteString("    Set-VMMemory -VMName $vmName -DynamicMemoryEnabled $false -StartupBytes $memoryBytes -ErrorAction Stop\r\n")
	b.WriteString("    Set-VM -Name $vmName -AutomaticStopAction TurnOff -CheckpointType Disabled -AutomaticCheckpointsEnabled $false -ErrorAction Stop\r\n")
	if spec.EnableGPU {
		b.WriteString("    Add-VMGpuPartitionAdapter -VMName $vmName -ErrorAction Stop | Out-Null\r\n")
		b.WriteString("    Set-VMGpuPartitionAdapter -VMName $vmName -MinPartitionVRAM 2147483648 -MaxPartitionVRAM 8589934592 -OptimalPartitionVRAM 4294967296 -ErrorAction Stop | Out-Null\r\n")
		b.WriteString("    Set-VM -VMName $vmName -GuestControlledCacheTypes $true -LowMemoryMappedIoSpace 1073741824 -HighMemoryMappedIoSpace 34359738368 -ErrorAction Stop\r\n")
	}
	b.WriteString("    Start-VM -Name $vmName -ErrorAction Stop\r\n")
	b.WriteString("    Write-Output ('created ' + $vmName)\r\n")
	b.WriteString("}\r\n")
	b.WriteString("catch {\r\n")
	b.WriteString("    $msg = $_.Exception.Message\r\n")
	b.WriteString("    if ($createdVm) {\r\n")
	b.WriteString("        try {\r\n")
	b.WriteString("            $vm = Get-VM -Name $vmName -ErrorAction SilentlyContinue\r\n")
	b.WriteString("            if ($null -ne $vm) {\r\n")
	b.WriteString("                if ($vm.State -ne 'Off') { Stop-VM -Name $vmName -TurnOff -Force -ErrorAction SilentlyContinue }\r\n")
	b.WriteString("                Remove-VM -Name $vmName -Force -ErrorAction SilentlyContinue\r\n")
	b.WriteString("            }\r\n")
	b.WriteString("        } catch { }\r\n")
	b.WriteString("    }\r\n")
	b.WriteString("    if ($createdDisk) {\r\n")
	b.WriteString("        try { if (Test-Path -LiteralPath $l2) { Remove-Item -LiteralPath $l2 -Force -ErrorAction SilentlyContinue } } catch { }\r\n")
	b.WriteString("    }\r\n")
	b.WriteString("    [Console]::Error.WriteLine($msg)\r\n")
	b.WriteString("    exit 1\r\n")
	b.WriteString("}\r\n")
	return b.String()
}

// scriptStart 启动虚拟机；已运行直接成功。
func scriptStart(name string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vmName = " + psQuote(name) + "\r\n")
	b.WriteString("$vm = Get-VM -Name $vmName -ErrorAction SilentlyContinue\r\n")
	b.WriteString("if ($null -eq $vm) { throw ('VM not found: ' + $vmName) }\r\n")
	b.WriteString("if ($vm.State -eq 'Running') { Write-Output 'already-running'; exit 0 }\r\n")
	b.WriteString("Start-VM -Name $vmName -ErrorAction Stop\r\n")
	b.WriteString("Write-Output 'started'\r\n")
	return b.String()
}

// scriptStop 强制关机；虚拟机不存在或已关机视为成功。
func scriptStop(name string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vmName = " + psQuote(name) + "\r\n")
	b.WriteString("$vm = Get-VM -Name $vmName -ErrorAction SilentlyContinue\r\n")
	b.WriteString("if ($null -eq $vm -or $vm.State -eq 'Off') { Write-Output 'already-off'; exit 0 }\r\n")
	b.WriteString("Stop-VM -Name $vmName -TurnOff -Force -ErrorAction Stop\r\n")
	b.WriteString("Write-Output 'stopped'\r\n")
	return b.String()
}

// scriptRemoveVM 删除虚拟机；不存在视为成功。
func scriptRemoveVM(name string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vmName = " + psQuote(name) + "\r\n")
	b.WriteString("$vm = Get-VM -Name $vmName -ErrorAction SilentlyContinue\r\n")
	b.WriteString("if ($null -eq $vm) { Write-Output 'absent'; exit 0 }\r\n")
	b.WriteString("if ($vm.State -ne 'Off') { Stop-VM -Name $vmName -TurnOff -Force -ErrorAction SilentlyContinue }\r\n")
	b.WriteString("Remove-VM -Name $vmName -Force -ErrorAction Stop\r\n")
	b.WriteString("Write-Output 'removed'\r\n")
	return b.String()
}

// scriptRemoveDisk 删除 VHDX 文件；不存在视为成功。
func scriptRemoveDisk(diskPath string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$disk = " + psQuote(diskPath) + "\r\n")
	b.WriteString("if (-not (Test-Path -LiteralPath $disk)) { Write-Output 'absent'; exit 0 }\r\n")
	b.WriteString("Remove-Item -LiteralPath $disk -Force -ErrorAction Stop\r\n")
	b.WriteString("Write-Output 'removed'\r\n")
	return b.String()
}

// scriptState 输出虚拟机状态，不存在输出 NotExist。
func scriptState(name string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vm = Get-VM -Name " + psQuote(name) + " -ErrorAction SilentlyContinue\r\n")
	b.WriteString("if ($null -eq $vm) { Write-Output 'NotExist' } else { Write-Output ([string]$vm.State) }\r\n")
	return b.String()
}

// scriptList 输出 name|state 行。
func scriptList(prefix string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$pattern = " + psQuote(prefix+"*") + "\r\n")
	b.WriteString("Get-VM -ErrorAction Stop | Where-Object { $_.Name -like $pattern } | Sort-Object Name | ForEach-Object { Write-Output ($_.Name + '|' + [string]$_.State) }\r\n")
	return b.String()
}

// scriptHeartbeat 输出 OK/NotOK/NotExist，用于 Integration Services 心跳探测。
func scriptHeartbeat(name string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vm = Get-VM -Name " + psQuote(name) + " -ErrorAction SilentlyContinue\r\n")
	b.WriteString("if ($null -eq $vm) { Write-Output 'NotExist'; exit 0 }\r\n")
	b.WriteString("if ($vm.State -ne 'Running') { Write-Output 'NotOK'; exit 0 }\r\n")
	b.WriteString("$svc = Get-VMIntegrationService -VMName " + psQuote(name) + " -Name 'Heartbeat' -ErrorAction SilentlyContinue\r\n")
	b.WriteString("if ($null -eq $svc) { Write-Output 'NotOK'; exit 0 }\r\n")
	b.WriteString("$desc = [string]$svc.PrimaryStatusDescription\r\n")
	b.WriteString("if ($desc -eq 'OK' -or $desc -eq '正常') { Write-Output 'OK' } else { Write-Output ('NotOK: ' + $desc) }\r\n")
	return b.String()
}

// scriptSoftReset 通过 PowerShell Direct 执行 guest 内重置脚本。
func scriptSoftReset(req SoftResetRequest) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vmName = " + psQuote(req.VMName) + "\r\n")
	b.WriteString("$scriptPath = " + psQuote(req.ScriptPath) + "\r\n")
	b.WriteString("$sessionId = " + psQuote(req.SessionID) + "\r\n")
	b.WriteString("$guestUser = " + psQuote(req.GuestUser) + "\r\n")
	b.WriteString("$secure = ConvertTo-SecureString " + psQuote(req.GuestPassword) + " -AsPlainText -Force\r\n")
	b.WriteString("$cred = New-Object System.Management.Automation.PSCredential($guestUser, $secure)\r\n")
	b.WriteString(fmt.Sprintf("$allUserTemp = $%t\r\n", req.AllUserTemp))
	b.WriteString("try {\r\n")
	b.WriteString("    $result = Invoke-Command -VMName $vmName -Credential $cred -ErrorAction Stop -ArgumentList $scriptPath, $sessionId, $allUserTemp -ScriptBlock {\r\n")
	b.WriteString("        param($guestScript, $sid, $cleanAllUsers)\r\n")
	b.WriteString("        $guestArgs = @('-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', $guestScript, '-SessionId', $sid, '-Confirm')\r\n")
	b.WriteString("        if ($cleanAllUsers) { $guestArgs += '-AllUserTemp' }\r\n")
	b.WriteString("        & powershell.exe @guestArgs\r\n")
	b.WriteString("        if ($LASTEXITCODE -ne 0) { throw ('reset-session.ps1 exit code ' + $LASTEXITCODE) }\r\n")
	b.WriteString("        Write-Output 'soft-reset-ok'\r\n")
	b.WriteString("    }\r\n")
	b.WriteString("    Write-Output $result\r\n")
	b.WriteString("}\r\n")
	b.WriteString(failBlock(""))
	return b.String()
}

// scriptLaunchAgent 通过 PowerShell Direct 在 guest 内启动 cg-agent。
//
// 所有外部参数先用 psQuote 转义成 PowerShell 变量，再通过 -ArgumentList 逐项传入 guest，
// 避免 token/URL 中的特殊字符被 PowerShell 二次解析。guest 内按 --session 判断幂等：
// 已有相同 sessionNo 的进程直接返回 already|pid；force=true 时先 Stop-Process 再启动。
func scriptLaunchAgent(req LaunchRequest) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vmName = " + psQuote(req.VMName) + "\r\n")
	b.WriteString("$agentExe = " + psQuote(req.AgentExe) + "\r\n")
	b.WriteString("$sessionNo = " + psQuote(req.SessionNo) + "\r\n")
	b.WriteString("$signalingUrl = " + psQuote(req.SignalingURL) + "\r\n")
	b.WriteString("$agentToken = " + psQuote(req.Token) + "\r\n")
	b.WriteString(fmt.Sprintf("$width = %d\r\n", req.Width))
	b.WriteString(fmt.Sprintf("$height = %d\r\n", req.Height))
	b.WriteString(fmt.Sprintf("$fps = %d\r\n", req.FPS))
	b.WriteString(fmt.Sprintf("$bitrate = %d\r\n", req.BitrateKbps))
	b.WriteString(fmt.Sprintf("$force = $%t\r\n", req.Force))
	b.WriteString("$guestUser = " + psQuote(req.GuestUser) + "\r\n")
	b.WriteString("$secure = ConvertTo-SecureString " + psQuote(req.GuestPassword) + " -AsPlainText -Force\r\n")
	b.WriteString("$cred = New-Object System.Management.Automation.PSCredential($guestUser, $secure)\r\n")
	b.WriteString("try {\r\n")
	// 参数逐项传入；guest 内再拼 --signaling/--session/...，避免任何字符串插值。
	b.WriteString("    $result = Invoke-Command -VMName $vmName -Credential $cred -ErrorAction Stop -ArgumentList $agentExe, $sessionNo, $signalingUrl, $agentToken, $width, $height, $fps, $bitrate, $force -ScriptBlock {\r\n")
	b.WriteString("        param($exe, $sid, $signaling, $token, $width, $height, $fps, $bitrate, $force)\r\n")
	b.WriteString("        if (-not (Test-Path -LiteralPath $exe)) { throw ('cg-agent not found: ' + $exe) }\r\n")
	b.WriteString("        $agentArgs = @('--signaling', $signaling, '--session', $sid, '--token', $token, '--width', [string]$width, '--height', [string]$height, '--fps', [string]$fps, '--bitrate', [string]$bitrate)\r\n")
	b.WriteString("        $exeName = Split-Path -Leaf $exe\r\n")
	// 只匹配 --session <sessionNo>，避免 token/日志中恰好包含同一串时误判。
	b.WriteString("        $sessionPattern = '--session\\s+\"?(' + [regex]::Escape($sid) + ')\"?(\\s|$)'\r\n")
	b.WriteString("        $agents = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object { $_.Name -eq $exeName })\r\n")
	b.WriteString("        $current = $null\r\n")
	b.WriteString("        foreach ($proc in $agents) {\r\n")
	b.WriteString("            if ($proc.CommandLine -and $proc.CommandLine -match $sessionPattern) { $current = $proc; break }\r\n")
	b.WriteString("        }\r\n")
	b.WriteString("        if ($null -ne $current -and -not $force) {\r\n")
	b.WriteString("            Write-Output ('already|' + $current.ProcessId)\r\n")
	b.WriteString("            return\r\n")
	b.WriteString("        }\r\n")
	b.WriteString("        if ($force -and $agents.Count -gt 0) {\r\n")
	b.WriteString("            foreach ($proc in $agents) { Stop-Process -Id $proc.ProcessId -Force -ErrorAction Stop }\r\n")
	b.WriteString("            $deadline = (Get-Date).AddSeconds(5)\r\n")
	b.WriteString("            while ((Get-Date) -lt $deadline) {\r\n")
	b.WriteString("                $agents = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object { $_.Name -eq $exeName })\r\n")
	b.WriteString("                if ($agents.Count -eq 0) { break }\r\n")
	b.WriteString("                Start-Sleep -Milliseconds 200\r\n")
	b.WriteString("            }\r\n")
	b.WriteString("            if ($agents.Count -gt 0) { throw ('old cg-agent did not exit in 5s') }\r\n")
	b.WriteString("        }\r\n")
	b.WriteString("        $proc = Start-Process -FilePath $exe -ArgumentList $agentArgs -WorkingDirectory (Split-Path -Parent $exe) -PassThru -ErrorAction Stop\r\n")
	b.WriteString("        Start-Sleep -Milliseconds 800\r\n")
	b.WriteString("        $proc.Refresh()\r\n")
	b.WriteString("        if ($proc.HasExited) { throw ('cg-agent exited immediately, exit code ' + $proc.ExitCode) }\r\n")
	b.WriteString("        Write-Output ('started|' + $proc.Id)\r\n")
	b.WriteString("    }\r\n")
	b.WriteString("    Write-Output $result\r\n")
	b.WriteString("}\r\n")
	b.WriteString(failBlock(""))
	return b.String()
}

// scriptValidateSessionDisk 删除 L2 前校验：必须是 Differencing、有 ParentPath 且父盘存在。
// 防止路径配置错误时误删基础镜像/系统盘，或把 VM 留在缺盘状态。
func scriptValidateSessionDisk(diskPath string) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$disk = " + psQuote(diskPath) + "\r\n")
	b.WriteString("if (-not (Test-Path -LiteralPath $disk)) { throw ('Session differencing disk not found: ' + $disk) }\r\n")
	b.WriteString("$vhd = Get-VHD -Path $disk -ErrorAction Stop\r\n")
	b.WriteString("$vhdType = [string]$vhd.VhdType\r\n")
	b.WriteString("if ($vhdType -ne 'Differencing') { throw ('Refusing to delete disk because VhdType is not Differencing: VhdType=' + $vhdType + ', Path=' + $disk) }\r\n")
	b.WriteString("$parent = [string]$vhd.ParentPath\r\n")
	b.WriteString("if ([string]::IsNullOrWhiteSpace($parent)) { throw ('Differencing disk has no ParentPath: ' + $disk) }\r\n")
	b.WriteString("if ($parent -eq $disk) { throw ('Differencing disk parent equals itself: ' + $disk) }\r\n")
	b.WriteString("if (-not (Test-Path -LiteralPath $parent)) { throw ('Differencing disk parent is missing: ' + $parent + ' (disk=' + $disk + ')') }\r\n")
	b.WriteString("Write-Output ('ok|' + $parent)\r\n")
	return b.String()
}

// scriptWaitOff 在指定时间内等待虚拟机进入 Off；用于硬重置/销毁前确认磁盘已释放。
func scriptWaitOff(name string, timeoutSeconds int) string {
	var b strings.Builder
	b.WriteString(prologue)
	b.WriteString("$vmName = " + psQuote(name) + "\r\n")
	b.WriteString(fmt.Sprintf("$deadline = (Get-Date).AddSeconds(%d)\r\n", timeoutSeconds))
	b.WriteString("while ((Get-Date) -lt $deadline) {\r\n")
	b.WriteString("    $vm = Get-VM -Name $vmName -ErrorAction SilentlyContinue\r\n")
	b.WriteString("    if ($null -eq $vm -or $vm.State -eq 'Off') { Write-Output 'off'; exit 0 }\r\n")
	b.WriteString("    Start-Sleep -Milliseconds 500\r\n")
	b.WriteString("}\r\n")
	b.WriteString("throw ('VM did not reach Off state: ' + $vmName)\r\n")
	return b.String()
}
