package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"syscall"
	"time"
	"unsafe"
)

/* 原生窗口：自绘标题栏 + 内嵌 WebView2 承载本地界面。
   全程不依赖 CGO，WebView2 的 COM 接口按虚表下标直接调用。 */

const (
	窗口宽 = 486
	窗口高 = 606

	消息销毁       = 0x0002
	消息关闭       = 0x0010
	消息尺寸       = 0x0005
	消息系统命令   = 0x0112
	命令最小化     = 0xF020
	消息非客户下按 = 0x00A1
	消息拖动窗口   = 0x8000 + 2
	消息诊断       = 0x8000 + 3
	消息建控制器   = 0x8000 + 5
	消息准备网页   = 0x8000 + 6
	消息终止       = 0x8000 + 7
	返回标题区     = 2
)

var (
	过程注册类     = 用户32.NewProc("RegisterClassExW")
	过程创建窗口   = 用户32.NewProc("CreateWindowExW")
	过程默认过程   = 用户32.NewProc("DefWindowProcW")
	过程显示窗口   = 用户32.NewProc("ShowWindow")
	过程更新窗口   = 用户32.NewProc("UpdateWindow")
	过程取消息     = 用户32.NewProc("GetMessageW")
	过程翻译消息   = 用户32.NewProc("TranslateMessage")
	过程分发消息   = 用户32.NewProc("DispatchMessageW")
	过程发送消息   = 用户32.NewProc("SendMessageW")
	过程投递消息   = 用户32.NewProc("PostMessageW")
	过程销毁窗口   = 用户32.NewProc("DestroyWindow")
	过程退出循环   = 用户32.NewProc("PostQuitMessage")
	过程释放捕获   = 用户32.NewProc("ReleaseCapture")
	过程模块句柄   = 内核32.NewProc("GetModuleHandleW")
	过程置前窗口   = 用户32.NewProc("SetForegroundWindow")
	过程取光标     = 用户32.NewProc("LoadCursorW")
	过程DPI上下文  = 用户32.NewProc("SetProcessDpiAwarenessContext")
	过程系统DPI    = 用户32.NewProc("GetDpiForSystem")
	过程取客户区   = 用户32.NewProc("GetClientRect")
	过程DPI感知    = 用户32.NewProc("SetProcessDPIAware")

	ole32       = syscall.NewLazyDLL("ole32.dll")
	过程COM初始化 = ole32.NewProc("CoInitializeEx")
	过程释放内存   = ole32.NewProc("CoTaskMemFree")
)

type 窗口类结构 struct {
	大小     uint32
	风格     uint32
	窗口过程 uintptr
	类附加   int32
	窗口附加 int32
	实例     uintptr
	图标     uintptr
	光标     uintptr
	背景     uintptr
	菜单名   *uint16
	类名     *uint16
	小图标   uintptr
}

type 消息结构 struct {
	窗口   uintptr
	消息   uint32
	w参数  uintptr
	l参数  uintptr
	时间   uint32
	横     int32
	纵     int32
	私有   uint32
}

type 矩形 struct {
	左 int32
	上 int32
	右 int32
	下 int32
}

var (
	窗口句柄   uintptr
	控制器句柄 uintptr
	网页句柄   uintptr
	环境指针   uintptr
	原生窗口模式 bool

	宿主完成   = make(chan struct{})
	宿主错误   error
	待导航地址 string
	运行时库   syscall.Handle
	宿主日志   *日志器
)

func 记录(文本 string) {
	if 宿主日志 != nil {
		宿主日志.写(文本)
	}
}

/* ---------------- COM 回调对象 ---------------- */

// com对象 内存布局首字段必须是虚表指针，调用方按 this 指针直接取用。
type com对象 struct {
	虚表 uintptr
	标记 uintptr
}

var (
	环境虚表   = [4]uintptr{}
	控制器虚表 = [4]uintptr{}
	完成虚表   = [4]uintptr{}
	环境对象   com对象
	控制器对象 com对象
	导航对象   com对象
)

