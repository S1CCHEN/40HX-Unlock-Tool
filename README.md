# 40HX PCIe Gen3 一键解锁

面向 NVIDIA CMP 40HX（TU106）的 Windows 图形化一键解锁工具。单文件 EXE，内置全部组件，提供「一键解锁」与「卸载还原」两个入口，支持在线更新。

## 功能

- PCIe 链路解锁：开机阶段由固件在驱动接管前完成 Gen3（8 GT/s）训练，重启不会丢失
- 视频接口解锁：可选开启，写入打补丁的 VBIOS 覆盖值，不刷写 SPI Flash
- 算力解锁：按芯片实际缺陷屏蔽情况开放 RT/TTU 与 SM 数量
- 环境自检：默认展示 5 项核心检测条件，其余检测项折叠
- 在线更新：读取 GitHub Release，优先使用增量补丁，缺失时回退完整安装包

## 解锁后必经步骤

解锁写入完成后**必须冷关机**，再按机箱电源键开机，由固件在 Windows 驱动加载前完成链路训练。界面不提供重启按钮，重启会导致解锁状态被覆盖。

## 目录

- `02-外壳程序/` 主程序（Go）：界面服务、解锁流程、显示解锁、在线更新
- `02-外壳程序/界面/` 界面资源（HTML/CSS/JS）
- `02-外壳程序/内嵌组件/` 随包组件与内置原版 VBIOS 镜像
- `03-图标资源/` 图标矢量源与 ICO

## 构建

依赖 Go 1.21+、Rust（UEFI 目标）与上游 cmpunlocker 源码。

```
cd 02-外壳程序
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o 输出/40HX一键解锁.exe .
```

## 更新机制

客户端请求 `releases/latest`，比较版本号后：

1. 若 Release 中存在 `patch_v{当前}_to_v{最新}.bsdiff`，只下载补丁并本地合成；
2. 否则下载完整 EXE；
3. 依据 `SHA256SUMS.txt` 校验结果，替换当前程序并自动重启。

## 声明

本工具仅用于恢复已购硬件的正常规格，不修改芯片熔丝，不刷写 VBIOS Flash。任何操作均有风险，请自行评估并承担后果。

底层解锁逻辑来自 [cmpunlocker](https://github.com/Project40HX/cmpunlocker) 与 [cmp40hx-display-unlock](https://github.com/cat3399/cmp40hx-display-unlock)，遵循其原始许可。

整合加壳 by @暴走的小鱿鱼
