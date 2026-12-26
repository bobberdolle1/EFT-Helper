param([Parameter(Mandatory=$true)][ValidatePattern('^[\w.-]+@[\w.-]+$')][string]$Destination)
$ErrorActionPreference = 'Stop'
$folder = Join-Path $env:LOCALAPPDATA 'EftShtab'
$exe = Join-Path $folder 'eft-radio.exe'
$source = Get-Item -LiteralPath (Join-Path $PSScriptRoot '..\dist\eft-radio.exe')
New-Item $folder -ItemType Directory -Force | Out-Null
Get-Process 'eft-radio' -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $exe } | ForEach-Object {
    $_.Kill()
    if (-not $_.WaitForExit(5000)) { throw 'EFT Radio is still running' }
}
Copy-Item -LiteralPath $source.FullName -Destination $exe -Force
$launcher = Join-Path ([Environment]::GetFolderPath('Startup')) 'EFT Radio.vbs'
$command = '"' + $exe + '" bridge ' + $Destination
$vb = 'CreateObject("WScript.Shell").Run "' + $command.Replace('"','""') + '", 0, False'
Set-Content -Path $launcher -Value $vb -Encoding Unicode
Remove-Item Env:BOT_TOKEN,Env:ADMIN_IDS -ErrorAction SilentlyContinue
Start-Process -FilePath 'wscript.exe' -ArgumentList ('"' + $launcher + '"')
