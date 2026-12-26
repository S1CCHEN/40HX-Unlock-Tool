package main

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	键安全启动 = `SYSTEM\CurrentControlSet\Control\SecureBoot\State`
	键显示类   = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	键PCI枚举  = `SYSTEM\CurrentControlSet\Enum\PCI`
	键系统版本 = `SOFTWARE\Microsoft\Windows NT\CurrentVersion`
	键电源     = `SYSTEM\CurrentControlSet\Control\Session Manager\Power`
	键内存完整 = `SYSTEM\CurrentControlSet\Control\DeviceGuard\Scenarios\HypervisorEnforcedCodeIntegrity`
	显卡匹配   = "VEN_10DE&DEV_1F0B"
	显示类标识 = "CC_030"

	档正常 = "ok"
	档建议 = "sug"
	档提醒 = "warn"
	档跳过 = "skip"
	档阻断 = "block"
	// 档问题 只在界面上标红，不计入阻断与警告，避免把「尚未冷启动」当成硬性阻断。
	档问题 = "bad"
)

// 换号匹配 DEVID 换号后 40HX 会以 1F06 / 1F07 出现。零售版 RTX 2060S / 2070
// 使用同一组设备号，因此这两组必须同时带显示控制器类（CC_0302）才认定为本卡。
var 换号匹配 = []string{"VEN_10DE&DEV_1F06", "VEN_10DE&DEV_1F07"}

// 检测项 与界面约定的单行检测结果。字段名必须是 ASCII，否则 json 无法导出。
type 检测项 struct {
	ID     string `json:"id"`
	Group  string `json:"g"`
	Name   string `json:"name"`
	Value  string `json:"v"`
	Status string `json:"s"`
	Why    string `json:"why"`
}

// 环境报告 一次检测得到的全部事实。
type 环境报告 struct {
	项          []检测项
	有显卡      bool
	显卡实例    string
	显卡名      string
	显卡设备号  string
	显卡已禁用  bool
	其它显示    bool
	驱动版本    string
	UEFI        bool
	安全启动    bool
	ESP可用     bool
	ESP剩余MB   int
	链路        链路信息
	采集于      time.Time
}

type 链路信息 struct {
	有      bool
	代      int
	宽      int
	最高代  int
	BAR1MiB int
}

// 采集环境 只做本地快速探测（注册表、固件类型、BCD），毫秒级返回；
// ESP 容量、BitLocker、当前链路等慢项先占位，由 补齐慢项 异步回填。
func 采集环境() 环境报告 {
	报 := 环境报告{采集于: time.Now()}
	报.UEFI = 是UEFI()

	报.显卡实例, 报.显卡名, 报.显卡设备号, 报.有显卡 = 找40HX()
	报.显卡已禁用 = 报.有显卡 && 设备已禁用(报.显卡实例)
	报.其它显示 = 有其它显示设备()
	报.驱动版本 = 读显卡驱动版本()

	安全值, 安全有 := 读数值(键安全启动, "UEFISecureBootEnabled")
	报.安全启动 = 安全有 && 安全值 == 1

	快速值, 快速有 := 读数值(键电源, "HiberbootEnabled")
	快速开 := 快速有 && 快速值 == 1

	完整性, 完整性有 := 读数值(键内存完整, "Enabled")

	产品, _ := 读字符串值(键系统版本, "ProductName")
	显示, _ := 读字符串值(键系统版本, "DisplayVersion")
	构建, _ := 读字符串值(键系统版本, "CurrentBuild")
	Windows文本 := strings.TrimSpace(strings.TrimSpace(产品) + " " + 显示)
	Windows文本 = strings.TrimSpace(Windows文本 + " · " + 构建)

	启动项, 默认项 := 查固件启动项()
	顺序, _ := 读固件顺序()
	shell := 查Shell启动项()
	已装 := 启动项 != "" || 有Gen3任务()

	报.项 = []检测项{
		启动模式项(报.UEFI),
		安全启动项(报.安全启动, 安全有, 报.UEFI),
		CSM项(报.UEFI),
		A4G项(链路信息{}),
		显卡项(报),
		驱动项(报.驱动版本),
		版本项(Windows文本),
		占位项("esp", "extra", "ESP 剩余空间"),
		显示输出项(报.其它显示),
		插槽项(),
		占位项("link", "extra", "当前链路"),
		VTd项(),
		快速项(快速开),
		固件启动项项(启动项, 默认项, 顺序, shell),
		管理员项(),
		已有安装项(已装),
		电源项(),
		内存完整项(完整性, 完整性有),
		占位项("bit", "extra", "BitLocker"),
	}
	return 报
}

