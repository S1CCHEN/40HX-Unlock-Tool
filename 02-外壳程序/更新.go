package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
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
	Progress float64 `json:"progress"`
	Got      int64   `json:"got"`
	Total    int64   `json:"total"`
	Rate     float64 `json:"rate"`
	Busy     bool    `json:"busy"`
	Ready    bool    `json:"ready"`
	Err      string  `json:"error"`
	Checked  bool    `json:"checked"`
}

type 发布资源 struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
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
	if 完整, ok := 发布.取资源(".exe"); ok {
		状态.Size = 完整.Size
	} else {
		状态.Avail = false
		状态.Err = "发布包中缺少可执行文件"
	}
	f.记录("发现新版本 " + 最新 + "，安装包 " + strconv.FormatInt(状态.Size, 10) + " 字节")
	f.mu.Lock()
	f.更新 = 状态
	f.mu.Unlock()
}

// 开始更新 下载完整包，校验后替换自身并重启。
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

	当前, err := os.Executable()
	if err != nil {
		更新失败(f, "无法定位当前程序")
		return
	}
	暂存 := 当前 + ".new"
	defer os.Remove(暂存)

	完整, ok := 发布.取资源(".exe")
	if !ok {
		更新失败(f, "发布包中缺少可执行文件")
		return
	}
	重置速率()
	更新取消.Store(false)
	if err := 下载(完整.URL, 暂存, 完整.Size, func(已, 总 int64) { 设进度(f, 已, 总) }); err != nil {
		if 更新取消.Load() {
			更新失败(f, "已取消更新")
			return
		}
		更新失败(f, "安装包下载失败："+err.Error())
		return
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

// 更新取消 下载过程中置位，各拉取循环见到后立刻退出。
var 更新取消 atomic.Bool

// 取消更新 界面点「取消」时调用，让正在进行的下载尽快停下。
func 取消更新() {
	更新取消.Store(true)
}

// 更新失败 置灰下载态并把原因交给界面显示。
func 更新失败(f *流程, 原因 string) {
	f.记录("更新失败：" + 原因)
	f.mu.Lock()
	f.更新.Busy = false
	f.更新.Err = 原因
	f.mu.Unlock()
}

func 设进度(f *流程, 已, 总 int64) {
	速率 := 更新速率(已)
	f.mu.Lock()
	if 总 > 0 {
		比 := float64(已) * 100 / float64(总)
		if 比 > 100 {
			比 = 100
		}
		f.更新.Progress = 比
		f.更新.Total = 总
	}
	f.更新.Got = 已
	f.更新.Rate = 速率
	f.mu.Unlock()
}

var (
	速率锁   sync.Mutex
	上次时刻 time.Time
	上次字节 int64
	平滑速率 float64
)

// 重置速率 每次开始下载前清空采样，避免沿用上一次的数值。
func 重置速率() {
	速率锁.Lock()
	上次时刻 = time.Now()
	上次字节 = 0
	平滑速率 = 0
	速率锁.Unlock()
}

// 更新速率 每半秒采一次样并做平滑，避免界面上的速度疯狂跳动。
func 更新速率(已 int64) float64 {
	速率锁.Lock()
	defer 速率锁.Unlock()
	if 上次时刻.IsZero() {
		上次时刻 = time.Now()
		上次字节 = 已
		return 平滑速率
	}
	间隔 := time.Since(上次时刻).Seconds()
	if 间隔 < 0.5 {
		return 平滑速率
	}
	瞬时 := float64(已-上次字节) / 间隔
	if 平滑速率 == 0 {
		平滑速率 = 瞬时
	} else {
		平滑速率 = 平滑速率*0.6 + 瞬时*0.4
	}
	上次时刻 = time.Now()
	上次字节 = 已
	return 平滑速率
}

// 取校验值 优先用发布清单里的 digest（走 api.github.com，稳定且快），取不到再读 SHA256SUMS.txt。
func 取校验值(发布 发布信息) string {
	if 完整, ok := 发布.取资源(".exe"); ok && 完整.Digest != "" {
		return strings.TrimPrefix(完整.Digest, "sha256:")
	}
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
	分段最小量 = 256 * 1024
	单段重试   = 3
	探测字节   = 32 * 1024
	探测时限   = 15 * time.Second
)

// 镜像前缀 GitHub 直连在国内常常只有十几 KB/s，更新时把分段摊到多个源上并行拉取。
var 镜像前缀 = []string{
	"https://ghfast.top/",
	"https://gh-proxy.com/",
	"https://ghproxy.net/",
}

// 下载源 一个可用下载地址及其实测吞吐。
type 下载源 struct {
	地址 string
	长度 int64
	速率 float64
}

// 下载 先并发试读选源，再把分段摊到各源并行拉取；全部源不可用时退回官方单流。
func 下载(地址, 目标 string, 总长 int64, 回调 func(int64, int64)) error {
	源 := 选源(地址)
	if len(源) == 0 {
		return 单流下载(地址, 目标, 总长, 回调)
	}
	长度 := 总长
	if 长度 <= 0 {
		长度 = 源[0].长度
	}
	err := 分段下载(源, 目标, 长度, 回调)
	if err == nil {
		return nil
	}
	if 兜底 := 单流下载(地址, 目标, 总长, 回调); 兜底 != nil {
		return err
	}
	return nil
}

// 选源 并发对各候选地址试读一小段，只保留支持分段的源，并按实际传输速率从高到低排序。
func 选源(地址 string) []下载源 {
	候选 := make([]string, 0, len(镜像前缀)+1)
	for _, 前缀 := range 镜像前缀 {
		候选 = append(候选, 前缀+地址)
	}
	候选 = append(候选, 地址)

	结果 := make([]下载源, len(候选))
	var 组 sync.WaitGroup
	for i, u := range 候选 {
		组.Add(1)
		go func(i int, u string) {
			defer 组.Done()
			长度, 速率 := 试读(u)
			结果[i] = 下载源{地址: u, 长度: 长度, 速率: 速率}
		}(i, u)
	}
	组.Wait()

	可用 := make([]下载源, 0, len(结果))
	for _, r := range 结果 {
		if r.长度 > 0 {
			可用 = append(可用, r)
		}
	}
	sort.SliceStable(可用, func(i, j int) bool { return 可用[i].速率 > 可用[j].速率 })
	return 可用
}

// 试读 用一小段范围请求确认可分段，并按首字节到读完的耗时算出纯传输速率。
func 试读(地址 string) (int64, float64) {
	请求, err := http.NewRequest("GET", 地址, nil)
	if err != nil {
		return 0, 0
	}
	请求.Header.Set("Range", fmt.Sprintf("bytes=0-%d", 探测字节-1))
	请求.Header.Set("User-Agent", "40HX-Unlock-Tool")
	客户端 := &http.Client{Transport: 下载传输, Timeout: 探测时限}
	响应, err := 客户端.Do(请求)
	if err != nil {
		return 0, 0
	}
	defer 响应.Body.Close()
	if 响应.StatusCode != http.StatusPartialContent {
		return 0, 0
	}
	长度 := 解析总长(响应.Header.Get("Content-Range"))
	if 长度 <= 0 {
		return 0, 0
	}
	缓冲 := make([]byte, 16*1024)
	var 读量 int64
	var 起始 time.Time
	for 读量 < 探测字节 {
		n, rerr := 响应.Body.Read(缓冲)
		if n > 0 {
			if 起始.IsZero() {
				起始 = time.Now()
			}
			读量 += int64(n)
		}
		if rerr != nil {
			break
		}
	}
	if 起始.IsZero() {
		return 长度, 0
	}
	用时 := time.Since(起始).Seconds()
	if 用时 < 0.001 {
		用时 = 0.001
	}
	return 长度, float64(读量) / 用时
}

// 解析总长 从 "bytes 0-0/25471488" 里取出文件总长度。
func 解析总长(范围 string) int64 {
	if i := strings.LastIndex(范围, "/"); i >= 0 {
		总 := strings.TrimSpace(范围[i+1:])
		if 总 != "" && 总 != "*" {
			var n int64
			if _, err := fmt.Sscanf(总, "%d", &n); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// 分段下载 把文件切成多段，按源数量轮转分摊并并发拉取，单段失败时换源从断点续传。
func 分段下载(源 []下载源, 目标 string, 长度 int64, 回调 func(int64, int64)) error {
	if 长度 <= 0 {
		return fmt.Errorf("未能确定文件长度")
	}
	if 回调 != nil {
		回调(0, 长度)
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
	池 := 选择池(源)

	var 已读 int64
	报告 := func(增量 int64) {
		n := atomic.AddInt64(&已读, 增量)
		if 回调 != nil {
			回调(n, 长度)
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
		go func(序号 int, 起, 止 int64) {
			defer 组.Done()
			位置 := 起
			var 最后 error
			// 按速率分池轮转，慢源只做失败备胎，避免拖住整体进度。
			起点 := 序号 % 池
			for k := 0; k < len(源); k++ {
				当前 := 源[(起点+k)%len(源)]
				位置, 最后 = 拉取分段(当前.地址, 文件, 位置, 止, 报告)
				if 最后 == nil {
					return
				}
				if 更新取消.Load() {
					break
				}
			}
			错 <- 最后
		}(i, 起, 止)
	}
	组.Wait()
	close(错)
	for err := range 错 {
		return fmt.Errorf("分段下载失败：%v", err)
	}
	_ = 文件.Sync()
	return nil
}

// 选择池 只让速率接近最快源的几个源参与轮流分担，明显偏慢的留作失败备胎。
func 选择池(源 []下载源) int {
	if len(源) == 0 {
		return 1
	}
	门槛 := 源[0].速率 * 0.3
	数 := 1
	for i := 1; i < len(源); i++ {
		if 源[i].速率 < 门槛 {
			break
		}
		数++
	}
	return 数
}

// 拉取分段 在同一源上重试拉完一段，返回已到达的位置，便于换源后从这里续传。
func 拉取分段(地址 string, 文件 *os.File, 起, 止 int64, 报告 func(int64)) (int64, error) {
	位置 := 起
	var 最后 error
	for 尝试 := 0; 尝试 < 单段重试; 尝试++ {
		if 更新取消.Load() {
			return 位置, fmt.Errorf("已取消")
		}
		if 位置 > 止 {
			return 位置, nil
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
			return 位置, nil
		}
	}
	if 最后 == nil {
		最后 = fmt.Errorf("分段未完成")
	}
	return 位置, 最后
}

// 下载传输 强制走 HTTP/1.1：HTTP/2 会把多段请求复用进同一条连接，失去多连接提速的效果。
var 下载传输 = &http.Transport{
	Proxy: http.ProxyFromEnvironment,
	DialContext: (&net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext,
	TLSHandshakeTimeout:   15 * time.Second,
	ResponseHeaderTimeout: 30 * time.Second,
	MaxIdleConns:          64,
	MaxIdleConnsPerHost:   16,
	IdleConnTimeout:       60 * time.Second,
	TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
}

// 拉取一次 用一条独立连接拉取 [起,止] 区间，30 秒没有任何进展就掐断重连。
func 拉取一次(地址 string, 文件 *os.File, 起, 止 int64, 追加 func(int64)) error {
	请求, err := http.NewRequest("GET", 地址, nil)
	if err != nil {
		return err
	}
	请求.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", 起, 止))
	请求.Header.Set("User-Agent", "40HX-Unlock-Tool")
	客户端 := &http.Client{Transport: 下载传输, Timeout: 10 * time.Minute}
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

	var 活跃 int64
	atomic.StoreInt64(&活跃, time.Now().UnixNano())
	停止 := make(chan struct{})
	defer close(停止)
	go func() {
		定时 := time.NewTicker(2 * time.Second)
		defer 定时.Stop()
		for {
			select {
			case <-停止:
				return
			case <-定时.C:
				if time.Since(time.Unix(0, atomic.LoadInt64(&活跃))) > 30*time.Second {
					响应.Body.Close()
					return
				}
			}
		}
	}()

	偏移 := 起
	缓冲 := make([]byte, 128*1024)
	for 偏移 <= 止 {
		if 更新取消.Load() {
			return fmt.Errorf("已取消")
		}
		n, err := 响应.Body.Read(缓冲)
		if n > 0 {
			atomic.StoreInt64(&活跃, time.Now().UnixNano())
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
func 单流下载(地址, 目标 string, 总长 int64, 回调 func(int64, int64)) error {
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
		if 更新取消.Load() {
			return fmt.Errorf("已取消")
		}
		n, err := 响应.Body.Read(缓冲)
		if n > 0 {
			if _, werr := 文件.Write(缓冲[:n]); werr != nil {
				return werr
			}
			已读 += int64(n)
			if 总长 > 0 && 回调 != nil {
				回调(已读, 总长)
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