func 虚表方法(对象 uintptr, 序号 int) uintptr {
	if 对象 == 0 {
		return 0
	}
	表 := *(*uintptr)(unsafe.Pointer(对象))
	if 表 == 0 {
		return 0
	}
	return *(*uintptr)(unsafe.Pointer(表 + uintptr(序号)*unsafe.Sizeof(uintptr(0))))
}

func 调用方法(对象 uintptr, 序号 int, 参数 ...uintptr) uintptr {
	方法 := 虚表方法(对象, 序号)
	if 方法 == 0 {
		return 0x80004005
	}
	r, _, _ := syscall.SyscallN(方法, append([]uintptr{对象}, 参数...)...)
	return r
}

func 注册COM回调() {
	环境虚表[0] = syscall.NewCallback(com查询接口)
	环境虚表[1] = syscall.NewCallback(com加引用)
	环境虚表[2] = syscall.NewCallback(com释放)
	环境虚表[3] = syscall.NewCallback(环境已创建)

	控制器虚表[0] = 环境虚表[0]
	控制器虚表[1] = 环境虚表[1]
	控制器虚表[2] = 环境虚表[2]
	控制器虚表[3] = syscall.NewCallback(控制器已创建)

	完成虚表[0] = 环境虚表[0]
	完成虚表[1] = 环境虚表[1]
	完成虚表[2] = 环境虚表[2]
	完成虚表[3] = syscall.NewCallback(导航完成)

	环境对象.虚表 = uintptr(unsafe.Pointer(&环境虚表[0]))
	控制器对象.虚表 = uintptr(unsafe.Pointer(&控制器虚表[0]))
	导航对象.虚表 = uintptr(unsafe.Pointer(&完成虚表[0]))
}

// 导航完成 记录页面加载结果，便于排查导航失败的具体原因。
func 导航完成(自身, 网页, 参数 uintptr) uintptr {
	if 参数 == 0 {
		记录("导航完成但缺少结果参数")
		return 0
	}
	var 成功 int32
	调用方法(参数, 3, uintptr(unsafe.Pointer(&成功)))
	var 状态 int32
	调用方法(参数, 4, uintptr(unsafe.Pointer(&状态)))
	记录(fmt.Sprintf("导航完成 成功=%v 错误码=%d", 成功 != 0, 状态))
	return 0
}

// com查询接口 此对象只用于接收完成通知，任何接口请求均回指向自身即可。
func com查询接口(自身, 接口, 出 uintptr) uintptr {
	if 出 != 0 {
		*(*uintptr)(unsafe.Pointer(出)) = 自身
	}
	return 0
}

func com加引用(自身 uintptr) uintptr { return 1 }

func com释放(自身 uintptr) uintptr { return 1 }

// 环境已创建 完成回调可能不在界面线程上，统一转交界面线程继续。
func 环境已创建(自身, 结果, 环境 uintptr) uintptr {
	if int32(结果) < 0 || 环境 == 0 {
		宿主错误 = fmt.Errorf("创建网页环境失败 0x%08X", uint32(结果))
		投递消息(窗口句柄, 消息终止, 0, 0)
		return 0
	}
	// 持有环境引用，否则回调返回后整个网页进程会被销毁，后续导航无效。
	调用方法(环境, 1)
	环境指针 = 环境
	投递消息(窗口句柄, 消息建控制器, 0, 0)
	return 0
}

func 控制器已创建(自身, 结果, 控制器 uintptr) uintptr {
	if int32(结果) < 0 || 控制器 == 0 {
		宿主错误 = fmt.Errorf("创建网页控制器失败 0x%08X", uint32(结果))
		投递消息(窗口句柄, 消息终止, 0, 0)
		return 0
	}
	调用方法(控制器, 1)
	控制器句柄 = 控制器
	投递消息(窗口句柄, 消息准备网页, 0, 0)
	return 0
}

