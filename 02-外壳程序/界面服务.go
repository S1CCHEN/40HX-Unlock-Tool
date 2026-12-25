package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type 界面服务 struct {
	流程     *流程
	令牌     string
	地址串   string
	服务器   *http.Server
	完成     chan struct{}
	退出一次 sync.Once

	mu       sync.Mutex
	上次心跳 time.Time
}

func 新建界面服务(f *流程) *界面服务 {
	缓冲 := make([]byte, 16)
	_, _ = rand.Read(缓冲)
	return &界面服务{
		流程:     f,
		令牌:     hex.EncodeToString(缓冲),
		完成:     make(chan struct{}),
		上次心跳: time.Now(),
	}
}

func (s *界面服务) 地址() string { return s.地址串 }

func (s *界面服务) 启动() error {
	监听, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.地址串 = "http://" + 监听.Addr().String() + "/"

	多路 := http.NewServeMux()
	多路.HandleFunc("/", s.首页)
	多路.HandleFunc("/界面.css", s.静态文件("界面/界面.css", "text/css; charset=utf-8"))
	多路.HandleFunc("/界面.js", s.静态文件("界面/界面.js", "application/javascript; charset=utf-8"))

	多路.HandleFunc("/api/snapshot", s.包装(s.取快照, "GET"))
	多路.HandleFunc("/api/unlock", s.包装(s.解锁, "POST"))
	多路.HandleFunc("/api/retry", s.包装(s.重试, "POST"))
	多路.HandleFunc("/api/uninstall", s.包装(s.卸载, "POST"))
	多路.HandleFunc("/api/shutdown", s.包装(s.关机, "POST"))
	多路.HandleFunc("/api/rescan", s.包装(s.重新检测, "POST"))
	多路.HandleFunc("/api/lockfreq", s.包装(s.锁频, "POST"))
	多路.HandleFunc("/api/update", s.包装(s.更新, "POST"))
	多路.HandleFunc("/api/reset", s.包装(s.重置, "POST"))
	多路.HandleFunc("/api/ping", s.包装(s.心跳, "POST"))
	多路.HandleFunc("/api/quit", s.包装(s.退出, "POST"))
	多路.HandleFunc("/api/minimize", s.包装(s.最小化, "POST"))
	多路.HandleFunc("/api/drag", s.包装(s.拖动, "POST"))
	多路.HandleFunc("/api/close", s.包装(s.关闭界面, "POST"))

	s.服务器 = &http.Server{Handler: 多路, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.服务器.Serve(监听) }()
	go s.看门狗()
	return nil
}

func (s *界面服务) 等待() {
	<-s.完成
	if s.服务器 != nil {
		_ = s.服务器.Close()
	}
}

// 关闭 结束界面服务与主进程。
func (s *界面服务) 关闭() {
	s.退出一次.Do(func() { close(s.完成) })
}

// 看门狗 界面窗口被关闭后自动退出，避免残留后台进程。
func (s *界面服务) 看门狗() {
	计 := time.NewTicker(3 * time.Second)
	defer 计.Stop()
	for {
		select {
		case <-s.完成:
			return
		case <-计.C:
			if s.流程.快照().Busy {
				continue
			}
			s.mu.Lock()
			上次 := s.上次心跳
			s.mu.Unlock()
			if time.Since(上次) > 20*time.Second {
				关闭窗口()
				s.关闭()
				return
			}
		}
	}
}

func (s *界面服务) 包装(处理 http.HandlerFunc, 方法 string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != 方法 {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("X-Token") != s.令牌 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if !strings.HasPrefix(r.Host, "127.0.0.1:") {
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		处理(w, r)
	}
}

func (s *界面服务) 首页(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	数据, err := 界面资源.ReadFile("界面/界面.html")
	if err != nil {
		http.Error(w, "界面资源缺失", http.StatusInternalServerError)
		return
	}
	页面 := strings.ReplaceAll(string(数据), "{{令牌}}", s.令牌)
	页面 = strings.ReplaceAll(页面, "{{版本}}", 版本号)
	原生 := "0"
	if 原生窗口模式 {
		原生 = "1"
	}
	页面 = strings.ReplaceAll(页面, "{{原生}}", 原生)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(页面))
}

func (s *界面服务) 静态文件(路径, 类型 string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		数据, err := 界面资源.ReadFile(路径)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", 类型)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(数据)
	}
}

func 回应(w http.ResponseWriter, 载荷 map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(载荷)
}

func (s *界面服务) 取快照(w http.ResponseWriter, _ *http.Request) {
	// 页面轮询同时充当心跳，窗口关闭后看门狗收不到心跳即退出。
	s.mu.Lock()
	s.上次心跳 = time.Now()
	s.mu.Unlock()
	回应(w, map[string]any{"ok": true, "snapshot": s.流程.快照()})
}