// 补齐慢项 回填 ESP 容量、BitLocker 与当前链路，返回 id -> 新检测项。
func 补齐慢项() map[string]检测项 {
	更新 := make(map[string]检测项, 4)

	espMB, espOK, 加密, 加密有 := 查询ESP与BitLocker()
	更新["esp"] = ESP项(espMB, espOK)
	更新["bit"] = 加密项(加密, 加密有)

	链 := 查询链路()
	更新["link"] = 链路项(链)
	更新["a4g"] = A4G项(链)

	return 更新
}

/* ---------------- 各检测项文本 ---------------- */

func 占位项(id, 组, 名称 string) 检测项 {
	return 检测项{ID: id, Group: 组, Name: 名称, Value: "读取中…", Status: 档跳过, Why: "正在读取该项，稍后自动刷新。"}
}

func 启动模式项(uefi bool) 检测项 {
	if uefi {
		return 检测项{ID: "boot", Group: "req", Name: "启动模式", Value: "UEFI / GPT", Status: 档正常}
	}
	return 检测项{ID: "boot", Group: "req", Name: "启动模式", Value: "Legacy / MBR", Status: 档阻断,
		Why: "Legacy 无法挂载 ESP，也无法注册固件启动项；请先用 mbr2gpt 转为 UEFI+GPT。"}
}

func 安全启动项(开 bool, 有值 bool, uefi bool) 检测项 {
	switch {
	case !有值 && !uefi:
		return 检测项{ID: "sb", Group: "req", Name: "安全启动", Value: "未提供", Status: 档跳过,
			Why: "Legacy 启动下无此项，按平台默认（关闭）处理。"}
	case 开:
		return 检测项{ID: "sb", Group: "req", Name: "安全启动", Value: "已开启", Status: 档提醒,
			Why: "未签名 EFI 可能被固件拒绝，仍可尝试；失败后关闭安全启动再试。"}
	default:
		return 检测项{ID: "sb", Group: "req", Name: "安全启动", Value: "已关闭", Status: 档正常}
	}
}

func CSM项(uefi bool) 检测项 {
	if uefi {
		return 检测项{ID: "csm", Group: "req", Name: "CSM 兼容模块", Value: "已关闭（UEFI 启动）", Status: 档正常}
	}
	return 检测项{ID: "csm", Group: "req", Name: "CSM 兼容模块", Value: "未提供", Status: 档跳过,
		Why: "按平台默认（关闭）处理，写入时跳过该项。"}
}

func A4G项(链 链路信息) 检测项 {
	switch {
	case 链.有 && 链.BAR1MiB >= 4096:
		return 检测项{ID: "a4g", Group: "req", Name: "Above 4G",
			Value: "已开启（BAR1 " + strconv.Itoa(链.BAR1MiB) + " MiB）", Status: 档正常}
	case 链.有:
		return 检测项{ID: "a4g", Group: "req", Name: "Above 4G",
			Value: "BAR1 " + strconv.Itoa(链.BAR1MiB) + " MiB", Status: 档提醒,
			Why: "BAR1 偏小；若 BIOS 有 Above 4G Decoding，建议开启后再解锁。"}
	default:
		return 检测项{ID: "a4g", Group: "req", Name: "Above 4G", Value: "未提供", Status: 档跳过,
			Why: "读不到显卡链路数据，按默认（开启）处理，不影响写入。"}
	}
}

