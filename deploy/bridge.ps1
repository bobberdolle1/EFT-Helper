<#
.SYNOPSIS
    EFT Radio — Windows companion launcher and controller.
    Supports:
      1) Friend Mode (zero SSH, zero Go compiler needed with prebuilt eft-radio.exe):
         .\deploy\bridge.ps1 -PortalUrl https://...   (paste token at the secure prompt)
      2) Admin Mode (SSH AI bridge + passive EFT log/PrtScn GPS/hotkey watcher):
         .\deploy\bridge.ps1 -Destination user@host [-PortalUrl https://...]
         (also accepts positional user@host for backward compatibility with v2.0!)
      3) Operations & Diagnostics (no more silent black-box .vbs failures!):
         .\deploy\bridge.ps1 -Menu
         .\deploy\bridge.ps1 -EnableUpdates
         .\deploy\bridge.ps1 -DisableUpdates
         .\deploy\bridge.ps1 -Status
         .\deploy\bridge.ps1 -Logs [-Tail 80] [-Follow]
         .\deploy\bridge.ps1 -Stop

.DESCRIPTION
    Reads EFT logs and screenshot filenames, registers Windows global hotkeys.
    -PruneNavShots explicitly opts into deleting processed screenshots.
    No game memory reads, overlays, hooks or simulated inputs. No anti-cheat guarantees.
