package main

import (
	"bytes"
	"compress/flate"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

//go:embed 内嵌压缩/*
var 压缩组件资源 embed.FS

// 组件资源 只保留非可执行的内嵌数据（原版 VBIOS 镜像）。
//go:embed 内嵌组件/TU106.rom
var 组件资源 embed.FS

//go:embed 界面/*
var 界面资源 embed.FS

const (
	组件安装器 = "40HXInstaller.exe"
	组件检查器 = "40HXCheck.exe"
	组件卸载器 = "40HXUninstaller.exe"
)

func 公共程序目录() string {
	if p := os.Getenv("ProgramData"); p != "" {
		return p
	}
	return `C:\ProgramData`
}

// 数据根目录 本工具自己的稳定目录，与上游 %ProgramData%\40HXUnlock 区分开，
// 避免卸载时被上游一并清理掉正在运行的可执行文件。
func 数据根目录() string { return filepath.Join(公共程序目录(), "40HXUnlockTool") }

func 组件目录() string { return filepath.Join(数据根目录(), "组件") }
func 状态文件() string { return filepath.Join(数据根目录(), "状态.json") }
func 日志文件() string { return filepath.Join(数据根目录(), "运行日志.txt") }

func 组件路径(名称 string) string { return filepath.Join(组件目录(), 名称) }

// 解压组件 把内嵌的上游组件释放到稳定目录（登录任务会记住该绝对路径）。
// 内嵌的是 Deflate 压缩后的数据，避免可执行文件以静态 PE 形式留在宿主程序里，
// 减少安全软件的启发式误判。
func 解压组件() error {
	if err := os.MkdirAll(组件目录(), 0o755); err != nil {
		return err
	}
	for _, 名称 := range []string{组件安装器, 组件检查器, 组件卸载器} {
		压缩, err := 压缩组件资源.ReadFile("内嵌压缩/" + 名称 + ".z")
		if err != nil {
			return fmt.Errorf("内置组件缺少 %s", 名称)
		}
		解压器 := flate.NewReader(bytes.NewReader(压缩))
		数据, err := io.ReadAll(解压器)
		_ = 解压器.Close()
		if err != nil {
			return fmt.Errorf("内置组件 %s 解压失败：%v", 名称, err)
		}
		目标 := 组件路径(名称)
		// 只比大小会漏掉「大小相同但内容不同」的重编组件，必须逐字节比对。
		if 现有, err := os.ReadFile(目标); err == nil && bytes.Equal(现有, 数据) {
			continue
		}
		if err := os.WriteFile(目标, 数据, 0o755); err != nil {
			return fmt.Errorf("释放 %s 失败：%v", 名称, err)
		}
	}
	return nil
}

/* ---------------- 上游组件调用 ---------------- */

// 运行安装器 依次追加语言参数并回读上游日志。
// 上游安装器会把标准输出重定向到 %TEMP%\40HX_installer.log，因此标准输出为空，
// 需要回读该日志才能拿到真实的过程信息。
func 运行安装器(超时 time.Duration, 参数 ...string) 命令结果 {
	参数 = append(参数, "-lang", "zh")
	结果 := 执行(超时, 组件路径(组件安装器), 参数...)
	if 数据, err := os.ReadFile(安装器日志路径()); err == nil {
		结果.输出 = 文本(数据)
	}
	return 结果
}

func 安装器日志路径() string {
	return filepath.Join(os.TempDir(), "40HX_installer.log")
}

// 运行安装器带环境 调用上游安装器并追加环境变量，之后同样回读上游日志。
func 运行安装器带环境(超时 time.Duration, 附加环境 []string, 参数 ...string) 命令结果 {
	参数 = append(参数, "-lang", "zh")
	结果 := 执行带环境(超时, 附加环境, 组件路径(组件安装器), 参数...)
	if 数据, err := os.ReadFile(安装器日志路径()); err == nil {
		结果.输出 = 文本(数据)
	}
	return 结果
}

func 运行检查(超时 time.Duration) (*检查报告, string) {
	结果 := 执行(超时, 组件路径(组件检查器), "-json", "-lang", "zh")
	原文 := 结果.输出
	i := strings.Index(原文, "{")
	j := strings.LastIndex(原文, "}")
	if i < 0 || j <= i {
		return nil, 原文
	}
	var 报 检查报告
	if err := json.Unmarshal([]byte(原文[i:j+1]), &报); err != nil {
		return nil, 原文
	}
	return &报, 原文
}

type 检查报告 struct {
	Schema   string `json:"schema"`
	Version  string `json:"version"`
	Admin    bool   `json:"administrator"`
	OS       string `json:"os"`
	GPU      struct {
		Present40HX bool    `json:"cmp40hx_present"`
		BDF         *string `json:"bdf"`
	} `json:"gpu"`
	Firmware struct {
		SecureBoot  bool   `json:"secure_boot"`
		BootMode    string `json:"boot_mode"`
		FastStartup bool   `json:"fast_startup"`
		UnlockEFI   string `json:"unlock_efi_state"`
	} `json:"firmware"`
	Compute struct {
		Measured bool     `json:"measured"`
		Unlocked bool     `json:"unlocked"`
		Dp4a     *float64 `json:"dp4a_tops"`
		Wmma     *float64 `json:"wmma_fp16_tflops"`
	} `json:"compute"`
	PCIe struct {
		Measured  bool   `json:"measured"`
		LinkSpeed uint32 `json:"link_speed_gen"`
		MaxSpeed  uint32 `json:"max_link_speed_gen"`
		LinkWidth uint32 `json:"link_width"`
		ASPM      string `json:"aspm"`
	} `json:"pcie"`
	ReBAR struct {
		Measured bool   `json:"measured"`
		Enabled  bool   `json:"enabled"`
		BAR1MiB  uint32 `json:"bar1_mib"`
	} `json:"rebar"`
	Verdict struct {
		Status  string `json:"status"`
		Compute string `json:"compute"`
		PCIe    string `json:"pcie"`
	} `json:"verdict"`
}

func (报 *检查报告) 结论() string {
	if 报 == nil {
		return "inconclusive"
	}
	return 报.Verdict.Status
}

// 结论说明 把上游 verdict.status 翻译成给用户看的一句话。
func 结论说明(状态 string, 报 *检查报告) string {
	switch 状态 {
	case "unlock_ok":
		return "已验证：算力与 PCIe Gen3 x16 均已生效。"
	case "compute_only":
		return "算力已解锁，链路已稳定在 PCIe Gen2 x16；Gen3 需单独排查。"
	case "not_unlocked":
		return "本次解锁未保持：可能是开机没有从「40HX Unlock」启动项进入固件，也可能是进入系统后显卡驱动重新初始化把门控重置了。请关机后再冷启动一次。"
	case "driver_not_ready":
		return "显卡驱动未就绪，无法完成验证；请确认驱动正常且无错误代码 43。"
	case "legacy_boot_no_efi":
		return "当前为 Legacy 启动，无法加载解锁固件，需转换为 UEFI+GPT。"
	case "secure_boot_blocks_unsigned_efi":
		return "安全启动拒绝了未签名解锁固件，请在 BIOS 关闭安全启动。"
	default:
		if 报 != nil && 报.Verdict.PCIe != "" {
			return "验证结果不确定（" + 报.Verdict.PCIe + "），建议再冷启动一次。"
		}
		return "验证结果不确定，建议再冷启动一次。"
	}
}
