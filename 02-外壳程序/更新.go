package main

import (
	"bytes"
	"compress/bzip2"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// 在线更新：从 GitHub Release 读取最新版本，优先使用增量补丁，缺失时退回完整安装包。
const (
	更新仓库 = "S1CCHEN/40HX-Unlock-Tool"
	更新清单 = "https://api.github.com/repos/" + 更新仓库 + "/releases/latest"
)

// 更新状态 界面轮询读取的更新信息。字段名必须是 ASCII，否则 json 无法导出。
type 更新状态 struct {
	Avail    bool    `json:"avail"`
	Version  string  `json:"version"`
	Notes    string  `json:"notes"`
	Size     int64   `json:"size"`
	Delta    bool    `json:"delta"`
	Progress float64 `json:"progress"`
	Busy     bool    `json:"busy"`
	Ready    bool    `json:"ready"`
	Err      string  `json:"error"`
	Checked  bool    `json:"checked"`
}

type 发布资源 struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"browser_download_url"`
}

type 发布信息 struct {
	Tag        string     `json:"tag_name"`
	Body       string     `json:"body"`
	Assets     []发布资源 `json:"assets"`
	Prerelease bool       `json:"prerelease"`
	Draft      bool       `json:"draft"`
}

func (p 发布信息) 取资源(后缀 string) (发布资源, bool) {
	for _, 资源 := range p.Assets {
		if strings.HasSuffix(strings.ToLower(资源.Name), 后缀) {
			return 资源, true
		}
	}
	return 发布资源{}, false
}

func (p 发布信息) 取文件(名称 string) (发布资源, bool) {
	for _, 资源 := range p.Assets {
		if strings.EqualFold(资源.Name, 名称) {
			return 资源, true
		}
	}
	return 发布资源{}, false
}

// 版本号数值化，用于比较 "1.0.10" 与 "1.0.9"。
func 版本数值(文本 string) []int {
	文本 = strings.TrimPrefix(strings.TrimSpace(文本), "v")
	段 := strings.Split(文本, ".")
	结果 := make([]int, 0, 4)
	for _, s := range 段 {
		if i := strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }); i >= 0 {
			s = s[:i]
		}
		n, _ := strconv.Atoi(s)
		结果 = append(结果, n)
	}
	return 结果
}

func 版本更新(旧, 新 string) bool {
	a, b := 版本数值(旧), 版本数值(新)
	for i := 0; i < 4; i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if y > x {
			return true
		}
		if y < x {
			return false
		}
	}
	return false
}

func 取发布清单() (发布信息, error) {
	var 发布 发布信息
	请求, err := http.NewRequest("GET", 更新清单, nil)
	if err != nil {
		return 发布, err
	}
	请求.Header.Set("Accept", "application/vnd.github+json")
	请求.Header.Set("User-Agent", "40HX-Unlock-Tool")
	客户端 := &http.Client{Timeout: 20 * time.Second}
	响应, err := 客户端.Do(请求)
	if err != nil {
		return 发布, fmt.Errorf("无法连接更新服务器")
	}
	defer 响应.Body.Close()
	if 响应.StatusCode == http.StatusNotFound {
		return 发布, fmt.Errorf("尚未发布任何版本")
	}
	if 响应.StatusCode != http.StatusOK {
		return 发布, fmt.Errorf("更新服务器返回 %d", 响应.StatusCode)
	}
	if err := json.NewDecoder(响应.Body).Decode(&发布); err != nil {
		return 发布, fmt.Errorf("更新信息解析失败")
	}
	return 发布, nil
}

// 检查更新 只读取清单并比较版本，不做任何写入。
func (f *流程) 检查更新() {
	f.mu.Lock()
	f.更新.Busy = true
	f.更新.Err = ""
	f.mu.Unlock()

	发布, err := 取发布清单()
	状态 := 更新状态{Checked: true}
	if err != nil {
		状态.Err = err.Error()
		f.mu.Lock()
		f.更新 = 状态
		f.mu.Unlock()
		return
	}
	最新 := strings.TrimPrefix(发布.Tag, "v")
	状态.Version = 最新
	if !版本更新(版本号, 最新) {
		状态.Notes = "当前已是最新版本"
		f.mu.Lock()
		f.更新 = 状态
		f.mu.Unlock()
		return
	}
	状态.Avail = true
	状态.Notes = strings.TrimSpace(发布.Body)
	if 补丁, ok := 发布.取文件(补丁名称(最新)); ok {
		状态.Delta = true
		状态.Size = 补丁.Size
	} else if 完整, ok := 发布.取资源(".exe"); ok {
		状态.Size = 完整.Size
	} else {
		状态.Avail = false
		状态.Err = "发布包中缺少可执行文件"
	}
	f.记录("发现新版本 " + 最新 + "，增量=" + strconv.FormatBool(状态.Delta))
	f.mu.Lock()
	f.更新 = 状态
	f.mu.Unlock()
}

func 补丁名称(最新 string) string {
	return "patch_v" + strings.TrimPrefix(版本号, "v") + "_to_v" + strings.TrimPrefix(最新, "v") + ".bsdiff"
}

// 开始更新 下载补丁或完整包，校验后替换自身并重启。
func (f *流程) 开始更新() {
	f.mu.Lock()
	目标 := f.更新
	f.更新.Busy = true
	f.更新.Err = ""
	f.mu.Unlock()
	if !目标.Avail {
		f.mu.Lock()
		f.更新.Busy = false
		f.mu.Unlock()
		return
	}

	发布, err := 取发布清单()
	if err != nil {
		更新失败(f, err.Error())
		return
	}
	最新 := strings.TrimPrefix(发布.Tag, "v")

	当前, err := os.Executable()
	if err != nil {
		更新失败(f, "无法定位当前程序")
		return
	}
	暂存 := 当前 + ".new"
	defer os.Remove(暂存)

	if 补丁, ok := 发布.取文件(补丁名称(最新)); ok {
		补丁文件 := 当前 + ".patch"
		defer os.Remove(补丁文件)
		if err := 下载(补丁.URL, 补丁文件, 补丁.Size, func(比 float64) { 设进度(f, 比) }); err != nil {
			更新失败(f, "补丁下载失败："+err.Error())
			return
		}
		if err := 打补丁(当前, 补丁文件, 暂存); err != nil {
			更新失败(f, "补丁应用失败："+err.Error())
			return
		}
	} else {
		完整, ok := 发布.取资源(".exe")
		if !ok {
			更新失败(f, "发布包中缺少可执行文件")
			return
		}
		if err := 下载(完整.URL, 暂存, 完整.Size, func(比 float64) { 设进度(f, 比) }); err != nil {
			更新失败(f, "安装包下载失败："+err.Error())
			return
		}
	}

	if 期望 := 取校验值(发布); 期望 != "" {
		实际, _ := 文件摘要(暂存)
		if !strings.EqualFold(期望, 实际) {
			更新失败(f, "更新包校验不一致，已中止")
			return
		}
	}

	f.mu.Lock()
	f.更新.Progress = 100
	f.更新.Ready = true
	f.更新.Busy = false
	f.mu.Unlock()
	f.记录("更新包已就绪，准备替换并重启")

	if err := 替换并重启(暂存, 当前); err != nil {
		更新失败(f, "替换程序失败："+err.Error())
		return
	}
	time.Sleep(400 * time.Millisecond)
	os.Exit(0)
}

func 更新失败(f *流程, 原因 string) {
	f.记录("更新失败：" + 原因)
	f.mu.Lock()
	f.更新.Busy = false
	f.更新.Err = 原因
	f.mu.Unlock()
}

func 设进度(f *流程, 比 float64) {
	f.mu.Lock()
	f.更新.Progress = 比
	f.mu.Unlock()
}

// 取校验值 从 SHA256SUMS.txt 里取 exe 的摘要，取不到返回空串。
func 取校验值(发布 发布信息) string {
	资源, ok := 发布.取文件("SHA256SUMS.txt")
	if !ok {
		return ""
	}
	客户端 := &http.Client{Timeout: 20 * time.Second}
	响应, err := 客户端.Get(资源.URL)
	if err != nil {
		return ""
	}
	defer 响应.Body.Close()
	数据, err := io.ReadAll(io.LimitReader(响应.Body, 8192))
	if err != nil {
		return ""
	}
	for _, 行 := range strings.Split(string(数据), "\n") {
		域 := strings.Fields(strings.TrimSpace(行))
		if len(域) >= 2 && strings.HasSuffix(strings.ToLower(域[1]), ".exe") {
			return 域[0]
		}
	}
	return ""
}

func 文件摘要(路径 string) (string, error) {
	文件, err := os.Open(路径)
	if err != nil {
		return "", err
	}
	defer 文件.Close()
	哈希 := sha256.New()
	if _, err := io.Copy(哈希, 文件); err != nil {
		return "", err
	}
	return hex.EncodeToString(哈希.Sum(nil)), nil
}

const (
	下载分段数 = 8
	分段最小量 = 768 * 1024
	单段重试   = 4
)

// 下载 多连接分段拉取：单连接被限速时靠并发把速度拉起来。
// 服务器不支持 Range 或文件较小时退回单连接下载。
func 下载(地址, 目标 string, 总长 int64, 回调 func(float64)) error {
	长度, 可分段 := 探测分段(地址)
	if !可分段 || 长度 <= 0 {
		return 单流下载(地址, 目标, 总长, 回调)
	}
	if 回调 != nil {
		回调(0)
	}

	文件, err := os.Create(目标)
	if err != nil {
		return err
	}
	defer 文件.Close()
	if err := 文件.Truncate(长度); err != nil {
		return err
	}

	段数 := 下载分段数
	if 长度/int64(段数) < 分段最小量 {
		段数 = int(长度/分段最小量) + 1
		if 段数 < 1 {
			段数 = 1
		}
	}

	var 已读 int64
	报告 := func(增量 int64) {
		n := atomic.AddInt64(&已读, 增量)
		if 回调 != nil {
			回调(float64(n) * 100 / float64(长度))
		}
	}

	错 := make(chan error, 段数)
	var 组 sync.WaitGroup
	步长 := (长度 + int64(段数) - 1) / int64(段数)
	for i := 0; i < 段数; i++ {
		起 := int64(i) * 步长
		止 := 起 + 步长 - 1
		if 止 >= 长度 {
			止 = 长度 - 1
		}
		if 起 > 止 {
			break
		}
		组.Add(1)
		go func(起, 止 int64) {
			defer 组.Done()
			if err := 拉取分段(地址, 文件, 起, 止, 报告); err != nil {
				错 <- err
			}
		}(起, 止)
	}
	组.Wait()
	close(错)
	for err := range 错 {
		return fmt.Errorf("分段下载失败：%v", err)
	}
	_ = 文件.Sync()
	return nil
}

// 探测分段 用 0-0 的范围请求确认服务器支持断点分段并取回总长度。
func 探测分段(地址 string) (int64, bool) {
	请求, err := http.NewRequest("GET", 地址, nil)
	if err != nil {
		return 0, false
	}
	请求.Header.Set("Range", "bytes=0-0")
	请求.Header.Set("User-Agent", "40HX-Unlock-Tool")
	客户端 := &http.Client{Timeout: 20 * time.Second}
	响应, err := 客户端.Do(请求)
	if err != nil {
		return 0, false
	}
	defer 响应.Body.Close()
	if 响应.StatusCode != http.StatusPartialContent {
		return 0, false
	}
	范围 := 响应.Header.Get("Content-Range")
	if i := strings.LastIndex(范围, "/"); i >= 0 {
		总 := strings.TrimSpace(范围[i+1:])
		if 总 != "" && 总 != "*" {
			var n int64
			if _, err := fmt.Sscanf(总, "%d", &n); err == nil && n > 0 {
				return n, true
			}
		}
	}
	return 0, false
}

func 拉取分段(地址 string, 文件 *os.File, 起, 止 int64, 报告 func(int64)) error {
	位置 := 起
	var 最后 error
	for 尝试 := 0; 尝试 < 单段重试; 尝试++ {
		if 位置 > 止 {
			return nil
		}
		if err := 拉取一次(地址, 文件, 位置, 止, func(n int64) {
			位置 += n
			报告(n)
		}); err != nil {
			最后 = err
			time.Sleep(time.Duration(400+尝试*600) * time.Millisecond)
			continue
		}
		if 位置 > 止 {
			return nil
		}
	}
	if 最后 == nil {
		最后 = fmt.Errorf("分段未完成")
	}
	return 最后
}

func 拉取一次(地址 string, 文件 *os.File, 起, 止 int64, 追加 func(int64)) error {
	请求, err := http.NewRequest("GET", 地址, nil)
	if err != nil {
		return err
	}
	请求.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", 起, 止))
	请求.Header.Set("User-Agent", "40HX-Unlock-Tool")
	客户端 := &http.Client{Timeout: 10 * time.Minute}
	响应, err := 客户端.Do(请求)
	if err != nil {
		return err
	}
	defer 响应.Body.Close()
	if 响应.StatusCode == http.StatusOK {
		return fmt.Errorf("服务器忽略了分段请求")
	}
	if 响应.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("服务器返回 %d", 响应.StatusCode)
	}

	偏移 := 起
	缓冲 := make([]byte, 128*1024)
	for 偏移 <= 止 {
		n, err := 响应.Body.Read(缓冲)
		if n > 0 {
			片 := 缓冲[:n]
			if 偏移+int64(len(片))-1 > 止 {
				片 = 片[:止-偏移+1]
			}
			if _, werr := 文件.WriteAt(片, 偏移); werr != nil {
				return werr
			}
			偏移 += int64(len(片))
			追加(int64(len(片)))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if 偏移 <= 止 {
		return fmt.Errorf("连接提前结束")
	}
	return nil
}

// 单流下载 分段不可用时的兜底路径。
func 单流下载(地址, 目标 string, 总长 int64, 回调 func(float64)) error {
	客户端 := &http.Client{Timeout: 30 * time.Minute}
	响应, err := 客户端.Get(地址)
	if err != nil {
		return err
	}
	defer 响应.Body.Close()
	if 响应.StatusCode != http.StatusOK {
		return fmt.Errorf("服务器返回 %d", 响应.StatusCode)
	}
	if 总长 <= 0 {
		总长 = 响应.ContentLength
	}
	文件, err := os.Create(目标)
	if err != nil {
		return err
	}
	defer 文件.Close()
	缓冲 := make([]byte, 256*1024)
	var 已读 int64
	for {
		n, err := 响应.Body.Read(缓冲)
		if n > 0 {
			if _, werr := 文件.Write(缓冲[:n]); werr != nil {
				return werr
			}
			已读 += int64(n)
			if 总长 > 0 && 回调 != nil {
				回调(float64(已读) * 100 / float64(总长))
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	_ = 文件.Sync()
	return nil
}

// 替换并重启 由独立脚本在进程退出后完成替换，避免文件占用冲突。
func 替换并重启(新文件, 当前 string) error {
	脚本 := filepath.Join(os.TempDir(), "40hx_update.cmd")
	内容 := "@echo off\r\n" +
		"for /l %%i in (1,1,40) do (\r\n" +
		"  move /y \"" + 新文件 + "\" \"" + 当前 + "\" >nul 2>&1\r\n" +
		"  if not errorlevel 1 goto run\r\n" +
		"  ping 127.0.0.1 -n 2 >nul\r\n" +
		")\r\n" +
		":run\r\n" +
		"start \"\" \"" + 当前 + "\"\r\n" +
		"del \"%~f0\"\r\n"
	if err := os.WriteFile(脚本, []byte(内容), 0o644); err != nil {
		return err
	}
	命令 := exec.Command("cmd.exe", "/c", 脚本)
	命令.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return 命令.Start()
}

/* ---------------- bsdiff 补丁 ---------------- */

// 打补丁 应用 bsdiff(1) 格式的增量补丁：头部 24 字节 + 三个 bzip2 段。
func 打补丁(源, 补丁, 目标 string) error {
	旧, err := os.ReadFile(源)
	if err != nil {
		return err
	}
	补丁数据, err := os.ReadFile(补丁)
	if err != nil {
		return err
	}
	if len(补丁数据) < 32 || !bytes.HasPrefix(补丁数据, []byte("BSDIFF40")) {
		return fmt.Errorf("补丁格式不正确")
	}
	读 := func(起 int) int64 {
		var 值 int64
		片 := 补丁数据[起 : 起+8]
		for i := 7; i >= 0; i-- {
			值 = 值<<8 | int64(片[i])
		}
		return 值
	}
	控制长度 := 读(8)
	差异长度 := 读(16)
	新长度 := 读(24)

	控制段 := 补丁数据[32 : 32+控制长度]
	差异段 := 补丁数据[32+控制长度 : 32+控制长度+差异长度]
	剩余段 := 补丁数据[32+控制长度+差异长度:]

	控制 := bzip2.NewReader(bytes.NewReader(控制段))
	差异 := 分流读取(差异段)
	剩余 := 分流读取(剩余段)
	_ = 剩余

	结果 := make([]byte, 0, 新长度)
	旧位置 := int64(0)
	读控制 := func() (int64, int64, int64, error) {
		var 组 [3]int64
		for i := 0; i < 3; i++ {
			var 原 [8]byte
			if _, err := io.ReadFull(控制, 原[:]); err != nil {
				return 0, 0, 0, err
			}
			for j := 7; j >= 0; j-- {
				组[i] = 组[i]<<8 | int64(原[j])
			}
		}
		return 组[0], 组[1], 组[2], nil
	}
	for int64(len(结果)) < 新长度 {
		加长, 复制长, 跳跃, err := 读控制()
		if err != nil {
			break
		}
		差异块 := make([]byte, 加长)
		if 加长 > 0 {
			if _, err := io.ReadFull(差异, 差异块); err != nil {
				return fmt.Errorf("补丁差异段损坏")
			}
		}
		for i := int64(0); i < 加长; i++ {
			基址 := 旧位置 + i
			var 原 byte
			if 基址 >= 0 && 基址 < int64(len(旧)) {
				原 = 旧[基址]
			}
			结果 = append(结果, 差异块[i]+原)
		}
		旧位置 += 加长
		剩余块 := make([]byte, 复制长)
		if 复制长 > 0 {
			if _, err := io.ReadFull(剩余, 剩余块); err != nil {
				return fmt.Errorf("补丁附加段损坏")
			}
			结果 = append(结果, 剩余块...)
		}
		旧位置 += 跳跃
	}
	if int64(len(结果)) != 新长度 {
		return fmt.Errorf("补丁输出长度不符")
	}
	return os.WriteFile(目标, 结果, 0o755)
}

// 分流读取 把一段 bzip2 数据包装成可顺次读取的流。
func 分流读取(段 []byte) io.Reader {
	return bzip2.NewReader(bytes.NewReader(段))
}
