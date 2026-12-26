package main

import (
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	阶段检测中 = "locked"
	阶段写入中 = "installing"
	阶段待关机 = "reboot"
	阶段关机中 = "rebooting"
	阶段复查中 = "verifying"
	阶段已解锁 = "unlocked"
	阶段失败   = "failed"
	阶段耗尽   = "exhausted"
	阶段卸载中 = "uninstalling"

	最大尝试次数 = 3
)

// 指标组 成功页展示的四项实测值。字段名必须是 ASCII，否则 json 无法导出。
type 指标组 struct {
	Rate   float64 `json:"rate"`
	Width  int     `json:"width"`
	Gen    int     `json:"gen"`
	Tops   float64 `json:"tops"`
	Tflops float64 `json:"tflops"`
	RT     int     `json:"rt"`
	Valid  bool    `json:"valid"`
}

// 存档结构 落盘到 %ProgramData%\40HXUnlockTool\状态.json。
type 存档结构 struct {
	Stage       string   `json:"stage"`
	Attempts    int      `json:"attempts"`
	PrevDefault string   `json:"prevDefault"`
	PrevOrder   []string `json:"prevOrder"`
	EntryGuid   string   `json:"entryGuid"`
	BootAt      string   `json:"bootAt"`
	GPUInstance string   `json:"gpuInstance"`
	GPUDisabled bool     `json:"gpuDisabled"`
	Gen3Blocked bool     `json:"gen3Blocked"`
	Video       string   `json:"video"`
	VideoSettled bool    `json:"videoSettled"`
	DevidSwap   bool     `json:"devidSwap"`
	Route       string   `json:"route"`
	LockAsked   bool     `json:"lockAsked"`
	LockFloor   bool     `json:"lockFloor"`
	LastReason  string   `json:"lastReason"`
}

// 快照 界面轮询得到的完整状态。
type 快照 struct {
	Phase        string   `json:"phase"`
	Progress     float64  `json:"progress"`
	Step         string   `json:"step"`
	Reason       string   `json:"reason"`
	Hint         string   `json:"hint"`
	Attempts     int      `json:"attempts"`
	MaxAttempts  int      `json:"maxAttempts"`
	Busy         bool     `json:"busy"`
	Items        []检测项 `json:"items"`
	Metrics     指标组   `json:"metrics"`
	HasGPU       bool     `json:"hasGpu"`
	GPUName      string   `json:"gpuName"`
	Block        int      `json:"block"`
	Warn         int      `json:"warn"`
	OtherDisplay bool     `json:"otherDisplay"`
	GPUDisabled  bool     `json:"gpuDisabled"`
	Video        string   `json:"video"`
	Version      string   `json:"version"`
	MaxGen       int      `json:"maxGen"`
	VideoW       int      `json:"videoW"`
	VideoH       int      `json:"videoH"`
	VideoHz      int      `json:"videoHz"`
	ComputeOK    bool     `json:"computeOk"`
	AskLock      bool     `json:"askLock"`
	LockFloor    bool     `json:"lockFloor"`
	LockMsg      string   `json:"lockMsg"`
	DevidSwap    bool     `json:"devidSwap"`
	Route        string   `json:"route"`
	Update      更新状态 `json:"update"`
}

type 流程 struct {
	mu    sync.Mutex
	阶段  string
	进度  float64
	步骤  string
	原因  string
	提示  string
	尝试  int
	报告  环境报告
	指标  指标组
	存档  存档结构
	上限  int
	显示  显示模式
	算力  bool
	忙碌  bool
	问锁频 bool
	锁频错误 string
	更新  更新状态
	日志  *日志器
}

func 新建流程(日志 *日志器) *流程 {
	return &流程{阶段: 阶段检测中, 日志: 日志, 存档: 读存档()}
}

func (f *流程) 记录(文本 string) { f.日志.写(文本) }

func (f *流程) 快照() 快照 {
	f.mu.Lock()
	defer f.mu.Unlock()
	阻断, 警告 := 计票(f.报告.项)
	项 := f.报告.项
	if 项 == nil {
		项 = []检测项{}
	}
	return 快照{
		Phase: f.阶段, Progress: f.进度, Step: f.步骤, Reason: f.原因, Hint: f.提示,
		Attempts: f.尝试, MaxAttempts: 最大尝试次数, Busy: f.忙碌,
		Items: 项, Metrics: f.指标,
		HasGPU: f.报告.有显卡, GPUName: f.报告.显卡名,
		Block: 阻断, Warn: 警告, Version: 版本号,
		OtherDisplay: f.报告.其它显示, GPUDisabled: f.报告.显卡已禁用,
		Video: f.存档.Video,
		MaxGen: f.上限, VideoW: f.显示.宽, VideoH: f.显示.高, VideoHz: f.显示.刷新,
		ComputeOK: f.算力,
		AskLock: f.问锁频, LockFloor: f.存档.LockFloor, LockMsg: f.锁频错误,
		DevidSwap: f.存档.DevidSwap,
		Route:     归一化路线(f.存档.Route),
		Update: f.更新,
	}
}

func 计票(项 []检测项) (int, int) {
	阻断, 警告 := 0, 0
	for _, x := range 项 {
		switch x.Status {
		case 档阻断:
			阻断++
		case 档提醒:
			警告++
		}
	}
	return 阻断, 警告
}

func 阻断项(项 []检测项) string {
	for _, x := range 项 {
		if x.Status == 档阻断 {
			if x.Why != "" {
				return x.Name + "：" + x.Why
			}
			return x.Name + " 不满足解锁条件。"
		}
	}
	return ""
}

func (f *流程) 设(阶段 string, 进度 float64, 步骤 string) {
	f.mu.Lock()
	f.阶段, f.进度, f.步骤 = 阶段, 进度, 步骤
	f.mu.Unlock()
}

