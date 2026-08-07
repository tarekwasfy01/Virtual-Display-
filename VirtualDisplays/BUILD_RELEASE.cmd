@echo off
setlocal EnableExtensions
cd /d "%~dp0"

echo ============================================================
echo  VirtualDisplays - Windows x64 Release Builder
echo  Embeds the application icon into the EXE resource section
echo ============================================================
echo.

where go.exe >nul 2>nul
if errorlevel 1 (
  echo ERROR: Go was not found in PATH.
  echo Install Go for Windows, reopen this folder, and run this file again.
  pause
  exit /b 1
)

set "RSRC=%USERPROFILE%\go\bin\rsrc.exe"
if not exist "%RSRC%" (
  echo [1/5] Installing the MIT-licensed rsrc resource compiler...
  go install github.com/akavel/rsrc@v0.10.2
  if errorlevel 1 (
    echo.
    echo ERROR: rsrc could not be installed.
    echo Check the internet connection and Go proxy settings.
    pause
    exit /b 1
  )
)

echo [2/5] Generating the Windows icon and manifest resource...
del /q "cmd\virtualdisplay\rsrc_windows_amd64.syso" 2>nul
"%RSRC%" ^
  -arch amd64 ^
  -ico "assets\VirtualDisplay.ico" ^
  -manifest "assets\VirtualDisplay.exe.manifest" ^
  -o "cmd\virtualdisplay\rsrc_windows_amd64.syso"
if errorlevel 1 (
  echo ERROR: Windows resource generation failed.
  pause
  exit /b 1
)

if not exist Release mkdir Release
if exist Release\VirtualDisplays.exe del /q Release\VirtualDisplays.exe

echo [3/5] Building the native Windows x64 Onefile EXE...
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -trimpath -ldflags="-H=windowsgui -s -w" ^
  -o "Release\VirtualDisplays.exe" ^
  ".\cmd\virtualdisplay"
if errorlevel 1 (
  echo ERROR: Go build failed.
  pause
  exit /b 1
)

echo [4/5] Copying the visible driver and license folders...
if exist Release\drivers rmdir /s /q Release\drivers
xcopy /E /I /Y drivers Release\drivers >nul
copy /Y assets\VirtualDisplay.ico Release\VirtualDisplay.ico >nul
copy /Y README_BUILD.txt Release\README_BUILD.txt >nul

echo [5/5] Verifying output...
if not exist Release\VirtualDisplays.exe (
  echo ERROR: The EXE was not created.
  pause
  exit /b 1
)

echo.
echo BUILD COMPLETED SUCCESSFULLY
echo.
echo Output:
echo   Release\VirtualDisplays.exe
echo.
echo The Explorer file icon is embedded directly in the EXE.
echo If Explorer still shows an old cached icon, rename the EXE once or restart Explorer.
echo.
pause
exit /b 0
