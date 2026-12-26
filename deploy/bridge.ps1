<#
.SYNOPSIS
    EFT Radio (v2.1) — 100% BattlEye-safe Windows Companion launcher & controller.
    Supports:
      1) Friend Mode (zero SSH, zero Go compiler needed with prebuilt eft-radio.exe):
         .\deploy\bridge.ps1 -PortalUrl https://... -Token <radio-token>
      2) Admin Mode (SSH AI bridge + passive EFT log/PrtScn GPS/hotkey watcher):
         .\deploy\bridge.ps1 -Destination user@host [-PortalUrl https://... -Token <radio-token>]
         (also accepts positional user@host for backward compatibility with v2.0!)
      3) Operations & Diagnostics (no more silent black-box .vbs failures!):
         .\deploy\bridge.ps1 -Status
         .\deploy\bridge.ps1 -Logs [-Tail 80] [-Follow]
         .\deploy\bridge.ps1 -Stop

.DESCRIPTION
    Strictly passive & ToS-safe: reads EFT Logs/ and Screenshots/ read-only and registers
    standard Windows global hotkeys (Ctrl+Alt+1..5). Zero memory reads, zero overlays,
    zero hooks, zero simulated inputs.
#>
[CmdletBinding(DefaultParameterSetName = 'Run')]
param(
    [Parameter(ParameterSetName = 'Run', Position = 0)]
    [ValidatePattern('^$|^[\w.-]+@[\w.-]+$')]
    [string]$Destination = '',

    [Parameter(ParameterSetName = 'Run')]
    [string]$PortalUrl = '',

    [Parameter(ParameterSetName = 'Run')]
    [string]$Token = '',

    [Parameter(ParameterSetName = 'Run')]
    [string]$LogsDir = '',

    [Parameter(ParameterSetName = 'Run')]
    [string]$ScreenshotsDir = '',

    [Parameter(ParameterSetName = 'Run')]
    [string]$BinaryPath = '',

    [Parameter(ParameterSetName = 'Run')]
    [switch]$Backfill,

    [Parameter(ParameterSetName = 'Run')]
    [switch]$PruneNavShots,

    [Parameter(ParameterSetName = 'Run')]
    [switch]$NoHotkeys,

    [Parameter(ParameterSetName = 'Run')]
    [switch]$NoBeep,

    [Parameter(ParameterSetName = 'Run')]
    [switch]$NoAutostart,

    [Parameter(ParameterSetName = 'Run')]
    [switch]$Foreground,

    [Parameter(ParameterSetName = 'Status', Mandatory = $true)]
    [switch]$Status,

    [Parameter(ParameterSetName = 'Logs', Mandatory = $true)]
    [switch]$Logs,

    [Parameter(ParameterSetName = 'Logs')]
    [int]$Tail = 60,

    [Parameter(ParameterSetName = 'Logs')]
    [switch]$Follow,

    [Parameter(ParameterSetName = 'Stop', Mandatory = $true)]
    [switch]$Stop
)

$ErrorActionPreference = 'Stop'

$folder       = Join-Path $env:LOCALAPPDATA 'EftShtab'
$exe          = Join-Path $folder 'eft-radio.exe'
$logFile      = Join-Path $folder 'radio.log'
$stderrLog    = Join-Path $folder 'radio-stderr.log'
$launcherBat  = Join-Path $folder 'run-radio.cmd'
$metaFile     = Join-Path $folder 'radio-config.json'
$startupVbs   = Join-Path ([Environment]::GetFolderPath('Startup')) 'EFT Radio.vbs'

function Get-EftRadioProcesses {
    Get-Process -Name 'eft-radio' -ErrorAction SilentlyContinue | Where-Object {
        try { $_.Path -eq $exe } catch { $true }
    }
}

function Stop-EftRadio {
    param([switch]$RemoveAutostart)
    $procs = @(Get-EftRadioProcesses)
    if ($procs.Count -eq 0) {
        Write-Host '[eft-radio] No running eft-radio.exe process found.' -ForegroundColor Yellow
    } else {
        foreach ($p in $procs) {
            Write-Host "[eft-radio] Stopping PID $($p.Id)..." -ForegroundColor Cyan
            $p.Kill()
            if (-not $p.WaitForExit(5000)) {
                throw "eft-radio.exe (PID $($p.Id)) did not exit within 5 seconds"
            }
        }
        Write-Host '[eft-radio] Stopped.' -ForegroundColor Green
    }
    if ($RemoveAutostart -and (Test-Path -LiteralPath $startupVbs)) {
        Remove-Item -LiteralPath $startupVbs -Force
        Write-Host "[eft-radio] Removed Startup launcher: $startupVbs" -ForegroundColor DarkGray
    }
}

