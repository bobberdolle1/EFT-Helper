@echo off
setlocal
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -ExecutionPolicy Bypass -File "%~dp0bridge.ps1" -Menu
set "result=%errorlevel%"
pause
exit /b %result%