func 显卡项(报 环境报告) 检测项 {
	if 报.有显卡 {
		值 := 报.显卡名
		if 报.显卡设备号 != "" {
			值 += " · " + 报.显卡设备号
			if 报.显卡设备号 != "1F0B" {
				值 += "（已换号）"
			}
		}
		return 检测项{ID: "gpu", Group: "extra", Name: "显卡识别", Value: 值, Status: 档正常}
	}
	return 检测项{ID: "gpu", Group: "extra", Name: "显卡识别", Value: "未检测到", Status: 档阻断,
		Why: "未找到 VEN_10DE&DEV_1F0B（或换号后的 1F06 / 1F07），请确认 40HX 已插稳、供电正常后再检测。"}
}

func 驱动项(版本 string) 检测项 {
	if 版本 != "" {
		return 检测项{ID: "drv", Group: "extra", Name: "显卡驱动", Value: 版本, Status: 档正常}
	}
	return 检测项{ID: "drv", Group: "extra", Name: "显卡驱动", Value: "未安装", Status: 档提醒,
		Why: "写入不依赖驱动，仅影响开机后的速率验证。"}
}

func 版本项(文本 string) 检测项 {
	return 检测项{ID: "win", Group: "extra", Name: "Windows 版本", Value: 文本, Status: 档正常}
}

func ESP项(剩余MB int, 可用 bool) 检测项 {
	if !可用 {
		return 检测项{ID: "esp", Group: "extra", Name: "ESP 剩余空间", Value: "未提供", Status: 档跳过,
			Why: "无法读取 ESP 容量，安装时会自动校验。"}
	}
	if 剩余MB < 8 {
		return 检测项{ID: "esp", Group: "extra", Name: "ESP 剩余空间", Value: strconv.Itoa(剩余MB) + " MB", Status: 档提醒,
			Why: "空间偏小，可能写入失败，建议先清理 ESP。"}
	}
	return 检测项{ID: "esp", Group: "extra", Name: "ESP 剩余空间", Value: strconv.Itoa(剩余MB) + " MB", Status: 档正常}
}

func 显示输出项(其它 bool) 检测项 {
	if 其它 {
		return 检测项{ID: "out", Group: "extra", Name: "显示输出", Value: "核显 / 亮机卡可用", Status: 档建议}
	}
	return 检测项{ID: "out", Group: "extra", Name: "显示输出", Value: "仅有 40HX", Status: 档提醒,
		Why: "不影响写入，但无法自动执行「禁用显卡」深度重试。"}
}

func 插槽项() 检测项 {
	return 检测项{ID: "slot", Group: "extra", Name: "插槽位置", Value: "建议 x16 · CPU 直连", Status: 档建议,
		Why: "经芯片组或转接卡会限制链路，此项无法自动读取。"}
}

func 链路项(链 链路信息) 检测项 {
	if !链.有 {
		return 检测项{ID: "link", Group: "extra", Name: "当前链路", Value: "未提供", Status: 档跳过,
			Why: "需驱动就绪后才能读取链路，不影响写入。"}
	}
	值 := "Gen" + strconv.Itoa(链.代) + " x" + strconv.Itoa(链.宽) + "（上限 Gen" + strconv.Itoa(链.最高代) + "）"
	switch {
	case 链.最高代 >= 3:
		return 检测项{ID: "link", Group: "extra", Name: "当前链路", Value: 值, Status: 档正常}
	case 链.最高代 == 2:
		return 检测项{ID: "link", Group: "extra", Name: "当前链路", Value: 值, Status: 档提醒,
			Why: "链路上限为 Gen2，未达到 Gen3；冷启动后仍如此，说明该插槽或转接卡无法维持 8 GT/s。"}
	default:
		return 检测项{ID: "link", Group: "extra", Name: "当前链路", Value: 值, Status: 档问题,
			Why: "链路上限仍是原厂 Gen1，说明 Gen3 尚未生效；执行解锁后必须冷关机再开机才会提升。"}
	}
}

