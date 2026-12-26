package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	Gen3任务名 = "40HX PCIe Gen3 Bring-up"
	复查任务名 = "40HX 一键解锁 · 开机复查"
	解锁启动项名 = "40HX Unlock"
)

var (
	guid正则   = regexp.MustCompile(`\{[0-9a-fA-F-]{36}\}`)
	默认项正则 = regexp.MustCompile(`(?m)^\s*default\s+(\{[0-9a-fA-F-]{36}\})`)
)

// 有启动脚本 ESP 根目录上的 startup.nsh 才是解锁固件真正的执行入口。
func 有启动脚本() bool {
	卷 := esp卷路径()
	if 卷 == "" {
		return false
	}
	信息, err := os.Stat(filepath.Join(卷, "startup.nsh"))
	return err == nil && 信息.Size() > 0
}

// 查固件启动项 返回「40HX Unlock」启动项 GUID 与当前固件默认项 GUID。
func 查固件启动项() (启动项, 默认项 string) {
	输出 := 执行(25*time.Second, "bcdedit.exe", "/enum", "firmware").输出
	for _, 块 := range regexp.MustCompile(`\r?\n\r?\n`).Split(输出, -1) {
		if strings.Contains(块, 解锁启动项名) {
			if m := guid正则.FindString(块); m != "" {
				启动项 = m
			}
		}
	}
	_, 默认项 = 读固件顺序()
	return
}

func 设默认启动项(guid string) error {
	if guid == "" {
		return fmt.Errorf("启动项为空")
	}
	r := 执行(25*time.Second, "bcdedit.exe", "/set", "{fwbootmgr}", "default", guid)
	if r.码 != 0 {
		return fmt.Errorf("%s", 摘要(r.输出))
	}
	return nil
}

// 读固件顺序 解析 {fwbootmgr} 的 displayorder 列表与 default。
// 固件真正按 displayorder 的第一项启动，光设 default 常常不生效。
func 读固件顺序() (顺序 []string, 默认 string) {
	输出 := 执行(25*time.Second, "bcdedit.exe", "/enum", "{fwbootmgr}").输出
	if m := 默认项正则.FindStringSubmatch(输出); m != nil {
		默认 = m[1]
	}
	收集中 := false
	for _, 行 := range strings.Split(输出, "\n") {
		文本 := strings.TrimSpace(行)
		if strings.HasPrefix(文本, "displayorder") {
			收集中 = true
			if m := guid正则.FindString(文本); m != "" {
				顺序 = append(顺序, m)
			}
			continue
		}
		if !收集中 {
			continue
		}
		if m := guid正则.FindString(文本); m != "" && !strings.Contains(文本, ":") {
			顺序 = append(顺序, m)
			continue
		}
		收集中 = false
	}
	return
}

// 置为第一启动项 把解锁启动项插到固件启动顺序最前面。
func 置为第一启动项(guid string) error {
	if guid == "" {
		return fmt.Errorf("启动项为空")
	}
	r := 执行(25*time.Second, "bcdedit.exe", "/set", "{fwbootmgr}", "displayorder", guid, "/addfirst")
	if r.码 != 0 {
		return fmt.Errorf("%s", 摘要(r.输出))
	}
	return nil
}

// 已排在第一 校验固件启动顺序是否真的接受了修改。
func 已排在第一(guid string) bool {
	顺序, 默认 := 读固件顺序()
	if len(顺序) > 0 && strings.EqualFold(顺序[0], guid) {
		return true
	}
	return strings.EqualFold(默认, guid)
}

// 查Shell启动项 返回固件自带的 EFI Shell 启动项 GUID。
// 本机固件（ERYING HM570 / AMI）不执行 bcdedit 复制出来的应用型启动项：
// 「40HX Unlock」在 displayorder 里排第一也照样跳过，BIOS 启动菜单里也看不到它。
// 固件自带的「UEFI: Built-in EFI Shell」是真实项，改由它执行 ESP 上的 startup.nsh。
func 查Shell启动项() string {
	输出 := 执行(25*time.Second, "bcdedit.exe", "/enum", "firmware").输出
	for _, 块 := range regexp.MustCompile(`\r?\n\r?\n`).Split(输出, -1) {
		if !strings.Contains(strings.ToLower(块), "efi shell") {
			continue
		}
		if m := guid正则.FindString(块); m != "" {
			return m
		}
	}
	return ""
}

// 设开机执行通道 把内置 EFI Shell 排到启动顺序第一位并回读校验。
func 设开机执行通道() (string, error) {
	shell := 查Shell启动项()
	if shell == "" {
		return "", fmt.Errorf("固件里没有 EFI Shell 启动项")
	}
	// 本机 AMI 固件 POST 时读取的是 bootsequence 而不是 displayorder：
	// 只改 displayorder 会出现「回读第一位、开机却直接进 Windows」的现象。
	_ = 执行(25*time.Second, "bcdedit.exe", "/set", "{fwbootmgr}", "bootsequence", shell, "/addfirst")
	if err := 置为第一启动项(shell); err != nil {
		return shell, err
	}
	if !已排在第一(shell) {
		return shell, fmt.Errorf("固件未接受启动顺序修改")
	}
	return shell, nil
}

