# Koma 热插拔插件架构设计方案

> **一帧清光，恰如其分。**
> 本文档定义 Koma 的热插拔插件体系：在不破坏核心「轻量、零 WebView、纯 Go `CGO_ENABLED=0`、低内存托盘常驻」底线的前提下，为非必需但特定用户强需求的长尾能力提供安全、免重启、可扩展的插件运行时。

---

## 1. 设计目标与硬约束

Koma 的核心定位是“安静的光学仪器”（见 [演进路线图](roadmap.md)）。插件体系必须满足以下 5 项硬边界：

1. **宿主零膨胀**：保持 `CGO_ENABLED=0`，`Koma.exe` 本体不引入重型第三方运行时或 WebView；0 插件用户的包体积、启动速度和托盘静置内存基本零增量。
2. **真正热插拔（Windows 友好）**：不重启 Koma 即可发现、启用、停用、热重载、升级与卸载插件，彻底规避 Windows DLL `FreeLibrary` 陷阱与文件锁残留。
3. **宿主独占 UI 渲染（Host-Owned UI）**：插件严禁直接访问 MyGo UI 或 D3D11 着色器。配置表单、工具栏槽位与结果反馈全部通过声明式契约由 Koma 原生 Liquid Glass 控件统一渲染，确保视觉一致与 [arch_invariants_test.go](../arch_invariants_test.go) 不变量不被破坏。
4. **隐私与故障隔离**：截屏内容常含代码密钥、聊天记录或财务信息。插件默认零权限，必须在清单中显式声明网络域名/剪贴板/密钥权限；崩溃、死循环或 OOM 绝不拖垮 Koma 主进程；脱敏类插件严格遵守 **Fail-Closed**。
5. **覆盖完整长尾需求**：
   - **A 类（~60%）后处理与连接器**：S3/R2/PicGo/兰空图床（含 SigV4 等复杂鉴权）、原位划词 AI 翻译与视觉问答、Webhook / Notion / Obsidian / 飞书联动。
   - **B 类（~25%）本地图像与语义算子**：美化套壳（Beautify 背景/投影）、水印、自定义企业脱敏规则、特殊格式导出。
   - **C 类（~15%）系统级与重型能力**：GIF/MP4 录屏、本地重型模型（LaTeX 公式识别 / VLM）、调用外部 CLI 工具。

---

## 2. 帕累托前沿分析与 Step 0 实测决策

### 2.1 候选运行时对比

