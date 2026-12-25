@echo off
chcp 65001 >nul
setlocal EnableExtensions
cd /d "%~dp0"

set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
rem 国内网络使用 goproxy.cn，直连 proxy.golang.org 常常超时
set GOPROXY=https://goproxy.cn,direct

set TOOLS=..\_上游源码_cmpunlocker\windows\tools
set OUT=%~dp0内嵌组件

if not exist "%TOOLS%\inst40hx" (
    echo [错误] 找不到上游源码: %TOOLS%
    exit /b 1
)
if not exist "%OUT%" mkdir "%OUT%"

echo [1/3] 编译 40HXInstaller.exe ...
go build -C "%TOOLS%\inst40hx" -trimpath -ldflags "-H=windowsgui -s -w" -o "%OUT%\40HXInstaller.exe" .
if errorlevel 1 goto :fail

echo [2/3] 编译 40HXCheck.exe ...
go build -C "%TOOLS%\check40x" -trimpath -ldflags "-H=windowsgui -s -w" -o "%OUT%\40HXCheck.exe" .
if errorlevel 1 goto :fail

echo [3/3] 编译 40HXUninstaller.exe ...
go build -C "%TOOLS%\uninstall40x" -trimpath -ldflags "-H=windowsgui -s -w" -o "%OUT%\40HXUninstaller.exe" .
if errorlevel 1 goto :fail

echo 完成，可继续运行 构建.bat
exit /b 0

:fail
echo [错误] 上游组件编译失败
exit /b 1