func (f *流程) 推进(进度 float64, 步骤 string) {
	f.mu.Lock()
	f.进度, f.步骤 = 进度, 步骤
	f.mu.Unlock()
	// 各步骤本身耗时很短，界面轮询容易一闪而过；这里给每一步留出可见停留时间。
	time.Sleep(320 * time.Millisecond)
}

func (f *流程) 设提示(s string) {
	f.mu.Lock()
	f.提示 = s
	f.mu.Unlock()
}

/* ---------------- 存档 ---------------- */

func 读存档() 存档结构 {
	var 存 存档结构
	数据, err := os.ReadFile(状态文件())
	if err != nil {
		return 存
	}
	_ = json.Unmarshal(数据, &存)
	return 存
}

func 保存存档(存 存档结构) {
	数据, err := json.MarshalIndent(存, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(数据根目录(), 0o755)
	_ = os.WriteFile(状态文件(), 数据, 0o644)
}

func 开机时刻() time.Time {
	r, _, _ := 过程开机毫秒.Call()
	return time.Now().Add(-time.Duration(int64(r)) * time.Millisecond)
}

// 同一开机会话 判断记录是否产生于「本次开机之后」。
// 记录时间早于本次开机时间，说明中间经历过关机冷启动，必须重新复查。
func 同一开机会话(记录 string) bool {
	if 记录 == "" {
		return false
	}
	t, err := time.Parse(time.RFC3339, 记录)
	if err != nil {
		return false
	}
	差 := 开机时刻().Sub(t)
	return 差 < 0 && 差 > -3*time.Minute
}

/* ---------------- 检测 ---------------- */

// 重新检测 先出快速结果，随后异步补齐 ESP / BitLocker / 当前链路。
func (f *流程) 重新检测() {
	报 := 采集环境()
	f.mu.Lock()
	f.报告 = 报
	f.mu.Unlock()

	gofunc := func() {
		更新 := 补齐慢项()
		f.mu.Lock()
		for i := range f.报告.项 {
			if v, ok := 更新[f.报告.项[i].ID]; ok {
				f.报告.项[i] = v
			}
		}
		f.mu.Unlock()
	}
	go gofunc()
}

/* ---------------- 解锁 ---------------- */

func (f *流程) 开始解锁(保留尝试 bool) {
	f.mu.Lock()
	if f.忙碌 {
		f.mu.Unlock()
		return
	}
	f.忙碌 = true
	if !保留尝试 {
		f.尝试 = 0
		f.存档.Attempts = 0
	}
	// 用户主动重新解锁时重新允许请求 Gen3，由本轮复查重新判定。
	f.存档.Gen3Blocked = false
	f.阶段, f.进度, f.步骤, f.原因, f.提示 = 阶段写入中, 0, "准备解锁组件", "", ""
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.忙碌 = false
		f.mu.Unlock()
	}()

	f.记录("开始解锁流程（第 " + strconv.Itoa(f.尝试+1) + " 次）")

	if err := 解压组件(); err != nil {
		f.失败("无法释放内置组件："+err.Error(), false)
		return
	}
	f.推进(5, "校验启动环境")
	报 := 采集环境()
	慢 := 补齐慢项()
	for i := range 报.项 {
		if v, ok := 慢[报.项[i].ID]; ok {
			报.项[i] = v
		}
	}
	f.mu.Lock()
	f.报告 = 报
	f.mu.Unlock()

	if 原因 := 阻断项(报.项); 原因 != "" {
		f.失败(原因, false)
		return
	}

	f.推进(12, "部署解锁组件")
	结果 := 运行安装器(900*time.Second, "-y")
	f.记录("安装器退出码 " + strconv.Itoa(结果.码))
	f.mu.Lock()
	路线 := 归一化路线(f.存档.Route)
	f.mu.Unlock()
	// 官方驱动路线必须保留 SYSTEM 登录任务：设备号换号后，Gen3 速率只能由驱动加载后的
	// RM 请求（40HXInstaller -gen3）拉起，固件只负责打开能力位。装专用驱动时保留禁用，
	// 避免旧驱动配置下的 0x10E 蓝屏。
	if 路线 == "官方" {
		if 执行(30*time.Second, "schtasks.exe", "/change", "/tn", Gen3任务名, "/enable").码 == 0 {
			f.记录("已启用 Gen3 登录任务（官方驱动路线：由 RM 在驱动加载后请求 8 GT/s）")
		} else {
			f.记录("警告：Gen3 登录任务启用失败，链路可能停留在低速率")
		}
	} else if 执行(30*time.Second, "schtasks.exe", "/change", "/tn", Gen3任务名, "/disable").码 == 0 {
		f.记录("已禁用自动 Gen3 登录任务（专用驱动路线，避免 0x10E）")
	}

	// 视频输出与 Gen3 / 算力互不依赖，失败只记录、不中断主流程。
	f.推进(30, "准备视频输出")
	f.mu.Lock()
	设备号伪装 := 路线 != "专用"
	f.mu.Unlock()
	视频 := 准备视频输出(f.记录, 设备号伪装)
	f.mu.Lock()
	f.存档.Video = 视频.文本()
	f.存档.Route = 路线
	f.存档.DevidSwap = 设备号伪装
	视频存档 := f.存档
	f.mu.Unlock()
	保存存档(视频存档)
	写Gen3策略值(f.记录)

	f.推进(66, "核对固件启动项")
	启动项, 默认项 := 查固件启动项()
	if 启动项 == "" {
		// 自定义启动项缺失时退回内置 EFI Shell 通道：上游安装器本就把启动顺序
		// 指向 Shell，由 ESP 上的 startup.nsh 拉起解锁固件。
		if 有启动脚本() {
			if guid := 查Shell启动项(); guid != "" {
				启动项 = guid
				f.记录("未找到 40HX Unlock 启动项，改用内置 EFI Shell + startup.nsh 通道（" + guid + "）")
			}
		}
	}
	if 启动项 == "" {
		f.失败("安装器未写入固件启动项："+摘要(结果.输出), false)
		return
	}
	if !有Gen3任务() {
		f.记录("警告：未检测到 Gen3 登录任务")
	}

	f.推进(74, "接通开机执行通道")
	顺序, 默认项 := 读固件顺序()
	f.mu.Lock()
	if f.存档.PrevDefault == "" && 默认项 != "" && !strings.EqualFold(默认项, 启动项) {
		f.存档.PrevDefault = 默认项
	}
	if len(f.存档.PrevOrder) == 0 && len(顺序) > 0 {
		f.存档.PrevOrder = 顺序
	}
	f.存档.EntryGuid = 启动项
	f.存档.GPUInstance = 报.显卡实例
	f.存档.Stage = "待复查"
	f.存档.BootAt = 开机时刻().Format(time.RFC3339)
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)

	// 本机固件不执行 bcdedit 复制出来的应用型启动项，唯一可靠通道是固件自带的
	// EFI Shell：由 ESP 上的 startup.nsh 拉起解锁 EFI，解锁后再接手 bootmgfw。
	shell, 通道错 := 设开机执行通道()
	顺序生效 := 通道错 == nil
	if 通道错 != nil {
		f.记录("接通开机执行通道失败：" + 通道错.Error())
	}
	_ = 设默认启动项(shell)
	激活后, _ := 读固件顺序()
	f.记录("开机执行通道：Shell=" + shell + " 生效=" + strconv.FormatBool(顺序生效) + " " + strings.Join(激活后, " "))
	if !顺序生效 {
		f.记录("警告：固件未接受启动顺序修改，需要进 BIOS 把「UEFI: Built-in EFI Shell」设为第一启动项")
	}

	f.推进(80, "登记开机复查任务")
	exe, _ := os.Executable()
	复查登记失败 := false
	if err := 建复查任务(exe); err != nil {
		复查登记失败 = true
		f.记录("复查任务登记失败：" + err.Error())
	}

	f.推进(86, "核对链路状态")
	// 链路速率改由固件在驱动接管前完成 8 GT/s 训练；驱动侧 RM 的调速请求在
	// 这张挖矿 VBIOS 上会被拒绝并打断链路，这里不再下发请求。
	if 链 := 查询链路(); 链.有 {
		f.记录("当前链路：" + 链路文本(链))
	}

	f.推进(94, "验证解锁结果")
	检查, _ := 运行检查(240 * time.Second)
	// 冷启动之前链路仍是原厂 Gen1，此时不具备判定条件，统一留到开机复查阶段验收。
	if 状态 := 检查.结论(); (状态 == "unlock_ok" || 状态 == "compute_only") && 从检查(检查).Gen >= 3 {
		f.成功(检查)
		return
	}

	f.设(阶段待关机, 100, "")
	if 顺序生效 {
		文本 := "组件已写入，请执行关机（不要用系统重启），关机后按电源键开机即自动生效。若开机后显示异常或显卡报错，进入安全模式运行本工具执行「卸载并还原」可恢复原状。"
		if 视频.状态 == 视频已就绪 {
			文本 = "组件已写入，请执行关机（不要用系统重启），关机后按电源键开机即自动生效。冷启动后显卡按 1F06 / 1F07 设备号上报，" +
				"若系统提示重新安装显卡驱动，请安装对应的官方 GeForce 驱动；若开机后显示异常，" +
				"进入安全模式运行本工具执行「卸载并还原」可恢复原状。"
		}
		f.设提示(文本)
	} else {
		f.设提示("组件已写入，但固件未接受启动顺序修改：请进 BIOS 把「UEFI: Built-in EFI Shell」设为第一启动项后再冷启动。")
	}
	if 复查登记失败 {
		f.设提示("组件已写入。开机自动复查任务未能登记，开机进入桌面后请手动运行本程序完成复查。")
	}
}

