@echo off
rem Double-click to build and reinstall FileDO, Commander and the service - no tests.
rem Options: -SkipBuild (install the newest setup in dist\), -NoService.
pwsh -NoProfile -File "%~dp0reinstall.ps1" %*
set "reinstall_exit=%ERRORLEVEL%"
if not "%reinstall_exit%"=="0" pause
exit /b %reinstall_exit%
