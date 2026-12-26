package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	内核32 = syscall.NewLazyDLL("kernel32.dll")
	用户32 = syscall.NewLazyDLL("user32.dll")
	外壳32 = syscall.NewLazyDLL("shell32.dll")
	dwmapi = syscall.NewLazyDLL("dwmapi.dll")

	过程固件类型 = 内核32.NewProc("GetFirmwareType")
	过程开机毫秒 = 内核32.NewProc("GetTickCount64")
	过程消息框   = 用户32.NewProc("MessageBoxW")
	过程屏幕     = 用户32.NewProc("GetSystemMetrics")
	过程取光标位置 = 用户32.NewProc("GetCursorPos")
	过程取监视器   = 用户32.NewProc("MonitorFromPoint")
	过程监视信息   = 用户32.NewProc("GetMonitorInfoW")
	过程找窗口   = 用户32.NewProc("FindWindowW")
	过程执行     = 外壳32.NewProc("ShellExecuteW")
	过程管理员   = 外壳32.NewProc("IsUserAnAdmin")
	过程创建互斥 = 内核32.NewProc("CreateMutexW")
	过程设窗口属性 = dwmapi.NewProc("DwmSetWindowAttribute")
)

const (
	图标错误 = 0x10
	图标提示 = 0x40
	图标询问 = 0x24
)

// 是管理员 判断当前进程是否已提权。
func 是管理员() bool {
	r, _, _ := 过程管理员.Call()
	return r != 0
}

// 请求提权 以 runas 重新拉起自身，成功则返回 true。
func 请求提权() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	动词, _ := syscall.UTF16PtrFromString("runas")
	文件, _ := syscall.UTF16PtrFromString(exe)
	参数, _ := syscall.UTF16PtrFromString(命令行参数文本())
	r, _, _ := 过程执行.Call(0,
		uintptr(unsafe.Pointer(动词)),
		uintptr(unsafe.Pointer(文件)),
		uintptr(unsafe.Pointer(参数)), 0, 1)
	return r > 32
}

func 命令行参数文本() string {
	参数 := append([]string{}, os.Args[1:]...)
	for i, a := range 参数 {
		if strings.ContainsAny(a, " \t") {
			参数[i] = `"` + a + `"`
		}
	}
	return strings.Join(参数, " ")
}

func 消息框(标题, 内容 string, 图标 uintptr) {
	t, _ := syscall.UTF16PtrFromString(标题)
	c, _ := syscall.UTF16PtrFromString(内容)
	过程消息框.Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(t)), 图标)
}

// 询问框 是 / 否 确认框，选「是」返回 true。
func 询问框(标题, 内容 string) bool {
	t, _ := syscall.UTF16PtrFromString(标题)
	c, _ := syscall.UTF16PtrFromString(内容)
	r, _, _ := 过程消息框.Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(t)), 图标询问)
	return r == 6
}

// 是UEFI 通过 GetFirmwareType 判断固件启动模式，2 = UEFI。
func 是UEFI() bool {
	var 类型 uint32
	过程固件类型.Call(uintptr(unsafe.Pointer(&类型)))
	return 类型 == 2
}

func 屏幕尺寸() (int, int) {
	w, _, _ := 过程屏幕.Call(0)
	h, _, _ := 过程屏幕.Call(1)
	return int(w), int(h)
}

type 坐标 struct {
	X int32
	Y int32
}

type 监视信息 struct {
	大小   uint32
	显示器 矩形
	工作区 矩形
	标志   uint32
}

// 工作区 返回鼠标所在显示器的可用区域（已扣除任务栏）。显卡视频输出异常时，
// 主显示器可能背黑，窗口若按主屏居中会弹在黑屏上，改用光标所在显示器可保证可见。
func 工作区() (int, int, int, int) {
	var 点 坐标
	if r, _, _ := 过程取光标位置.Call(uintptr(unsafe.Pointer(&点))); r != 0 {
		// MONITOR_DEFAULTTONEAREST = 2；POINT 在 x64 上按 8 字节整体传入。
		打包 := uintptr(uint32(点.X)) | uintptr(uint32(点.Y))<<32
		if 监视, _, _ := 过程取监视器.Call(打包, 2); 监视 != 0 {
			信息 := 监视信息{大小: uint32(unsafe.Sizeof(监视信息{}))}
			if r, _, _ := 过程监视信息.Call(监视, uintptr(unsafe.Pointer(&信息))); r != 0 {
				宽, 高 := int(信息.工作区.右-信息.工作区.左), int(信息.工作区.下-信息.工作区.上)
				if 宽 > 0 && 高 > 0 {
					return int(信息.工作区.左), int(信息.工作区.上), 宽, 高
				}
			}
		}
	}
	宽, 高 := 屏幕尺寸()
	return 0, 0, 宽, 高
}

// 创建互斥 返回句柄与「是否已存在」。
func 创建互斥(名称 string) (uintptr, bool) {
	n, _ := syscall.UTF16PtrFromString(名称)
	h, _, 错 := 过程创建互斥.Call(0, 0, uintptr(unsafe.Pointer(n)))
	if h == 0 {
		return 0, false
	}
	if 错 == syscall.ERROR_ALREADY_EXISTS {
		return h, true
	}
	return h, false
}

type 命令结果 struct {
	输出 string
	码   int
	错误 error
}

// 执行 运行外部命令，隐藏控制台窗口并带超时。
func 执行(超时 time.Duration, 程序 string, 参数 ...string) 命令结果 {
	return 执行带环境(超时, nil, 程序, 参数...)
}