| 方案 | 帕累托状态 | 结论与取舍依据 |
| :--- | :--- | :--- |
| Go stdlib `plugin` / `yaegi` / 通用 Native DLL / WebView | **被支配（淘汰）** | Windows 不支持或违反 `CGO_ENABLED=0`；DLL 崩溃连坐且 `FreeLibrary` 热卸载极易死锁；WebView 违背零浏览器底线。 |
| 纯声明式 JSON 模板 | 极轻但能力天花板低 | 无法处理 S3 签名、多步鉴权、复杂响应解析或图像编排。 |
| 外部 Bun 宿主（Magpie 路线） | 能力强但运行时偏重 | ~90 MB 外部运行时对仅 6.4 MB 安装包的 Koma 过重，且不适合本地 4K 像素/DXGI 负载。 |
| **`moejs` 纯 Go JS/TS 沙箱**（[MoeForge/moejs](https://github.com/MoeForge/moejs)） | **帕累托前沿核心点** | 纯 Go `CGO_ENABLED=0`、原生 `CompileTS`、硬 `MemoryLimit`、`RunContext` 超时中断、`webapi.AllowHosts` 域名白名单、`[]byte` 零拷贝、单沙箱 81 KiB / 微秒级创建、零 Windows Defender 误报。 |
| **进程外 Sidecar（JSON-RPC + 共享内存）** | **帕累托前沿核心点** | 宿主增量 < 150 KB，0 常驻内存，支持任意语言与重型能力（GIF 录屏、本地 AI、外部 CLI），Windows Job Object 彻底隔离崩溃与文件锁。 |

### 2.2 Step 0 实测数据（Go 1.27.4 `windows/amd64`，`CGO_ENABLED=0`，`-ldflags="-s -w"`）

在将 `moejs v0.1.1` 引入设计前，我们实测了基线与 `moejs + eventloop + webapi` 的构建体积与沙箱能力：

| 指标 | 实测结果 |
| :--- | :--- |
| 当前 Koma 基线 | `Koma.exe` 20.25 MB（`21,230,592 B`）；安装包 6.44 MB（`6,758,054 B`） |
| 空白 HTTP 程序基线 (`base.exe` / `.zip`) | `3.53 MB` / `1.57 MB` |
| 引入 `moejs v0.1.1`（`spike.exe` / `.zip`，`-tags purego`） | `14.18 MB` / `5.97 MB`（**增量：未压缩 +10.65 MB，压缩 +4.40 MB**） |
| `CompileTS` + `[]byte → ArrayBuffer` 零拷贝 | 通过（JS 修改 `Uint8Array` 直接回写 Go slice，无额外拷贝） |
| `Options.MemoryLimit` 不可捕获 OOM 拦截 | 通过（JS `try/catch` 无法拦截，返回 `moejs.ErrMemoryLimit`） |
| `RunContext` 死循环强中断 | 通过（`while(true){}` 在 50 ms 准时返回 `context deadline exceeded`） |
| `webapi.Install` + `webapi.AllowHosts` | 通过（白名单域名放行，未授权域名抛出拦截错误） |

### 2.3 实测驱动的架构拍板

`moejs` 沙箱质量极高，但由于内置了完整的 ES2023+/TS 编译器、Unicode 17 表与 11 语言 CLDR `Intl` 表，**直接内嵌进 `Koma.exe` 会让便携版膨胀 +53%（20 MB → 31 MB）、安装包膨胀 +63%（6.4 MB → 10.5 MB）**，违背 Koma 核心轻量化护栏。

因此采用**帕累托最优组合：核心零依赖调度层 + 独立微宿主 `koma-js-host.exe`（基于 `moejs`）+ 通用 Sidecar 协议**：

- **`Koma.exe` 核心（`internal/plugin`）**：100% 纯 Go 标准库 + 已有 `golang.org/x/sys/windows`，**零新第三方依赖，本体增重 < 150 KB**。
- **`cmd/koma-js-host`（独立 Go Module）**：编译为单个 `koma-js-host.exe`（压缩后仅 ~6 MB，比 Bun 小 15 倍），放在 `.\runtimes\` 或 `%APPDATA%\Koma\runtimes\`，支持按需下载与 SHA-256 校验（复用 [internal/ocr/manager.go](../internal/ocr/manager.go) 模式）。
- **双重防御纵深**：JS/TS 插件在 `koma-js-host.exe` 内既受 `moejs` 沙箱（`MemoryLimit` + 域名白名单 + 超时中断 + 禁 `eval`）约束，又受外层独立进程 + Windows Job Object + 60 秒闲置收割隔离。

---

## 3. 三层架构拓扑（融合 Magpie 双层思想）

借鉴 [yetone/magpie](https://github.com/yetone/magpie) 的工程实践，将 Koma 的模块化与扩展演进分为三层：

```text
┌──────────────────────────────────────────────────────────────────────┐
│                 Koma Core (MyGo D3D11 · Liquid Glass UI)             │
│  Overlay 工具栏胶囊 · Live Text 语义条 · 智能打码 · 设置 › 插件页       │
└───────────────────┬───────────────────────────────┬──────────────────┘
                    │                               │
     [L0 · 后续演进：internal/pluginrt]   [L1 + L2 · 首期落地：internal/plugin]
     内置非必需模块热开关核（学 Magpie）    外部热插拔扩展调度内核
     ───────────────────────────────      ───────────────────────────────
     · Reconcile / 逆序 OnDispose         · manifest.json + Note 索引缓存
     · InUse 防误关 + AST 导入护栏         · Windows DPAPI 加密密钥存储
     · 一键极简预设（Essentials）          · 权限首次授权 + Fail-Closed 策略
                                                    │
                         ┌──────────────────────────┴──────────────────────────┐
                         ▼                                                     ▼
         ┌──────────────────────────────────┐            ┌──────────────────────────────────┐
         │ L1: JS/TS 微宿主 (koma-js-host)   │            │ L2: 通用 Sidecar (runtime: exec) │
         │ · 基于 moejs v0.1.1 (独立 module) │            │ · 任意语言 (Go/Rust/Python/C++)  │
         │ · 单文件 .ts/.js 零编译、0 误报    │            │ · JSON-RPC 2.0 over stdio        │
         │ · Ephemeral 沙箱 + 域名白名单      │            │ · CreateFileMappingW 共享内存     │
         │ · 宿主提供 multipart/图像原语      │            │ · Win Job Object + EcoQoS + 60s  │
         └──────────────────────────────────┘            └──────────────────────────────────┘
```

---

## 4. 核心协议与运行时设计

### 4.1 目录约定与零启动发现（Note 缓存）

- **插件扫描目录**（便携版优先，同名 ID 前者覆盖后者）：
  1. `<Koma.exe 同级目录>\plugins\<plugin-id>\`
  2. `%APPDATA%\Koma\plugins\<plugin-id>\`
- **运行时查找与版本化目录**（按操作系统与架构隔离，支持自动回滚）：
  1. 环境变量 `KOMA_JS_HOST`（开发调试覆盖）
  2. `<Koma.exe 同级目录 或 %APPDATA%\Koma>\runtimes\js-host\<goos>-<goarch>\<version>\koma-js-host.exe` + `state.json`（记录 `current` / `previous` / `bad[]`）
  3. 兼容开发期扁平路径 `<runtimes>\koma-js-host.exe`
- **双架构按需下载与安全升级**（借鉴 Magpie `bun.go` / `bunupdate.go`）：
  - Release 随每次发版自动交叉编译并上传 `koma-js-host-windows-amd64.zip`、`koma-js-host-windows-arm64.zip` 与官方校验清单 `koma-js-host-SHA256SUMS`；
  - 流式写入同目录临时 `.zip`（零内存峰值）+ 60 秒卡死超时 + HTTP/1.1 断流自动降级重试 + SHA-256 校验 + `.part` 原子重命名；
  - 启用前强制执行 `koma-js-host.exe --self-test` 冒烟验活；升级保留 `previous` 旧版并清理更早版本，若新版自检或启动失败则写入 `bad[]` 永久隔离并自动回退到旧版。
- **零启动自省**：Koma 仅解析各插件目录下的 `manifest.json` 并落盘轻量索引缓存 `plugins-index.json`（借鉴 Magpie Note 文件）。**唤醒截屏遮罩时 0 进程启动、0 脚本执行**，直接从内存注册表渲染原生玻璃按钮。

### 4.2 统一清单契约（`manifest.json`）

```json
{
  "id": "koma-ai-translate",
  "api": "^1.0",
  "name": "AI 划词翻译",
  "version": "1.0.0",
  "description": "将选中的实况文字调用 OpenAI 兼容接口翻译为中文或英文",
  "runtime": "js",
  "entry": "main.ts",
  "slots": ["live_ocr.action", "overlay.action"],
  "timeout_ms": 20000,
  "memory_limit_mb": 32,
  "permissions": {
    "network": ["api.openai.com", "api.deepseek.com"],
    "clipboard": ["write"],
    "secrets": ["apiKey"]
  },
  "settings": [
    { "key": "endpoint", "type": "string", "title": "API 地址", "default": "https://api.openai.com/v1/chat/completions", "grants_network_host": true, "required": true },
    { "key": "model", "type": "string", "title": "模型", "default": "gpt-4o-mini" },
    { "key": "apiKey", "type": "secret", "title": "API Key", "required": true },
    { "key": "targetLang", "type": "select", "title": "目标语言", "default": "中文", "options": ["中文", "English", "日本語"] }
  ]
}
```

### 4.2.1 两层精细网络权限（解决用户自建/中转 API 域名未知问题）

静态 `permissions.network` 无法预知用户自建的 OpenAI 中转、Ollama 或私有图床域名，但放开全局 `*` 通配又会破坏安全边界。Koma 采用**两层合并白名单**，全程拒绝 `*` 全局通配：

1. **清单静态声明（`manifest.permissions.network`）**：插件作者声明的默认官方域名；
2. **配置字段自动派生（`grants_network_host: true`）**：当配置项标记该属性时，宿主在执行前解析用户亲手填写的 `http(s)` URL，自动提取精确 Hostname 放行——用户改填任意私有 API / 本地 Ollama 地址即可开箱即用，而插件仍无法向未授权域名外传数据。

### 4.3 开放的 6 个克制扩展槽位（`slots`）

| 槽位 ID | 挂载位置 | 典型用途 | 故障策略 |
| :--- | :--- | :--- | :--- |
| `overlay.action` | 选区主工具栏「插件」折叠胶囊（0 插件时不显示） | AI 识图问答、一键上传、自定义处理 | Fail-Open（Toast 提示） |
| `live_ocr.action` | 实况文字二级条与划词浮层 | AI 翻译、解释代码、术语检索 | Fail-Open（Toast 提示） |
| `export.target` | 选区工具栏「插件」/ 导出动作 | S3/R2/PicGo/兰空图床、Webhook | Fail-Open（Toast 提示） |
| `image.processor` | 选区/工作台图像后处理 | Beautify 背景套壳、水印、去背景 | Fail-Open（保持原图） |
| `redact.detector` | 智能打码联动 `redactPixelRects` | 企业自定义敏感号段/正则/NER | **Fail-Closed（阻断并报错）** |
| `capture.mode` | 托盘菜单与全局快捷动作（L2） | GIF/MP4 录屏、独立工具 | Fail-Open |

### 4.4 跨进程通信与 4K 图像零拷贝（JSON-RPC 2.0 + SHM）

Koma 与 `koma-js-host.exe` 及 L2 `exec` 插件均使用 **NDJSON 行分隔 JSON-RPC 2.0 over stdio**（单行上限 32 MiB，防异常进程撑爆宿主）：

- **方法 `plugin.invoke`**：
  - `plugin_dir`、`entry`、`slot`、`text`（选中或全部 OCR 文本）、`settings`（含已解密的本插件声明 `secrets`）、`permissions`（供微宿主强制执行域名白名单）、`timeout_ms`、`memory_limit_mb`；
  - `image` 描述载荷：支持 `png_path`（零门槛临时 PNG 文件路径）与 `shm`（Windows `CreateFileMappingW` 命名共享内存，传 Raw RGBA 像素头与缓冲，4K 画面 `< 2 ms`）。
- **标准化返回值 `InvokeResponse`**（Host-Owned UI）：
  - `toast`：全局液态玻璃轻提示；
  - `copy_text` / `copy_image_path`：写入系统剪贴板；
  - `replace_image_path`：替换当前选区/工作台图像；
  - `open_url`：仅允许 `http://` / `https://` 安全协议打开浏览器；
  - `card_title` + `card_text`：复用 Koma 原生结果窗口展示长文本（如 AI 翻译与解释）；
  - `redactions`：像素矩形数组 `[{x, y, w, h}]`，直接转为 Koma 单步可撤销马赛克标注。

### 4.5 Windows 进程治理与密钥安全

1. **进程树绑定（Windows Job Object）**：所有子进程加入 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 作业对象，Koma 退出、崩溃或卸载插件时，Windows 内核自动清理整棵进程树，彻底消除僵尸进程与 `.exe` 文件锁。
2. **效能模式与 60 秒自动收割**：常驻型微宿主（`koma-js-host` 或 `daemon` 模式 Sidecar）启用 Windows EcoQoS 效能模式（`SetProcessInformation` / `ProcessPowerThrottling`），闲置 60 秒自动发送 `shutdown` 并退出，归还 100% 内存。
3. **平滑热重载与换代**：修改 `.ts` 脚本时无需重启宿主（`koma-js-host` 按文件 `mtime + sha256` 自动重编）；停用/卸载插件时优雅关闭进程并立即释放文件锁。
4. **DPAPI 加密密钥存储**：插件配置中 `type: "secret"` 的字段（如 API Key、S3 Secret）绝不明文存入 `plugins.json`，而是通过 `crypt32.dll` 的 `CryptProtectData` / `CryptUnprotectData` 绑定当前 Windows 用户加密后单独存储。
5. **`koma-js-host` 内置宿主能力**：为 JS/TS 插件注入受控全局 `koma` 对象，补齐 `moejs` 当前缺失的 `multipart/form-data` 上传能力（`koma.http.multipart(url, opts)`，复用同一套 `AllowHosts` 白名单）以及基础图像读取/缩放辅助。

---

## 5. 插件编写与包规范（借鉴 Magpie）

参考 [yetone/magpie](https://github.com/yetone/magpie) 的 `internal/middleware`、`internal/jsmod` 与 `internal/pluginrt/schema.go` 规范，Koma 面向插件作者定义以下极简且严格的编写约定：

### 5.1 三种包发现形态（均保证零启动自省）

1. **标准目录包（推荐）**：`<plugins>/<id>/manifest.json` + 入口文件（如 `main.ts` 或可执行文件）。
2. **兼容 npm / Git 仓库结构**：`<plugins>/<dir>/package.json` 中携带 `"koma": { ... }` 声明字段（自动回退读取 `name` / `version` / `description` / `main`）。
3. **零样板单文件插件**：直接将 `<name>.koma.ts` / `<name>.koma.js` 放入 `plugins/` 根目录，顶部可选单行 JSON 头注释 `// @koma {"name":"...","slots":["live_ocr.action"]}`，无需创建目录与 `manifest.json`。

### 5.2 命名生命周期钩子与 `(input, ctx)` 双参签名

JS/TS 插件按槽位导出具名钩子函数（未命中时自动回退到 `run` 或 `default`），业务输入与宿主能力严格分离：

| 槽位（`slot`） | 优先导出的具名钩子 | 回退钩子 |
| :--- | :--- | :--- |
| `overlay.action` | `onOverlayAction(input, ctx)` | `run` / `default` |
| `live_ocr.action` | `onLiveOCR(input, ctx)` | `run` / `default` |
| `export.target` | `onExport(input, ctx)` | `run` / `default` |
| `image.processor` | `onProcessImage(input, ctx)` | `run` / `default` |
| `redact.detector` | `onRedact(input, ctx)` | `run` / `default` |
| `capture.mode` | `onCaptureMode(input, ctx)` | `run` / `default` |

- **`input`**：`{ plugin_id, slot, text, selectedText, image: { pngPath, width, height } }`。
- **`ctx`**：`{ pluginId, slot, locale, options, secrets, http.multipart, image.readBase64, reject(msg) }`。
- 返回 `undefined`/`null` 视为无操作；返回对象即触发宿主原生动作；调用 `ctx.reject("原因")` 可显式阻断流程（在 `onRedact` 中触发 Fail-Closed）。

### 5.3 多文件相对导入沙箱（对齐 Magpie `internal/jsmod`）

`koma-js-host` 通过 `moejs.Link` 支持插件内部拆分 `./helper.ts`、`../shared.js` 相对路径模块，但：
- **严禁越出插件根目录**（`..` 越界直接报错拦截）；
- **不支持裸 `node_modules` 导入**（第三方 JS 依赖需预先打包进插件文件，保持单目录零依赖分发）；
- 修改主入口或任意被导入的相对子模块，下次调用都会自动触发热重编，无需重启宿主。

### 5.4 配置 Schema 强校验、`.bak` 备份与调用观测

- 配置项支持 `string` / `secret` / `bool` / `select`（校验 `options` 枚举）/ `number`（校验 `minimum` / `maximum`），在落盘前统一强校验。
- `plugins.json` 与 `plugin-secrets.json` 原子写入并自动保留 `.bak` 上一版本备份。
- 宿主按插件记录运行统计（调用次数 `Calls`、失败次数 `Failures`、平均耗时 `AvgMS`、最近错误 `LastError`），在主窗口独立「扩展插件」页直观呈现运行健康度，并支持「测试」按钮一键实测运行。

### 5.5 外部生态分发、发现与更新（借鉴 Magpie `market.go` / `updates.go`）

- **主程序零硬编码插件源码**：`Koma.exe` 不内置任何示例插件代码；所有官方精选插件与 TypeScript SDK 维护在独立外部仓库 [Kutius/koma-plugins](https://github.com/Kutius/koma-plugins) 中，主程序仅内置极轻量的 `market_builtin.json` 离线索引兜底。
- **双通道发现**：
  1. **官方精选清单**：在线拉取 `registry.json`（支持一键开启「国内镜像」通过 jsDelivr 加速，并自动本地缓存与离线回退）；
  2. **GitHub 社区自动发现**：查询带 `koma-plugin` topic 的公开仓库，明确标注「第三方开源」，妥善处理 GitHub API 限流状态。
- **多源安全安装与原子更新**：
  - 统一 `Install(ctx, spec)` 支持官方插件名、`github:owner/repo[/subpath][@ref]`、直链 `.zip`/`.koma.ts`、以及系统原生对话框选取的本地目录/压缩包/单文件；
  - 严格执行 Zip Slip 路径越界拦截、文件数/大小硬上限、清单校验；
  - 升级采用原子目录替换并自动回滚，100% 保留用户配置与 DPAPI 加密密钥；若新版权限扩大则自动停用并要求行内重新确认。
  - 更新检查遵循诚实状态模型（`available` / `up_to_date` / `unknown`），拉取失败绝不谎称已是最新。

---

## 6. 演进路线

1. **已落地（Production-Ready 生态闭环）**：
   - 核心 `internal/plugin`（Manifest、两层精细网络权限、注册表、热加载、DPAPI 密钥库、Windows Job Object + EcoQoS + SHM、JSON-RPC Runner、双架构版本化 `koma-js-host` 按需下载与自动回滚、外部市场发现、多源安全安装器与诚实更新检查）；
   - 独立模块 `cmd/koma-js-host`（基于 `moejs v0.1.1`，完整实现 `CompileTS`、`moejs.Link` 相对导入、`MemoryLimit`、`RunContext` 超时、`AllowHosts`、`ctx.http.multipart`、`ctx.image.readBase64`）；
   - 外部官方插件仓库 [Kutius/koma-plugins](https://github.com/Kutius/koma-plugins)（`registry.json` + 4 款生产插件：`AI 划词翻译`、`AI 识图解读`、`图床上传 (Webhook)`、`OCR 排版整理` + `sdk/koma-plugin.d.ts`）；
   - 主窗口独立「扩展插件」页（`发现` | `已安装` 双 Tab、国内镜像切换、原生目录/文件选择器、行内权限同意、一键测试运行、两步安全删除），以及选区、工作台、实况文字、托盘 `capture.mode` 与 `redact.detector` Fail-Closed 全槽位打通。
2. **下一阶段（P0-3 宿主图像原语 + L0 内置模块解耦）**：
   - 在 `koma-js-host` 中补充纯 Go `ctx.image.compose` 图像合成原语（圆角、投影、渐变背景、水印、裁剪缩放），解锁 30 行 TS 的 Beautify / 水印插件；
   - 引入精简版 `internal/pluginrt` 与 AST 导入护栏，支持对滚动长截图、贴图、二维码、智能打码等内置可选模块做热开关与“极简模式”预设。