// 建立控制器 在界面线程上创建网页控制器。
func 建立控制器() {
	if 环境指针 == 0 {
		宿主错误 = errors.New("网页环境未就绪")
		标记完成()
		return
	}
	r := 调用方法(环境指针, 3, 窗口句柄, uintptr(unsafe.Pointer(&控制器对象)))
	if int32(r) < 0 {
		宿主错误 = fmt.Errorf("创建网页控制器失败 0x%08X", uint32(r))
		标记完成()
	}
}

// 准备网页 在界面线程上设置尺寸、取网页对象并开始导航。
func 准备网页() {
	defer 标记完成()
	控制器 := 控制器句柄
	if 控制器 == 0 {
		宿主错误 = errors.New("网页控制器未就绪")
		return
	}

	var 框 矩形
	if r, _, _ := 过程取客户区.Call(窗口句柄, uintptr(unsafe.Pointer(&框))); r != 0 && 框.右 > 0 && 框.下 > 0 {
		框指针 := &框
		if hr := 调用方法(控制器, 6, uintptr(unsafe.Pointer(框指针))); int32(hr) < 0 {
			记录(fmt.Sprintf("设置网页边界失败 0x%08X", uint32(hr)))
		}
		runtime.KeepAlive(框指针)
	}
	if hr := 调用方法(控制器, 4, 1); int32(hr) < 0 {
		记录(fmt.Sprintf("显示网页失败 0x%08X", uint32(hr)))
	}

	var 网页 uintptr
	if hr := 调用方法(控制器, 25, uintptr(unsafe.Pointer(&网页))); int32(hr) < 0 {
		记录(fmt.Sprintf("获取网页对象失败 0x%08X", uint32(hr)))
	}
	if 网页 == 0 {
		宿主错误 = errors.New("无法获取网页对象")
		return
	}
	网页句柄 = 网页

	var 注册令牌 [2]uint64
	if hr := 调用方法(网页, 15, uintptr(unsafe.Pointer(&导航对象)), uintptr(unsafe.Pointer(&注册令牌[0]))); int32(hr) < 0 {
		记录(fmt.Sprintf("注册导航事件失败 0x%08X", uint32(hr)))
	}
	runtime.KeepAlive(&注册令牌)

	if 待导航地址 == "" {
		return
	}
	地址指针, err := syscall.UTF16PtrFromString(待导航地址)
	if err != nil {
		宿主错误 = err
		return
	}
	hr := 调用方法(网页, 5, uintptr(unsafe.Pointer(地址指针)))
	runtime.KeepAlive(地址指针)
	if int32(hr) < 0 {
		宿主错误 = fmt.Errorf("导航失败 0x%08X", uint32(hr))
		记录(宿主错误.Error())
		return
	}
	记录("已开始加载界面：" + 待导航地址)
}

func 标记完成() {
	defer func() { _ = recover() }()
	close(宿主完成)
}

/* ---------------- 窗口与消息循环 ---------------- */

// 启用DPI感知 让窗口与网页按物理像素渲染，避免高分屏下发虚。
func 启用DPI感知() {
	if 过程DPI上下文.Find() == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
		if r, _, _ := 过程DPI上下文.Call(^uintptr(3)); r != 0 {
			return
		}
	}
	if 过程DPI感知.Find() == nil {
		_, _, _ = 过程DPI感知.Call()
	}
}

func 取DPI缩放() float64 {
	if 过程系统DPI.Find() == nil {
		if dpi, _, _ := 过程系统DPI.Call(); dpi >= 96 {
			return float64(dpi) / 96
		}
	}
	return 1
}

