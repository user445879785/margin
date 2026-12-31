@echo off
rem Your iCloud Obsidian vaults on the tablet: see vault.ps1.
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0vault.ps1" %*
if errorlevel 1 pause
