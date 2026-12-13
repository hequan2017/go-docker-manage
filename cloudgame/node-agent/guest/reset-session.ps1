#Requires -RunAsAdministrator
<#
.SYNOPSIS
    Guest-side soft reset for one cloud-gaming session (run inside the VM).

.DESCRIPTION
    Invoked by the Windows host node-agent through PowerShell Direct:
      Invoke-Command -VMName <vm> -Credential <cred> -ScriptBlock {
          & powershell.exe -NoProfile -ExecutionPolicy Bypass -File C:\cg\reset-session.ps1 -SessionId <id>
      }

    It only performs a fixed whitelist of cleanup steps and never accepts arbitrary commands.
    Exit code 0 means the VM can be returned to the ready pool; non-zero makes the host
    fall back to a hard reset (power off, delete L2, recreate L2, boot).

    The hard reset already removes the L2 session disk, so this script intentionally does
    not touch drivers or the registry.
.PARAMETER SessionId
    Session identifier passed by the host; used for logging only.
.PARAMETER ProcessWhitelist
    Process names to close/force-kill before reusing the VM. Adjust per game.
.PARAMETER CleanDownloads
    Also delete files in the current user's Downloads directory (default off).
#>
[CmdletBinding()]
param(
    [string]$SessionId = "",
    [string[]]$ProcessWhitelist = @(
        "GenshinImpact", "YuanShen", "StarRail", "ZenlessZoneZero",
        "LeagueClient", "LeagueClientUx", "League of Legends",
        "valorant", "VALORANT-Win64-Shipping", "csgo", "cs2",
        "steam", "steamwebhelper", "EpicGamesLauncher", "Battle.net",
        "WeGame", "wegame", "QQMusic", "chrome", "msedge"
    ),
    [string]$AgentServiceName = "cg-agent",
    [string]$AgentTaskName = "cg-agent",
    [string]$MarkerPath = "C:\cg\reset-ok.json",
    [string]$LogPath = "C:\cg\logs\reset-session.log",
    [switch]$CleanDownloads,
    [bool]$RestartExplorer = $true
)

$ErrorActionPreference = "Continue"
$start = Get-Date
$steps = New-Object System.Collections.Generic.List[string]

function Write-ResetLog {
    param([string]$Message)
    try {
        $dir = Split-Path -Parent $LogPath
        if (-not (Test-Path -LiteralPath $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
        $line = '{0} [{1}] {2}' -f (Get-Date).ToString('o'), $SessionId, $Message
        Add-Content -LiteralPath $LogPath -Value $line -Encoding UTF8 -ErrorAction SilentlyContinue
    } catch { }
}

function Add-Step {
    param([string]$Message)
    $steps.Add($Message)
    Write-ResetLog $Message
}

Add-Step ('soft reset start, session=' + $SessionId)

# 1. Close game/platform/browser windows gracefully, then force-kill leftovers.
foreach ($name in $ProcessWhitelist) {
    Get-Process -Name $name -ErrorAction SilentlyContinue | ForEach-Object {
        try { $_.CloseMainWindow() | Out-Null } catch { }
    }
}
Start-Sleep -Seconds 2
foreach ($name in $ProcessWhitelist) {
    Get-Process -Name $name -ErrorAction SilentlyContinue | ForEach-Object {
        try { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue } catch { }
    }
}
Add-Step 'game processes stopped'

# 2. Stop cg-agent (service preferred, then scheduled task/process).
$agentService = Get-Service -Name $AgentServiceName -ErrorAction SilentlyContinue
if ($null -ne $agentService) {
    try { Stop-Service -Name $AgentServiceName -Force -ErrorAction SilentlyContinue } catch { }
}
try { Stop-ScheduledTask -TaskName $AgentTaskName -ErrorAction SilentlyContinue } catch { }
Get-Process -Name 'cg-agent' -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
Add-Step 'cg-agent stopped'

# 3. Clean temp directories, recycle bin and optionally Downloads.
$tempDirs = @($env:TEMP, (Join-Path $env:LOCALAPPDATA 'Temp')) | Where-Object { $_ -and (Test-Path -LiteralPath $_) }
foreach ($dir in $tempDirs) {
    Get-ChildItem -LiteralPath $dir -Force -ErrorAction SilentlyContinue |
        Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
}
try { Clear-RecycleBin -Force -ErrorAction SilentlyContinue } catch { }
if ($CleanDownloads) {
    $downloads = Join-Path $env:USERPROFILE 'Downloads'
    if (Test-Path -LiteralPath $downloads) {
        Get-ChildItem -LiteralPath $downloads -Force -ErrorAction SilentlyContinue |
            Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
    }
}
Add-Step 'temp files cleaned'

# 4. Best-effort display reset. HDR/refresh-rate reset belongs to the guest agent
#    because it needs a logged-in interactive session; skip silently when unavailable.
$displayReset = Get-Command Set-DisplayResolution -ErrorAction SilentlyContinue
if ($null -ne $displayReset) {
    try { Set-DisplayResolution -Width 1920 -Height 1080 -Force -ErrorAction SilentlyContinue } catch { }
    Add-Step 'display reset attempted'
} else {
    Add-Step 'display reset skipped (no Set-DisplayResolution)'
}

# 5. Restart explorer to clear shell/UI state (optional).
if ($RestartExplorer) {
    Stop-Process -Name explorer -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 800
    Start-Process -FilePath 'explorer.exe' -ErrorAction SilentlyContinue
    Add-Step 'explorer restarted'
}

# 6. Start cg-agent again.
$agentStarted = $false
$agentTask = Get-ScheduledTask -TaskName $AgentTaskName -ErrorAction SilentlyContinue
$agentExpected = ($null -ne $agentService) -or ($null -ne $agentTask)
if ($null -ne $agentService) {
    try {
        Start-Service -Name $AgentServiceName -ErrorAction Stop
        $agentStarted = $true
    } catch {
        Write-ResetLog ('start service failed: ' + $_.Exception.Message)
    }
}
if (-not $agentStarted) {
    if ($null -ne $agentTask) {
        try {
            Start-ScheduledTask -TaskName $AgentTaskName -ErrorAction Stop
            $agentStarted = $true
        } catch {
            Write-ResetLog ('start scheduled task failed: ' + $_.Exception.Message)
        }
    }
}
if (-not $agentStarted) {
    # The image may start the agent from another mechanism; log but do not fail the reset.
    Write-ResetLog 'cg-agent service/task not found, skip auto start'
}
Add-Step 'cg-agent start attempted'

# 7. Write reset marker for the host/console collector.
$end = Get-Date
$durationMs = [int]($end - $start).TotalMilliseconds
$marker = [pscustomobject]@{
    sessionId = $SessionId
    ok = ($agentStarted -or (-not $agentExpected))
    startedAt = $start.ToString('o')
    endedAt = $end.ToString('o')
    durationMs = $durationMs
    steps = $steps
}
try {
    $markerDir = Split-Path -Parent $MarkerPath
    if (-not (Test-Path -LiteralPath $markerDir)) { New-Item -ItemType Directory -Path $markerDir -Force | Out-Null }
    $marker | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath $MarkerPath -Encoding UTF8 -Force
} catch {
    Write-ResetLog ('write marker failed: ' + $_.Exception.Message)
    exit 1
}

Write-ResetLog ('soft reset done in ' + $durationMs + ' ms')
if ($agentExpected -and -not $agentStarted) {
    Write-ResetLog 'cg-agent was expected but failed to start, ask host for hard reset'
    exit 1
}
exit 0