// 删除Gen3登录任务 移除安装器登记的「40HX PCIe Gen3 Bring-up」SYSTEM 登录任务。
// 该任务会在登录后自行请求 Gen3 调速，与本工具的开机复查互相冲突。
func 删除Gen3登录任务(记录 func(string)) {
	if 记录 == nil {
		记录 = func(string) {}
	}
	结果 := 执行(30*time.Second, "schtasks.exe", "/delete", "/tn", "40HX PCIe Gen3 Bring-up", "/f")
	if 结果.码 == 0 {
		记录("已移除重复的 Gen3 登录任务")
	}
}

// 重新初始化显卡 让 NVIDIA 驱动脱挂再重挂一次。上游 Gen2 实测与研究记录都表明：
// 首次调速请求通常不生效，驱动重新初始化后的第二次请求才能真正切到目标速率。
func (f *流程) 重新初始化显卡(实例 string) bool {
	if 实例 == "" {
		f.记录("未取得显卡实例路径，跳过驱动重新初始化")
		return false
	}
	f.记录("重新初始化显卡驱动（禁用后重新启用）")
	if err := 禁用显卡设备(实例); err != nil {
		f.记录("禁用显卡失败：" + err.Error())
		return false
	}
	time.Sleep(3 * time.Second)
	if err := 启用显卡设备(实例); err != nil {
		f.记录("启用显卡失败：" + err.Error())
		return false
	}
	for i := 0; i < 20; i++ {
		time.Sleep(3 * time.Second)
		if 链 := 查询链路(); 链.有 {
			f.记录("驱动已就绪，链路：" + 链路文本(链))
			return true
		}
	}
	f.记录("等待驱动就绪超时")
	return false
}

