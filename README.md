<p align="center">
  <img src="resources/icon.png" width="88" height="88" alt="Koma icon" />
</p>

<h1 align="center">Koma</h1>

<p align="center">
  <strong>一帧清光，恰如其分。</strong><br/>
  <em>Frame the moment, effortlessly.</em>
</p>

<p align="center">
  <a href="https://github.com/Kutius/koma/releases"><img src="https://img.shields.io/github/v/release/Kutius/koma?style=flat-square&color=1E62F0" alt="Release" /></a>
  <img src="https://img.shields.io/badge/Platform-Windows%2010%2F11%20%7C%20macOS%2012%2B-18181B?style=flat-square" alt="Platform" />
  <img src="https://img.shields.io/badge/Go-1.27%2B%20%7C%20D3D11%20%2F%20Metal-2667F5?style=flat-square" alt="Go" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-3F3F46?style=flat-square" alt="License" /></a>
</p>

---

市面上优秀的截图工具已经很多了。做 **Koma**（源自影像中的「コマ」，意为一帧、一格）的初衷其实很简单：想在 Windows 与 macOS 上做一个像 **QQ 截图** 那样顺手、不用切来切去的原位截图工具，同时尽量把它做得**轻量、好看**。

基于纯 Go 与 **MyGo**（Windows Direct3D 11 / macOS Metal 原生渲染，零 CGO、零 WebView/Electron），体积小巧，常驻托盘或菜单栏低内存占用。

<p align="center">
  <img src="docs/images/cover.png" alt="Koma Cover" width="100%" />
</p>

## 预览

| 原位截图与标注 | 原位实况文字（Live Text OCR） |
| :---: | :---: |
| ![原位截图与标注](docs/images/overlay-light.png) | ![原位实况文字](docs/images/overlay-ocr.png) |
| **极简主界面（浅色）** | **极简主界面（深色）** |
| ![极简主界面浅色](docs/images/home.png) | ![极简主界面深色](docs/images/home-dark.png) |
| **设置面板（浅色）** | **设置面板（深色）** |
| ![设置面板浅色](docs/images/settings-light.png) | ![设置面板深色](docs/images/settings-dark.png) |

## 特性

### 核心功能

- **原位截图与磁吸标注**：冻结多屏画面并自动吸附窗口与内部控件，支持纯净圆角窗口截图与自动离线识别二维码。矩形、聚光灯、荧光笔与马赛克悬停按钮、卡片或文字时可单击智能贴合成框，箭头自动停在目标外缘，双击选区即复制退出。
- **折叠抽帧（Koma Cut）**：按 `K` 划过画面中间冗余的日志、空列或表格行，即可将头尾两段直接折叠拼合，支持折痕、撕线与无痕三种接缝样式。
- **多图拼接**：选区后按 `F` 可连续截取最多 6 处画面，自动排版为横排对照、竖排步骤图或宫格拼图，支持序号角标、来源说明与工作台无损重排。
- **历史截图归类与搜字找图**：自动记录截图来源应用并离线归类（游戏、代码、网页、聊天、设计、二维码），支持按 `Ctrl+F` 搜索图内文字与窗口标题、星标收藏、一键定位原文件与勾选多图拼接。
- **无打断游戏与全屏快门**：全屏截图支持设为 `F12` 等单键，默认静默自动保存至图片目录并复制到剪贴板，游戏与全屏应用内连拍不抢焦点、不切屏。
- **滚动长截图**：支持手动滚轮或自动滚动拼接，剔除固定顶栏、底栏与滚动条，右侧实时预览长图。
- **桌面悬浮贴图**：提供圆角卡片、直角投影与无框原图三种样式（贴图上按 `B` 实时切换），无框原图可在原位 1:1 严丝合缝融入背景且透明贴纸无黑底，支持锁定纵横比缩放、调透明度、旋转翻转与鼠标穿透。
- **原位实况文字与双引擎 OCR**：按 `Ctrl+Shift+O` 框选后即可在原图直接划词复制，默认调用增强后的系统原生 OCR，也可按需下载本地 PP-OCRv6 模型，高精度识别中英混排与代码。
- **本地智能打码**：提供晶格、模糊、像素、遮盖 4 种样式，可离线识别并一键遮挡密钥、手机号、邮箱等敏感信息，也支持点词打码。

### 原生体验

- **HDR 屏幕保真**：自动适配 HDR 显示器色调映射，开启 HDR 截图不再泛白过曝，支持直接导出无损 16-bit HDR PNG。
- **Liquid Glass 光学界面**：GPU 着色器实时呈现液态玻璃边缘折射、通透层次、背景自适应可读性与弹簧微动效，支持浅色、深色与跟随系统主题，统一高对比度钴蓝强调色。
- **低内存常驻**：历史截图采用压缩存储，关闭截图遮罩或贴图后立即释放内存与显存，闲置 OCR 模型 60 秒自动卸载。

## 下载与安装