// 强制开机通道 关机前再确认一次 bootsequence 与 displayorder 都指向 EFI Shell。
func 强制开机通道(shell string) bool {
	if shell == "" {
		return false
	}
	_ = 执行(25*time.Second, "bcdedit.exe", "/set", "{fwbootmgr}", "bootsequence", shell, "/addfirst")
	_ = 执行(25*time.Second, "bcdedit.exe", "/set", "{fwbootmgr}", "displayorder", shell, "/addfirst")
	return 已排在第一(shell)
}

// 恢复启动顺序 按原顺序逐项插回最前面，还原成安装前的排列。
func 恢复启动顺序(原顺序 []string) {
	for i := len(原顺序) - 1; i >= 0; i-- {
		_ = 执行(25*time.Second, "bcdedit.exe", "/set", "{fwbootmgr}", "displayorder", 原顺序[i], "/addfirst")
	}
}

func 有Gen3任务() bool {
	return 执行(25*time.Second, "schtasks.exe", "/query", "/tn", Gen3任务名).码 == 0
}

// 建复查任务 用计划任务在下次登录后自动拉起本程序做效果复查。
// 任务以「最高权限 + 交互式令牌」注册，登录时不会弹 UAC。
func 建复查任务(exe路径 string) error {
	用户 := os.Getenv("USERDOMAIN") + `\` + os.Getenv("USERNAME")
	命令 := strings.ReplaceAll(exe路径, "&", "&amp;")
	模板 := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>40HX PCIe Gen3 一键解锁 · 开机后自动复查</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <Delay>PT25S</Delay>
      <UserId>` + 用户 + `</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + 用户 + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT30M</ExecutionTimeLimit>
    <Priority>4</Priority>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + 命令 + `</Command>
      <Arguments>-复查</Arguments>
    </Exec>
  </Actions>
</Task>
`
	临时 := filepath.Join(os.TempDir(), "40hx-复查任务.xml")
	if err := 写UTF16文件(临时, 模板); err != nil {
		return err
	}
	defer os.Remove(临时)
	r := 执行(60*time.Second, "schtasks.exe", "/create", "/tn", 复查任务名, "/xml", 临时, "/f")
	if r.码 != 0 {
		return fmt.Errorf("%s", 摘要(r.输出))
	}
	return nil
}

func 删复查任务() {
	执行(30*time.Second, "schtasks.exe", "/delete", "/tn", 复查任务名, "/f")
}

func 写UTF16文件(路径, 内容 string) error {
	单元 := utf16.Encode([]rune(内容))
	缓冲 := make([]byte, 0, 2+len(单元)*2)
	缓冲 = append(缓冲, 0xFF, 0xFE)
	for _, u := range 单元 {
		缓冲 = append(缓冲, byte(u), byte(u>>8))
	}
	return os.WriteFile(路径, 缓冲, 0o644)
}

// 设一次性启动 用 BootNext 强制下一次启动走解锁 EFI。
// 部分固件会把 displayorder 改回 Windows 第一，BootNext 是唯一可靠的兜底。
func 设一次性启动(guid string) error {
	if guid == "" {
		return fmt.Errorf("启动项为空")
	}
	r := 执行(25*time.Second, "bcdedit.exe", "/set", "{fwbootmgr}", "bootsequence", guid)
	if r.码 != 0 {
		return fmt.Errorf("%s", 摘要(r.输出))
	}
	return nil
}

func 立即关机() {
	执行(30*time.Second, "shutdown.exe", "/s", "/t", "0", "/f")
}

func 禁用显卡设备(实例 string) error {
	if 实例 == "" {
		return fmt.Errorf("未取得显卡实例路径")
	}
	r := 执行(120*time.Second, "pnputil.exe", "/disable-device", 实例)
	if r.码 != 0 {
		return fmt.Errorf("%s", 摘要(r.输出))
	}
	return nil
}

func 启用显卡设备(实例 string) error {
	if 实例 == "" {
		return fmt.Errorf("未取得显卡实例路径")
	}
	r := 执行(120*time.Second, "pnputil.exe", "/enable-device", 实例)
	if r.码 != 0 {
		return fmt.Errorf("%s", 摘要(r.输出))
	}
	return nil
}

// 摘要 取命令输出的尾部若干行，用于界面上的失败原因。
func 摘要(s string) string {
	行 := strings.Split(strings.TrimSpace(s), "\n")
	if len(行) > 3 {
		行 = 行[len(行)-3:]
	}
	文本结果 := strings.TrimSpace(strings.Join(行, " "))
	if 文本结果 == "" {
		return "无输出"
	}
	if len(文本结果) > 160 {
		文本结果 = 文本结果[:160] + "…"
	}
	return 文本结果
}