// 标记Gen3阻止 记录「本机 Gen3 请求会让显卡掉线」，下一次开机复查不再自动请求。
func (f *流程) 标记Gen3阻止() {
	f.mu.Lock()
	f.存档.Gen3Blocked = true
	标识 := strings.TrimSpace(f.存档.EntryGuid)
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)

	// 上一次请求 Gen3 已经把显卡打断；此时再让固件在开机时去操作显卡，
	// 会出现卡在开机 logo、需要手动断电重开的情况，因此取消开机解锁启动项，
	// 保证下一次开机直接进入 Windows。
	if 标识 == "" {
		return
	}
	if !strings.HasPrefix(标识, "{") {
		标识 = "{" + 标识 + "}"
	}
	结果 := 执行(30*time.Second, "bcdedit.exe", "/delete", 标识, "/f")
	f.记录("已取消开机解锁启动项（退出码 " + strconv.Itoa(结果.码) + "），下次开机直接进入 Windows")
}

// 冷启动失败原因 若解锁后的那次冷启动发生过蓝屏重启，用明确说明替代通用文案，
// 避免把驱动崩溃误报成「没走启动项」。
func (f *流程) 冷启动失败原因(默认 string) (string, bool) {
	f.mu.Lock()
	记录 := f.存档.BootAt
	f.mu.Unlock()
	起, err := time.Parse(time.RFC3339, 记录)
	if err != nil {
		return 默认, false
	}
	码, 有 := 最近蓝屏(起)
	if !有 {
		return 默认, false
	}
	说明 := "上一次冷启动在显卡驱动加载阶段蓝屏重启（" + 码 + "）"
	if 码 == "0X0000010E" {
		说明 += "，显存管理内部错误"
	}
	return 说明 + "，解锁状态已随重启丢失。已自动关闭 Gen3 开机解锁以免再次蓝屏；请执行「卸载并还原」后重新解锁并冷启动。", true
}

func (f *流程) 失败(原因 string, 可重试 bool) {
	f.记录("失败：" + 原因)
	f.mu.Lock()
	if 可重试 {
		f.尝试++
	}
	f.原因 = 原因
	f.存档.Attempts = f.尝试
	f.存档.LastReason = 原因
	f.存档.Stage = "失败"
	f.阶段 = 阶段失败
	if 可重试 && f.尝试 >= 最大尝试次数 {
		f.存档.Stage = "耗尽"
		f.阶段 = 阶段耗尽
	}
	f.进度 = 100
	f.步骤 = ""
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)
}

// 提升到Gen2 驱动加载后链路会回到 2.5 GT/s，这里通过上游 RM 通道（
// NV2080_CTRL_CMD_BUS_SET_PCIE_SPEED）请求 5 GT/s。本卡 RM 的链路能力上限就是 Gen2，
// 直接请求 8 GT/s 会返回 NV_ERR_NOT_SUPPORTED，所以只请求 Gen2 并等待链路稳定。
func (f *流程) 提升到Gen2(链 链路信息) 链路信息 {
	if 链.有 && 链.代 >= 2 {
		return 链
	}
	环境 := []string{"CMP40_MAX_SPEED=2"}
	for 次 := 1; 次 <= 3; 次++ {
		f.记录("请求 Gen2（第 " + strconv.Itoa(次) + " 次）")
		结果 := 运行安装器带环境(180*time.Second, 环境, "-gen3")
		已请求 := strings.Contains(结果.输出, "SET_PCIE_SPEED(2) -> status=0x0")
		time.Sleep(3 * time.Second)
		新链 := 查询链路()
		if 新链.有 && 新链.代 >= 2 {
			f.记录("链路已提升至 " + 链路文本(新链))
			return 新链
		}
		if !已请求 {
			f.记录("本轮 Gen2 请求未被驱动接受（status 非 0）")
		}
	}
	return 查询链路()
}

// 未达Gen3原因 链路上限没到 Gen3 时的说明。本卡原厂上限就是 Gen1，
// 因此「上限仍是 Gen1/Gen2」一律按未生效处理，不给完成页。
func (f *流程) 未达Gen3原因(组 指标组, 上限 int) string {
	if !组.Valid {
		return "无法读取当前 PCIe 链路状态，请确认显卡驱动正常后再复查一次。"
	}
	当前 := "Gen" + strconv.Itoa(组.Gen) + " x" + strconv.Itoa(组.Width)
	f.mu.Lock()
	开机 := f.存档.BootAt
	f.mu.Unlock()
	请求时刻, _ := time.Parse(time.RFC3339, 开机)
	诊断, 固件执行 := 固件诊断(请求时刻)
	if !固件执行 && 诊断 != "" {
		return 诊断
	}
	if 上限 > 0 && 上限 < 3 {
		return "链路上限仍为 Gen" + strconv.Itoa(上限) + " x" + strconv.Itoa(组.Width) +
			"（" + strconv.FormatFloat(2.5*math.Pow(2, float64(上限-1)), 'f', 1, 64) +
			" GT/s），未达到 Gen3 x16。解锁固件本次开机已执行，但门控没有保持到驱动加载之后：" +
			"请关闭快速启动（powercfg /h off）、冷关机后重新开机，再复查一次；" +
			"若固件日志里 GEN3: LINK 一行显示训练失败，说明该插槽或转接卡无法维持 8 GT/s。"
	}
	return "链路上限已达 Gen3，但当前链路仍为 " + 当前 + "，请冷关机后重新开机再复查一次。"
}