function Show-EftRadioStatus {
    $procs = @(Get-EftRadioProcesses)
    Write-Host '=== EFT Radio Companion Status ===' -ForegroundColor Cyan
    if ($procs.Count -gt 0) {
        foreach ($p in $procs) {
            $mb = [math]::Round($p.WorkingSet64 / 1MB, 1)
            $started = try { $p.StartTime.ToString('yyyy-MM-dd HH:mm:ss') } catch { 'unknown' }
            Write-Host "  Process : RUNNING (PID $($p.Id), RAM ${mb} MB, started $started)" -ForegroundColor Green
        }
    } else {
        Write-Host '  Process : STOPPED' -ForegroundColor Red
    }

    Write-Host "  Binary  : $exe ($(if (Test-Path -LiteralPath $exe) { 'present' } else { 'missing' }))"
    Write-Host "  Autostart: $(if (Test-Path -LiteralPath $startupVbs) { "enabled ($startupVbs)" } else { 'disabled' })"

    if (Test-Path -LiteralPath $metaFile) {
        try {
            $meta = Get-Content -LiteralPath $metaFile -Raw | ConvertFrom-Json
            Write-Host "  Mode    : $($meta.mode)"
            if ($meta.portalUrl) { Write-Host "  Portal  : $($meta.portalUrl)" }
            if ($meta.destination) { Write-Host "  SSH     : $($meta.destination)" }
            Write-Host "  Hotkeys : $(if ($meta.hotkeys) { 'Ctrl+Alt+1..5 ON' } else { 'OFF' }) | PruneShots: $($meta.pruneNavShots) | Backfill: $($meta.backfill)"
            Write-Host "  Updated : $($meta.updatedAt)"
        } catch {
            Write-Host "  Config  : unreadable ($($_.Exception.Message))" -ForegroundColor Yellow
        }
    } else {
        Write-Host '  Config  : not configured yet' -ForegroundColor Yellow
    }

    if (Test-Path -LiteralPath $logFile) {
        $info = Get-Item -LiteralPath $logFile
        $kb = [math]::Round($info.Length / 1KB, 1)
        Write-Host "  Log     : $logFile (${kb} KB, last write $($info.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss')))"
        Write-Host '--- Recent log lines ---' -ForegroundColor DarkGray
        Get-Content -LiteralPath $logFile -Tail 8 -Encoding UTF8 -ErrorAction SilentlyContinue
    } else {
        Write-Host "  Log     : $logFile (not created yet)" -ForegroundColor Yellow
    }
}

function Show-EftRadioLogs {
    param([int]$Lines = 60, [switch]$Wait)
    if (-not (Test-Path -LiteralPath $logFile)) {
        Write-Host "[eft-radio] Log file not found yet: $logFile" -ForegroundColor Yellow
        Write-Host '[eft-radio] Run with -Status to verify whether eft-radio.exe is running.' -ForegroundColor DarkGray
        return
    }
    if ($Wait) {
        Write-Host "[eft-radio] Tailing $logFile (Ctrl+C to stop)..." -ForegroundColor Cyan
        Get-Content -LiteralPath $logFile -Tail $Lines -Encoding UTF8 -Wait
    } else {
        Get-Content -LiteralPath $logFile -Tail $Lines -Encoding UTF8
    }
}

function Resolve-BinarySource {
    param([string]$ExplicitPath)
    $candidates = @()
    if ($ExplicitPath) { $candidates += $ExplicitPath }
    if ($PSScriptRoot) {
        $candidates += (Join-Path $PSScriptRoot '..\dist\eft-radio.exe')
        $candidates += (Join-Path $PSScriptRoot 'eft-radio.exe')
    }
    $candidates += (Join-Path (Get-Location).Path 'eft-radio.exe')
    $candidates += (Join-Path (Get-Location).Path 'dist\eft-radio.exe')
    $candidates += $exe

    foreach ($c in $candidates) {
        if ($c -and (Test-Path -LiteralPath $c -PathType Leaf)) {
            return (Get-Item -LiteralPath $c).FullName
        }
    }
    throw @"
Could not find prebuilt eft-radio.exe.
Checked:
  - $($candidates -join "`n  - ")
Friends: place eft-radio.exe next to bridge.ps1 (or pass -BinaryPath path\to\eft-radio.exe).
Admins/devs: build with: go build -trimpath -ldflags="-s -w" -o dist/eft-radio.exe .
"@
}