func (s *界面服务) 解锁(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.上次心跳 = time.Now()
	s.mu.Unlock()
	go s.流程.开始解锁(false)
	回应(w, map[string]any{"ok": true})
}

func (s *界面服务) 重试(w http.ResponseWriter, _ *http.Request) {
	go s.流程.再试一次()
	回应(w, map[string]any{"ok": true})
}

func (s *界面服务) 卸载(w http.ResponseWriter, _ *http.Request) {
	go s.流程.开始卸载()
	回应(w, map[string]any{"ok": true})
}

func (s *界面服务) 重新检测(w http.ResponseWriter, _ *http.Request) {
	go s.流程.重新检测()
	回应(w, map[string]any{"ok": true})
}

// 锁频 接收用户对核心频率下限的选择：apply 为真表示立即设置，为假表示暂不设置。
func (s *界面服务) 锁频(w http.ResponseWriter, r *http.Request) {
	var 请求 struct {
		Apply bool `json:"apply"`
	}
	_ = json.NewDecoder(r.Body).Decode(&请求)
	go s.流程.答复锁频(请求.Apply)
	回应(w, map[string]any{"ok": true})
}

func (s *界面服务) 重置(w http.ResponseWriter, _ *http.Request) {
	go s.流程.重置()
	回应(w, map[string]any{"ok": true})
}

// 更新 处理在线更新请求：action=check 检查新版本，action=apply 下载并替换。
func (s *界面服务) 更新(w http.ResponseWriter, r *http.Request) {
	var 请求 struct {
		Action string `json:"action"`
	}
	_ = json.NewDecoder(r.Body).Decode(&请求)
	switch 请求.Action {
	case "apply":
		go s.流程.开始更新()
	case "cancel":
		取消更新()
	default:
		go s.流程.检查更新()
	}
	回应(w, map[string]any{"ok": true})
}

func (s *界面服务) 关机(w http.ResponseWriter, _ *http.Request) {
	回应(w, map[string]any{"ok": true})
	go func() {
		s.流程.设(阶段关机中, 100, "正在关机")
		s.流程.记录("用户确认，执行关机")
		// 固件可能把启动顺序改回 Windows 第一，关机前用 BootNext 钉死下一次启动，
		// 指向固件自带的 EFI Shell（由 startup.nsh 拉起解锁 EFI）。
		if shell := 查Shell启动项(); shell != "" {
			if err := 设一次性启动(shell); err != nil {
				s.流程.记录("设置一次性启动失败：" + err.Error())
			} else {
				s.流程.记录("已锁定下一次启动：EFI Shell " + shell)
			}
			// 本机固件按 bootsequence 启动，BootNext 不生效；关机前把这条也钉死。
			if 强制开机通道(shell) {
				s.流程.记录("已确认 bootsequence 与 displayorder 均指向 EFI Shell")
			} else {
				s.流程.记录("警告：固件未接受 bootsequence 修改，本次开机可能仍直接进入 Windows")
			}
		}
		if 引导 := s.流程.启动项(); 引导 != "" {
			// 解锁启动项本身不可用时也要保留记录，便于开机复查对照。
			s.流程.记录("解锁启动项：" + 引导)
		}
		time.Sleep(700 * time.Millisecond)
		立即关机()
	}()
}

func (s *界面服务) 心跳(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	s.上次心跳 = time.Now()
	s.mu.Unlock()
	回应(w, map[string]any{"ok": true})
}

func (s *界面服务) 退出(w http.ResponseWriter, _ *http.Request) {
	回应(w, map[string]any{"ok": true})
	go func() {
		time.Sleep(200 * time.Millisecond)
		关闭窗口()
		s.关闭()
	}()
}

func (s *界面服务) 最小化(w http.ResponseWriter, _ *http.Request) {
	回应(w, map[string]any{"ok": true})
	go func() {
		time.Sleep(60 * time.Millisecond)
		最小化窗口()
	}()
}

func (s *界面服务) 拖动(w http.ResponseWriter, _ *http.Request) {
	回应(w, map[string]any{"ok": true})
	go func() {
		time.Sleep(30 * time.Millisecond)
		拖动窗口()
	}()
}

// 关闭界面 标题栏关闭按钮：原生窗口直接销毁，浏览器模式则结束本地服务。
func (s *界面服务) 关闭界面(w http.ResponseWriter, _ *http.Request) {
	回应(w, map[string]any{"ok": true})
	go func() {
		time.Sleep(120 * time.Millisecond)
		if 窗口句柄 == 0 {
			s.关闭()
			return
		}
		关闭窗口()
	}()
}