func (f *流程) 成功(检查 *检查报告) {
	组 := 从检查(检查)
	上限 := 0
	if 检查 != nil {
		上限 = int(检查.PCIe.MaxSpeed)
	}
	// 显卡驱动的 RM 在这张矿卡上只肯报 Gen1，而固件在开机阶段已经把能力位改成 Gen3，
	// 系统读到的上限才是真实能力，两者取大值作为判定依据。
	if 系统 := 系统链路上限(); 系统 > 上限 {
		上限 = 系统
	}
	// 判定只看「链路能力上限」：上限已是 Gen3 就说明固件门控生效、解锁成功，
	// 当前实际速率停在 Gen1 / Gen2 只属训练或空闲降速，在完成页标注即可。
	if !组.Valid || 上限 < 3 {
		f.失败(f.未达Gen3原因(组, 上限), true)
		return
	}
	// 保留开机复查任务：解锁完成后每次开机仍会自动弹回结果，便于确认新一次开机是否保持住。
	f.补全视频输出()
	视频 := f.刷新视频输出()
	模式 := 显示模式{}
	if strings.HasPrefix(视频, 视频已识别) || strings.HasPrefix(视频, 视频已解锁) {
		// 只在首次解锁成功时收敛一次刷新率；此后无论用户手动改成多少，
		// 都只读取当前模式，不再回改，避免覆盖用户自己的显示设置。
		f.mu.Lock()
		已收敛 := f.存档.VideoSettled
		f.mu.Unlock()
		上限 := 0
		if !已收敛 {
			上限 = 显示上限()
		}
		模式 = 收敛显示刷新(f.记录, 上限, !已收敛)
		if !已收敛 && 模式.有效 {
			f.mu.Lock()
			f.存档.VideoSettled = true
			f.mu.Unlock()
		}
	}
	能力上限 := 0
	if 检查 != nil {
		能力上限 = int(检查.PCIe.MaxSpeed)
	}
	// 能力上限以 RM 读到的 GPU 侧能力为准：固件把熔丝影子改成 Gen3 后，RM 的 max 仍只报
	// Gen2，只有 genInfo 里的 gpu 字段反映真实能力位，缺了它会把 Gen3 误显示成 Gen2。
	if 链 := 查询链路(); 链.有 && 链.最高代 > 能力上限 {
		能力上限 = 链.最高代
	}
	// 显示接口可用时询问是否设置核心频率下限：本卡低功耗档位切换激进，
	// 部分配置下核心频率会在 P3 与 P8 之间反复抖动，表现为画面闪烁与顿挫。
	显示可用 := strings.HasPrefix(视频, 视频已识别) || strings.HasPrefix(视频, 视频已解锁)
	f.mu.Lock()
	if 显示可用 && !f.存档.LockAsked && !f.存档.LockFloor {
		f.问锁频 = true
	}
	f.阶段 = 阶段已解锁
	f.进度 = 100
	f.步骤 = ""
	f.原因 = ""
	f.提示 = ""
	f.上限 = 能力上限
	f.显示 = 模式
	f.算力 = 检查 != nil && 检查.Compute.Unlocked
	if 模式.上限 > 0 && 模式.有效 {
		f.提示 = "视频输出已解锁，显示接口工作正常；为保证稳定，刷新率已自动收敛至 " +
			strconv.Itoa(模式.上限) + "Hz 以内。"
	}
	if 组.Gen < 3 {
		说明 := "算力与 RT 已解锁，链路当前为 Gen" + strconv.Itoa(组.Gen) + " x" + strconv.Itoa(组.Width)
		if 组.Gen == 2 {
			说明 += "（5 GT/s）。驱动上报的链路能力上限为 Gen2，8 GT/s 请求会被驱动直接拒绝，" +
				"因此 Gen2 已是本机当前可稳定达到的最高速率。"
		} else {
			说明 += "，未达到 Gen3 的 8 GT/s，属链路训练结果差异；冷关机后重新开机可再次训练。"
		}
		f.提示 = 说明
	}
	f.指标 = 组
	f.存档.Video = 视频
	f.存档.Stage = "已解锁"
	f.存档.Attempts = f.尝试
	f.存档.LastReason = ""
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)
	f.记录("解锁成功：Gen" + strconv.Itoa(组.Gen) + " x" + strconv.Itoa(组.Width))
}

// 答复锁频 记录用户对核心频率下限的选择，确认后立即生效；失败时保留询问并回显原因。
func (f *流程) 答复锁频(应用 bool) {
	f.mu.Lock()
	f.问锁频 = false
	f.锁频错误 = ""
	f.存档.LockAsked = true
	f.存档.LockFloor = 应用
	存 := f.存档
	f.mu.Unlock()
	if !应用 {
		保存存档(存)
		f.记录("用户选择暂不设置核心频率下限")
		return
	}
	if err := 设置频率下限(true); err != nil {
		f.mu.Lock()
		f.存档.LockFloor = false
		f.存档.LockAsked = false
		f.锁频错误 = err.Error()
		f.问锁频 = true
		存 = f.存档
		f.mu.Unlock()
		保存存档(存)
		f.记录("设置核心频率下限失败：" + err.Error())
		return
	}
	保存存档(存)
	f.记录("已设置核心频率下限，用于消除画面闪烁与顿挫")
}

// 补全视频输出 首次运行时解锁固件还没导出原版 VBIOS，冷启动后的复查阶段自动补齐，
// 让用户只需要点一次按钮、再按一次电源键。
func (f *流程) 补全视频输出() {
	f.mu.Lock()
	待补 := strings.HasPrefix(f.存档.Video, 视频待补全)
	开机记录 := f.存档.BootAt
	f.mu.Unlock()
	// 换设备号或换驱动后驱动实例会重建，覆盖值留在旧实例上，这里按当前实例补写一次。
	if !待补 && 视频覆盖缺失() {
		f.记录("检测到当前显示实例缺少 VBIOS 覆盖值，按新实例重写视频输出")
		待补 = true
	}
	if !待补 || 同一开机会话(开机记录) {
		return
	}
	f.记录("开始补全视频输出")
	f.mu.Lock()
	设备号伪装 := f.存档.DevidSwap
	f.mu.Unlock()
	结果 := 准备视频输出(f.记录, 设备号伪装)
	f.mu.Lock()
	f.存档.Video = 结果.文本()
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)
}

