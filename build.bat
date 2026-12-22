@echo off
setlocal
chcp 65001 >nul
powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0build.ps1" %*
set "BUILD_RC=%ERRORLEVEL%"
endlocal & exit /b %BUILD_RC%