function Format-CmdArg {
    param([string]$Value)
    if ($Value -match '[\s"&|<>^()]') {
        return '"' + $Value.Replace('"', '""') + '"'
    }
    return $Value
}

# --- Dispatch control commands ---

if ($Status) {
    Show-EftRadioStatus
    exit 0
}

if ($Logs) {
    Show-EftRadioLogs -Lines $Tail -Wait:$Follow
    exit 0
}

if ($Stop) {
    Stop-EftRadio -RemoveAutostart
    exit 0
}

# --- Validate run mode ---

$hasSSH    = -not [string]::IsNullOrWhiteSpace($Destination)
$hasPortal = -not [string]::IsNullOrWhiteSpace($PortalUrl)
$hasToken  = -not [string]::IsNullOrWhiteSpace($Token)

if ($hasPortal -xor $hasToken) {
    throw 'Friend/HTTP mode requires BOTH -PortalUrl and -Token (copy them from Web UI -> Профиль -> Рация).'
}
if (-not $hasSSH -and -not $hasPortal) {
    throw @"
Specify either:
  Friend mode (no SSH): .\deploy\bridge.ps1 -PortalUrl https://your-portal -Token <token>
  Admin mode  (SSH+AI): .\deploy\bridge.ps1 -Destination user@host [-PortalUrl https://... -Token <token>]
  Diagnostics         : .\deploy\bridge.ps1 -Status | -Logs | -Stop
"@
}
if ($hasPortal) {
    $PortalUrl = $PortalUrl.Trim().TrimEnd('/')
    if ($PortalUrl -notmatch '^https?://') {
        throw "Invalid -PortalUrl '$PortalUrl' (must start with http:// or https://)"
    }
    $Token = $Token.Trim()
}

$mode = if ($hasSSH -and $hasPortal) { 'admin+http' } elseif ($hasSSH) { 'admin-ssh' } else { 'friend-http' }
$sourceExe = Resolve-BinarySource -ExplicitPath $BinaryPath

New-Item -Path $folder -ItemType Directory -Force | Out-Null
Stop-EftRadio

if ($sourceExe -ne $exe) {
    Copy-Item -LiteralPath $sourceExe -Destination $exe -Force
}

# Build CLI arguments & env variables for eft-radio.exe
$radioFlags = [System.Collections.Generic.List[string]]::new()
if ($hasPortal) {
    $radioFlags.Add('-portal'); $radioFlags.Add($PortalUrl)
    $radioFlags.Add('-token');  $radioFlags.Add($Token)
}
if ($hasSSH) {
    $radioFlags.Add('-ssh'); $radioFlags.Add($Destination)
}
if ($LogsDir) {
    $radioFlags.Add('-logs-dir'); $radioFlags.Add($LogsDir)
}
if ($ScreenshotsDir) {
    $radioFlags.Add('-screenshots-dir'); $radioFlags.Add($ScreenshotsDir)
}
$radioFlags.Add('-log-file'); $radioFlags.Add($logFile)
if ($Backfill)      { $radioFlags.Add('-backfill') }
if ($PruneNavShots) { $radioFlags.Add('-prune-nav-shots') }
if ($NoHotkeys)     { $radioFlags.Add('-hotkeys=false') }
if ($NoBeep)        { $radioFlags.Add('-beep=false') }

# In Admin mode (`bridge user@host`), pass companion env vars alongside `bridge` so
# both the AI bridge and the passive EFT watcher run under one process.
# In Friend mode, invoke `eft-radio.exe radio ...` directly (zero SSH, zero OMP needed).
$argList = [System.Collections.Generic.List[string]]::new()
if ($hasSSH) {
    $argList.Add('bridge')
    $argList.Add($Destination)
} else {
    $argList.Add('radio')
    foreach ($f in $radioFlags) { $argList.Add($f) }
}

$envPairs = [ordered]@{
    'EFT_PORTAL_URL'      = $PortalUrl
    'EFT_RADIO_TOKEN'     = $Token
    'EFT_SSH_HOST'        = $Destination
    'EFT_LOGS_DIR'        = $LogsDir
    'EFT_SCREENSHOTS_DIR' = $ScreenshotsDir
    'EFT_RADIO_LOG'       = $logFile
    'EFT_RADIO_BACKFILL'  = $(if ($Backfill) { '1' } else { '0' })
    'EFT_PRUNE_NAV_SHOTS' = $(if ($PruneNavShots) { '1' } else { '0' })
    'EFT_RADIO_HOTKEYS'   = $(if ($NoHotkeys) { '0' } else { '1' })
    'EFT_RADIO_BEEP'      = $(if ($NoBeep) { '0' } else { '1' })
}

# Save sanitized status metadata (NEVER persist raw radio token in metadata JSON!)
$meta = [ordered]@{
    mode          = $mode
    portalUrl     = $PortalUrl
    destination   = $Destination
    hotkeys       = (-not $NoHotkeys)
    beep          = (-not $NoBeep)
    backfill      = [bool]$Backfill
    pruneNavShots = [bool]$PruneNavShots
    logsDir       = $LogsDir
    shotsDir      = $ScreenshotsDir
    updatedAt     = (Get-Date).ToString('yyyy-MM-dd HH:mm:ss')
}
$meta | ConvertTo-Json -Depth 3 | Set-Content -LiteralPath $metaFile -Encoding UTF8

# Write helper batch launcher inside %LOCALAPPDATA%\EftShtab (not in Startup directly so Startup only holds thin hidden .vbs)
$cmdLines = [System.Collections.Generic.List[string]]::new()
$cmdLines.Add('@echo off')
$cmdLines.Add('setlocal')
$cmdLines.Add('set "BOT_TOKEN="')
$cmdLines.Add('set "ADMIN_IDS="')
foreach ($k in $envPairs.Keys) {
    $val = $envPairs[$k]
    if ($null -ne $val -and $val -ne '') {
        # Escape percent signs for cmd.exe
        $safeVal = $val.Replace('%', '%%')
        $cmdLines.Add("set `"$k=$safeVal`"")
    }
}
$formattedArgs = ($argList | ForEach-Object { Format-CmdArg $_ }) -join ' '
# Redirect stdout/stderr to a separate file so cmd.exe never locks radio.log while eft-radio.exe writes/rotates it.
$cmdLines.Add("`"$exe`" $formattedArgs >> `"$stderrLog`" 2>&1")
Set-Content -LiteralPath $launcherBat -Value ($cmdLines -join "`r`n") -Encoding ASCII

# Restrict permissions on run-radio.cmd (holds bearer token) to current user only
try {
    & icacls.exe $launcherBat /inheritance:r /grant:r "${env:USERNAME}:(R,W)" | Out-Null
} catch {
    # Non-fatal on non-NTFS filesystems
}

if (-not $NoAutostart) {
    $vbCommand = 'cmd.exe /c "' + $launcherBat + '"'
    $vb = 'CreateObject("WScript.Shell").Run "' + $vbCommand.Replace('"', '""') + '", 0, False'
    Set-Content -LiteralPath $startupVbs -Value $vb -Encoding Unicode
}

# Clear sensitive server vars from current process before launch
Remove-Item Env:BOT_TOKEN, Env:ADMIN_IDS -ErrorAction SilentlyContinue

if ($Foreground) {
    Write-Host "[eft-radio] Starting in foreground ($mode)..." -ForegroundColor Cyan
    foreach ($k in $envPairs.Keys) {
        if ($envPairs[$k]) {
            Set-Item -Path "Env:$k" -Value $envPairs[$k]
        }
    }
    & $exe @argList
    exit $LASTEXITCODE
}

# Start detached hidden launcher and verify it stays alive (never fail silently!)
Start-Process -FilePath 'cmd.exe' -ArgumentList @('/c', "`"$launcherBat`"") -WindowStyle Hidden
Start-Sleep -Milliseconds 1200

$running = @(Get-EftRadioProcesses)
if ($running.Count -eq 0) {
    Write-Host '[eft-radio] ERROR: eft-radio.exe exited immediately after launch!' -ForegroundColor Red
    if (Test-Path -LiteralPath $stderrLog) {
        Write-Host '--- Tail of radio-stderr.log ---' -ForegroundColor Yellow
        Get-Content -LiteralPath $stderrLog -Tail 25 -Encoding UTF8
    }
    if (Test-Path -LiteralPath $logFile) {
        Write-Host '--- Tail of radio.log ---' -ForegroundColor Yellow
        Get-Content -LiteralPath $logFile -Tail 25 -Encoding UTF8
    }
    exit 1
}

Write-Host "[eft-radio] Started ($mode) PID=$($running[0].Id)" -ForegroundColor Green
Write-Host "[eft-radio] Log file : $logFile"
if (-not $NoHotkeys) {
    Write-Host '[eft-radio] Hotkeys  : Ctrl+Alt+1 Машина уехала | 2 ООН враждебна | 3 Погиб | 4 Точка сбора | 5 План Б' -ForegroundColor Cyan
}
Write-Host '[eft-radio] Controls : .\deploy\bridge.ps1 -Status | -Logs -Follow | -Stop' -ForegroundColor DarkGray