// 刷新视频输出 解锁流程处理过视频输出时，用当前实测状态更新成功页文案。
// 冷启动之前的「未生效」属正常现象，保留「已就绪」，避免误报失败。
func (f *流程) 刷新视频输出() string {
	f.mu.Lock()
	已有 := f.存档.Video
	开机记录 := f.存档.BootAt
	f.mu.Unlock()
	if 已有 == "" || strings.HasPrefix(已有, 视频待补全) {
		return 已有
	}
	结果 := 验证显示输出()
	if 结果.状态 == 视频已识别 || 结果.状态 == 视频已解锁 {
		return 结果.文本()
	}
	if 同一开机会话(开机记录) {
		return 已有
	}
	return 结果.文本()
}

// 归一化路线 空值按官方驱动处理：解锁时一并写入 DEVID.CFG 换号。
func 归一化路线(路线 string) string {
	if 路线 == "专用" {
		return "专用"
	}
	return "官方"
}

// 设驱动路线 记录解锁时采用的驱动路线。官方=解锁时一并换号并安装 NVIDIA 官方驱动；
// 专用=保持原厂 1F0B，继续配 40HX 专用驱动。此操作只记偏好，不立即改动 ESP。
func (f *流程) 设驱动路线(路线 string) error {
	路线 = 归一化路线(路线)
	f.mu.Lock()
	f.存档.Route = 路线
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)
	说明 := "官方驱动（解锁时一并换号）"
	if 路线 == "专用" {
		说明 = "40HX 专用驱动（保持原厂 1F0B）"
	}
	f.记录("驱动路线已设为" + 说明)
	return nil
}

// 设设备号伪装 立即写入或删除 ESP 上的 DEVID.CFG，冷启动后由固件按 1F06 / 1F07 上报设备号。
// 伪装后必须安装 NVIDIA 官方驱动，否则 Windows 会因设备号与 40HX 专用驱动不匹配报代码 43。
func (f *流程) 设设备号伪装(开 bool) error {
	if err := 写设备ID开关(开); err != nil {
		f.记录("设备号伪装切换失败：" + err.Error())
		return err
	}
	f.mu.Lock()
	f.存档.DevidSwap = 开
	if 开 {
		f.存档.Route = "官方"
	} else {
		f.存档.Route = "专用"
	}
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)
	if 开 {
		f.记录("已开启设备号伪装（DEVID.CFG=1），冷启动后设备号变为 1F06 / 1F07")
	} else {
		f.记录("已关闭设备号伪装（DEVID.CFG 已删除），冷启动后恢复原厂 1F0B")
	}
	return nil
}

func 从检查(检查 *检查报告) 指标组 {
	组 := 指标组{RT: 34}
	if 检查 == nil {
		return 组
	}
	代 := int(检查.PCIe.LinkSpeed)
	组.Gen = 代
	组.Width = int(检查.PCIe.LinkWidth)
	if 代 > 0 {
		组.Rate = 2.5 * math.Pow(2, float64(代-1))
	}
	if 检查.Compute.Dp4a != nil {
		组.Tops = *检查.Compute.Dp4a
	}
	if 检查.Compute.Wmma != nil {
		组.Tflops = *检查.Compute.Wmma
	}
	组.Valid = 代 > 0
	return 组
}

/* ---------------- 复查 ---------------- */

