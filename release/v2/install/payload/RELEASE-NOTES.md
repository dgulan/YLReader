# YLReader v2.0.9 · 阅读器交互打磨、可观测性与并发一致性加固版

**YLReader v2.0.9（Latest）** 基于 `v2.0.8` 完成全仓增量审计闭环（`NEW-24` ~ `NEW-30`），落地移动端 PWA 阅读器与书架微交互设计工程（两期，含设置抽屉 1:1 跟手下拉关闭），并进一步加固登录恢复可观测性、封面补全跨事务换源一致性与前后端 Unicode 归一化对齐，同时保持 PostgreSQL 16.16、Valkey 8.1.13、冻结数据库 Schema 与同代原地升级完全兼容。

## 本版核心更新（相对 `v2.0.8`）

- **移动端 PWA 阅读器与书架微交互体验升级（PR #129–#131、#133）**：
  - 统一全局 `ease-out` 动效令牌，阅读器章节进度条改为 GPU 合成 `transform: scaleX(...)`（`120ms` 响应），顶栏/底栏与 4 个原生 `<dialog>`（目录、换源、书签、单章覆盖）采用 `@starting-style` 渐进增强平滑显隐（统一 `16px` 圆角、禁用 `scale(0)` 并严格遵守 `prefers-reduced-motion`）。
  - 书架 Toast 改为可中断过渡、卡片菜单支持左右锚点 Origin-aware 展开、封面异步解码平滑淡入；移动端与横屏触控设备（`(pointer: coarse)`）统一补齐 `44px` 有效触控热区（含书架封面菜单 `44×44` 内扩命中区、`SourceSwitcher` 与阅读器工具栏按钮）。
  - 阅读器底部排版设置抽屉新增视觉手柄条与 1:1 跟手 Pointer 下拉关闭手势（支持距离/速度双阈值与停顿回弹，仅在 `scrollTop === 0` 或标题区接管，严格避让交互控件与横向翻页手势）。
- **书源恢复、加书回执核对与 Unicode 归一化闭环（PR #132–#133）**：
  - **NEW-24**：后端 `BookService.Create` 跨封面补全外部抓取与重试事务按 `book.ID` 保留 `needs_source` 观测状态，阻断封面抓取窗口期与并发换源交错产生同源双址。
  - **NEW-25 ~ NEW-27**：发现页加书未知回执核对改为按精确活动源址或权威映射列表确认（杜绝同名异源误判成功），支持有界多页核对（`q` 与无过滤各最多 5 页）、超时透传 `AbortSignal` 中止底层请求，并在核对未确认时为发现页与 `SourceSwitcher` 提供人工「解除锁定」出口（绝不自动盲重发）。
  - **NEW-28**：前端 `goNorm` 按原始码点顺序复现 `golang.org/x/text/unicode/norm` 流安全分段规则（覆盖混合组合类与 Hangul Jamo V/T 及 Unicode 17 向后组合字符），与后端 Go `textnorm` 零差异对齐。
- **可观测性与前台恢复体验加固（PR #128）**：
  - 独立跟踪会话恢复确认状态与脱敏失败原因，「重试确认」增加「确认中…」禁用态；前台唤醒首包遇瞬断自动执行一次受控重试；阅读器无离线缓存报错前置明确传输原因并保留结构化 `502`/`504` 上游书源错误透传。
  - 后端访问日志对客户端主动取消请求归类为 `request_canceled`，不改变既有 OpenAPI 错误响应契约。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:165c65e85add7df44427e89a32dcc80a3000caa393cd66382dcd75b4cb496f8a`（同时提供 `:v2.0.9` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:6261b7b39571357bfb5f494cdb5adba8efb49234786548d760e5650bd6014b93`（同时提供 `:v2.0.9` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `:v2.0.9` 镜像与双 Valkey 编排，全新建库自动启用改名权限）。
- **从 `v2.0.0`–`v2.0.8` 原地升级至 `v2.0.9`**：保持 PostgreSQL 16.16、Valkey 8.1.13 镜像与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（保留全部 6 个数据卷、账号与证书；双实例之间升级支持按提示执行 `upgrade.py --rollback` 受控回退）。