#>
[CmdletBinding(DefaultParameterSetName = 'Run')]
param(
    [Parameter(ParameterSetName = 'Run', Position = 0)]
    [ValidatePattern('^$|^[\w.][\w.-]*@[\w.-]+$')]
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

    [Parameter(ParameterSetName = 'Run')]
    [switch]$AutoUpdate,

    [Parameter(ParameterSetName = 'Updates', Mandatory = $true)]
    [switch]$EnableUpdates,

    [Parameter(ParameterSetName = 'Manual', Mandatory = $true)]
    [switch]$DisableUpdates,

    [Parameter(ParameterSetName = 'Menu', Mandatory = $true)]
    [switch]$Menu,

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

. (Join-Path $PSScriptRoot 'radio-update.ps1')
$logFile      = Join-Path $folder 'radio.log'
$stderrLog    = Join-Path $folder 'radio-stderr.log'
$launcherBat  = Join-Path $folder 'run-radio.cmd'
$metaFile     = Join-Path $folder 'radio-config.json'
$startup      = [Environment]::GetFolderPath('Startup')
$startupVbs   = Join-Path $startup 'EFT Radio.vbs'
$startupLink  = Join-Path $startup 'EFT Radio.lnk'
$manifestFile = Join-Path $PSScriptRoot 'eft-radio-release.txt'
$updateSource = Join-Path $PSScriptRoot 'radio-update.ps1'
$voiceFile = Join-Path $folder 'voice-enabled'
$talkFile = Join-Path $folder 'talk-enabled'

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
    if ($RemoveAutostart) {
        # The previous .cmd could contain a plaintext bearer token.
        foreach ($file in @($startupLink, $startupVbs, $launcherBat, $launcher, $profileFile, $updater, $readyFile, $voiceFile, $talkFile)) {
            if (Test-Path -LiteralPath $file) { Remove-Item -LiteralPath $file -Force }
        }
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
    Write-Host "  Updates : $(if (Test-Path -LiteralPath $updater) { 'automatic' } else { 'manual' })"
    if (Test-Path -LiteralPath $readyFile) {
        Write-Host "  Last ready (PID version): $([IO.File]::ReadAllText($readyFile))"
    }
    $updateLog = Join-Path $folder 'radio-update.log'
    if (Test-Path -LiteralPath $updateLog) { Get-Content -LiteralPath $updateLog -Tail 1 -Encoding UTF8 }
    Write-Host "  Autostart: $(if (Test-Path -LiteralPath $startupLink) { 'enabled' } elseif (Test-Path -LiteralPath $startupVbs) { 'legacy (re-run setup)' } else { 'disabled' })"

    if (Test-Path -LiteralPath $metaFile) {
        try {
            $meta = Get-Content -LiteralPath $metaFile -Raw -Encoding UTF8 | ConvertFrom-Json
            Write-Host "  Mode    : $($meta.mode)"
            if ($meta.portalUrl) { Write-Host "  Portal  : $($meta.portalUrl)" }
            if ($meta.destination) { Write-Host "  SSH     : $($meta.destination)" }
            Write-Host "  Hotkeys : $(if ($meta.hotkeys) { 'Ctrl+Alt+1..7 ON' } else { 'OFF' }) | PruneShots: $($meta.pruneNavShots) | Backfill: $($meta.backfill)"
            Write-Host "  AI talk : $(if ([IO.File]::Exists($talkFile)) { 'push to talk (7)' } else { 'off' })"
            Write-Host "  Voice   : $(if ([IO.File]::Exists($voiceFile)) { 'push to talk (6)' } else { 'off' })"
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
    if ($ExplicitPath) {
        $candidates += $ExplicitPath
    } else {
        $candidates += (Join-Path $PSScriptRoot 'eft-radio.exe')
        $candidates += (Join-Path $PSScriptRoot '..\dist\eft-radio.exe')
        $candidates += $exe
    }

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

# This block is also the entire UTF-8 startup script. Arguments and user paths
# are data, never interpolated into shell commands or saved in the shortcut.
$launch = {
    param($settings, [bool]$interactive = $false)
    $ErrorActionPreference = 'Stop'
    $folder = Join-Path $env:LOCALAPPDATA 'EftShtab'
    $exe = Join-Path $folder 'eft-radio.exe'
    if ($null -eq $settings) {
        $cipher = Get-Content -LiteralPath (Join-Path $folder 'radio-settings.dpapi') -Raw -Encoding UTF8
        $secure = ConvertTo-SecureString -String $cipher.Trim()
        $settings = [System.Net.NetworkCredential]::new('', $secure).Password | ConvertFrom-Json
    }
    $arguments = @('radio')
    if ($settings.EFT_SSH_HOST) { $arguments = @('bridge', $settings.EFT_SSH_HOST) }
    $saved = @{}
    try {
        foreach ($entry in $settings.PSObject.Properties) {
            $saved[$entry.Name] = [Environment]::GetEnvironmentVariable($entry.Name)
            [Environment]::SetEnvironmentVariable($entry.Name, $entry.Value)
        }
        if ($interactive) {
            & $exe @arguments
            return $LASTEXITCODE
        }
        Start-Process -FilePath $exe -ArgumentList $arguments -WorkingDirectory $folder -WindowStyle Hidden `
            -RedirectStandardError (Join-Path $folder 'radio-stderr.log')
    } finally {
        foreach ($key in $saved.Keys) { [Environment]::SetEnvironmentVariable($key, $saved[$key]) }
    }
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

if ($Menu) {
    Write-Host 'ШТАБ  /  РАЦИЯ ДЛЯ WINDOWS' -ForegroundColor Cyan
    Write-Host "Автообновление: $(if ([IO.File]::Exists($updater)) { 'включено' } else { 'выключено' })"
    Write-Host 'Проверка подписанных версий с GitHub каждые 6 часов. Только при закрытой игре.'
    if ([IO.File]::Exists($profileFile)) {
        Write-Host '1  Обновить и включить автообновление, сохранив токен'
        Write-Host '2  Отключить автообновление'
    }
    Write-Host '3  Подключить ПК по новому токену из Telegram (/radio new)'
    Write-Host '4  Быстрая справка без ИИ · Ctrl+Alt+6'
    Write-Host "5  Разговор с ИИ · Ctrl+Alt+7 · $(if ([IO.File]::Exists($talkFile)) { 'отключить' } else { 'включить' })"
    Write-Host '0  Выйти без изменений'
    switch (Read-Host 'Выберите действие') {
        '1' { $EnableUpdates = $true }
        '2' { $DisableUpdates = $true }
        '5' {
            if ([IO.File]::Exists($talkFile)) {
                [IO.File]::Delete($talkFile)
                Write-Host 'Разговор с ИИ выключен. Быстрая справка не изменилась.'
                exit 0
            }
            Write-Host 'Удерживай 7 после Ctrl+Alt+7 до 18 секунд. Штаб распознаёт звук без сохранения.'
            Write-Host 'Текст и контекст рейда получит ИИ через OMP. При сбое Gemini получит вопрос, свои прошлые реплики и публичные справки. Не диктуй секреты.'
            if ((Read-Host '1 — разрешить, 0 — выход') -eq '1') {
                New-Item -Path $folder -ItemType Directory -Force | Out-Null
                [IO.File]::WriteAllText($talkFile, '1')
                Write-Host 'Разговор с ИИ включён. Скажи «Повтори» или «Новый разговор» для управления диалогом.'
            }
            exit 0
        }
        '4' {
            if ([IO.File]::Exists($voiceFile)) {
                [IO.File]::Delete($voiceFile)
                Write-Host 'Голосовой канал выключен. Для повторного включения потребуется разрешение.'
                exit 0
            }
            Write-Host 'Удерживайте 6 после Ctrl+Alt+6 и спросите: «Куда идти дальше?», «Какой выход?» или «Что собрать?»'
            Write-Host 'Только при удержании клавиши до 6 секунд звука отправляются в ваш Штаб. Запись не сохраняется.'
            if ((Read-Host '1 — разрешить, 0 — выход') -eq '1') {
                New-Item -Path $folder -ItemType Directory -Force | Out-Null
                [IO.File]::WriteAllText($voiceFile, '1')
                Write-Host 'Голосовой канал включён.'
            }
            exit 0
        }
        '3' {
            $PortalUrl = 'https://eft.blackwellhub.xyz'
            Write-Host "Адрес: $PortalUrl"
            switch (Read-Host 'Обновлять автоматически? 1 — да, 2 — нет, 0 — выход') {
                '1' { $AutoUpdate = $true }
                '2' { $AutoUpdate = $false }
                default { exit 0 }
            }
        }
        default { exit 0 }
    }
}

New-Item -Path $folder -ItemType Directory -Force | Out-Null
if ($Stop -or $DisableUpdates) {
    $lock = Lock-RadioInstall
    try {
        if ($Stop) {
            Stop-EftRadio -RemoveAutostart
        } else {
            [IO.File]::Delete($updater)
            Write-Host 'Автообновление отключено. Рация работает как раньше.'
        }
    } finally { $lock.Dispose() }
    exit 0
}

if (Test-EftRunning) { throw 'Сначала закройте Escape from Tarkov. Рация не изменена.' }
if ($EnableUpdates) {
    if (![IO.File]::Exists($profileFile) -or ![IO.File]::Exists($launcher) -or ![IO.File]::Exists($exe)) {
        throw 'Нет сохранённого профиля. Выберите пункт 3, чтобы подключить ПК.'
    }
    $release = Read-RadioManifest ([IO.File]::ReadAllText($manifestFile))
    $lock = Lock-RadioInstall
    $stage = Join-Path $folder 'radio-bootstrap.tmp'
    try {
        if ([IO.File]::Exists($readyFile) -and [IO.File]::ReadAllText($readyFile) -match '^\d+ ([0-9.]+)$' -and [version]$Matches[1] -gt $release.Version) {
            throw 'На ПК уже установлена более новая версия. Скачайте свежий архив.'
        }
        [IO.File]::Copy((Join-Path $PSScriptRoot 'eft-radio.exe'), $stage, $true)
        Assert-RadioHash $release $stage
        $restart = (Get-FileHash -LiteralPath $exe).Hash -ne $release.Hash -or !(Get-EftRadioProcesses)
        [IO.File]::WriteAllBytes($updater, [IO.File]::ReadAllBytes($updateSource))
        if ($restart) { Install-RadioRelease $release $stage 0 }
        [IO.File]::Delete($rejected)
        Write-Host "Рация $($release.Version) · автообновление включено. Токен и настройки сохранены." -ForegroundColor Green
    } finally {
        try { [IO.File]::Delete($stage) } finally { $lock.Dispose() }
    }
    exit 0
}

# --- Validate run mode ---
if ($AutoUpdate -and ($Foreground -or $NoAutostart)) {
    throw 'Auto-update requires a background installation with a saved profile.'
}

$hasSSH    = -not [string]::IsNullOrWhiteSpace($Destination)
$hasPortal = -not [string]::IsNullOrWhiteSpace($PortalUrl)

if (-not $hasPortal -and $Token) { throw 'Specify -PortalUrl together with -Token.' }
if (-not $hasSSH -and -not $hasPortal) {
    throw 'Specify -PortalUrl https://your-portal or -Destination user@host. Diagnostics: -Status | -Logs | -Stop'
}
if ($hasPortal) {
    $PortalUrl = $PortalUrl.Trim().TrimEnd('/')
    $uri = $null
    if (-not [Uri]::TryCreate($PortalUrl, [UriKind]::Absolute, [ref]$uri) -or
        $uri.Scheme -notin @('http','https') -or -not $uri.Host -or $uri.UserInfo -or
        $uri.Query -or $uri.Fragment -or $PortalUrl -match '[\\\s?#]') {
        throw 'Invalid -PortalUrl. Use the portal base URL without credentials, parameters or a login code.'
    }
    if ($uri.Scheme -eq 'http' -and -not $uri.IsLoopback) {
        if ($uri.Host -notmatch '^(10\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.)' -or
            $uri.HostNameType -ne [UriHostNameType]::IPv4) {
            throw 'Use HTTPS outside a private network.'
        }
        Write-Warning 'HTTP does not encrypt the token. Use it only on a trusted LAN.'
    }
    if (-not $Token) {
        $secret = Read-Host 'Вставь личный токен рации' -AsSecureString
        $Token = [System.Net.NetworkCredential]::new('', $secret).Password
    }
    $Token = $Token.Trim()
    if (-not $Token -or $Token -match '[^\x21-\x7e]') { throw 'Invalid radio token.' }
}

$mode = if ($hasSSH -and $hasPortal) { 'admin+http' } elseif ($hasSSH) { 'admin-ssh' } else { 'friend-http' }
$sourceExe = Resolve-BinarySource -ExplicitPath $BinaryPath

if ($Menu -or $AutoUpdate -or [IO.File]::Exists($manifestFile)) {
    Assert-RadioHash (Read-RadioManifest ([IO.File]::ReadAllText($manifestFile))) $sourceExe
}
function Install-EftRadio {
    if (Test-EftRunning) { throw 'Сначала закройте Escape from Tarkov.' }
    Stop-EftRadio -RemoveAutostart

    if ($sourceExe -ne $exe) {
        Copy-Item -LiteralPath $sourceExe -Destination $exe -Force
    }
    $meta | ConvertTo-Json -Depth 3 | Set-Content -LiteralPath $metaFile -Encoding UTF8
    if ($NoAutostart) { return }
    # DPAPI binds both the token and its destination to this Windows user.
    $json = $settings | ConvertTo-Json -Compress
    $secure = ConvertTo-SecureString -String $json -AsPlainText -Force
    ConvertFrom-SecureString $secure | Set-Content -LiteralPath $profileFile -Encoding UTF8
    [IO.File]::WriteAllText($launcher, $launch.ToString(), [Text.UTF8Encoding]::new($true))
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut($startupLink)
    $link.TargetPath = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
    $link.WorkingDirectory = $folder
    $link.Arguments = '-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy RemoteSigned -File "' + $launcher + '"'
    $link.WindowStyle = 7
    $link.Save()
    if ($AutoUpdate) {
        [IO.File]::WriteAllBytes($updater, [IO.File]::ReadAllBytes($updateSource))
        Write-Host 'Автообновление включено.' -ForegroundColor Green
    }
}

# Resolve overrides before changing the working directory for startup.
if ($LogsDir) { $LogsDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($LogsDir) }
if ($ScreenshotsDir) { $ScreenshotsDir = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($ScreenshotsDir) }
$settings = [pscustomobject]@{
    'BOT_TOKEN'           = ''
    'ADMIN_IDS'           = ''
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
$installLock = Lock-RadioInstall
try { Install-EftRadio } finally { $installLock.Dispose() }

if ($Foreground) {
    Write-Host "[eft-radio] Starting in foreground ($mode)..." -ForegroundColor Cyan
    exit (& $launch $settings $true)
}

& $launch $settings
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
    Write-Host '[eft-radio] Ctrl+Alt+1 Машина уехала | 2 ООН враждебна | 3 Погиб | 4 Сбор | 5 План Б | 6 Справка | 7 Разговор с ИИ (с разрешения)' -ForegroundColor Cyan
}
Write-Host '[eft-radio] Controls : .\deploy\bridge.ps1 -Status | -Logs -Follow | -Stop' -ForegroundColor DarkGray
