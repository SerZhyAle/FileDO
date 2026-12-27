@echo off
rem build-commander.bat is build-commander.ps1 for a cmd.exe prompt: builds
rem FileDO Commander alone without rebuilding or reinstalling the FileDO core.
rem Every argument is passed on (e.g. build-commander.bat -Test -Run), and its
rem exit code is build-commander.ps1's - 0 built, 1 defect, 2 could not verify.
pwsh -NoProfile -File "%~dp0build-commander.ps1" %*
exit /b %ERRORLEVEL%