// 打开原生界面 创建窗口并承载界面；返回 false 表示原生方案不可用，调用方应回退。
func 打开原生界面(地址 string, 日志 *日志器) bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// WebView2 环境必须在已初始化的 COM 单线程套间里创建。
	过程COM初始化.Call(0, 2)

	宿主日志 = 日志
	原生窗口模式 = true

	缩放 := 取DPI缩放()
	宽 := int(float64(窗口宽)*缩放 + 0.5)
	高 := int(float64(窗口高)*缩放 + 0.5)
	左, 上, 区宽, 区高 := 工作区()
	x, y := 左+(区宽-宽)/2, 上+(区高-高)/2
	if x < 左 {
		x = 左
	}
	if y < 上 {
		y = 上
	}

	实例, _, _ := 过程模块句柄.Call(0)
	类名, _ := syscall.UTF16PtrFromString("40HXUnlockHost")
	标题, _ := syscall.UTF16PtrFromString(界面标题)
	光标, _, _ := 过程取光标.Call(0, 32512)

	类 := 窗口类结构{
		风格:     0x0002 | 0x0001 | 0x00020000, // CS_HREDRAW | CS_VREDRAW | CS_DROPSHADOW
		窗口过程: syscall.NewCallback(窗口过程),
		实例:     实例,
		光标:     光标,
		类名:     类名,
	}
	类.大小 = uint32(unsafe.Sizeof(类))
	if r, _, err := 过程注册类.Call(uintptr(unsafe.Pointer(&类))); r == 0 {
		日志.写("注册窗口类失败：" + err.Error())
		原生窗口模式 = false
		return false
	}

	句柄, _, err := 过程创建窗口.Call(
		0x00040000, // WS_EX_APPWINDOW
		uintptr(unsafe.Pointer(类名)),
		uintptr(unsafe.Pointer(标题)),
		0x80000000, // WS_POPUP
		uintptr(x), uintptr(y), uintptr(宽), uintptr(高),
		0, 0, 实例, 0)
	if 句柄 == 0 {
		日志.写("创建窗口失败：" + err.Error())
		原生窗口模式 = false
		return false
	}
	窗口句柄 = 句柄

	var 圆角 int32 = 2 // DWMWCP_ROUND
	_, _, _ = 过程设窗口属性.Call(句柄, 33, uintptr(unsafe.Pointer(&圆角)), 4)

	过程显示窗口.Call(句柄, 5)
	过程置前窗口.Call(句柄)

	待导航地址 = 地址
	if err := 启动网页(地址); err != nil {
		日志.写("启动内嵌网页失败：" + err.Error())
		过程销毁窗口.Call(句柄)
		窗口句柄 = 0
		原生窗口模式 = false
		return false
	}
	go 等待网页(日志)

	消息循环()
	if 宿主错误 != nil {
		日志.写("内嵌网页不可用：" + 宿主错误.Error())
		原生窗口模式 = false
		return false
	}
	日志.写("窗口已关闭")
	return true
}

func 等待网页(日志 *日志器) {
	select {
	case <-宿主完成:
	case <-time.After(20 * time.Second):
		宿主错误 = errors.New("网页运行时启动超时")
	}
	if 宿主错误 != nil {
		投递消息(窗口句柄, 消息诊断, 0, 0)
		time.Sleep(400 * time.Millisecond)
		日志.写(宿主错误.Error())
		关闭窗口()
	}
}

// 读来源 读取网页当前地址，仅用于排查导航是否生效。
func 读来源() string {
	if 网页句柄 == 0 {
		return "(无网页对象)"
	}
	var 指针 *uint16
	if hr := 调用方法(网页句柄, 4, uintptr(unsafe.Pointer(&指针))); int32(hr) < 0 {
		return fmt.Sprintf("(读取失败 0x%08X)", uint32(hr))
	}
	if 指针 == nil {
		return "(空地址)"
	}
	文本 := syscall.UTF16ToString(unsafe.Slice(指针, 4096))
	过程释放内存.Call(uintptr(unsafe.Pointer(指针)))
	return 文本
}

func 窗口过程(句柄, 消息, w参数, l参数 uintptr) uintptr {
	switch 消息 {
	case 消息销毁:
		窗口句柄 = 0
		控制器句柄 = 0
		网页句柄 = 0
		过程退出循环.Call(0)
		return 0
	case 消息关闭:
		过程销毁窗口.Call(句柄)
		return 0
	case 消息尺寸:
		调整网页尺寸(句柄)
		return 0
	case 消息拖动窗口:
		过程释放捕获.Call()
		过程发送消息.Call(句柄, 消息非客户下按, 返回标题区, 0)
		return 0
	case 消息诊断:
		记录("当前页面地址：" + 读来源())
		return 0
	case 消息建控制器:
		建立控制器()
		return 0
	case 消息准备网页:
		准备网页()
		return 0
	case 消息终止:
		标记完成()
		关闭窗口()
		return 0
	}
	r, _, _ := 过程默认过程.Call(句柄, 消息, w参数, l参数)
	return r
}

