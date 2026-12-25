package main

import (
	"fmt"
	"os"
	"sync"
	"time"
)

type 日志器 struct {
	mu   sync.Mutex
	路径 string
}

func 新建日志() *日志器 {
	l := &日志器{路径: 日志文件()}
	if fi, err := os.Stat(l.路径); err == nil && fi.Size() > 2<<20 {
		_ = os.Remove(l.路径)
	}
	l.写("==== 40HX 一键解锁 ===")
	return l
}

func (l *日志器) 写(文本 string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.路径, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "[%s] %s\r\n", time.Now().Format("2006-01-02 15:04:05"), 文本)
}
