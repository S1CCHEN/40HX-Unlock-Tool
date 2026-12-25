@echo off
chcp 65001 >nul
setlocal EnableExtensions
cd /d "%~dp0"

set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
set GOPROXY=https://goproxy.cn,direct

echo ============================================
echo   40HX PCIe Gen3 一键解锁 - 外壳编译
echo ============================================

echo [1/3] 检查内嵌组件...
for %%f in (40HXInstaller.exe 40HXCheck.exe 40HXUninstaller.exe) do (
    if not exist "内嵌组件\%%f" (
        echo [错误] 缺少 内嵌组件\%%f
        echo        请先运行 编译上游组件.bat
        exit /b 1
    )
)

echo [2/3] 编译单文件主程序...
if not exist "输出" mkdir "输出"
go build -trimpath -ldflags "-s -w -H=windowsgui" -o "输出\40HX一键解锁.exe" .
if errorlevel 1 (
    echo [错误] 编译失败
    exit /b 1
)

echo [3/3] 完成
for %%f in ("输出\40HX一键解锁.exe") do echo        产物: %%~ff  ^(%%~zf 字节^)
endlocal
