# Run on the release workstation after building dist/eft-radio.exe.
# Publish the three outputs together on the matching stable vX.Y.Z tag.
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'radio-update.ps1')
$dist = (Resolve-Path (Join-Path $PSScriptRoot '..\dist')).Path
$binary = Join-Path $dist 'eft-radio.exe'
$version = & $binary version
if ($LASTEXITCODE -or $version -notmatch '^\d+\.\d+\.\d+$') { throw 'Build the radio first' }
$hash = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash
$payload = "eft-radio/windows-amd64/v1 $version $hash"
$csp = [Security.Cryptography.CspParameters]::new(24)
$csp.KeyContainerName = 'EFT-Helper.RadioRelease.v1'
$csp.Flags = [Security.Cryptography.CspProviderFlags]::UseExistingKey
$key = [Security.Cryptography.RSACryptoServiceProvider]::new($csp)
try {
    $signature = [Convert]::ToBase64String($key.SignData([Text.Encoding]::ASCII.GetBytes($payload), 'SHA256'))
} finally { $key.Dispose() }
$text = "$payload $signature"
Assert-RadioHash (Read-RadioManifest $text) $binary
$manifest = Join-Path $dist 'eft-radio-release.txt'
[IO.File]::WriteAllText($manifest, $text, [Text.Encoding]::ASCII)
$archive = Join-Path $dist 'eft-radio-windows.zip'
Compress-Archive -LiteralPath @($binary, $manifest, "$PSScriptRoot\bridge.ps1", "$PSScriptRoot\radio-update.ps1", "$PSScriptRoot\Radio.cmd") -DestinationPath $archive -Force
Write-Host "Signed Windows radio v$version"
Get-FileHash -LiteralPath $binary, $manifest, $archive | Format-Table Hash, Path -AutoSize