前往 [Releases](https://github.com/Kutius/koma/releases) 点击页面顶部「快速下载」表格或下载对应包：

- **Windows 安装程序（推荐）**：`Koma-<version>-Windows-x64-Setup.exe`（绝大多数 Windows 电脑）或 `Koma-<version>-Windows-ARM64-Setup.exe`（ARM64），支持应用内差分自动更新
- **Windows 便携版**：`Koma-<version>-Windows-x64-Portable.exe`（x64 单文件，双击即用）
- **macOS 一键安装（Apple Silicon / M 系列，推荐）**：
  ```sh
  curl -fsSL https://github.com/Kutius/koma/releases/latest/download/install.sh | sh
  ```
- **macOS 手动安装（Apple Silicon / M 系列）**：下载 `Koma-<version>-macOS-AppleSilicon.zip` 解压后拖入「应用程序」（未公证构建，若首次打开提示无法验证，可在终端执行 `xattr -cr /Applications/Koma.app`）

## 快捷键

全局快捷键、默认保存目录、导出格式（PNG / JPEG）与快速保存均可在设置中自定义。下表以 Windows 默认键位为例；macOS 全局默认使用 `⌃⌘` 组合（如 `⌃⌘A` / `⌃⌘L` / `⌃⌘O` / `⌃⌘S` / `⌃⌘D` / `⌃⌘P`），贴图与编辑分别使用 `⌘T` 与 `⌘`。

| 快捷键 | 功能 |
| :--- | :--- |
| `Ctrl+Shift+A` | 区域截图（原位标注） |
| `Ctrl+Shift+L` | 滚动长截图 |
| `Ctrl+Shift+O` | 文字识别（框选直达） |
| `Ctrl+Shift+S`（可设为 `F12`） | 全屏截图（默认静默自动保存并复制，游戏内不抢焦点） |
| `Ctrl+Shift+D` | 3 秒延时截图 |
| `Ctrl+Shift+P` | 从剪贴板贴图 |
| `双击选区` / `Enter` / `Ctrl+T` | 完成并复制到剪贴板 / 贴图到桌面 |
| `E` / `F` / `L` / `Shift+C`（选区后） | 在工作台编辑 / 加入多图拼接 / 转为长截图 / 提取文字（快捷键可在设置中修改） |
| `Ctrl+F`（工作台 / 首页） | 打开历史截图并按图内文字、来源应用或标题搜索 |
| `B` / `H` / `0`（贴图窗口） | 切换贴图样式（圆角卡片、直角投影、无框原图）/ 收起为标题条 / 重置缩放与透明度 |
| `↑ ↓ ← →` / `Shift+方向键` | 选区或标注 1px 微调 / 调边 |
| `右键单击` | 重新框选 / 退出截图 |
| `Tab` / `滚轮`（窗口吸附时） | 深入选取窗口内部控件 / 返回上层窗口 |
| `W`（窗口吸附时） | 切换圆角 / 圆角投影 / 直角窗口样式 |
| `Space` / `Shift` / `C` / `M` | 切换窗口吸附 / 切换取色格式（HEX、RGB、HSL）/ 复制色值 / 像素测距 |
| `R` `O` `A` `P` `H` | 矩形 / 椭圆 / 箭头 / 画笔 / 荧光笔 |
| `X` `B` `S` `Z` `K` | 马赛克 / 高斯模糊 / 聚光灯 / 局部放大镜 / 折叠抽帧 |
| `T` `N` `Shift+X` / `[` `]` | 原地文字 / 序号 / 智能打码 / 调节字号、线宽与打码粒度 |

## 开发与构建

环境要求：Go 1.27+（Windows x64/ARM64 或 macOS Apple Silicon）。

```powershell
# 运行单元测试与界面回归测试
$env:CGO_ENABLED="0"; go test -count=1 ./...

# Windows：停止托盘常驻进程并构建 Koma.exe 与安装包
Get-Process -Name Koma -ErrorAction SilentlyContinue | Stop-Process -Force
go tool mygo build
```

构建产物位于 `build/windows-amd64/`（`Koma.exe` 与 `koma-setup-<version>-amd64.exe`）或 `build/darwin-arm64/`（`Koma.app`）。

## 致谢

- 原生 UI 框架：[MyGo](https://github.com/egoist/mygo)
- 界面图标：[Solar Icons](https://icon-sets.iconify.design/solar/)（CC BY 4.0）
- 光学玻璃着色器与动效灵感：[glisse](https://github.com/0kzh/glisse)、[liquid-glass](https://github.com/bilalgursen/liquid-glass)、[glasswork](https://github.com/kubai087/glasswork)
- 本地高精度 OCR 模型与推理引擎：[RapidOCR](https://github.com/RapidAI/RapidOCR)（PP-OCRv6）、[ONNX Runtime](https://github.com/microsoft/onnxruntime)

## License

[MIT](LICENSE)

## Star History

[![Star History Chart](https://api.star-history.com/chart?repos=kutius/koma&type=date&legend=bottom-right)](https://www.star-history.com/?repos=kutius%2Fkoma&type=date&legend=bottom-right)