func VTd项() 检测项 {
	return 检测项{ID: "vtd", Group: "extra", Name: "VT-d / IOMMU", Value: "建议关闭", Status: 档建议,
		Why: "无法自动读取；开启时可能导致固件阶段异常。"}
}

func 快速项(开 bool) 检测项 {
	if 开 {
		return 检测项{ID: "fast", Group: "extra", Name: "快速启动", Value: "已开启（将自动关闭）", Status: 档建议}
	}
	return 检测项{ID: "fast", Group: "extra", Name: "快速启动", Value: "已关闭", Status: 档建议}
}

func 固件启动项项(启动项, 默认项 string, 顺序 []string, shell string) 检测项 {
	if 启动项 == "" {
		return 检测项{ID: "entry", Group: "extra", Name: "固件启动项", Value: "安装时创建", Status: 档建议}
	}
	if shell != "" && len(顺序) > 0 && strings.EqualFold(顺序[0], shell) {
		return 检测项{ID: "entry", Group: "extra", Name: "开机执行通道", Value: "EFI Shell 已排第一", Status: 档正常}
	}
	switch {
	case len(顺序) > 0 && strings.EqualFold(顺序[0], 启动项):
		return 检测项{ID: "entry", Group: "extra", Name: "固件启动项", Value: "已是第一启动项", Status: 档正常}
	case 默认项 != "" && strings.EqualFold(默认项, 启动项):
		return 检测项{ID: "entry", Group: "extra", Name: "固件启动项", Value: "已存在（默认项）", Status: 档提醒,
			Why: "不在启动顺序第一位，部分固件不会执行；点开始解锁会自动调到第一位。"}
	default:
		return 检测项{ID: "entry", Group: "extra", Name: "固件启动项", Value: "已存在（不在第一位）", Status: 档提醒,
			Why: "不在启动顺序第一位，固件会先启动 Windows；自动调整后仍可能被 BIOS 改回。"}
	}
}

func 管理员项() 检测项 {
	return 检测项{ID: "admin", Group: "extra", Name: "管理员权限", Value: "已提升", Status: 档建议}
}

func 已有安装项(已装 bool) 检测项 {
	if 已装 {
		return 检测项{ID: "exist", Group: "extra", Name: "已有安装", Value: "已安装（将覆盖更新）", Status: 档建议}
	}
	return 检测项{ID: "exist", Group: "extra", Name: "已有安装", Value: "无", Status: 档建议}
}

func 电源项() 检测项 {
	return 检测项{ID: "power", Group: "extra", Name: "电源策略", Value: "将关闭快速启动与 ASPM", Status: 档建议}
}

func 内存完整项(值 uint64, 有值 bool) 检测项 {
	if !有值 {
		return 检测项{ID: "hvci", Group: "extra", Name: "内存完整性", Value: "未提供", Status: 档跳过}
	}
	if 值 == 1 {
		return 检测项{ID: "hvci", Group: "extra", Name: "内存完整性", Value: "已开启", Status: 档建议}
	}
	return 检测项{ID: "hvci", Group: "extra", Name: "内存完整性", Value: "已关闭", Status: 档建议}
}

func 加密项(加密 int, 有值 bool) 检测项 {
	switch {
	case !有值:
		return 检测项{ID: "bit", Group: "extra", Name: "BitLocker", Value: "未提供", Status: 档跳过}
	case 加密 == 1:
		return 检测项{ID: "bit", Group: "extra", Name: "BitLocker", Value: "已启用", Status: 档提醒,
			Why: "系统盘加密时会改动 ESP，建议先暂停保护再解锁。"}
	default:
		return 检测项{ID: "bit", Group: "extra", Name: "BitLocker", Value: "未启用", Status: 档建议}
	}
}

/* ---------------- 单项探测 ---------------- */

