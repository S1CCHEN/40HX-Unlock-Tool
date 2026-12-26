/* 40HX PCIe Gen3 一键解锁 · 界面交互 */
(function () {
  "use strict";
  var $ = function (id) { return document.getElementById(id); };
  var 令牌 = window.__令牌 || "";
  var 展开 = false;
  var 上次签名 = "";
  var 上次阶段 = "";

  function 请求(路径, 方法, 载荷) {
    var 选项 = {
      method: 方法 || "GET",
      headers: { "X-Token": 令牌 },
      cache: "no-store"
    };
    if (载荷 !== undefined) {
      选项.headers["Content-Type"] = "application/json";
      选项.body = JSON.stringify(载荷);
    }
    return fetch(路径, 选项).then(function (r) { return r.json(); });
  }
  function 动作(名) {
    return 请求("/api/" + 名, "POST").catch(function () {});
  }
  function 转义(t) {
    return String(t == null ? "" : t).replace(/[&<>"]/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" }[c];
    });
  }

  function 主键(文字, 禁用, 进度) {
    $("label").textContent = 文字;
    var b = $("main");
    b.classList.toggle("is-progress", !!进度);
    if (禁用) { b.setAttribute("disabled", ""); } else { b.removeAttribute("disabled"); }
  }
  function 芯片(状态) {
    ["c1", "c2", "c3"].forEach(function (id, i) {
      $(id).className = "chip" + (状态[i] ? " " + 状态[i] : "");
    });
  }

  /* ---------- 检测项渲染 ---------- */
  function 签名(s) {
    var 项 = (s.items || []).map(function (x) { return [x.id, x.s, x.v, x.why].join("|"); }).join("~");
    return 项 + "|" + (展开 ? "1" : "0");
  }

  function 行(x) {
    var d = document.createElement("div");
    d.className = "row " + x.s;
    var 点 = document.createElement("span"); 点.className = "dot";
    var 名 = document.createElement("span"); 名.textContent = x.name;
    var 值 = document.createElement("span"); 值.className = "v"; 值.textContent = x.v;
    d.appendChild(点); d.appendChild(名); d.appendChild(值);
    return d;
  }

  function 渲染项(s) {
    var 签 = 签名(s);
    if (签 === 上次签名) { return; }
    上次签名 = 签;

    var req = $("reqList"), ext = $("extra");
    req.innerHTML = ""; ext.innerHTML = "";
    ext.hidden = !展开;
    var 全部 = s.items || [];

    全部.forEach(function (x) {
      var 目标 = x.g === "req" ? req : ext;
      目标.appendChild(行(x));
      if ((x.s === "block" || x.s === "warn") && (x.g === "req" || 展开)) {
        var f = document.createElement("div");
        f.className = "fix";
        var b = document.createElement("b");
        if (x.s === "warn") { b.className = "soft"; }
        b.textContent = x.s === "block" ? "阻断" : "可继续";
        f.appendChild(b);
        f.appendChild(document.createTextNode(" · " + (x.why || "")));
        目标.appendChild(f);
      }
    });

    var 折叠数 = 全部.filter(function (x) { return x.g === "extra"; }).length;
    var 折叠警告 = 全部.filter(function (x) {
      return x.g === "extra" && (x.s === "warn" || x.s === "block");
    }).length;

    var 更多 = $("more");
    更多.textContent = 展开 ? "收起" : "展开 " + 折叠数 + " 项";
    if (!展开 && 折叠警告 > 0) {
      var 点 = document.createElement("span");
      点.className = "fold-dot";
      更多.appendChild(点);
    }
  }

  /* ---------- 指标 ---------- */
  function 计数(el, 目标, 小数) {
    if (!目标) { el.textContent = "—"; return; }
    var 起 = null;
    function 帧(ts) {
      if (起 === null) { 起 = ts; }
      var p = Math.min(1, (ts - 起) / 900);
      el.textContent = (目标 * (1 - Math.pow(1 - p, 3))).toFixed(小数);
      if (p < 1) { requestAnimationFrame(帧); }
    }
    requestAnimationFrame(帧);
  }

  function 代数文本(g) {
    if (!g) { return "—"; }
    return g === 1 ? "PCIe 1.1" : "PCIe " + g + ".0";
  }

  function 短代数(g) {
    if (!g) { return "—"; }
    return g === 1 ? "1.1" : g + ".0";
  }

  function 代数速率(g) {
    return g > 0 ? 2.5 * Math.pow(2, g - 1) : 0;
  }

  // 链路档位配色：Gen1 红、Gen2 橙、Gen3 绿。
  function 链路类(g) {
    if (!g) { return ""; }
    return g >= 3 ? "good" : (g === 2 ? "mid" : "bad");
  }

  function 渲染完成页(s, 动画) {
    var m = s.metrics || {};
    var 上限 = s.maxGen || 0;
    var 宽度 = m.width || 0;
    var 当前 = m.gen || 0;
    var 上限速率 = 代数速率(上限);
    var 当前速率 = 代数速率(当前);
    var 未达标 = 上限 > 0 && 当前 > 0 && 当前 < 上限;
    var 达Gen3 = 上限 >= 3;

    $("sucH").textContent = 达Gen3 ? "PCIe 3.0 x" + 宽度 + " 已解锁" : "解锁完成";
    if (!达Gen3 && 上限 > 0) {
      $("sucP").textContent = "算力与 RT 已解锁；链路能力上限为 " + 代数文本(上限) + " x" + 宽度 +
        "（" + 上限速率.toFixed(1) + " GT/s），未达到 Gen3。";
    } else {
      $("sucP").textContent = 上限 > 0
        ? "链路能力上限已提升至 " + 代数文本(上限) + " x" + 宽度 + "（" + 上限速率.toFixed(1) +
          " GT/s），并由固件在开机阶段自动保持。"
        : "算力与 RT 已解锁，链路能力上限保持出厂值。";
    }

    $("gpuMax").textContent = 上限 > 0 ? 短代数(上限) + " x" + 宽度 : "—";
    $("gpuNow").textContent = 当前 > 0 ? 短代数(当前) + " x" + 宽度 : "—";
    $("gpuMax").className = 链路类(上限);
    // 上限已是 Gen3 时，当前链路偏低属空闲降速（不是解锁失败），用橙色而非红色。
    // 按阶梯着色：1.0 红、2.0 橙、3.0 绿。判定仍只看能力上限，颜色只作提示。
    $("gpuNow").className = 链路类(当前);
    $("m5").className = 链路类(上限);
    if (!达Gen3) {
      $("gpuTag").textContent = "已解锁 · 未达 Gen3";
      $("gpuTag").className = "sc-tag warn";
    } else if (未达标) {
      $("gpuTag").textContent = "未达上限";
      $("gpuTag").className = "sc-tag warn";
    } else {
      $("gpuTag").textContent = "能力已解锁";
      $("gpuTag").className = "sc-tag";
    }

    var 算力 = !!s.computeOk;
    $("cpuTag").textContent = 算力 ? "已解锁" : "未确认";
    $("cpuTag").className = "sc-tag" + (算力 ? "" : " warn");
    $("cpuStatus").textContent = 算力 ? "已解锁" : "未确认";
    $("cpuRt").textContent = m.rt ? m.rt + " 个" : "—";

    var 视频 = s.video || "";
    var 已识别 = 视频.indexOf("已识别显示器") >= 0;
    var 已启用 = 视频.indexOf("接口已解锁") >= 0;
    var 无输出 = 视频.indexOf("无可用输出") >= 0 || 视频.indexOf("未生效") >= 0;
    var 正常 = 已识别 || 已启用;
    $("vidTag").textContent = 正常 ? "已解锁" : (无输出 ? "未检测到输出" : "待补全");
    $("vidTag").className = "sc-tag" + (正常 ? "" : " warn");
    $("vidOut").textContent = 已识别 ? "已点亮" : (已启用 ? "已启用" : "无输出");
    $("vidRes").textContent = s.videoW > 0
      ? s.videoW + "×" + s.videoH + (s.videoHz > 0 ? " · " + s.videoHz + "Hz" : "")
      : "—";

    // 三卡并排后不再逐卡写说明，只保留一条需要用户知道的提示。
    var 提醒 = $("sucWarn");
    if (!达Gen3) {
      提醒.hidden = false;
      提醒.textContent = "链路上限为 " + 代数文本(上限) + " x" + 宽度 + "，未达到 Gen3 x16（8 GT/s）；" +
        "属链路训练结果差异，冷关机后重新开机可再次训练。";
    } else if (未达标) {
      提醒.hidden = false;
      提醒.textContent = "当前链路未达到 " + 代数文本(上限) +
        " 上限，属链路训练结果差异，冷启动后可重试；空闲时降至 1.1 属正常降速。";
    } else if (无输出) {
      提醒.hidden = false;
      提醒.textContent = "未检测到显示输出：请确认显示器已接在显卡接口并已通电；若仍无信号，检查显卡接口母座针脚是否氧化（DP 的 AUX 针脚接触不良会直接导致不亮）。";
    } else {
      提醒.hidden = true;
      提醒.textContent = "";
    }

    if (动画) {
      计数($("m1"), m.tops || 0, 1);
      计数($("m2"), m.tflops || 0, 1);
      计数($("m3"), m.rt || 0, 0);
      计数($("m4"), 宽度, 0);
      计数($("m5"), 上限速率, 1);
    } else {
      $("m1").textContent = m.tops ? m.tops.toFixed(1) : "—";
      $("m2").textContent = m.tflops ? m.tflops.toFixed(1) : "—";
      $("m3").textContent = m.rt ? String(m.rt) : "—";
      $("m4").textContent = 宽度 ? String(宽度) : "—";
      $("m5").textContent = 上限速率 ? 上限速率.toFixed(1) : "—";
    }
  }

  /* ---------- 提示条 ---------- */
  function 提示(s) {
    var n = $("note");
    n.className = "note";
    if (s.phase === "failed") {
      n.className = "note show red";
      n.innerHTML = "第 " + s.attempts + " 次未生效：" + 转义(s.reason) +
        "<br>再冷启动一次多数情况下即可生效。";
    } else if (s.phase === "exhausted") {
      n.className = "note show red";
      n.innerHTML = "已连续 " + s.maxAttempts + " 次未生效，最后一次原因：" + 转义(s.reason) +
        "<br>自动重试已停止，请按排查指引处理后重新检测。";
    } else if (s.block > 0) {
      n.className = "note show red";
      n.textContent = "存在硬性阻断项，处理方式见红色行下方说明，处理后点「重新检测」。";
    } else if (s.warn > 0) {
      n.className = "note show amber";
      n.textContent = "有 " + s.warn + " 项未满足，仍可继续，但可能失败。";
    } else if (s.hint) {
      n.className = "note show grey";
      n.textContent = s.hint;
    }
  }

  /* ---------- 圆形进度环 ---------- */
  var 环周长 = 279.6;
  function 设环(百分比, 失败) {
    var 弧 = $("rpArc");
    if (!弧) { return; }
    var p = Math.max(0, Math.min(100, 百分比 || 0));
    弧.style.strokeDashoffset = String(环周长 * (1 - p / 100));
    $("rpNum").textContent = Math.round(p) + "%";
    $("ringp").classList.toggle("is-bad", !!失败);
  }

  /* ---------- 主渲染 ---------- */
  function 刷驱动面板(s) {
    var 开 = !!(s && s.devidSwap);
    $("drvState").textContent = 开 ? "已开启设备号伪装，冷启动后按 1F06 / 1F07 上报" : "当前未开启设备号伪装";
    $("drvBtn").textContent = 开 ? "关闭设备号伪装" : "开启设备号伪装";
  }

  function 绘制(s) {
    if (!s) { return; }
    var 失败 = s.phase === "failed" || s.phase === "exhausted";
    设环(失败 ? 100 : (s.progress || 0), 失败);

    ["p1", "p2", "p3"].forEach(function (id) { $(id).classList.add("is-hidden"); });
    $("unin").hidden = !(s.phase === "unlocked" || s.phase === "uninstalling");
    var 执行中 = s.phase === "installing" || s.phase === "reboot" || s.phase === "rebooting" ||
      s.phase === "verifying" || s.phase === "uninstalling";
    $("drvLink").hidden = 执行中 || s.phase !== "locked";
    $("routeRow").hidden = s.phase !== "locked";
    if (s.phase === "locked" && document.activeElement !== $("routeSel")) {
      $("routeSel").value = s.route === "专用" ? "专用" : "官方";
    }
    $("guideLink").hidden = !(s.phase === "failed" || s.phase === "exhausted");
    $("devidState").textContent = s.devidSwap
      ? "当前已开启设备号伪装，冷启动后按 1F06 / 1F07 上报"
      : "当前未开启设备号伪装";
    $("devidBtn").textContent = s.devidSwap ? "关闭设备号伪装" : "开启设备号伪装";
    刷驱动面板(s);

    var 徽章 = $("badge");
    徽章.className = "p-badge";

    if (s.phase !== "unlocked" && $("panel").classList.contains("go")) {
      $("panel").classList.remove("go");
    }

    switch (s.phase) {
      case "locked":
        $("p1").classList.remove("is-hidden");
        芯片(["on", "", ""]);
        渲染项(s);
        if (s.block > 0) {
          徽章.textContent = "环境不通过"; 徽章.classList.add("bad");
          主键("重新检测");
          $("desc").textContent = "存在硬性阻断项，处理后点「重新检测」。";
        } else if (s.warn > 0) {
          徽章.textContent = "可尝试"; 徽章.classList.add("warn");
          主键("开始解锁");
          $("desc").textContent = "以下为固件条件，其中 " + s.warn + " 项未满足，可强行继续；一次完成 Gen3、算力与视频接口解锁。";
        } else {
          徽章.textContent = "环境合规"; 徽章.classList.add("ok");
          主键("开始解锁");
          $("desc").textContent = "以下为固件条件，全部满足即可开始；一次完成 Gen3、算力与视频接口解锁。";
        }
        提示(s);
        break;

      case "installing":
        $("p2").classList.remove("is-hidden");
        芯片(["done", "on", ""]);
        徽章.textContent = "正在解锁";
        $("t2").textContent = "正在写入解锁组件";
        $("d2").textContent = s.step || "正在写入";
        $("rpTxt").textContent = "正在写入";
        $("hint").textContent = "请勿关闭程序或断电，全过程约半分钟。";
        主键("正在写入…", true);
        break;

      case "reboot":
        $("p2").classList.remove("is-hidden");
        芯片(["done", "on", ""]);
        徽章.textContent = "待冷启动"; 徽章.classList.add("warn");
        $("t2").textContent = "写入完成，请关机后冷启动";
        $("d2").textContent = "全部组件已就绪，关机后按电源键开机，链路与显示输出自动生效。";
        $("rpTxt").textContent = "写入完成";
        $("hint").textContent = "关机后按电源键开机才生效；若显示器无信号，可用核显启动后点「卸载并还原」。";
        主键("立即关机");
        break;

      case "rebooting":
        $("p2").classList.remove("is-hidden");
        芯片(["done", "on", ""]);
        徽章.textContent = "关机中"; 徽章.classList.add("warn");
        $("t2").textContent = "正在关机";
        $("d2").textContent = "正在保存配置并关机，请稍候。";
        $("rpTxt").textContent = "正在关机";
        $("hint").textContent = "关机后按机箱电源键开机，开机进入桌面后本程序会自动复查。";
        主键("关机中…", true);
        break;

      case "verifying":
        $("p2").classList.remove("is-hidden");
        芯片(["done", "on", ""]);
        徽章.textContent = "正在复查";
        $("t2").textContent = "正在复查解锁结果";
        $("d2").textContent = s.step || "正在验证";
        $("rpTxt").textContent = "正在复查";
        $("hint").textContent = "自动验证中，约需 1 分钟，无需操作。";
        主键("正在复查…", true);
        break;

      case "unlocked":
        $("p3").classList.remove("is-hidden");
        芯片(["done", "done", "done"]);
        徽章.textContent = "已解锁"; 徽章.classList.add("ok");
        主键("完成");
        if (上次阶段 !== "unlocked") {
          $("panel").classList.add("go");
          渲染完成页(s, true);
        } else {
          渲染完成页(s, false);
        }
        break;

      case "failed":
        $("p2").classList.remove("is-hidden");
        芯片(["done", "on", ""]);
        徽章.textContent = "第 " + s.attempts + " 次未生效"; 徽章.classList.add("bad");
        $("t2").textContent = "本次开机未生效";
        $("d2").textContent = s.reason || "写入已完成，但开机复查未通过。";
        $("rpTxt").textContent = "未生效";
        $("hint").textContent = "可以直接再试一次；未装驱动时复查必然未通过，需要装官方驱动请回首页点「官方驱动」。";
        主键("再试一次（第 " + (s.attempts + 1) + " 次）");
        break;

      case "exhausted":
        $("p2").classList.remove("is-hidden");
        芯片(["done", "on", ""]);
        徽章.textContent = "重试已停止"; 徽章.classList.add("bad");
        $("t2").textContent = "自动重试已停止";
        $("d2").textContent = s.reason || "连续多次开机复查均未通过。";
        $("rpTxt").textContent = "未生效";
        $("hint").textContent = "请按排查指引处理后，点下方按钮重新检测。";
        主键("重新检测");
        break;

      case "uninstalling":
        $("p1").classList.remove("is-hidden");
        芯片(["on", "", ""]);
        渲染项(s);
        徽章.textContent = "正在还原";
        提示(s);
        $("desc").textContent = "正在移除解锁组件并恢复固件默认启动项。";
        主键("正在还原…", true, true);
        break;

      default:
        期初();
    }

    上次阶段 = s.phase;
    当前 = s;
    同步锁频(s);
    渲染更新(s.update);
  }

  /* ---------- 核心频率下限确认 ---------- */
  function 同步锁频(s) {
    var 框 = $("lock");
    if (!框) { return; }
    var 打开 = 框.classList.contains("open");
    if (s.askLock) {
      var 错 = $("lockErr");
      if (s.lockMsg) { 错.textContent = s.lockMsg; 错.hidden = false; }
      else { 错.hidden = true; 错.textContent = ""; }
      if (!打开) { 框.classList.add("open"); }
    } else if (打开) {
      框.classList.remove("open");
    }
  }

  function 答复锁频(应用) {
    $("lock").classList.remove("open");
    请求("/api/lockfreq", "POST", { apply: !!应用 }).catch(function () {});
  }

  var 当前 = null;

  /* ---------- 在线更新 ---------- */
  var 更新中 = false;
  var 已取消 = false;

  function 打开更新() {
    更新中 = false;
    已取消 = false;
    $("updH").textContent = "检查更新";
    $("updText").textContent = "正在获取最新版本信息…";
    $("updNotes").hidden = true;
    $("updBarWrap").hidden = true;
    $("upd-ok").hidden = true;
    $("upd-cancel").textContent = "关闭";
    $("upd").classList.add("open");
    请求("/api/update", "POST", { action: "check" }).catch(function () {
      $("updText").textContent = "无法连接更新服务器，请稍后重试。";
    });
  }

  function 渲染更新(u) {
    if (!u || !$("upd").classList.contains("open")) { return; }
    if (u.busy && !u.avail) {
      // 检查清单阶段也会置 busy，不能当成下载，否则完成后会永远停在 0%。
      更新中 = false;
      $("updH").textContent = "检查更新";
      $("updText").textContent = "正在获取最新版本信息…";
      $("updBarWrap").hidden = true;
      $("upd-ok").hidden = true;
      $("upd-cancel").textContent = "关闭";
      return;
    }
    if (u.busy) {
      更新中 = true;
      $("updH").textContent = "正在下载";
      $("updText").textContent = 已取消 ? "正在取消…" : (下载文本(u) + "，完成后程序会自动重启。");
      $("updBarWrap").hidden = 已取消;
      $("updBar").style.width = Math.max(0, Math.min(100, u.progress || 0)) + "%";
      $("upd-ok").hidden = true;
      $("upd-cancel").textContent = 已取消 ? "取消中…" : "取消更新";
      return;
    }
    已取消 = false;
    $("updBarWrap").hidden = true;
    if (u.error) {
      更新中 = false;
      $("updH").textContent = u.error === "已取消更新" ? "已取消"
        : (u.avail ? "更新失败" : "检查失败");
      $("updText").textContent = u.error === "已取消更新" ? "更新已取消，可稍后重新检查。" : u.error;
      $("upd-cancel").textContent = "关闭";
      $("upd-ok").hidden = true;
      return;
    }
    if (更新中) { return; }
    if (u.checked && !u.avail) {
      $("updH").textContent = "已是最新版本";
      $("updText").textContent = "当前版本 v" + ((当前 && 当前.version) || "") + "，无需更新。";
      $("upd-ok").hidden = true;
      return;
    }
    if (u.checked && u.avail) {
      $("updH").textContent = "发现新版本 v" + u.version;
      $("updText").textContent = "安装包 " + 大小文本(u.size) + "，更新后程序会自动重启。";
      if (u.notes) {
        $("updNotes").hidden = false;
        $("updNotes").textContent = u.notes;
      }
      $("upd-ok").hidden = false;
    }
  }

  function 大小文本(字节) {
    if (!字节) { return "未知大小"; }
    if (字节 < 1024 * 1024) { return (字节 / 1024).toFixed(0) + " KB"; }
    return (字节 / 1024 / 1024).toFixed(1) + " MB";
  }

  function 速率文本(字节) {
    if (!字节 || 字节 <= 0) { return ""; }
    if (字节 >= 1024 * 1024) { return (字节 / 1024 / 1024).toFixed(1) + " MB/s"; }
    return Math.max(1, Math.round(字节 / 1024)) + " KB/s";
  }

  function 下载文本(u) {
    var 总 = u.total || 0;
    var 已 = u.got || 0;
    var 速度 = 速率文本(u.rate);
    if (!总) { return "正在连接更新服务器"; }
    var 文本 = "已下载 " + (已 > 0 ? 大小文本(已) : "0 KB") + " / " + 大小文本(总) +
      "（" + Math.floor((u.progress || 0) * 10) / 10 + "%）";
    if (速度) { 文本 += " · " + 速度; }
    return 文本;
  }

  /* ---------- 标题栏 ---------- */
  (function 绑定标题栏() {
    var 条 = $("tb");
    if (!条) { return; }
    if (!window.__原生) { 条.hidden = true; return; }
    $("upBtn").addEventListener("click", 打开更新);
    $("minBtn").addEventListener("click", function () {
      请求("/api/minimize", "POST", {}).catch(function () {});
    });
    $("closeBtn").addEventListener("click", function () {
      请求("/api/close", "POST", {}).catch(function () {});
    });
    条.addEventListener("mousedown", function (e) {
      if (e.button !== 0) { return; }
      if (e.target && e.target.closest && e.target.closest("button")) { return; }
      请求("/api/drag", "POST", {}).catch(function () {});
    });
    条.addEventListener("dblclick", function (e) { e.preventDefault(); });
  })();

  $("upd-cancel").addEventListener("click", function () {
    if (更新中) {
      已取消 = true;
      $("updText").textContent = "正在取消…";
      $("upd-cancel").textContent = "取消中…";
      请求("/api/update", "POST", { action: "cancel" }).catch(function () {});
      return;
    }
    $("upd").classList.remove("open");
  });
  $("upd-ok").addEventListener("click", function () {
    $("upd-ok").hidden = true;
    请求("/api/update", "POST", { action: "apply" }).catch(function () {});
  });

  function 期初() {
    $("p1").classList.remove("is-hidden");
    主键("开始解锁");
  }

  /* ---------- 交互 ---------- */
  $("main").addEventListener("click", function () {
    var s = 当前;
    if (!s) { return; }
    if (s.phase === "locked") {
      if (s.block > 0) { 动作("rescan"); return; }
      if (s.warn > 0) { 打开风险(); return; }
      动作("unlock");
      return;
    }
    if (s.phase === "reboot") { 动作("shutdown"); return; }
    if (s.phase === "failed") { 动作("retry"); return; }
    if (s.phase === "exhausted") { 动作("reset"); return; }
    if (s.phase === "unlocked") {
      动作("quit");
      setTimeout(function () { window.close(); }, 200);
    }
  });

  function 打开风险() {
    var 列表 = (当前.items || []).filter(function (x) { return x.s === "warn"; });
    $("riskH").textContent = "有 " + 列表.length + " 项条件未满足";
    $("riskText").textContent = "以下项目不阻止写入，但可能导致解锁失败，或开机后固件中止。";
    $("riskList").innerHTML = 列表.map(function (x) {
      return "<li>" + 转义(x.name) + " · " + 转义(x.v) + "　" + 转义(x.why) + "</li>";
    }).join("");
    $("risk").classList.add("open");
  }

  $("risk-cancel").addEventListener("click", function () { $("risk").classList.remove("open"); });
  $("risk-ok").addEventListener("click", function () {
    $("risk").classList.remove("open");
    动作("unlock");
  });

  $("guideLink").addEventListener("click", function () { $("guide").classList.add("open"); });
  $("guide-close").addEventListener("click", function () { $("guide").classList.remove("open"); });

  $("drvLink").addEventListener("click", function () { 刷驱动面板(当前); $("drv").classList.add("open"); });
  $("drv-close").addEventListener("click", function () { $("drv").classList.remove("open"); });

  // 设备号伪装开关：只切换 ESP 上的 DEVID.CFG，冷启动后由固件按 1F06 / 1F07 上报。
  function 切换设备号(按钮) {
    var 开 = !(当前 && 当前.devidSwap);
    按钮.disabled = true;
    请求("/api/devid", "POST", { on: 开 }).then(function (r) {
      按钮.disabled = false;
      if (r && r.ok) { 上次签名 = ""; } else if (r && r.error) { alert("切换失败：" + r.error); }
    }).catch(function () { 按钮.disabled = false; });
  }

  $("devidBtn").addEventListener("click", function () { 切换设备号(this); });
  $("drvBtn").addEventListener("click", function () { 切换设备号(this); });

  // 驱动路线：只记录偏好，解锁时据此决定是否一并换号。
  $("routeSel").addEventListener("change", function () {
    var 选 = this.value;
    请求("/api/route", "POST", { route: 选 }).then(function (r) {
      if (r && r.ok) { 上次签名 = ""; } else if (r && r.error) { alert("设置失败：" + r.error); }
    });
  });

  $("lock-ok").addEventListener("click", function () { 答复锁频(true); });
  $("lock-skip").addEventListener("click", function () { 答复锁频(false); });

  $("unin").addEventListener("click", function () { $("overlay").classList.add("open"); });
  $("sheet-cancel").addEventListener("click", function () { $("overlay").classList.remove("open"); });
  $("sheet-ok").addEventListener("click", function () {
    $("overlay").classList.remove("open");
    动作("uninstall");
  });

  $("more").addEventListener("click", function () {
    展开 = !展开;
    上次签名 = "";
    if (当前) { 渲染项(当前); }
  });

  /* ---------- 背景水印 ---------- */
  (function 铺水印() {
    var 框 = $("wm");
    if (!框) { return; }
    var 内 = document.createElement("div");
    内.className = "wm-in";
    for (var i = 0; i < 45; i++) {
      var s = document.createElement("span");
      s.textContent = "整合加壳 by @暴走的小鱿鱼";
      内.appendChild(s);
    }
    框.appendChild(内);
  })();

  /* ---------- 轮询（同时作为心跳），执行中加快刷新 ---------- */
  function 轮询() {
    请求("/api/snapshot").then(function (r) {
      var 忙 = false;
      if (r && r.ok) { 绘制(r.snapshot); 忙 = !!(r.snapshot && r.snapshot.busy); }
      setTimeout(轮询, 忙 ? 180 : 900);
    }).catch(function () { setTimeout(轮询, 1200); });
  }
  轮询();
})();