func 调整网页尺寸(句柄 uintptr) {
	if 控制器句柄 == 0 {
		return
	}
	var 框 矩形
	if r, _, _ := 过程取客户区.Call(句柄, uintptr(unsafe.Pointer(&框))); r == 0 || 框.右 <= 0 || 框.下 <= 0 {
		return
	}
	调用方法(控制器句柄, 6, uintptr(unsafe.Pointer(&框)))
}

func 消息循环() {
	var 消息 消息结构
	for {
		r, _, _ := 过程取消息.Call(uintptr(unsafe.Pointer(&消息)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		过程翻译消息.Call(uintptr(unsafe.Pointer(&消息)))
		过程分发消息.Call(uintptr(unsafe.Pointer(&消息)))
	}
}

func 投递消息(句柄, 消息, w参数, l参数 uintptr) {
	if 句柄 == 0 {
		return
	}
	过程投递消息.Call(句柄, 消息, w参数, l参数)
}

/* ---------------- 标题栏动作 ---------------- */

func 最小化窗口() { 投递消息(窗口句柄, 消息系统命令, 命令最小化, 0) }

func 拖动窗口() { 投递消息(窗口句柄, 消息拖动窗口, 0, 0) }

func 关闭窗口() {
	if 窗口句柄 == 0 {
		return
	}
	投递消息(窗口句柄, 消息关闭, 0, 0)
}

/* ---------------- WebView2 运行时 ---------------- */

// 查找网页运行时 返回 EmbeddedBrowserWebView.dll 完整路径，找不到返回空串。
func 查找网页运行时() string {
	根目录 := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "EdgeWebView", "Application"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "EdgeWebView", "Application"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "EdgeWebView", "Application"),
	}
	for _, 根 := range 根目录 {
		if 根 == "" || 根 == "Microsoft\\EdgeWebView\\Application" {
			continue
		}
		条目, err := os.ReadDir(根)
		if err != nil {
			continue
		}
		版本 := make([]string, 0, len(条目))
		for _, it := range 条目 {
			if it.IsDir() {
				版本 = append(版本, it.Name())
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(版本)))
		for _, v := range 版本 {
			路径 := filepath.Join(根, v, "EBWebView", "x64", "EmbeddedBrowserWebView.dll")
			if _, err := os.Stat(路径); err == nil {
				return 路径
			}
		}
	}
	return ""
}

func 启动网页(地址 string) error {
	路径 := 查找网页运行时()
	if 路径 == "" {
		return errors.New("未检测到 WebView2 运行时")
	}
	库, err := syscall.LoadLibrary(路径)
	if err != nil {
		return fmt.Errorf("加载运行时失败：%v", err)
	}
	入口, err := syscall.GetProcAddress(库, "CreateWebViewEnvironmentWithOptionsInternal")
	if err != nil || 入口 == 0 {
		return errors.New("运行时缺少环境创建入口")
	}
	运行时库 = 库

	注册COM回调()

	缓存 := filepath.Join(数据根目录(), "网页缓存")
	_ = os.MkdirAll(缓存, 0o755)
	缓存指针, err := syscall.UTF16PtrFromString(缓存)
	if err != nil {
		return err
	}
	缓存长度 := uintptr(len(缓存)+1) * 2

	r, _, _ := syscall.SyscallN(入口,
		1, // 校验运行时版本
		缓存长度,
		uintptr(unsafe.Pointer(缓存指针)),
		0,
		uintptr(unsafe.Pointer(&环境对象)))
	runtime.KeepAlive(缓存指针)
	if int32(r) < 0 {
		return fmt.Errorf("创建网页环境失败 0x%08X", uint32(r))
	}
	return nil
}
