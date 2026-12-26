package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// 视频输出解锁：把显卡自带的 option ROM 打补丁后写入注册表覆盖值，
// 不刷写 SPI Flash，删除对应值即可回到出厂状态。

const (
	esp原版ROM路径  = `\EFI\40HX\VBIOS.ROM`
	esp显示开关路径 = `EFI\40HX\DISPLAY.CFG`
	esp设备ID路径   = `EFI\40HX\DEVID.CFG`
	设备ID开通内容  = "CMP40HX_DEVID_SWAP_V1=1\n"
	原版ROM长度     = 0x4FE00
	参考原版摘要    = "980b52f4220b63acab1f8d34ef018157c16a293402711a6a98cebf215ea9a7b4"
	视频备份文件名  = "视频输出原值.json"

	// 原版 VBIOS 原由解锁固件在开机阶段从显卡导出；本机固件回读 option ROM 时
	// 已被系统固件关闭解码窗口，只能返回 NOT_FOUND。这里内置同版本（90.06.67.00.04）
	// 的完整 Flash 镜像，由程序按显卡固件标准布局自行提取。
	内嵌原版ROM名称 = "TU106.rom"
	内嵌原版ROM摘要 = "dff2b27a8984c3d8a5e5540745758a0d95828ec305b11f069937bd164de6c674"
)

const (
	视频已识别 = "已识别显示器"
	视频已解锁 = "接口已解锁"
	视频已就绪 = "已就绪"
	视频待补全 = "待补全"
	视频未生效 = "未生效"
	视频无输出 = "无可用输出"
)

// 视频输出结果 视频接口解锁的最终状态。
type 视频输出结果 struct {
	状态 string
	说明 string
}

func (r 视频输出结果) 文本() string {
	switch {
	case r.状态 == "":
		return ""
	case r.说明 == "":
		return r.状态
	default:
		return r.状态 + " · " + r.说明
	}
}

func 原版ROM缓存路径() string { return filepath.Join(数据根目录(), "原版VBIOS.bin") }
func 视频备份路径() string   { return filepath.Join(数据根目录(), 视频备份文件名) }

/* ---------------- 取原版 VBIOS ---------------- */

// 取原版ROM 优先读本机缓存，其次读已带盘符的 ESP，最后临时挂载 ESP 读取。
// 原版 ROM 由解锁固件在开机阶段导出到 ESP，用户无需手动操作。
func 取原版ROM(记录 func(string)) ([]byte, string, error) {
	if 数据, err := os.ReadFile(原版ROM缓存路径()); err == nil {
		if _, err := 规范化ROM(数据); err == nil {
			记录("复用本机缓存的原版 VBIOS")
			return 数据, "本机缓存", nil
		}
	}
	for 字 := byte('C'); 字 <= 'Z'; 字++ {
		路径 := string(字) + `:` + esp原版ROM路径
		if 数据, err := os.ReadFile(路径); err == nil {
			记录("从 " + string(字) + ": 读取到原版 VBIOS，共 " + strconv.Itoa(len(数据)) + " 字节")
			return 数据, "ESP", nil
		}
	}
	数据, err := 读ESP原版ROM()
	if err == nil {
		记录("已从 ESP 读取原版 VBIOS，共 " + strconv.Itoa(len(数据)) + " 字节")
		return 数据, "ESP", nil
	}
	记录("解锁固件未导出原版 VBIOS（" + err.Error() + "），改用内置原版镜像")
	数据, err = 内嵌原版ROM()
	if err != nil {
		return nil, "", err
	}
	记录("已从内置原版镜像提取 VBIOS，共 " + strconv.Itoa(len(数据)) + " 字节")
	return 数据, "内置", nil
}

// 内嵌原版ROM 读取随程序打包的完整 Flash 镜像，校验摘要后提取 327168 字节原版 option ROM。
func 内嵌原版ROM() ([]byte, error) {
	容器, err := 组件资源.ReadFile("内嵌组件/" + 内嵌原版ROM名称)
	if err != nil {
		return nil, fmt.Errorf("程序内置的原版 VBIOS 缺失")
	}
	if 实际 := fmt.Sprintf("%x", sha256.Sum256(容器)); 实际 != 内嵌原版ROM摘要 {
		return nil, fmt.Errorf("程序内置的原版 VBIOS 校验不一致（%s）", 实际[:16])
	}
	return 从容器提取原版ROM(容器)
}

// 从容器提取原版ROM 完整 Flash 镜像里可能并排放着多份 option ROM，
// 按 0x55AA + PCIR(10DE:1F0B) + 三段显示脚本签名定位本卡那一份。
func 从容器提取原版ROM(容器 []byte) ([]byte, error) {
	if len(容器) < 原版ROM长度 {
		return nil, fmt.Errorf("内置镜像过短（%d 字节）", len(容器))
	}
	if 容器[0] == 0x55 && 容器[1] == 0xAA {
		return 容器[:原版ROM长度], nil
	}
	for 起 := 0; 起 <= len(容器)-原版ROM长度; 起++ {
		if 容器[起] != 0x55 || 容器[起+1] != 0xAA {
			continue
		}
		头 := int(容器[起+0x18]) | int(容器[起+0x19])<<8
		if 起+头+8 >= len(容器) || string(容器[起+头:起+头+4]) != "PCIR" {
			continue
		}
		if 容器[起+头+4] != 0xDE || 容器[起+头+5] != 0x10 ||
			容器[起+头+6] != 0x0B || 容器[起+头+7] != 0x1F {
			continue
		}
		// 三段签名对应补丁要改的 BIT 'd' / BIT 'U' / 显示脚本，签名不符说明不是同版固件。
		if !bytes.Equal(容器[起+0x5231:起+0x5234], []byte{0x20, 0x0D, 0x04}) ||
			!bytes.Equal(容器[起+0x4F35:起+0x4F38], []byte{0x22, 0x05, 0x02}) ||
			!bytes.Equal(容器[起+0x6819:起+0x681C], []byte{0x42, 0x0D, 0x02}) {
			continue
		}
		return 容器[起 : 起+原版ROM长度], nil
	}
	return nil, fmt.Errorf("内置镜像中没有 CMP 40HX 原版 option ROM")
}

// 读ESP原版ROM 先用卷 GUID 直接读（不需要盘符），失败再退回临时挂载盘符。
func 读ESP原版ROM() ([]byte, error) {
	if 卷 := esp卷路径(); 卷 != "" {
		if 数据, err := os.ReadFile(卷 + `EFI\40HX\VBIOS.ROM`); err == nil {
			return 数据, nil
		}
	}
	return 挂载ESP读ROM()
}