func (f *流程) 复查() {
	f.mu.Lock()
	if f.忙碌 {
		f.mu.Unlock()
		return
	}
	f.忙碌 = true
	f.阶段, f.进度, f.步骤, f.原因, f.提示 = 阶段复查中, 0, "准备复查", "", ""
	实例 := f.存档.GPUInstance
	已禁用 := f.存档.GPUDisabled
	Gen3已阻止 := f.存档.Gen3Blocked
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.忙碌 = false
		f.mu.Unlock()
	}()

	if 实例 == "" {
		报 := 采集环境()
		f.mu.Lock()
		f.报告 = 报
		f.mu.Unlock()
		实例 = 报.显卡实例
	}

	if 已禁用 && 实例 != "" {
		f.推进(6, "恢复显卡设备")
		if err := 启用显卡设备(实例); err != nil {
			f.记录("启用显卡失败：" + err.Error())
		} else {
			f.记录("显卡设备已恢复启用")
		}
		f.mu.Lock()
		f.存档.GPUDisabled = false
		存 := f.存档
		f.mu.Unlock()
		保存存档(存)
		time.Sleep(10 * time.Second)
	}

	// 冷启动后解锁固件已导出原版 VBIOS，先把视频输出补齐，避免被 Gen3 结果拖住。
	f.补全视频输出()

	初链 := 查询链路()
	f.记录("开机实测：" + 链路文本(初链) + "，掉卡=" + strconv.FormatBool(显卡掉卡()))
	// 驱动加载后链路会回落到 2.5 GT/s，这里通过 RM 通道把它提到本卡可持续的 5 GT/s。
	if 初链.有 && 初链.代 < 2 && !显卡掉卡() {
		f.推进(16, "提升 PCIe 链路到 Gen2")
		初链 = f.提升到Gen2(初链)
	}
	请求时刻, _ := time.Parse(time.RFC3339, f.存档.BootAt)
	诊断, 固件执行 := 固件诊断(请求时刻)
	if 诊断 != "" {
		f.记录("固件诊断：" + 诊断)
	}

	// 本次开机解锁固件没有执行时，链路上限仍是原厂值，任何调速请求都打不开门控，
	// 显示接口也不会被点亮，直接给出可执行的排查说明，避免误判成硬件上限。
	if 初链.有 && 初链.最高代 < 3 && !固件执行 {
		f.推进(30, "核对解锁固件执行情况")
		f.失败(诊断, true)
		return
	}

	// 上一轮请求 Gen3 已经让显卡掉线时不再自动重复，避免每次开机都把显卡打断。
	if Gen3已阻止 {
		f.记录("上一轮 Gen3 请求导致显卡掉线，本轮不再自动请求 Gen3")
		f.推进(40, "验证解锁结果")
		报, _ := 运行检查(240 * time.Second)
		if 报 == nil {
			f.失败("检测程序无响应，请重新检测后再试。", true)
			return
		}
		if 状态 := 报.结论(); 状态 == "unlock_ok" || 状态 == "compute_only" {
			f.成功(报)
			f.mu.Lock()
			f.提示 = "算力与 RT 已解锁。请求 Gen3 会让本机显卡从 PCIe 总线掉线，已停止自动请求；" +
				"如需再次尝试 Gen3，请先在 BIOS 开启 Above 4G Decoding、把 PCIe 链路速率设为 Auto，再点「再试一次」。"
			f.mu.Unlock()
			return
		}
		f.失败(结论说明(报.结论(), 报), true)
		return
	}

	// 链路上限没到 Gen3：交给 成功 判定，Gen2 按成功并标注，原厂 Gen1 按未生效。
	if 初链.有 && 初链.最高代 >= 1 && 初链.最高代 < 3 {
		f.记录("链路上限 Gen" + strconv.Itoa(初链.最高代) + "，未达到 Gen3，按实测结果判定")
		f.推进(40, "验证解锁结果")
		报, _ := 运行检查(240 * time.Second)
		if 报 == nil {
			f.失败("检测程序无响应，请重新检测后再试。", true)
			return
		}
		f.成功(报)
		return
	}

	// Gen3 由解锁固件在驱动接管链路之前训练完成，Windows 侧不再向 RM 请求调速：
	// 这张挖矿 VBIOS 上 SET_PCIE_SPEED(3) 会返回 0x40 并把显卡从总线直接打断。
	if 显卡掉卡() {
		f.记录("显卡已从 PCIe 总线掉线（GPU is lost）")
		f.标记Gen3阻止()
		f.失败("显卡当前不在 PCIe 总线上（Gen0 x0）。请关机后冷启动一次恢复显卡，再点「再试一次」。", false)
		return
	}

	后链 := 查询链路()
	f.记录("复查链路：" + 链路文本(后链))

	// 不再从 Windows 侧下发调速请求：该请求会把链路压到 5 GT/s，并让驱动上报的上限停在
	// Gen2，反而盖掉固件在开机阶段训练出的 Gen3 结果。速率只由固件决定，这里只做读数。
	if 后链.有 && 后链.代 < 2 {
		f.记录("当前链路偏低（可能是空闲降速），不向驱动请求调速，速率只由开机固件决定")
	}

	f.推进(40, "验证解锁结果")
	报, _ := 运行检查(240 * time.Second)
	if 报 == nil {
		f.失败("检测程序无响应，请重新检测后再试。", true)
		return
	}
	f.记录("复查结论：" + 报.结论())
	if 状态 := 报.结论(); 状态 == "unlock_ok" || 状态 == "compute_only" {
		f.成功(报)
		return
	}

	状态 := 报.结论()
	原因, 蓝屏 := f.冷启动失败原因(结论说明(状态, 报))
	if 状态 == "driver_not_ready" {
		f.mu.Lock()
		伪装 := f.存档.DevidSwap
		f.mu.Unlock()
		原因, 蓝屏 = 驱动失败原因(伪装), false
	}
	if 诊断 != "" && 状态 != "driver_not_ready" {
		原因 = 诊断
	}
	if 后链.有 && 后链.最高代 >= 3 && 后链.代 < 3 {
		// 门控已开、上限已是 Gen3，但固件这次训练没落到 8GT/s。
		原因 = "固件已打开 Gen3 门控（链路上限 Gen" + strconv.Itoa(后链.最高代) +
			"），但本次 8GT/s 训练没有成功，链路仍是 Gen" + strconv.Itoa(后链.代) + " x" + strconv.Itoa(后链.宽) +
			"。请查看「最近固件日志」里的 GEN3: LINK 行；再冷启动一次可重试训练。"
	}
	f.失败(原因, 状态 != "legacy_boot_no_efi")
	if 蓝屏 {
		f.关闭Gen3开机解锁()
	}
}

// 关闭Gen3开机解锁 冷启动蓝屏后清掉 GEN3.CFG 与登录任务，
// 保证下一次开机不再重演蓝屏；用户重新解锁时安装器会再次启用。
func (f *流程) 关闭Gen3开机解锁() {
	if _, err := os.Stat(组件路径(组件安装器)); err != nil {
		return
	}
	结果 := 运行安装器(180*time.Second, "-gen3-disable", "-silent")
	f.记录("已关闭 Gen3 开机解锁（退出码 " + strconv.Itoa(结果.码) + "）")
}

// 再试一次 重新完整部署一次再关机冷启动。
// 不在这里禁用显卡：冷启动时解锁固件刚刚建立的门控状态，
// 一旦在 Windows 里重新启用设备，驱动会重新初始化 GPU，解锁随即失效。
func (f *流程) 再试一次() {
	f.mu.Lock()
	if f.忙碌 {
		f.mu.Unlock()
		return
	}
	已禁用 := f.存档.GPUDisabled
	实例 := f.存档.GPUInstance
	f.mu.Unlock()

	if 已禁用 && 实例 != "" {
		if err := 启用显卡设备(实例); err != nil {
			f.记录("恢复显卡设备失败：" + err.Error())
		} else {
			f.记录("显卡设备已恢复启用")
		}
		f.mu.Lock()
		f.存档.GPUDisabled = false
		存 := f.存档
		f.mu.Unlock()
		保存存档(存)
		time.Sleep(3 * time.Second)
	}

	f.记录("重新部署解锁组件后重试")
	f.开始解锁(true)
}