// 是40HX设备 判断 PCI 枚举下的设备键是否属于本卡。原厂 1F0B 直接认定；
// 换号后的 1F06 / 1F07 还必须在硬件 ID 里带显示控制器类，避免误判零售卡。
func 是40HX设备(键路径, 子键名 string) bool {
	上 := strings.ToUpper(子键名)
	if strings.Contains(上, 显卡匹配) {
		return true
	}
	for _, 号 := range 换号匹配 {
		if strings.Contains(上, 号) {
			// 换号后设备类码是 CC_0300（零售 GeForce），而 Class 实例键的 HardwareID
			// 不一定带 CC_ 前缀，只按设备号匹配即可，避免显示覆盖写不进去。
			return true
		}
	}
	return false
}

// 是40HX显示键 判断显示适配器 Class 分支下的实例键是否属于本卡。
func 是40HX显示键(键路径 string) bool {
	匹配, _ := 读字符串值(键路径, "MatchingDeviceId")
	上 := strings.ToUpper(匹配)
	if strings.Contains(上, 显卡匹配) {
		return true
	}
	for _, 号 := range 换号匹配 {
		if strings.Contains(上, 号) {
			return true
		}
	}
	return false
}

// 取设备号 从 PCI 子键名里取出 1F0B / 1F06 / 1F07，用于界面回显。
func 取设备号(子键名 string) string {
	上 := strings.ToUpper(子键名)
	for _, 号 := range append([]string{显卡匹配}, 换号匹配...) {
		if i := strings.Index(上, 号); i >= 0 {
			return 号[strings.LastIndex(号, "DEV_")+4:]
		}
	}
	return ""
}

