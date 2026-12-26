# Installed only by explicit opt-in. The network supplies data and a signed
# Windows executable, never PowerShell, command arguments or a download URL.
param([int]$RadioPID, [version]$CurrentVersion)

$ErrorActionPreference = 'Stop'
$folder = Join-Path $env:LOCALAPPDATA 'EftShtab'
$exe = Join-Path $folder 'eft-radio.exe'
$launcher = Join-Path $folder 'run-radio.ps1'
$profileFile = Join-Path $folder 'radio-settings.dpapi'
$updater = Join-Path $folder 'radio-update.ps1'
$readyFile = Join-Path $folder 'radio-ready'
$rejected = Join-Path $folder 'radio-rejected.sha256'

function Get-EftRadioProcesses {
    Get-Process -Name 'eft-radio' -ErrorAction SilentlyContinue | Where-Object {
        try { $_.Path -eq $exe } catch { $false }
    }
}

function Test-EftRunning {
    return [bool]([Diagnostics.Process]::GetProcessesByName('EscapeFromTarkov').Length -or
        [Diagnostics.Process]::GetProcessesByName('EscapeFromTarkov_BE').Length)
}

function Lock-RadioInstall {
    [IO.File]::Open((Join-Path $folder 'radio-update.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
}

function Read-RadioManifest([string]$Text) {
    $public = '<RSAKeyValue><Modulus>pzfpkxOduDhjYDJjkSPSsS0pN1pBdy11gefDk4k3/e0w9ha6qPh6eX08O6eKSYkt7FfI/7rB2hJKPcFYHUlwdzhGp4NCMWT9QNTPjAYlzHPRyCJ6AwFPJuDUxqkU1v8n7jadggyb+2kfE6Y/ZxtcHYmC/6iHaxDKJyU4uxP/DRPlXaTBPTH1ZYDj6sokwwHSDY2kRH4dXNsyOzAKg6EcoIBpxk4mqyzL/7f4sQ48NalD7GXPzpcphmdoDY0o5/M92uydrtJtyRpBHeGvHcsOifWruWSKEP3qZcgjsKD4NOqWWGmkgbPkF1zi5o8UqL/oqK6qWCkEfeQAs5eZGMiuvyqGMYaVDcdTRbb5nHHHnAChv482X8aFLIvbb2A1jXlmkjTdKL/rmNJTdeLej1LFY+8gIremvggfC3WmGj17ITvh7SwnTGO7EFYSUpug5FUpxEetvlrs0ecbBKjHyu9Mbqn523/8P8jMBamRjQ15TPAZcRuOPb0VW+lp97jExcdp</Modulus><Exponent>AQAB</Exponent></RSAKeyValue>'
    if ($Text.Trim() -cnotmatch '^(eft-radio/windows-amd64/v1 ([0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}) ([A-F0-9]{64})) ([A-Za-z0-9+/]{512})$') {
        throw 'Invalid release manifest'
    }
    $rsa = [Security.Cryptography.RSACryptoServiceProvider]::new([Security.Cryptography.CspParameters]::new(24))
    try {
        $rsa.PersistKeyInCsp = $false
        $rsa.FromXmlString($public)
        $payload = [Text.Encoding]::ASCII.GetBytes($Matches[1])
        if (!$rsa.VerifyData($payload, 'SHA256', [Convert]::FromBase64String($Matches[4]))) {
            throw 'Invalid release signature'
        }
        [pscustomobject]@{Version=[version]$Matches[2]; Hash=$Matches[3]}
    } finally { $rsa.Dispose() }
}

function Assert-RadioHash($Release, [string]$File) {
    if ((Get-FileHash -LiteralPath $File -Algorithm SHA256).Hash -cne $Release.Hash) {
        throw 'Release SHA-256 mismatch'
    }
}

function Get-RadioAsset([string]$Path, [int]$Limit) {
    Add-Type -AssemblyName System.Net.Http
    $client = [Net.Http.HttpClient]::new()
    try {
        $client.Timeout = [TimeSpan]::FromSeconds(90)
        $client.MaxResponseContentBufferSize = $Limit
        $url = 'https://github.com/bobberdolle1/EFT-Helper/releases/' + $Path
        return ,$client.GetByteArrayAsync($url).GetAwaiter().GetResult()
    } finally { $client.Dispose() }
}

function Install-RadioRelease($Release, [string]$Staged, [int]$ExpectedPID) {
    Assert-RadioHash $Release $Staged
    if (!(Test-Path -LiteralPath $profileFile) -or !(Test-Path -LiteralPath $launcher)) {
        throw 'Saved profile missing. Pair this PC first.'
    }
    $running = @(Get-EftRadioProcesses)
    if ($running.Count -gt 1 -or ($ExpectedPID -and ($running.Count -ne 1 -or $running[0].Id -ne $ExpectedPID))) {
        throw 'Radio process changed. Update cancelled.'
    }
    # A missing DPAPI key must not turn a working session into a stopped one.
    $saved = ConvertTo-SecureString -String ([IO.File]::ReadAllText($profileFile).Trim())
    $saved.Dispose()
    $backup = Join-Path $folder 'radio-fallback.exe'
    # Check again AFTER the download, just before stopping the installed client.
    if (Test-EftRunning) { throw 'Close Escape from Tarkov before updating.' }
    if ($running.Count) {
        $running[0].Kill()
        if (!$running[0].WaitForExit(5000)) { throw 'Radio is still in use' }
    }
    $swapped = $false
    try {
        [IO.File]::Delete($readyFile)
        [IO.File]::Replace($Staged, $exe, $backup)
        $swapped = $true
        & $launcher
        $deadline = [DateTime]::UtcNow.AddSeconds(12)
        do {
            Start-Sleep -Milliseconds 250
            $client = @(Get-EftRadioProcesses)
            if ($client.Count -ne 1) { throw 'New radio exited' }
            if ([IO.File]::Exists($readyFile) -and [IO.File]::ReadAllText($readyFile) -ceq "$($client[0].Id) $($Release.Version)") {
                Start-Sleep -Milliseconds 1200
                if ($client[0].HasExited) { throw 'New radio failed at startup' }
                return
            }
        } while ([DateTime]::UtcNow -lt $deadline)
        throw 'New radio did not initialize'
    } catch {
        $failure = $_.Exception.Message
        if ($swapped) {
            foreach ($proc in @(Get-EftRadioProcesses)) {
                $proc.Kill()
                if (!$proc.WaitForExit(5000)) { throw 'Cannot restore: radio still running' }
            }
            [IO.File]::Replace($backup, $exe, $Staged)
        }
        & $launcher
        if ($swapped) { [IO.File]::WriteAllText($rejected, $Release.Hash) }
        throw "Previous radio restored: $failure"
    }
}

# Dot-sourcing from the installer or signing tool imports functions only.
if ($MyInvocation.InvocationName -eq '.') { return }
if (!$RadioPID -or !$CurrentVersion -or $PSCommandPath -ne $updater) { throw 'Run Radio.cmd instead.' }
$log = Join-Path $folder 'radio-update.log'
$stage = Join-Path $folder 'radio-next.tmp'
try {
    if (Test-EftRunning) { exit 10 }
    $manifest = Get-RadioAsset 'latest/download/eft-radio-release.txt' 2048
    $release = Read-RadioManifest ([Text.Encoding]::ASCII.GetString($manifest))
    if ($release.Version -le $CurrentVersion) { exit 0 }
    if ([IO.File]::Exists($rejected) -and [IO.File]::ReadAllText($rejected) -eq $release.Hash) { exit 0 }
    $bytes = Get-RadioAsset "download/v$($release.Version)/eft-radio.exe" 33554432
    $lock = Lock-RadioInstall
    try {
        if (![IO.File]::Exists($updater)) { exit 0 }
        if (Test-EftRunning) { exit 10 }
        [IO.File]::WriteAllBytes($stage, $bytes)
        $bytes = $null
        Install-RadioRelease $release $stage $RadioPID
        Set-Content -LiteralPath $log -Value "$(Get-Date -Format s) Updated to $($release.Version)" -Encoding UTF8
    } finally {
        try { [IO.File]::Delete($stage) } finally { $lock.Dispose() }
    }
} catch {
    Set-Content -LiteralPath $log -Value "$(Get-Date -Format s) $($_.Exception.Message)" -Encoding UTF8
    exit 1
}