// 执行带环境 与 执行 相同，但为子进程追加环境变量。
// 上游安装器用 CMP40_MAX_SPEED=2 限定只请求 5 GT/s：这张矿卡的 RM 链路能力上限就是
// Gen2，直接请求 8 GT/s 会被 NV_ERR_NOT_SUPPORTED 拒绝（实测 15 次重试全失败）。
func 执行带环境(超时 time.Duration, 附加环境 []string, 程序 string, 参数 ...string) 命令结果 {
	ctx, 取消 := context.WithTimeout(context.Background(), 超时)
	defer 取消()

	c := exec.CommandContext(ctx, 程序, 参数...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if len(附加环境) > 0 {
		c.Env = append(os.Environ(), 附加环境...)
	}
	out, err := c.CombinedOutput()

	码 := 0
	if err != nil {
		var 退出错 *exec.ExitError
		if ok := asExitError(err, &退出错); ok {
			码 = 退出错.ExitCode()
		} else {
			码 = -1
		}
	}
	if ctx.Err() == context.DeadlineExceeded {
		码 = -2
	}
	return 命令结果{输出: 文本(out), 码: 码, 错误: err}
}

func asExitError(err error, 目标 **exec.ExitError) bool {
	if e, ok := err.(*exec.ExitError); ok {
		*目标 = e
		return true
	}
	return false
}

// 文本 把控制台字节流整理成可安全处理的字符串（非 UTF-8 字节替换为空格）。
func 文本(b []byte) string {
	return strings.ToValidUTF8(string(b), " ")
}

/* ---------------- 注册表 ---------------- */

func 打开键(路径 string) (syscall.Handle, error) {
	var h syscall.Handle
	p, err := syscall.UTF16PtrFromString(路径)
	if err != nil {
		return 0, err
	}
	if err := syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, p, 0, syscall.KEY_READ, &h); err != nil {
		return 0, err
	}
	return h, nil
}

func 读字符串值(路径, 名称 string) (string, bool) {
	h, err := 打开键(路径)
	if err != nil {
		return "", false
	}
	defer syscall.RegCloseKey(h)

	n, err := syscall.UTF16PtrFromString(名称)
	if err != nil {
		return "", false
	}
	var 类型, 大小 uint32
	if err := syscall.RegQueryValueEx(h, n, nil, &类型, nil, &大小); err != nil {
		return "", false
	}
	if 大小 == 0 {
		return "", true
	}
	buf := make([]uint16, 大小/2+2)
	if err := syscall.RegQueryValueEx(h, n, nil, &类型, (*byte)(unsafe.Pointer(&buf[0])), &大小); err != nil {
		return "", false
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf)), true
}

// 读多字符串值 读取 REG_MULTI_SZ 的全部条目并拼成一行（以 ; 分隔）。
// 硬件 ID、兼容 ID 都是多字符串值，只取首条会漏掉显示控制器类（CC_0302）。
func 读多字符串值(路径, 名称 string) string {
	h, err := 打开键(路径)
	if err != nil {
		return ""
	}
	defer syscall.RegCloseKey(h)

	n, err := syscall.UTF16PtrFromString(名称)
	if err != nil {
		return ""
	}
	var 类型, 大小 uint32
	if err := syscall.RegQueryValueEx(h, n, nil, &类型, nil, &大小); err != nil || 大小 == 0 {
		return ""
	}
	缓冲 := make([]uint16, 大小/2+1)
	if err := syscall.RegQueryValueEx(h, n, nil, &类型, (*byte)(unsafe.Pointer(&缓冲[0])), &大小); err != nil {
		return ""
	}
	var 段 []string
	起 := 0
	for i, c := range 缓冲 {
		if c != 0 {
			continue
		}
		if i > 起 {
			段 = append(段, syscall.UTF16ToString(缓冲[起:i]))
		}
		起 = i + 1
	}
	return strings.Join(段, ";")
}

func 读数值(路径, 名称 string) (uint64, bool) {
	h, err := 打开键(路径)
	if err != nil {
		return 0, false
	}
	defer syscall.RegCloseKey(h)

	n, err := syscall.UTF16PtrFromString(名称)
	if err != nil {
		return 0, false
	}
	var 类型 uint32
	var buf [8]byte
	大小 := uint32(8)
	if err := syscall.RegQueryValueEx(h, n, nil, &类型, (*byte)(unsafe.Pointer(&buf[0])), &大小); err != nil {
		return 0, false
	}
	switch 类型 {
	case syscall.REG_DWORD:
		if 大小 >= 4 {
			return uint64(*(*uint32)(unsafe.Pointer(&buf[0]))), true
		}
	case syscall.REG_QWORD:
		if 大小 >= 8 {
			return *(*uint64)(unsafe.Pointer(&buf[0])), true
		}
	}
	return 0, false
}

func 枚举子键(路径 string) []string {
	h, err := 打开键(路径)
	if err != nil {
		return nil
	}
	defer syscall.RegCloseKey(h)

	var 结果 []string
	名字 := make([]uint16, 512)
	for i := uint32(0); i < 4096; i++ {
		长 := uint32(len(名字))
		if err := syscall.RegEnumKeyEx(h, i, &名字[0], &长, nil, nil, nil, nil); err != nil {
			break
		}
		结果 = append(结果, syscall.UTF16ToString(名字[:长]))
	}
	return 结果
}
