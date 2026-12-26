package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

const (
	版本号   = "1.0.5"
	应用标题 = "40HX PCIe Gen3 一键解锁"
	界面标题 = "40HX · Unlock V" + 版本号
)

var 浏览器临时目录 string

func main() {
	// 自带窗口需要按物理像素渲染，必须在创建任何窗口之前设置。
	启用DPI感知()

	// 先提权再建互斥：非提权进程先占互斥会让提权后的子进程误判「已在运行」而直接退出。
	if !是管理员() {
		if !请求提权() {
			消息框(应用标题, "解锁需要管理员权限。\n请右键本程序，选择「以管理员身份运行」。", 图标错误)
		}
		return
	}

	_ = os.MkdirAll(数据根目录(), 0o755)
	日志 := 新建日志()
	日志.写("版本 " + 版本号 + " 启动，参数：" + 命令行参数文本())

	_, 已存在 := 创建互斥(`Global\40HX一键解锁外壳`)
	if 已存在 {
		日志.写("检测到已有实例在运行，询问是否结束旧进程")
		if !询问框(应用标题, "检测到上一次的程序仍在后台运行（窗口可能已关闭，但进程未退出）。\n是否结束该进程并继续？") {
			日志.写("用户取消，本次启动终止")
			return
		}
		if err := 结束同名旧进程(); err != nil {
			日志.写("结束旧进程失败：" + err.Error())
			消息框(应用标题, "无法结束旧进程，请在任务管理器中结束同名程序后重试。", 图标错误)
			return
		}
		time.Sleep(800 * time.Millisecond)
		日志.写("旧进程已结束，继续启动")
	}

	// 先把上游组件释放到稳定目录，登录任务会记住该绝对路径。
	if err := 解压组件(); err != nil {
		日志.写("释放组件失败：" + err.Error())
	}

	流程 := 新建流程(日志)
	服务 := 新建界面服务(流程)
	if err := 服务.启动(); err != nil {
		消息框(应用标题, "无法启动本地界面服务："+err.Error(), 图标错误)
		return
	}

	流程.启动接管()
	if !打开原生界面(服务.地址(), 日志) {
		日志.写("原生窗口不可用，改用浏览器应用模式")
		打开界面窗口(服务.地址(), 日志)
		服务.等待()
	}
	服务.关闭()

	日志.写("界面已关闭，程序退出")
	if 浏览器临时目录 != "" {
		time.Sleep(1500 * time.Millisecond)
		_ = os.RemoveAll(浏览器临时目录)
	}
}

// 结束同名旧进程 窗口关掉但进程残留在后台时，让用户可以一键接管。
func 结束同名旧进程() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	结果 := 执行(15*time.Second, "taskkill.exe", "/F",
		"/FI", "IMAGENAME eq "+filepath.Base(exe),
		"/FI", "PID ne "+strconv.Itoa(os.Getpid()))
	// taskkill 找不到匹配进程时返回 128，同样视为已清理。
	if 结果.码 != 0 && 结果.码 != 128 {
		return syscall.Errno(结果.码)
	}
	return nil
}

// 浏览器路径 依次查找 Edge 与 Chrome 的注册表安装路径和常见目录。
func 浏览器路径() string {
	for _, 键 := range []string{
		`SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\msedge.exe`,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\chrome.exe`,
	} {
		if p, ok := 读字符串值(键, ""); ok && p != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	for _, p := range []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// 打开界面窗口 用系统自带的 Edge / Chrome 以应用模式（无地址栏）承载界面。
func 打开界面窗口(地址 string, 日志 *日志器) {
	浏览器 := 浏览器路径()
	日志.写("界面地址 " + 地址 + "，浏览器 " + 浏览器)
	if 浏览器 == "" {
		日志.写("未找到 Edge / Chrome，改用默认浏览器打开")
		_ = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", 地址).Start()
		return
	}

	宽, 高 := 470, 555
	左, 上, 区宽, 区高 := 工作区()
	x, y := 左+(区宽-宽)/2, 上+(区高-高)/2
	if x < 左 {
		x = 左
	}
	if y < 上 {
		y = 上
	}
	浏览器临时目录 = filepath.Join(os.TempDir(), "40HX界面-"+strconv.Itoa(os.Getpid()))

	参数 := []string{
		"--app=" + 地址,
		"--window-size=" + strconv.Itoa(宽) + "," + strconv.Itoa(高),
		"--window-position=" + strconv.Itoa(x) + "," + strconv.Itoa(y),
		"--user-data-dir=" + 浏览器临时目录,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-sync",
		"--disable-background-networking",
		"--no-service-autorun",
		"--disable-features=Translate,msEdgeSidebarV2",
	}
	c := exec.Command(浏览器, 参数...)
	if err := c.Start(); err != nil {
		日志.写("启动浏览器失败：" + err.Error() + "，改用默认浏览器")
		_ = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", 地址).Start()
		return
	}
	日志.写("界面窗口已启动")
	go 应用窗口圆角(界面标题)
}

// 应用窗口圆角 给界面窗口套用 Windows 11 的 8px 圆角（DWMWCP_ROUND）。
// 圆角由系统合成器绘制，因此是真正的窗口圆角，而不是网页里的假边框。
func 应用窗口圆角(标题 string) {
	指针, err := syscall.UTF16PtrFromString(标题)
	if err != nil {
		return
	}
	for i := 0; i < 60; i++ {
		h, _, _ := 过程找窗口.Call(0, uintptr(unsafe.Pointer(指针)))
		if h != 0 {
			var 偏好 int32 = 2 // DWMWCP_ROUND：8px 圆角
			_, _, _ = 过程设窗口属性.Call(h, 33, uintptr(unsafe.Pointer(&偏好)), 4)
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