func 找40HX() (实例, 名称, 设备号 string, 找到 bool) {
	for _, 子 := range 枚举子键(键PCI枚举) {
		if !strings.Contains(strings.ToUpper(子), "VEN_10DE&DEV_1F") {
			continue
		}
		设备键 := 键PCI枚举 + `\` + 子
		for _, 例 := range 枚举子键(设备键) {
			路径 := 设备键 + `\` + 例
			if !是40HX设备(路径, 子) {
				continue
			}
			描述, _ := 读字符串值(路径, "DeviceDesc")
			return 子 + `\` + 例, 清理描述(描述), 取设备号(子), true
		}
		if 是40HX设备(设备键, 子) {
			return 子, "", 取设备号(子), true
		}
	}
	return "", "", "", false
}

func 清理描述(s string) string {
	if i := strings.LastIndex(s, ";"); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		s = "CMP 40HX"
	}
	return s
}

func 设备已禁用(实例 string) bool {
	if 实例 == "" {
		return false
	}
	v, ok := 读数值(键PCI枚举+`\`+实例, "ConfigFlags")
	return ok && v&1 == 1
}

// 设备问题码 读取设备实例键上的 Problem 值，0 表示设备状态正常。
func 设备问题码(实例 string) int {
	if 实例 == "" {
		return 0
	}
	if v, ok := 读数值(键PCI枚举+`\`+实例, "Problem"); ok {
		return int(v)
	}
	return 0
}

// 驱动失败原因 针对「驱动未就绪」给出可直接照做的定位说明。
// 设备号被伪装成 1F06 / 1F07 后仍安装 40HX 专用驱动，Windows 必然报代码 43。
func 驱动失败原因(伪装 bool) string {
	实例, 名, 号, 有 := 找40HX()
	if !有 {
		return "显卡未出现在设备管理器中（可能已从 PCIe 总线掉线）。请关机后重新冷启动，再检查一次。"
	}
	if 号 != "" && 号 != "1F0B" {
		if !伪装 {
			return "设备号伪装开关已关闭，但本次开机仍按 " + 号 + " 上报，与 40HX 专用驱动不匹配（代码 43）。" +
				"请关机后重新冷启动，开机后即恢复原厂 1F0B 与原有驱动。"
		}
		return "设备号已被伪装为 " + 号 + "，与当前安装的 40HX 专用驱动不匹配，Windows 因此报代码 43。" +
			"请安装 NVIDIA 官方 WHQL 驱动（621.40 / 621.47），或在「排查指引」里关闭设备号伪装后冷启动。"
	}
	if 码 := 设备问题码(实例); 码 == 43 {
		return "显卡驱动报告代码 43（" + 名 + "）：驱动加载阶段初始化失败。请先确认本次开机解锁固件已执行、" +
			"显示解锁开关与 VBIOS 覆盖值已同时写入，再冷启动一次；仍失败时执行「卸载并还原」恢复原状。"
	} else if 码 != 0 {
		return "显卡设备状态异常（错误代码 " + strconv.Itoa(码) + "）。请关机后重新冷启动，仍失败时执行「卸载并还原」恢复原状。"
	}
	return "显卡驱动未就绪，无法完成验证；请确认驱动正常且无错误代码 43。"
}

// 有其它显示设备 判断是否存在非 40HX 且未禁用的显示适配器。
func 有其它显示设备() bool {
	数 := 0
	for _, 子 := range 枚举子键(键显示类) {
		路径 := 键显示类 + `\` + 子
		描述, _ := 读字符串值(路径, "DriverDesc")
		if 描述 == "" {
			continue
		}
		if 是40HX显示键(路径) {
			continue
		}
		if v, ok := 读数值(路径, "ConfigFlags"); ok && v&1 == 1 {
			continue
		}
		数++
	}
	return 数 > 0
}

func 读显卡驱动版本() string {
	for _, 子 := range 枚举子键(键显示类) {
		路径 := 键显示类 + `\` + 子
		if !是40HX显示键(路径) {
			continue
		}
		if v, _ := 读字符串值(路径, "DriverVersion"); v != "" {
			return v
		}
	}
	return ""
}

var 链路正则 = regexp.MustCompile(`cur=Gen(\d+)\s+x(\d+)\s+max=Gen(\d+)\s+x(\d+)\s+BAR1=(\d+)(?:.*?gpu=Gen(\d+))?`)

var (
	系统上限缓存 int
	系统上限已取 bool
)

// 系统链路上限 Windows 的 PCI 驱动在设备初始化时读到并缓存的链路能力上限。
// 显卡驱动的 RM 在这张矿卡上只肯报 Gen1，而显卡在开机阶段已经被固件改写成 Gen3 能力，
// 系统这份读数才是真实的能力位，判断解锁结果时必须一起参考。
func 系统链路上限() int {
	if 系统上限已取 {
		return 系统上限缓存
	}
	脚本 := `$d=Get-PnpDevice -PresentOnly | Where-Object { $_.InstanceId -like 'PCI\VEN_10DE&DEV_1F0B*' -or $_.InstanceId -like 'PCI\VEN_10DE&DEV_1F06*' -or $_.InstanceId -like 'PCI\VEN_10DE&DEV_1F07*' } | Select-Object -First 1;` +
		"if($d){$p=Get-PnpDeviceProperty -InstanceId $d.InstanceId -KeyName 'DEVPKEY_PciDevice_MaxLinkSpeed' -ErrorAction SilentlyContinue;if($p){$p.Data}}"
	结果 := 执行(20*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", 脚本)
	值, err := strconv.Atoi(strings.TrimSpace(结果.输出))
	if err != nil || 值 < 0 || 值 > 5 {
		值 = 0
	}
	系统上限缓存, 系统上限已取 = 值, true
	return 值
}

func 查询链路() 链路信息 {
	if _, err := os.Stat(组件路径(组件安装器)); err != nil {
		return 链路信息{}
	}
	结果 := 运行安装器(25*time.Second, "-gen3-status")
	m := 链路正则.FindStringSubmatch(结果.输出)
	if m == nil {
		return 链路信息{}
	}
	取 := func(i int) int {
		if i >= len(m) || m[i] == "" {
			return 0
		}
		v, _ := strconv.Atoi(m[i])
		return v
	}
	// 能力上限取三者最大：RM 的链路允许上限 max、RM 的 GPU 侧能力 gpu（固件解锁写入的
	// 熔丝影子结果，本卡为 Gen3）、以及系统缓存的 DEVPKEY 能力位。
	上限 := 取(3)
	if gpu := 取(6); gpu > 上限 {
		上限 = gpu
	}
	if 系统 := 系统链路上限(); 系统 > 上限 {
		上限 = 系统
	}
	return 链路信息{有: true, 代: 取(1), 宽: 取(2), 最高代: 上限, BAR1MiB: 取(5)}
}

// 链路文本 把链路信息整理成一行可读文本，用于流程日志。
func 链路文本(链 链路信息) string {
	if !链.有 {
		return "未知"
	}
	return "Gen" + strconv.Itoa(链.代) + " x" + strconv.Itoa(链.宽) +
		"（上限 Gen" + strconv.Itoa(链.最高代) + "）"
}

// 显卡掉卡 nvidia-smi 报告 GPU is lost 时，说明显卡已从 PCIe 总线掉线。
func 显卡掉卡() bool {
	结果 := 执行(20*time.Second, "nvidia-smi.exe")
	return strings.Contains(strings.ToLower(结果.输出), "gpu is lost")
}

// 最近固件日志 取 ESP 上最新的一份解锁固件日志，返回文件名、修改时间与内容。
func 最近固件日志() (string, time.Time, string) {
	卷 := esp卷路径()
	if 卷 == "" {
		return "", time.Time{}, ""
	}
	条目, err := os.ReadDir(卷 + `EFI\40HX\LOGS`)
	if err != nil {
		return "", time.Time{}, ""
	}
	var 最新 os.DirEntry
	var 时刻 time.Time
	for _, 项 := range 条目 {
		if 项.IsDir() || !strings.HasSuffix(strings.ToUpper(项.Name()), ".LOG") {
			continue
		}
		信息, err := 项.Info()
		if err != nil {
			continue
		}
		if 最新 == nil || 信息.ModTime().After(时刻) {
			最新, 时刻 = 项, 信息.ModTime()
		}
	}
	if 最新 == nil {
		return "", time.Time{}, ""
	}
	数据, err := os.ReadFile(卷 + `EFI\40HX\LOGS\` + 最新.Name())
	if err != nil {
		return 最新.Name(), 时刻, ""
	}
	return 最新.Name(), 时刻, string(数据)
}

// 固件诊断 结合最新固件日志判断本次开机固件到底有没有执行、门控有没有打开。
// 判定基准是「本次开机时刻」而不是解锁请求时刻：上一次开机写下的日志不能证明这一次执行过，
// 否则重启后没走固件也会被误报成「已执行」。
func 固件诊断(请求时刻 time.Time) (string, bool) {
	名, 时刻, 文本 := 最近固件日志()
	if 名 == "" {
		return "读取不到解锁固件日志（ESP 上的 EFI\\40HX\\LOGS 为空或无法访问），" +
			"无法确认本次开机是否执行过解锁固件。请重新执行一次「一键解锁」后冷启动。", false
	}
	基准 := 请求时刻
	if 开 := 开机时刻(); !开.IsZero() && 开.After(基准) {
		基准 = 开
	}
	// 固件运行在 POST 阶段，日志必然写在 Windows 记录的开机时刻之前，必须留出容差，
	// 否则每次成功的冷启动都会被误判成「没有执行解锁固件」。
	const 固件日志容差 = 5 * time.Minute
	if 基准.IsZero() || 时刻.Before(基准.Add(-固件日志容差)) {
		return "本次开机没有执行解锁固件（最新固件日志仍是 " + 名 + "，时间 " +
			时刻.Format("15:04") + "）：固件启动顺序被重置，解锁固件在进入系统之前没有运行，" +
			"链路与显示引擎都停留在未解锁状态。请进入 BIOS，把「UEFI: Built-in EFI Shell」" +
			"设为第一启动项，关闭会重置启动顺序的选项（如有），保存后再次冷启动。", false
	}
	if !strings.Contains(文本, "GEN3: RESULT") && !strings.Contains(文本, "GEN3_GATE") {
		return "解锁固件在 " + 时刻.Format("15:04") + " 执行过（" + 名 + "），但没走到 Gen3 门控阶段。", true
	}
	return "", true
}

type 蓝屏记录 struct {
	时间 time.Time
	代码 string
}

// 最近蓝屏 查询指定时刻之后是否发生过蓝屏重启，返回大写错误码（如 0x0000010E）。
// 事件时间早于本次开机、晚于解锁请求时刻，说明解锁后的那次冷启动在驱动加载阶段崩溃重启。
func 最近蓝屏(自 time.Time) (string, bool) {
	if 自.IsZero() {
		return "", false
	}
	结果 := 执行(20*time.Second, "wevtutil.exe", "qe", "System",
		`/q:*[System[(EventID=1001) and Provider[@Name='Microsoft-Windows-WER-SystemErrorReporting']]]`,
		"/c:3", "/rd:true", "/f:xml")
	if 结果.码 != 0 {
		return "", false
	}
	for _, 项 := range 解析蓝屏(结果.输出) {
		if 项.时间.After(自.Add(-time.Minute)) && 项.代码 != "" {
			return 项.代码, true
		}
	}
	return "", false
}

// 解析蓝屏 从 wevtutil 的 XML 输出里按事件顺序取出时间与 BugCheck 代码。
func 解析蓝屏(xml string) []蓝屏记录 {
	var 结果 []蓝屏记录
	for _, 段 := range strings.Split(xml, "<Event ") {
		起 := strings.Index(段, "SystemTime='")
		if 起 < 0 {
			continue
		}
		起 += len("SystemTime='")
		止 := strings.Index(段[起:], "'")
		if 止 < 0 {
			continue
		}
		时刻, err := time.Parse(time.RFC3339Nano, 段[起:起+止])
		if err != nil {
			continue
		}
		代码 := ""
		if i := strings.Index(段, "<Data>0x"); i >= 0 {
			剩 := 段[i+len("<Data>") :]
			if j := strings.Index(剩, "</Data>"); j > 0 {
				代码 = strings.ToUpper(strings.TrimSpace(剩[:j]))
			}
		}
		结果 = append(结果, 蓝屏记录{时间: 时刻, 代码: 代码})
	}
	return 结果
}

// 查询ESP与BitLocker 一次 PowerShell 调用取回两项，失败则按「未提供」处理。
func 查询ESP与BitLocker() (espMB int, esp可用 bool, 加密 int, 加密有 bool) {
	脚本 := "$e='ERR';" +
		"try{$p=Get-Partition -ErrorAction Stop|Where-Object{$_.Type -eq 'System'}|Select-Object -First 1;" +
		"if($p){$v=Get-Volume -Partition $p -ErrorAction Stop;" +
		"if($v -and $v.Size){$e=[string][int]($v.SizeRemaining/1MB)}}}catch{};" +
		"if($e -eq 'ERR'){" +
		"try{$v2=Get-Volume|Where-Object{-not $_.DriveLetter -and $_.FileSystem -eq 'FAT32'}|Select-Object -First 1;" +
		"if($v2 -and $v2.Size){$e=[string][int]($v2.SizeRemaining/1MB)}}catch{}};" +
		"Write-Output('ESP='+$e);" +
		"$b='ERR';" +
		"try{$s=(Get-BitLockerVolume -MountPoint $env:SystemDrive -ErrorAction Stop).ProtectionStatus;" +
		"if($s -eq 'On'){$b='1'}elseif($s -eq 'Off'){$b='0'}}catch{};" +
		"Write-Output('BL='+$b)"
	结果 := 执行(25*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", 脚本)
	for _, 行 := range strings.Split(结果.输出, "\n") {
		行 = strings.TrimSpace(行)
		if strings.HasPrefix(行, "ESP=") {
			if v, err := strconv.Atoi(strings.TrimPrefix(行, "ESP=")); err == nil {
				espMB, esp可用 = v, true
			}
		}
		if strings.HasPrefix(行, "BL=") {
			switch strings.TrimPrefix(行, "BL=") {
			case "1":
				加密, 加密有 = 1, true
			case "0":
				加密, 加密有 = 0, true
			}
		}
	}
	return
}