// 就地复查 在系统内直接验证解锁结果，不需要关机。
// 链路速率由解锁固件在开机时训练，这里不再向 RM 请求调速。
func (f *流程) 就地复查() bool {
	if 链 := 查询链路(); 链.有 {
		f.记录("当前链路：" + 链路文本(链))
	}
	f.推进(70, "验证解锁结果")
	报, _ := 运行检查(240 * time.Second)
	if 报 == nil {
		return false
	}
	if 状态 := 报.结论(); 状态 == "unlock_ok" || 状态 == "compute_only" {
		f.成功(报)
		return true
	}
	return false
}

// 启动项 返回已登记的解锁启动项 GUID。
func (f *流程) 启动项() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.存档.EntryGuid
}

/* ---------------- 卸载 ---------------- */

func (f *流程) 开始卸载() {
	f.mu.Lock()
	if f.忙碌 {
		f.mu.Unlock()
		return
	}
	f.忙碌 = true
	f.阶段, f.进度, f.步骤, f.原因, f.提示 = 阶段卸载中, 0, "卸载解锁组件", "", ""
	原默认 := f.存档.PrevDefault
	原顺序 := f.存档.PrevOrder
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.忙碌 = false
		f.mu.Unlock()
	}()

	f.记录("开始卸载并还原")
	结果 := 运行安装器(900*time.Second, "-uninstall", "-y")
	f.记录("卸载退出码 " + strconv.Itoa(结果.码))

	f.推进(30, "还原视频输出")
	还原视频输出(f.记录)

	// 曾设置过核心频率下限的，随卸载一并恢复驱动默认频率策略。
	f.mu.Lock()
	锁过 := f.存档.LockFloor
	f.mu.Unlock()
	if 锁过 {
		if err := 设置频率下限(false); err != nil {
			f.记录("恢复默认频率策略失败：" + err.Error())
		} else {
			f.记录("已恢复驱动默认频率策略")
		}
	}

	// 上游卸载会删除「40HX Unlock」启动项，这里把固件启动顺序与默认项还原。
	恢复启动顺序(原顺序)
	if 原默认 != "" {
		if err := 设默认启动项(原默认); err != nil {
			f.记录("恢复原默认启动项失败：" + err.Error())
			_ = 设默认启动项("{bootmgr}")
		}
	} else {
		_ = 设默认启动项("{bootmgr}")
	}
	删复查任务()
	_ = os.Remove(状态文件())

	f.mu.Lock()
	f.存档 = 存档结构{}
	f.尝试 = 0
	f.指标 = 指标组{}
	f.阶段, f.进度, f.步骤 = 阶段检测中, 0, ""
	f.原因 = ""
	f.提示 = "已卸载并还原到未解锁状态。"
	f.mu.Unlock()

	f.重新检测()
}

/* ---------------- 开机接管 ---------------- */

func (f *流程) 启动接管() {
	go func() {
		f.重新检测()
		f.mu.Lock()
		阶段 := f.存档.Stage
		开机记录 := f.存档.BootAt
		上次原因 := f.存档.LastReason
		伪装 := f.存档.DevidSwap
		f.mu.Unlock()

		// 让 ESP 上的设备号开关与本地记录一致：旧版本写入的伪装文件会在本次启动被清掉。
		if err := 同步设备号开关(伪装); err != nil {
			f.记录("设备号开关同步失败：" + err.Error())
		} else {
			f.记录("设备号开关已同步（伪装=" + strconv.FormatBool(伪装) + "）")
		}

		switch 阶段 {
		case "待复查":
			if 同一开机会话(开机记录) {
				f.设(阶段待关机, 100, "")
				f.设提示("组件已写入，关机后开机即自动生效。")
			} else {
				f.复查()
			}
		case "已解锁":
			// 解锁是易失的，每次开机（含重启）都要由固件重新执行一次；这里再钉一遍启动顺序，
			// 让下一次重启也尽量走 EFI Shell 通道，而不是直接进 Windows。
			if shell := 查Shell启动项(); shell != "" {
				if 强制开机通道(shell) {
					f.记录("已确认开机执行通道仍指向 EFI Shell")
				} else {
					f.记录("警告：固件未接受开机执行通道修改，请进 BIOS 把「UEFI: Built-in EFI Shell」设为第一启动项")
				}
			}
			f.核对已解锁()
		case "失败", "耗尽":
			f.mu.Lock()
			f.原因 = 上次原因
			if 阶段 == "耗尽" {
				f.阶段 = 阶段耗尽
			} else {
				f.阶段 = 阶段失败
			}
			f.mu.Unlock()
		}
	}()
}

// 重置 回到检测页并清空重试计数（用于「重新检测」按钮）。
func (f *流程) 重置() {
	f.mu.Lock()
	if f.忙碌 {
		f.mu.Unlock()
		return
	}
	f.阶段, f.进度, f.步骤, f.原因, f.提示 = 阶段检测中, 0, "", "", ""
	f.尝试 = 0
	f.存档.Stage = ""
	f.存档.Attempts = 0
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)
	f.重新检测()
}

func (f *流程) 核对已解锁() {
	检查, _ := 运行检查(240 * time.Second)
	if 状态 := 检查.结论(); 状态 == "unlock_ok" || 状态 == "compute_only" {
		f.成功(检查)
		return
	}
	f.mu.Lock()
	f.指标 = 指标组{}
	f.阶段 = 阶段检测中
	f.原因 = ""
	f.提示 = "当前未处于解锁状态（" + 结论说明(检查.结论(), 检查) + "）"
	f.存档.Stage = ""
	f.存档.Attempts = 0
	f.尝试 = 0
	存 := f.存档
	f.mu.Unlock()
	保存存档(存)
}