// esp卷路径 通过 PowerShell 取系统 EFI 分区的卷 GUID 路径，取不到返回空串。
func esp卷路径() string {
	脚本 := "$p=Get-Partition -ErrorAction Stop|Where-Object{$_.Type -eq 'System'}|Select-Object -First 1;" +
		"if($p){$v=Get-Volume -Partition $p -ErrorAction Stop;if($v){Write-Output $v.UniqueId}}"
	结果 := 执行(20*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", 脚本)
	行 := strings.TrimSpace(结果.输出)
	if !strings.HasPrefix(行, `\\?\Volume{`) {
		return ""
	}
	if i := strings.Index(行, `}\`); i >= 0 {
		行 = 行[:i+2]
	}
	if !strings.HasSuffix(行, `\`) {
		行 += `\`
	}
	return 行
}

func 挂载ESP读ROM() ([]byte, error) {
	盘符 := 空闲盘符()
	if 盘符 == "" {
		return nil, fmt.Errorf("没有空闲盘符用于挂载 ESP")
	}
	目标 := 盘符 + ":"
	if 挂 := 执行(40*time.Second, "mountvol.exe", 目标, "/S"); 挂.码 != 0 {
		return nil, fmt.Errorf("挂载 ESP 失败（退出码 %d，需要管理员权限）", 挂.码)
	}
	defer 执行(40*time.Second, "mountvol.exe", 目标, "/D")

	数据, err := os.ReadFile(目标 + esp原版ROM路径)
	if err != nil {
		return nil, fmt.Errorf("解锁固件尚未导出原版 VBIOS")
	}
	return 数据, nil
}

// 挂载ESP 返回可读写的 ESP 根路径（带结尾反斜杠）与卸载函数。
// 系统分区已能取到卷 GUID 时直接使用，取不到才临时挂一个空闲盘符。
func 挂载ESP() (string, func(), error) {
	if 卷 := esp卷路径(); 卷 != "" {
		return 卷, func() {}, nil
	}
	盘符 := 空闲盘符()
	if 盘符 == "" {
		return "", func() {}, fmt.Errorf("没有空闲盘符用于挂载 ESP")
	}
	目标 := 盘符 + ":"
	if 挂 := 执行(40*time.Second, "mountvol.exe", 目标, "/S"); 挂.码 != 0 {
		return "", func() {}, fmt.Errorf("挂载 ESP 失败（退出码 %d）", 挂.码)
	}
	return 盘符 + `:\`, func() { 执行(40*time.Second, "mountvol.exe", 目标, "/D") }, nil
}

// 写显示开关 在 ESP 上写入或删除 DISPLAY.CFG。解锁固件只有读到 on，
// 才会在开机阶段打开显示引擎；没有这个文件就只做算力与链路解锁。
func 写显示开关(开 bool) error {
	卷, 卸载, err := 挂载ESP()
	if err != nil {
		return err
	}
	defer 卸载()
	路径 := 卷 + esp显示开关路径
	if !开 {
		_ = os.Remove(路径)
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(路径), 0o755)
	if err := os.WriteFile(路径, []byte("on"), 0o644); err != nil {
		return fmt.Errorf("写入 DISPLAY.CFG 失败：%v", err)
	}
	return nil
}

// 写设备ID开关 在 ESP 上写入或删除 DEVID.CFG。解锁固件只有读到 1，
// 才会在开机阶段把显卡设备号换成 1F06 / 1F07，让官方 NVIDIA 驱动接管这张卡；
// 没有这个文件时显卡保持原厂 1F0B，显示输出只能依赖通用路径。
func 写设备ID开关(开 bool) error {
	卷, 卸载, err := 挂载ESP()
	if err != nil {
		return err
	}
	defer 卸载()
	路径 := 卷 + esp设备ID路径
	if !开 {
		_ = os.Remove(路径)
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(路径), 0o755)
	if err := os.WriteFile(路径, []byte(设备ID开通内容), 0o644); err != nil {
		return fmt.Errorf("写入 DEVID.CFG 失败：%v", err)
	}
	return nil
}

// 同步设备号开关 让 ESP 上的 DEVID.CFG 与本地记录保持一致。旧版本会无条件打开伪装，
// 升级后首次运行时需要按记录把它关掉，避免继续以 1F06 / 1F07 上报而与专用驱动冲突。
func 同步设备号开关(开 bool) error {
	卷, 卸载, err := 挂载ESP()
	if err != nil {
		return err
	}
	defer 卸载()
	路径 := 卷 + esp设备ID路径
	_, 错 := os.Stat(路径)
	if 开 == (错 == nil) {
		return nil
	}
	if !开 {
		return os.Remove(路径)
	}
	_ = os.MkdirAll(filepath.Dir(路径), 0o755)
	return os.WriteFile(路径, []byte(设备ID开通内容), 0o644)
}

func 空闲盘符() string {
	for 字 := byte('Z'); 字 >= 'N'; 字-- {
		if _, err := os.Stat(string(字) + `:\`); err != nil {
			return string(字)
		}
	}
	return ""
}

// 规范化ROM 按 PCIR 头里的 image length 截掉尾部填充，并校验签名与设备号。
func 规范化ROM(原 []byte) ([]byte, error) {
	if len(原) < 0x20 {
		return nil, fmt.Errorf("原版 VBIOS 过短（%d 字节）", len(原))
	}
	if 原[0] != 0x55 || 原[1] != 0xAA {
		return nil, fmt.Errorf("原版 VBIOS 缺少 0x55AA 签名")
	}
	pcir := int(原[0x18]) | int(原[0x19])<<8
	if pcir+0x12 > len(原) || string(原[pcir:pcir+4]) != "PCIR" {
		return nil, fmt.Errorf("原版 VBIOS 缺少 PCIR 头")
	}
	if 原[pcir+4] != 0xDE || 原[pcir+5] != 0x10 || 原[pcir+6] != 0x0B || 原[pcir+7] != 0x1F {
		return nil, fmt.Errorf("原版 VBIOS 设备号不是 10DE:1F0B")
	}
	// 这块卡的 option ROM 由 5 段镜像拼接而成，首段 PCIR 里的 image length 只有
	// 0xF400，按它截断会丢掉后 4 段。这里只按标准总长度截断，多出部分（Flash 尾部
	// 或对齐填充）一律丢弃。
	if len(原) < 原版ROM长度 {
		return nil, fmt.Errorf("原版 VBIOS 长度为 %d 字节，短于预期 %d 字节", len(原), 原版ROM长度)
	}
	return 原[:原版ROM长度], nil
}

// ROM版本 读出 VBIOS 内嵌的 "Version 90.06.67.00.04" 标记，用于与本机驱动报告的版本对齐。
func ROM版本(rom []byte) string {
	const 标记 = "Version "
	i := bytes.Index(rom, []byte(标记))
	if i < 0 || i+len(标记)+14 > len(rom) {
		return ""
	}
	return string(rom[i+len(标记) : i+len(标记)+14])
}

// 本机VBIOS版本 由 nvidia-smi 读取显卡当前 VBIOS 版本号。
func 本机VBIOS版本() string {
	结果 := 执行(20*time.Second, "nvidia-smi.exe", "--query-gpu=vbios_version", "--format=csv,noheader")
	行 := strings.TrimSpace(strings.Split(strings.TrimSpace(结果.输出), "\n")[0])
	return strings.TrimSpace(行)
}

/* ---------------- VBIOS 补丁 ---------------- */

type 补丁字节 struct {
	偏移 int
	原值 byte
	新值 byte
}

func 校验块(raw []byte, 偏移 int, 期望 string) error {
	期望值, err := hex.DecodeString(期望)
	if err != nil {
		return err
	}
	if 偏移 < 0 || 偏移+len(期望值) > len(raw) {
		return fmt.Errorf("偏移 0x%05X 越界", 偏移)
	}
	if !bytes.Equal(raw[偏移:偏移+len(期望值)], 期望值) {
		return fmt.Errorf("偏移 0x%05X 内容不符", 偏移)
	}
	return nil
}

func 写块(raw []byte, 偏移 int, 内容 string) error {
	值, err := hex.DecodeString(内容)
	if err != nil {
		return err
	}
	if 偏移 < 0 || 偏移+len(值) > len(raw) {
		return fmt.Errorf("偏移 0x%05X 越界", 偏移)
	}
	copy(raw[偏移:], 值)
	return nil
}

func 替换块(raw []byte, 偏移 int, 期望, 新值 string) error {
	if err := 校验块(raw, 偏移, 期望); err != nil {
		return err
	}
	return 写块(raw, 偏移, 新值)
}

func 应用补丁(raw []byte, 表 []补丁字节) error {
	for _, 项 := range 表 {
		if 项.偏移 < 0 || 项.偏移 >= len(raw) {
			return fmt.Errorf("偏移 0x%05X 越界", 项.偏移)
		}
		if raw[项.偏移] != 项.原值 {
			return fmt.Errorf("偏移 0x%05X 期望 0x%02X，实际 0x%02X", 项.偏移, 项.原值, raw[项.偏移])
		}
		raw[项.偏移] = 项.新值
	}
	return nil
}

func 写16(raw []byte, 偏移 int, 值 uint16) {
	raw[偏移] = byte(值)
	raw[偏移+1] = byte(值 >> 8)
}

func 写32(raw []byte, 偏移 int, 值 uint32) {
	raw[偏移] = byte(值)
	raw[偏移+1] = byte(值 >> 8)
	raw[偏移+2] = byte(值 >> 16)
	raw[偏移+3] = byte(值 >> 24)
}

// 编码PS6 按 P-State 表的 6 字节格式打包标称 / 最小 / 最大频率（MHz）。
func 编码PS6(标称, 最小, 最大 int) []byte {
	压缩 := uint32(最小&0x3FFF) | uint32(最大&0x3FFF)<<14
	return []byte{
		byte(标称), byte(标称 >> 8),
		byte(压缩), byte(压缩 >> 8), byte(压缩 >> 16), byte(压缩 >> 24),
	}
}

func 修正段校验(raw []byte, 起, 止 int) {
	var 和 byte
	for _, b := range raw[起 : 止-1] {
		和 += b
	}
	raw[止-1] = byte(256 - int(和))
}

func 段校验和(raw []byte, 起, 止 int) byte {
	var 和 byte
	for _, b := range raw[起:止] {
		和 += b
	}
	return 和
}

var 分段表 = []struct {
	名     string
	起, 止 int
}{
	{"ROM[0]", 0x00000, 0x0F400},
	{"ROM[1]", 0x0F400, 0x20400},
	{"ROM[2]", 0x20400, 0x2BA00},
	{"ROM[3]", 0x2BA00, 0x4E200},
	{"ROM[4]", 0x4E200, 0x4FE00},
}

const (
	原厂DP电平表 = "140022190a331e14442b28661e0033250f442f21662800443214663c0066" +
		"140022190a331e14442b28661e0033250f442f21662800443214663c0066" +
		"140022190a331e14442b28661e0033250f442f21662800443214663c0066" +
		"0f00221609331d0e44271266170033210944270e661f0044270966270066"
	TU106DP电平表 = "1501021b0b032116042b29061e0103230e042d1e06280104301306350106" +
		"1400021909031f13042924061d0003220c042919062600042d1006330006" +
		"0b00020f0603130e041818040e0002120703160f04120003160904170004" +
		"0f0022170a331e0f44271266170033210944270e661f0144270866270066"
)

// 生成补丁ROM 逐项复刻上游 patch_vbios.py 的 V19 档补丁，任何字节不符即拒绝写入。
func 生成补丁ROM(原 []byte) ([]byte, error) {
	if len(原) != 原版ROM长度 {
		return nil, fmt.Errorf("原版 VBIOS 长度为 %d 字节，与预期 %d 字节不符", len(原), 原版ROM长度)
	}
	raw := make([]byte, len(原))
	copy(raw, 原)

	// 1. 显示脚本根指针（BIT 'd' DP Info / BIT 'U' IED / 显示脚本）
	if err := 校验块(raw, 0x5231, "200d04"); err != nil {
		return nil, fmt.Errorf("BIT 'd' 签名不符")
	}
	if err := 校验块(raw, 0x4F35, "220502"); err != nil {
		return nil, fmt.Errorf("BIT 'U' 签名不符")
	}
	if err := 校验块(raw, 0x6819, "420d02"); err != nil {
		return nil, fmt.Errorf("显示脚本签名不符")
	}
	写16(raw, 0x03CC, 0x5231)
	if err := 写块(raw, 0x03CE, "354f000000"); err != nil {
		return nil, err
	}
	写16(raw, 0x03E1, 0x6819)

	// 2. GPIO v4.1 热插拔条目
	for _, 项 := range []struct {
		偏移     int
		期望, 新值 string
	}{
		{0x4C04, "0eff0041ef00", "0e070041bf01"},
		{0x4C16, "11ff0044ef00", "11520044bf01"},
		{0x4C1C, "12ff0045bf01", "125e0045bf01"},
		{0x4C52, "1bff0043ef00", "1b510043bf01"},
	} {
		if err := 替换块(raw, 项.偏移, 项.期望, 项.新值); err != nil {
			return nil, fmt.Errorf("GPIO 表 0x%05X：%v", 项.偏移, err)
		}
	}

	// 3. DCB 4.1 与连接器表：J1 原生 DP、J5 单链路 HDMI
	raw[0x53AE] = 0x10
	直连表 := [][2]uint32{
		{0x02800F66, 0x04600020},
		{0x02011F52, 0x00020010},
		{0x04822F76, 0x04600010},
		{0x01033F32, 0x00020010},
	}
	for i := 0; i < 16; i++ {
		头, 尾 := uint32(0x0000000F), uint32(0)
		if i < len(直连表) {
			头, 尾 = 直连表[i][0], 直连表[i][1]
		}
		写32(raw, 0x53CF+i*8, 头)
		写32(raw, 0x53CF+i*8+4, 尾)
	}
	raw[0x55C7] = 0x10
	for i, 连接 := range []uint32{0x00020046, 0x00010161, 0x01000246, 0x00001361} {
		写32(raw, 0x55CA+i*4, 连接)
	}

	// 4. BIT 'U' TMDS SOR_PLL / IED[0] / SOR_SEQ_INST（还原出厂挖矿固件被削掉的值）
	if err := 应用补丁(raw, []补丁字节{
		{0x52D0, 0x00, 0x05}, {0x52D1, 0x01, 0x05},
		{0x52E2, 0x00, 0x58},
		{0x52E9, 0x01, 0x00},
		{0x5303, 0x00, 0x05}, {0x5304, 0x01, 0x05},
		{0x5315, 0x00, 0x48},
		{0x531C, 0x01, 0x00},
		{0x5336, 0x00, 0x05}, {0x5337, 0x01, 0x05},
		{0x5348, 0x00, 0x38},
		{0x534F, 0x01, 0x00},
		{0x5368, 0x00, 0x03}, {0x5369, 0x00, 0x05}, {0x536A, 0x01, 0x03},
		{0x537B, 0x00, 0x38},
		{0x5382, 0x01, 0x00},
		{0x5396, 0xFC, 0x0C}, {0x5397, 0xFF, 0xF0},
		{0x539A, 0x01, 0x42}, {0x539B, 0x00, 0x04},
	}); err != nil {
		return nil, fmt.Errorf("TMDS 时钟表：%v", err)
	}

	if err := 应用补丁(raw, []补丁字节{
		{0x563F, 0x3A, 0x33}, {0x564D, 0x3A, 0x33},
		{0x5677, 0x3A, 0x33}, {0x5685, 0x3A, 0x33},
		{0x56AE, 0x3F, 0x33}, {0x56B7, 0x3F, 0x33},
		{0x56BD, 0x0A, 0x0F}, {0x56BE, 0x0A, 0x0F}, {0x56BF, 0x0A, 0x0F}, {0x56C0, 0x0A, 0x00},
		{0x56C6, 0x0A, 0x0F}, {0x56C7, 0x0A, 0x0F}, {0x56C8, 0x0A, 0x0F}, {0x56C9, 0x0A, 0x00},
		{0x56DA, 0x3D, 0x3F}, {0x56DB, 0x3E, 0x3F}, {0x56DD, 0x3A, 0x33},
		{0x56E7, 0x05, 0x03}, {0x56E8, 0x05, 0x03}, {0x56E9, 0x05, 0x03}, {0x56EA, 0x05, 0x00},
		{0x5708, 0x40, 0x20}, {0x5715, 0x40, 0x20},
	}); err != nil {
		return nil, fmt.Errorf("IED0 驱动表：%v", err)
	}

	if err := 应用补丁(raw, []补丁字节{
		{0x5CD7, 0x1F, 0x03},
		{0x5CDB, 0x06, 0x02}, {0x5CDF, 0x06, 0x02}, {0x5CE3, 0x06, 0x02},
		{0x5CFB, 0x1F, 0x03}, {0x5CFF, 0x1F, 0x03}, {0x5D03, 0x1F, 0x03},
		{0x5D07, 0x1F, 0x03}, {0x5D0B, 0x1F, 0x03}, {0x5D0F, 0x1F, 0x03}, {0x5D13, 0x1F, 0x03},
	}); err != nil {
		return nil, fmt.Errorf("SOR_SEQ_INST：%v", err)
	}

	// 5. DisplayPort：before_lt 时钟、ENT[3] PADCTL、DP_INFO 电平表
	for _, 项 := range []struct {
		偏移     int
		期望, 新值 string
	}{
		{0x5D3C, "6e38c16140fcffffff01000000", "6e38c161400cf0ffff42040000"},
		{0x5D49, "7a0cc0614010030001", "7a0cc0614010030505"},
		{0x5D5B, "7ab8c1614000050000", "7ab8c1614000050038"},
	} {
		if err := 替换块(raw, 项.偏移, 项.期望, 项.新值); err != nil {
			return nil, fmt.Errorf("DP 时钟脚本 0x%05X：%v", 项.偏移, err)
		}
	}
	for _, 项 := range []struct {
		偏移 int
		旧高 byte
	}{
		{0x623B, 0x50}, {0x624C, 0x50}, {0x625D, 0x40}, {0x626E, 0x30},
	} {
		期望 := "6e30c16160ff0fffff00" + fmt.Sprintf("%02x", 项.旧高) + "0000"
		if err := 替换块(raw, 项.偏移, 期望, "6e30c16160ff0fffff00200000"); err != nil {
			return nil, fmt.Errorf("ENT3 输出使能 0x%05X：%v", 项.偏移, err)
		}
	}
	if err := 替换块(raw, 0x6819, "420d02071304030a0428231923", "420d02071304030a0428232823"); err != nil {
		return nil, fmt.Errorf("DP_INFO 头：%v", err)
	}
	if err := 校验块(raw, 0x68AC, "0171c3f9c3f8c30b"); err != nil {
		return nil, fmt.Errorf("DP_INFO 电平表尾标记不符")
	}
	if err := 替换块(raw, 0x6834, 原厂DP电平表, TU106DP电平表); err != nil {
		return nil, fmt.Errorf("DP_INFO 电平表：%v", err)
	}

	// 6. HUBCLK / DISPCLK 时钟域与 P-State 曲线
	if err := 替换块(raw, 0x75B5, "000b0f1b0000007100ffff", "020c0f170200007100ffff"); err != nil {
		return nil, fmt.Errorf("HUBCLK 时钟域：%v", err)
	}
	if err := 替换块(raw, 0x75D6, "0000041b0000008000ffff", "010104000000008000ffff"); err != nil {
		return nil, fmt.Errorf("DISPCLK 时钟域：%v", err)
	}
	if err := 应用补丁(raw, []补丁字节{
		{0x20982, 0x1F, 0x11},
		{0x2099E, 0x0F, 0x01},
		{0x209BA, 0x0F, 0x01},
		{0x209D6, 0x0F, 0x01},
		{0x20AB6, 0x1F, 0x12},
		{0x20AD2, 0x1F, 0x12},
		{0x20AEE, 0x1F, 0x12},
		{0x20B0A, 0x1F, 0x12},
	}); err != nil {
		return nil, fmt.Errorf("时钟程序表：%v", err)
	}

	原厂27 := 编码PS6(27, 27, 27)
	for _, 档 := range []struct {
		序号     int
		头       byte
		HUB      [3]int
		DISP     [3]int
	}{
		{0, 0x07, [3]int{540, 405, 648}, [3]int{1080, 810, 1080}},
		{3, 0x0C, [3]int{540, 405, 810}, [3]int{1080, 810, 1330}},
		{6, 0x0F, [3]int{540, 405, 810}, [3]int{1080, 810, 1330}},
	} {
		档偏移 := 0x2BB55 + 10 + 档.序号*65
		if raw[档偏移] != 档.头 {
			return nil, fmt.Errorf("P-State[%d] 头标记不符（0x%05X）", 档.序号, 档偏移)
		}
		HUB偏移 := 档偏移 + 5 + 4*6
		DISP偏移 := 档偏移 + 5 + 7*6
		if !bytes.Equal(raw[HUB偏移:HUB偏移+6], 原厂27) || !bytes.Equal(raw[DISP偏移:DISP偏移+6], 原厂27) {
			return nil, fmt.Errorf("P-State[%d] 原厂 27MHz 基准不符", 档.序号)
		}
		copy(raw[HUB偏移:], 编码PS6(档.HUB[0], 档.HUB[1], 档.HUB[2]))
		copy(raw[DISP偏移:], 编码PS6(档.DISP[0], 档.DISP[1], 档.DISP[2]))
	}

	// 7. PCIe 链路策略：矿卡 devinit 这两处只按 Gen1 / Gen2 写，零售 RTX 2060S / 2070 不一样。
	//    0x0008841C（XVE 私有控制 1）写成 0x60B4AD00 才打开 Gen2 / Gen3 协议与 8 GT/s 覆盖；
	//    0x00088610（VSEC 层级）零售卡是 0x1001，矿卡是 0x1。驱动每次初始化都会照 ROM 的
	//    devinit 重写这两处，因此固件在开机阶段设好的 Gen3 策略会被覆盖回 Gen1 / Gen2，
	//    RM 随后以「不支持」拒绝提速。改在 ROM 里，驱动自己就会把 Gen3 策略写回去。
	if err := 替换块(raw, 0x07A99, "6e1c840800ffffffff00200000", "6e1c840800ffffffff00adb460"); err != nil {
		return nil, fmt.Errorf("XVE 私有控制寄存器：%v", err)
	}
	if err := 替换块(raw, 0x0DA93, "1086080001000000", "1086080001100000"); err != nil {
		return nil, fmt.Errorf("VSEC 层级寄存器：%v", err)
	}

	// 8. LPWR_PCIE 五条记录的第 9 字节：矿卡是 0xFB，零售 RTX 2060S / 2070 是 0xF8。
	// 这张表是驱动低功耗 PCIe 策略的数据源，该字节的低 2 位被驱动当成链路速率上限解释，
	// 置位时驱动只肯认 Gen1，连 Gen2 的提速请求都会以「不支持」拒绝。
	低功耗基数 := 0x2DC58
	for i := 0; i < 5; i++ {
		if err := 应用补丁(raw, []补丁字节{{低功耗基数 + 12*i, 0xFB, 0xF8}}); err != nil {
			return nil, fmt.Errorf("LPWR_PCIE[%d]：%v", i, err)
		}
	}

	// 9. 重算被改动分段的 sum8 校验
	修正段校验(raw, 0x00000, 0x0F400)
	修正段校验(raw, 0x20400, 0x2BA00)
	修正段校验(raw, 0x2BA00, 0x4E200)
	for _, 段 := range 分段表 {
		if 和 := 段校验和(raw, 段.起, 段.止); 和 != 0 {
			return nil, fmt.Errorf("%s 校验和不为 0（0x%02X）", 段.名, 和)
		}
	}
	return raw, nil
}

/* ---------------- 注册表 ---------------- */

var 视频输出数值表 = []struct {
	名 string
	值 uint32
}{
	{"AdapterType", 1},
	{"EnableMsHybrid", 0},
	{"EnableGpuFirmware", 0},
	{"RmDisableGspLoad", 1},
	{"RMDisableDispNotifyCfgCmd", 1},
	{"RMEnableIMP", 0},
	{"RmDisableDisplayMux", 17},
	{"RmDpuHdcpOffload", 0},
	{"RmDisableHdcp22", 1},
	{"RMHdcpOffload", 0},
	{"RMDisableOptimalPowerForPadlinkPll", 1},
	{"RMDisableDispClkDisablement", 1},
	{"RmDispLowPowerFeatures", 0},
	{"RmDispInitLatencyDispclkOptimization", 0},
	{"RMI2cValidatedPortMask", 0x3FF},
	{"RMI2cRevalidateDdcPortWAR", 1},
}

// 视频输出清理表 会抑制显示初始化的键，写入覆盖值前必须删除。
var 视频输出清理表 = []string{"RmDisableGsp", "RmDisableDisplay", "EdidLock", "DevicesConnected"}

var (
	注册32     = syscall.NewLazyDLL("advapi32.dll")
	过程设注册值 = 注册32.NewProc("RegSetValueExW")
	过程删注册值 = 注册32.NewProc("RegDeleteValueW")
)

func 设注册值(h syscall.Handle, 名 *uint16, 类型 uint32, 数据 []byte) error {
	var 指针 uintptr
	if len(数据) > 0 {
		指针 = uintptr(unsafe.Pointer(&数据[0]))
	}
	码, _, _ := 过程设注册值.Call(uintptr(h), uintptr(unsafe.Pointer(名)), 0,
		uintptr(类型), 指针, uintptr(len(数据)))
	if 码 != 0 {
		return syscall.Errno(码)
	}
	return nil
}

func 删注册值(h syscall.Handle, 名 *uint16) error {
	码, _, _ := 过程删注册值.Call(uintptr(h), uintptr(unsafe.Pointer(名)))
	if 码 != 0 && 码 != 2 { // 2 = ERROR_FILE_NOT_FOUND，值本来就不存在
		return syscall.Errno(码)
	}
	return nil
}

func 打开可写键(路径 string) (syscall.Handle, error) {
	var h syscall.Handle
	p, err := syscall.UTF16PtrFromString(路径)
	if err != nil {
		return 0, err
	}
	if err := syscall.RegOpenKeyEx(syscall.HKEY_LOCAL_MACHINE, p, 0, syscall.KEY_ALL_ACCESS, &h); err != nil {
		return 0, err
	}
	return h, nil
}

func 写数值值(路径, 名称 string, 值 uint32) error {
	h, err := 打开可写键(路径)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(h)

	n, err := syscall.UTF16PtrFromString(名称)
	if err != nil {
		return err
	}
	数据 := []byte{byte(值), byte(值 >> 8), byte(值 >> 16), byte(值 >> 24)}
	return 设注册值(h, n, syscall.REG_DWORD, 数据)
}

func 写二进制值(路径, 名称 string, 数据 []byte) error {
	h, err := 打开可写键(路径)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(h)

	n, err := syscall.UTF16PtrFromString(名称)
	if err != nil {
		return err
	}
	return 设注册值(h, n, syscall.REG_BINARY, 数据)
}

func 删数值(路径, 名称 string) error {
	h, err := 打开可写键(路径)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(h)

	n, err := syscall.UTF16PtrFromString(名称)
	if err != nil {
		return err
	}
	return 删注册值(h, n)
}

func 读原始值(路径, 名称 string) (uint32, []byte, bool) {
	h, err := 打开键(路径)
	if err != nil {
		return 0, nil, false
	}
	defer syscall.RegCloseKey(h)

	n, err := syscall.UTF16PtrFromString(名称)
	if err != nil {
		return 0, nil, false
	}
	var 类型, 大小 uint32
	if err := syscall.RegQueryValueEx(h, n, nil, &类型, nil, &大小); err != nil {
		return 0, nil, false
	}
	if 大小 == 0 {
		return 类型, []byte{}, true
	}
	缓冲 := make([]byte, 大小)
	if err := syscall.RegQueryValueEx(h, n, nil, &类型, &缓冲[0], &大小); err != nil {
		return 0, nil, false
	}
	return 类型, 缓冲[:大小], true
}

func 写原始值(路径, 名称 string, 类型 uint32, 数据 []byte) error {
	h, err := 打开可写键(路径)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(h)

	n, err := syscall.UTF16PtrFromString(名称)
	if err != nil {
		return err
	}
	return 设注册值(h, n, 类型, 数据)
}

// 显卡类键 返回 40HX 显示适配器在 Class 分支下的唯一实例键。
// 与上游脚本一致：只看 0000 这类四位数字实例键，出现多个时拒绝写入。
func 显卡类键() (string, error) {
	var 命中 []string
	for _, 子 := range 枚举子键(键显示类) {
		if len(子) != 4 || strings.Trim(子, "0123456789") != "" {
			continue
		}
		路径 := 键显示类 + `\` + 子
		if 是40HX显示键(路径) {
			命中 = append(命中, 路径)
		}
	}
	if len(命中) == 0 {
		return "", fmt.Errorf("未找到 40HX 的显示适配器注册表键")
	}
	if len(命中) > 1 {
		return "", fmt.Errorf("检测到 %d 个 40HX 显示实例，请先卸载多余驱动后重试", len(命中))
	}
	return 命中[0], nil
}

// 写Gen3策略值 补写显卡驱动的 PCIe 调速策略位。显卡驱动重装或降级时会把整个
// 显示适配器注册表键重建，这两个值会一起丢失，链路能力随即被驱动夹回 Gen1，
// 因此每次解锁都重新写一遍。
func 写Gen3策略值(记录 func(string)) {
	键, err := 显卡类键()
	if err != nil {
		if 记录 != nil {
			记录("跳过 Gen3 策略值：" + err.Error())
		}
		return
	}
	_ = 写数值值(键, "RMPcieLinkSpeed", 5)
	_ = 写数值值(键, "EnablePCIeGen3", 1)
	if 记录 != nil {
		记录("已写入 Gen3 策略值：RMPcieLinkSpeed=5、EnablePCIeGen3=1")
	}
}

/* ---------------- 注册表备份与还原 ---------------- */
// 单个原值 / 视频备份结构 直接序列化为 JSON，字段必须是导出名。
type 单个原值 struct {
	Has  bool   `json:"has"`
	Type uint32 `json:"type"`
	Data []byte `json:"data"`
}

type 视频备份结构 struct {
	Key    string              `json:"key"`
	Values map[string]单个原值 `json:"values"`
}

func 备份视频键(键 string) error {
	// 同一台机器只保留第一次解锁前的备份，避免二次解锁把补丁后的值当成原值。
	if _, err := os.Stat(视频备份路径()); err == nil {
		return nil
	}
	备 := 视频备份结构{Key: 键, Values: map[string]单个原值{}}
	名表 := append([]string{"vbios"}, 视频输出清理表...)
	for _, 项 := range 视频输出数值表 {
		名表 = append(名表, 项.名)
	}
	for _, 名 := range 名表 {
		类型, 数据, 有 := 读原始值(键, 名)
		备.Values[名] = 单个原值{Has: 有, Type: 类型, Data: 数据}
	}
	文本, err := json.MarshalIndent(备, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(视频备份路径(), 文本, 0o644)
}

// 还原视频键 按安装前的备份逐值恢复；没有备份时删除本工具写入的覆盖值。
func 还原视频键(键 string) error {
	数据, err := os.ReadFile(视频备份路径())
	if err != nil {
		_ = 删数值(键, "vbios")
		for _, 项 := range 视频输出数值表 {
			_ = 删数值(键, 项.名)
		}
		return nil
	}
	var 备 视频备份结构
	if err := json.Unmarshal(数据, &备); err != nil {
		return err
	}
	// 设备实例被重建时仍按当前键恢复，避免写回已失效的旧键。
	目标 := 键
	for 名, 值 := range 备.Values {
		if 值.Has {
			if err := 写原始值(目标, 名, 值.Type, 值.Data); err != nil {
				return fmt.Errorf("恢复 %s 失败：%v", 名, err)
			}
			continue
		}
		_ = 删数值(目标, 名)
	}
	_ = os.Remove(视频备份路径())
	return nil
}

func 写入视频键(键 string, 补丁 []byte) error {
	if err := 写二进制值(键, "vbios", 补丁); err != nil {
		return fmt.Errorf("写入 vbios 覆盖值失败：%v", err)
	}
	for _, 项 := range 视频输出数值表 {
		if err := 写数值值(键, 项.名, 项.值); err != nil {
			return fmt.Errorf("写入 %s 失败：%v", 项.名, err)
		}
	}
	for _, 名 := range 视频输出清理表 {
		_ = 删数值(键, 名)
	}
	return nil
}

// 视频覆盖缺失 当前活跃显卡类实例上没有 VBIOS 覆盖值。换设备号或换驱动后驱动实例会重建，
// 覆盖值留在旧实例键上，新实例必须按当前键重写一次，否则显示接口不会点亮。
func 视频覆盖缺失() bool {
	键, err := 显卡类键()
	if err != nil {
		return false
	}
	_, 数据, 有 := 读原始值(键, "vbios")
	return !有 || len(数据) == 0
}

/* ---------------- 设备与状态验证 ---------------- */

func 重启显卡设备(实例 string) error {
	if 实例 == "" {
		return fmt.Errorf("未取得显卡设备实例")
	}
	r := 执行(120*time.Second, "pnputil.exe", "/restart-device", `PCI\`+实例)
	if r.码 != 0 {
		return fmt.Errorf("%s", 摘要(r.输出))
	}
	return nil
}

func 去零(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func 位数(v uint32) int {
	n := 0
	for ; v != 0; v &= v - 1 {
		n++
	}
	return n
}

// 验证显示输出 用 NVAPI 读取物理输出、已连接输出与活动输出，判断三态。
func 验证显示输出() 视频输出结果 {
	nv, err := syscall.LoadDLL("nvapi64.dll")
	if err != nil {
		return 视频输出结果{状态: 视频未生效, 说明: "未加载到 NVIDIA 驱动，无法自动确认"}
	}
	defer nv.Release()

	查询, err := nv.FindProc("nvapi_QueryInterface")
	if err != nil {
		return 视频输出结果{状态: 视频未生效, 说明: "NVAPI 接口不可用"}
	}
	取址 := func(id uint32) uintptr {
		地址, _, _ := 查询.Call(uintptr(id))
		return 地址
	}

	初始化 := 取址(0x0150E828)
	枚举 := 取址(0xE5AC921F)
	全部 := 取址(0x7D554F8E)
	连接 := 取址(0x1730BFC9)
	活动 := 取址(0xE3E89B6F)
	取名 := 取址(0xCEEE8E9F)
	if 初始化 == 0 || 枚举 == 0 || 全部 == 0 {
		return 视频输出结果{状态: 视频未生效, 说明: "NVAPI 接口不完整"}
	}
	if 码, _, _ := syscall.SyscallN(初始化); int32(码) != 0 {
		return 视频输出结果{状态: 视频未生效, 说明: "NVAPI 初始化失败（" + strconv.Itoa(int(int32(码))) + "）"}
	}

	var 显卡表 [64]uintptr
	var 数量 uint32
	if 码, _, _ := syscall.SyscallN(枚举, uintptr(unsafe.Pointer(&显卡表[0])), uintptr(unsafe.Pointer(&数量))); int32(码) != 0 {
		return 视频输出结果{状态: 视频未生效, 说明: "NVAPI 枚举显卡失败"}
	}

	选中, 回退 := -1, -1
	for i := 0; i < int(数量) && i < len(显卡表); i++ {
		if 回退 < 0 {
			回退 = i
		}
		if 取名 == 0 {
			continue
		}
		缓冲 := make([]byte, 64)
		_, _, _ = syscall.SyscallN(取名, 显卡表[i], uintptr(unsafe.Pointer(&缓冲[0])))
		名 := strings.ToUpper(去零(缓冲))
		if strings.Contains(名, "40HX") || strings.Contains(名, "CMP") {
			选中 = i
			break
		}
	}
	if 选中 < 0 {
		选中 = 回退
	}
	if 选中 < 0 {
		return 视频输出结果{状态: 视频未生效, 说明: "未找到 NVIDIA 显卡"}
	}

	var 全部位, 连接位, 活动位 uint32
	_, _, _ = syscall.SyscallN(全部, 显卡表[选中], uintptr(unsafe.Pointer(&全部位)))
	// 已连接输出在新驱动里可能被标记为废弃，取不到时只按物理输出判断。
	if 连接 != 0 {
		_, _, _ = syscall.SyscallN(连接, 显卡表[选中], uintptr(unsafe.Pointer(&连接位)))
	}
	if 活动 != 0 {
		_, _, _ = syscall.SyscallN(活动, 显卡表[选中], uintptr(unsafe.Pointer(&活动位)))
	}

	switch {
	case 连接位 != 0 || 活动位 != 0:
		路 := 位数(连接位 | 活动位)
		return 视频输出结果{状态: 视频已识别, 说明: strconv.Itoa(路) + " 路输出已点亮"}
	case 全部位 != 0:
		return 视频输出结果{状态: 视频已解锁, 说明: "接口已启用，当前未接入显示器"}
	default:
		// 驱动连一路物理输出都没有枚举到：可能是该卡本身没有 DVI / DP 接口，
		// 也可能是显示引擎尚未由固件打开。两种情况都不该报成“需要再操作”。
		return 视频输出结果{状态: 视频无输出, 说明: "未枚举到物理视频输出"}
	}
}

/* ---------------- 对外入口 ---------------- */

// 显示解锁实验 默认启用：显示引擎解锁与 Gen3 门控在同一次冷启动里执行，直接决定
// 视频接口能否点亮。只有在数据目录放置「显示解锁.cfg」并写入 off 时才跳过，
// 用于显示解锁出现异常时快速退回纯 Gen3 通道，无需重新打包。
func 显示解锁实验() bool {
	数据, err := os.ReadFile(filepath.Join(数据根目录(), "显示解锁.cfg"))
	if err != nil {
		return true
	}
	return !strings.EqualFold(strings.TrimSpace(string(数据)), "off")
}

// 准备视频输出 一次性完成视频接口解锁，任何一步失败都只影响视频输出，不阻断 Gen3 与算力解锁。
// 本阶段 PDISP 尚未解锁，实际点亮必须等本次关机后的冷启动，因此未点亮会记为「已就绪」。
// 设备号伪装默认关闭：开启后设备号变成 1F06 / 1F07，必须配合官方 GeForce 驱动，
// 否则 Windows 会因设备号与 40HX 专用驱动不匹配报代码 43。
func 准备视频输出(记录 func(string), 设备号伪装 bool) 视频输出结果 {
	if 记录 == nil {
		记录 = func(string) {}
	}
	if !显示解锁实验() {
		记录("视频输出：显示解锁默认关闭（与 Gen3 能力保留冲突，需单独验证），本轮跳过")
		return 视频输出结果{状态: 视频待补全, 说明: "显示解锁暂缓，以优先保证 Gen3 能力位稳定"}
	}

	原版, 来源, err := 取原版ROM(记录)
	if err != nil {
		记录("视频输出：未取得原版 VBIOS —— " + err.Error())
		return 视频输出结果{状态: 视频待补全, 说明: "原版 VBIOS 不可用，视频输出已跳过"}
	}
	规范, err := 规范化ROM(原版)
	if err != nil {
		记录("视频输出：原版 VBIOS 校验失败 —— " + err.Error())
		return 视频输出结果{状态: 视频待补全, 说明: err.Error()}
	}

	if 实际 := fmt.Sprintf("%x", sha256.Sum256(规范)); 实际 != 参考原版摘要 {
		记录("视频输出：原版 VBIOS 摘要与参考值不同（" + 实际 + "），继续按逐字节断言校验")
	}

	补丁, err := 生成补丁ROM(规范)
	if err != nil && 来源 != "ESP" {
		// 缓存可能是换卡或更新 BIOS 前的旧文件，丢掉后重新从 ESP 取一次。
		记录("视频输出：缓存 ROM 未通过校验，丢弃后重新读取：" + err.Error())
		_ = os.Remove(原版ROM缓存路径())
		原版, 来源, err = 取原版ROM(记录)
		if err == nil {
			if 规范, err = 规范化ROM(原版); err == nil {
				补丁, err = 生成补丁ROM(规范)
			}
		}
	}
	if err != nil {
		记录("视频输出：补丁未通过逐字节校验 —— " + err.Error())
		return 视频输出结果{状态: 视频待补全, 说明: "原版 VBIOS 布局与预期不符，已放弃写入"}
	}
	_ = os.WriteFile(原版ROM缓存路径(), 规范, 0o644)

	// 内置镜像来自同版本批次，但不同品牌/批次的卡仍可能有布局差异，
	// 写进注册表前先和本机驱动报告的 VBIOS 版本对齐，不一致就不写。
	if 来源 == "内置" {
		if 版本 := ROM版本(规范); 版本 != "" {
			if 本机 := 本机VBIOS版本(); 本机 != "" && !strings.EqualFold(本机, 版本) {
				记录("视频输出：内置镜像版本 " + 版本 + " 与本机显卡 " + 本机 + " 不一致，已放弃写入")
				return 视频输出结果{状态: 视频待补全, 说明: "内置原版 VBIOS 与本机批次不符，请先用显卡工具导出本机 ROM"}
			}
		}
	}

	键, err := 显卡类键()
	if err != nil {
		记录("视频输出：未找到显卡注册表键 —— " + err.Error())
		return 视频输出结果{状态: 视频待补全, 说明: err.Error()}
	}
	if err := 备份视频键(键); err != nil {
		记录("视频输出：备份原有注册表失败 —— " + err.Error())
	}
	if err := 写入视频键(键, 补丁); err != nil {
		记录("视频输出：写入注册表失败 —— " + err.Error())
		return 视频输出结果{状态: 视频待补全, 说明: "写入显卡注册表失败"}
	}
	// 覆盖值与显示开关必须同时就绪：只有覆盖值而没有开关，固件不会打开显示引擎；
	// 只有开关而没有覆盖值，显卡驱动会按未修补的 VBIOS 去初始化显示而蓝屏。
	if err := 写显示开关(true); err != nil {
		记录("视频输出：显示解锁开关写入失败 —— " + err.Error())
		return 视频输出结果{状态: 视频待补全, 说明: "VBIOS 覆盖已写入，但未能打开显示解锁开关"}
	}
	记录("视频输出：显示解锁开关已打开（DISPLAY.CFG=on），冷启动后由固件打开显示引擎")
	if 设备号伪装 {
		if err := 写设备ID开关(true); err != nil {
			记录("视频输出：设备 ID 换号开关写入失败，显示接口仍按原厂 1F0B 初始化 —— " + err.Error())
		} else {
			记录("视频输出：设备 ID 换号开关已打开（DEVID.CFG=1），冷启动后固件按 1F06 / 1F07 上报设备号")
		}
	} else if err := 写设备ID开关(false); err != nil {
		记录("视频输出：设备 ID 换号开关关闭失败 —— " + err.Error())
	} else {
		记录("视频输出：保持原厂设备号 1F0B（DEVID.CFG 未启用）")
	}

	记录("视频输出：覆盖值已写入（原版来源 " + 来源 + "，补丁 " +
		strconv.Itoa(len(补丁)) + " 字节）")
	// 覆盖值只在驱动重新加载时生效，而显示引擎要等固件在下次开机阶段打开 PDISP。
	// 此时重启显卡设备会让驱动按尚未解锁的显示熔丝初始化，直接卡在「设备无法启动」，
	// 因此这里不做设备重启，统一等本次关机后的冷启动点亮。
	记录("视频输出：等待本次关机后的冷启动点亮")
	return 视频输出结果{状态: 视频已就绪, 说明: "冷启动后点亮"}
}

// 还原视频输出 删除覆盖值并恢复安装前的注册表内容，用于「卸载并还原」。
func 还原视频输出(记录 func(string)) {
	if 记录 == nil {
		记录 = func(string) {}
	}
	// 两个 ESP 开关无论注册表能否恢复都要关掉，否则固件会继续按解锁路径初始化显卡。
	defer func() {
		if err := 写显示开关(false); err != nil {
			记录("还原视频输出：关闭显示解锁开关失败 —— " + err.Error())
		} else {
			记录("还原视频输出：已关闭显示解锁开关")
		}
		if err := 写设备ID开关(false); err != nil {
			记录("还原视频输出：删除设备 ID 换号开关失败 —— " + err.Error())
		} else {
			记录("还原视频输出：已删除设备 ID 换号开关")
		}
	}()

	键, err := 显卡类键()
	if err != nil {
		记录("还原视频输出：未找到显卡注册表键 —— " + err.Error())
		return
	}
	if err := 还原视频键(键); err != nil {
		记录("还原视频输出：恢复注册表失败 —— " + err.Error())
		return
	}
	记录("还原视频输出：显卡注册表已恢复为安装前状态")

	if 实例, _, _, 有 := 找40HX(); 有 {
		if err := 重启显卡设备(实例); err != nil {
			记录("还原视频输出：重启显卡设备失败 —— " + err.Error())
		}
	}
}

/* ---------------- 刷新率收敛 ---------------- */

// 显示收敛脚本 找出挂在 NVIDIA 适配器上且正在使用的输出，把高于上限的刷新率
// 降到同分辨率下不超过上限的最高档。脚本必须保持纯 ASCII，避免 PowerShell 5.1
// 按 GBK 读取 UTF-8 内容时解析失败。
const 显示收敛脚本 = `Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;
public class HX {
  [StructLayout(LayoutKind.Sequential, CharSet=CharSet.Unicode)]
  public struct DISPLAY_DEVICE {
    public int cb;
    [MarshalAs(UnmanagedType.ByValTStr, SizeConst=32)] public string DeviceName;
    [MarshalAs(UnmanagedType.ByValTStr, SizeConst=128)] public string DeviceString;
    public int StateFlags;
    [MarshalAs(UnmanagedType.ByValTStr, SizeConst=128)] public string DeviceID;
    [MarshalAs(UnmanagedType.ByValTStr, SizeConst=128)] public string DeviceKey;
  }
  [StructLayout(LayoutKind.Sequential, CharSet=CharSet.Unicode)]
  public struct DEVMODE {
    [MarshalAs(UnmanagedType.ByValTStr, SizeConst=32)] public string dmDeviceName;
    public ushort dmSpecVersion;
    public ushort dmDriverVersion;
    public ushort dmSize;
    public ushort dmDriverExtra;
    public uint dmFields;
    public int dmPositionX;
    public int dmPositionY;
    public uint dmDisplayOrientation;
    public uint dmDisplayFixedOutput;
    public short dmColor;
    public short dmDuplex;
    public short dmYResolution;
    public short dmTTOption;
    public short dmCollate;
    [MarshalAs(UnmanagedType.ByValTStr, SizeConst=32)] public string dmFormName;
    public ushort dmLogPixels;
    public uint dmBitsPerPel;
    public uint dmPelsWidth;
    public uint dmPelsHeight;
    public uint dmDisplayFlags;
    public uint dmDisplayFrequency;
    public uint dmICMMethod;
    public uint dmICMIntent;
    public uint dmMediaType;
    public uint dmDitherType;
    public uint dmReserved1;
    public uint dmReserved2;
    public uint dmPanningWidth;
    public uint dmPanningHeight;
  }
  [DllImport("user32.dll", CharSet=CharSet.Unicode, EntryPoint="EnumDisplayDevicesW")]
  public static extern bool EnumDisplayDevices(string dev, uint n, ref DISPLAY_DEVICE d, uint flags);
  [DllImport("user32.dll", CharSet=CharSet.Unicode, EntryPoint="EnumDisplaySettingsExW")]
  public static extern bool EnumDisplaySettingsEx(string dev, int mode, ref DEVMODE dm, uint flags);
  [DllImport("user32.dll", CharSet=CharSet.Unicode, EntryPoint="ChangeDisplaySettingsExW")]
  public static extern int ChangeDisplaySettingsEx(string dev, ref DEVMODE dm, IntPtr hwnd, uint flags, IntPtr param);
}
"@
$limit = __LIMIT__
$apply = __APPLY__
$size = [uint16][System.Runtime.InteropServices.Marshal]::SizeOf([type][HX+DEVMODE])
$none = [NullString]::Value
for ($i = 0; $i -lt 16; $i++) {
  $d = New-Object HX+DISPLAY_DEVICE
  $d.cb = [System.Runtime.InteropServices.Marshal]::SizeOf([type][HX+DISPLAY_DEVICE])
  if (-not [HX]::EnumDisplayDevices($none, [uint32]$i, [ref]$d, 0)) { break }
  if (($d.StateFlags -band 1) -eq 0) { continue }
  if ($d.DeviceString -notmatch 'NVIDIA') { continue }
  $cur = New-Object HX+DEVMODE
  $cur.dmSize = $size
  if (-not [HX]::EnumDisplaySettingsEx($d.DeviceName, -1, [ref]$cur, 0)) { continue }
  Write-Output ('NOW ' + $d.DeviceName + ' ' + $cur.dmPelsWidth + 'x' + $cur.dmPelsHeight + '@' + $cur.dmDisplayFrequency)
  if ($apply -eq 0) { continue }
  if ($cur.dmDisplayFrequency -le $limit) { continue }
  $best = 0
  $pick = $null
  for ($m = 0; $m -lt 900; $m++) {
    $dm = New-Object HX+DEVMODE
    $dm.dmSize = $size
    if (-not [HX]::EnumDisplaySettingsEx($d.DeviceName, $m, [ref]$dm, 0)) { break }
    if ($dm.dmPelsWidth -ne $cur.dmPelsWidth -or $dm.dmPelsHeight -ne $cur.dmPelsHeight) { continue }
    if ($dm.dmDisplayFrequency -gt $limit) { continue }
    if ($dm.dmDisplayFrequency -gt $best) { $best = $dm.dmDisplayFrequency; $pick = $dm }
  }
  if ($null -eq $pick) { Write-Output ('NOFIT ' + $d.DeviceName); continue }
  $pick.dmFields = 0x00080000 -bor 0x00100000 -bor 0x00040000 -bor 0x00400000
  if ([HX]::ChangeDisplaySettingsEx($d.DeviceName, [ref]$pick, [IntPtr]::Zero, 2, [IntPtr]::Zero) -ne 0) {
    Write-Output ('TESTFAIL ' + $d.DeviceName)
    continue
  }
  $rc = [HX]::ChangeDisplaySettingsEx($d.DeviceName, [ref]$pick, [IntPtr]::Zero, 0, [IntPtr]::Zero)
  Write-Output ('SET ' + $d.DeviceName + ' ' + $cur.dmDisplayFrequency + '->' + $best + ' rc=' + $rc)
}
`

// 显示模式 解锁后实测到的输出模式，供完成页展示分辨率与刷新率。
type 显示模式 struct {
	宽   int
	高   int
	刷新 int
	上限 int
	有效 bool
}

// 解析模式行 从 "1920x1080@144" 这类片段里取出宽、高与刷新率。
func 解析模式行(片段 string) (宽, 高, 刷新 int) {
	at := strings.LastIndex(片段, "@")
	if at < 0 {
		return
	}
	fmt.Sscanf(片段[:at], "%dx%d", &宽, &高)
	fmt.Sscanf(片段[at+1:], "%d", &刷新)
	return
}

// 显示上限 首次收敛刷新率时使用的上限，默认 60Hz。60Hz 是所有显示器都支持的
// 通用档位，不涉及具体分辨率与机型；需要更高刷新率的用户可手动在系统里改，
// 工具不会回改，也可以在「显示刷新上限.cfg」里写上自己想要的数值。
func 显示上限() int {
	上限 := 60
	if 数据, err := os.ReadFile(filepath.Join(数据根目录(), "显示刷新上限.cfg")); err == nil {
		if 数, err := strconv.Atoi(strings.TrimSpace(string(数据))); err == nil {
			上限 = 数
		}
	}
	return 上限
}

// 收敛显示刷新 显卡输出解锁后，部分高刷新档位在个别卡上无法稳定锁相（表现为画面顿挫
// 或黑屏），因此首次解锁成功后把 NVIDIA 输出上的刷新率收敛到一个通用安全档：
// 同分辨率下不超过 60Hz 的最高档。只执行一次，之后完全尊重用户手动设置的
// 分辨率与刷新率，不再回改。上限可由数据目录的「显示刷新上限.cfg」调整，
// 写 0 表示只读取当前模式、不做任何修改。
func 收敛显示刷新(记录 func(string), 上限 int, 应用 bool) 显示模式 {
	if 记录 == nil {
		记录 = func(string) {}
	}
	模式 := 显示模式{上限: 上限}
	if 上限 <= 0 {
		应用 = false
	}
	脚本 := strings.Replace(显示收敛脚本, "__LIMIT__", strconv.Itoa(模式.上限), 1)
	应用值 := "0"
	if 应用 {
		应用值 = "1"
	}
	脚本 = strings.Replace(脚本, "__APPLY__", 应用值, 1)
	路径 := filepath.Join(os.TempDir(), "40hx-display.ps1")
	if err := os.WriteFile(路径, []byte(脚本), 0o644); err != nil {
		记录("显示刷新：无法写入临时脚本 —— " + err.Error())
		return 模式
	}
	结果 := 执行(60*time.Second, "powershell.exe", "-NoProfile", "-NonInteractive",
		"-ExecutionPolicy", "Bypass", "-File", 路径)
	for _, 行 := range strings.Split(结果.输出, "\n") {
		行 = strings.TrimSpace(行)
		switch {
		case strings.HasPrefix(行, "NOW "):
			记录("显示刷新：当前输出 " + strings.TrimPrefix(行, "NOW "))
			域 := strings.Fields(行)
			if 宽, 高, 刷 := 解析模式行(域[len(域)-1]); 宽 > 0 {
				模式.宽, 模式.高, 模式.刷新, 模式.有效 = 宽, 高, 刷, true
			}
		case strings.HasPrefix(行, "SET "):
			记录("显示刷新：已收敛 " + strings.TrimPrefix(行, "SET "))
			域 := strings.Fields(行)
			if len(域) >= 4 {
				if i := strings.Index(域[3], "->"); i >= 0 {
					if 刷, err := strconv.Atoi(域[3][i+2:]); err == nil {
						模式.刷新 = 刷
					}
				}
			}
		case strings.HasPrefix(行, "NOFIT "):
			记录("显示刷新：没有低于 " + strconv.Itoa(模式.上限) + "Hz 的同分辨率档位，保持原设置")
		}
	}
	return 模式
}

/* ---------------- 核心频率下限 ---------------- */

const 频率下限兆赫 = 900

// 设置频率下限 用 nvidia-smi 把核心频率稳定在高频档位。本卡低功耗档位切换激进，
// 核心频率在 P3 与 P8 之间反复抖动会导致画面闪烁与顿挫；下限只在用户确认后设置，
// 卸载还原时用 -rgc 交还驱动默认策略。
func 设置频率下限(开 bool) error {
	if !开 {
		结果 := 执行(60*time.Second, "nvidia-smi.exe", "-rgc")
		if 结果.码 != 0 {
			return fmt.Errorf("nvidia-smi -rgc 返回码 %d（%s）", 结果.码, 单行摘要(结果.输出))
		}
		return nil
	}
	上限 := 最大图形频率()
	if 上限 <= 频率下限兆赫 {
		return fmt.Errorf("未能读取显卡最大图形频率，已跳过")
	}
	参数 := strconv.Itoa(频率下限兆赫) + "," + strconv.Itoa(上限)
	结果 := 执行(60*time.Second, "nvidia-smi.exe", "-lgc", 参数)
	if 结果.码 != 0 {
		return fmt.Errorf("nvidia-smi -lgc %s 返回码 %d（%s）", 参数, 结果.码, 单行摘要(结果.输出))
	}
	return nil
}

// 最大图形频率 读取本卡报告的最大图形频率作为锁定上限，不写死任何机型参数。
func 最大图形频率() int {
	结果 := 执行(30*time.Second, "nvidia-smi.exe",
		"--query-gpu=clocks.max.graphics", "--format=csv,noheader,nounits")
	for _, 行 := range strings.Split(结果.输出, "\n") {
		if v, err := strconv.Atoi(strings.TrimSpace(行)); err == nil && v > 0 {
			return v
		}
	}
	return 0
}

// 单行摘要 把外部命令输出压成一行短文本，便于放进提示与日志。
func 单行摘要(原文 string) string {
	行 := strings.Join(strings.Fields(原文), " ")
	if len(行) > 160 {
		行 = 行[:160] + "…"
	}
	return 行
}
