@echo off
rem Elevates and runs setup-lhm.ps1 from the same folder.
powershell -NoProfile -Command "Start-Process powershell -Verb RunAs -ArgumentList '-NoProfile -ExecutionPolicy Bypass -NoExit -File \"%~dp0setup-lhm.ps1\"'"
