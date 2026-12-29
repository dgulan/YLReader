# YLReader v2.0.0 · 正式版发布说明

**YLReader V2.0.0 GA（Latest）** 正式发布。基于独立净室重构的 **Go + Vue 3 / TypeScript / PWA + PostgreSQL 16.16 + Valkey 8.1.13 + 双无网络沙箱 Worker** 架构，兼容阅读 3.0（Legado）书源生态，支持 **Debian**、**PVE LXC Debian** 与 **群晖 Synology DSM 7.2 / 7.4+（Docker 24.0.2 / Compose v2.20.1+）** 三平台部署。

## 核心亮点

- **安全隔离与书源沙箱**：所有书源脚本在无网络（`network_mode: none`）、只读、非 root 的双 Worker 容器中运行，内建 SSRF 内网防护、执行超时与正则/DOM/RESP 内存预算；PG 与 Valkey 仅在容器内部私网通信，不暴露宿主机端口。
- **全面阅读与书架体验**：支持本地 EPUB/TXT 导入、多源并发搜索与受控封面预览代理（3–5× 提速、缓存去抖零闪屏）、整本换源与单章覆盖、正文净化替换规则、书签重定位保护、IndexedDB 离线章节缓存与跨设备进度冲突协调。
- **移动端与 iOS / Android PWA 精修**：手机端 4 列紧凑书架、深绿激活态导航、紧凑按钮与阅读设置抽屉、沉浸阅读顶部半透明悬浮章名；修复 iOS 26/27 主屏幕 PWA 全部 5 套阅读主题（日间 / 书卷 / 羊皮纸 / 护眼 / 夜间）顶部状态栏同步着色。
- **多平台兼容部署**：
  - **SSH 一键安装向导（`ylreader-install.py`）**：自动识别 Debian / PVE LXC Debian 现代环境（Docker Engine ≥ 28.0 / Compose ≥ 2.33.1）与群晖 DSM 7.x 兼容环境（Docker 24.0.2 API 1.43 / Compose v2.20.1+），自动探测 Docker/`ip`/`openssl` 路径与无冲突网段，自动签发局域网/公网私有 CA。
  - **群晖 Container Manager GUI 项目导入**：仓库内置 `deploy/synology/` 完整模板（`docker-compose.yml` + `init-synology.sh` + 中文图文指南），支持在 DSM Container Manager 图形界面直接导入构建。
- **全仓深度审计清零与灾备演练验证**：完成两轮外部独立只读审计（覆盖全仓 242/242 生产源码文件，全部 P1/P2 缺陷 100% 清零）及真实 PVE Debian LXC 原地升级、幂等重跑、受控回退与 Format 2 加密备份空目标灾备恢复实测。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:98340b0358530032c1c7875d4a6669a37717913221da2533ae27009ae7f764bf`（同时提供 `:v2.0.0` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:bf62c2080af3e269bdd96cd1e5f0a391b92c9bf2c4bb992078d7f47fc53ded16`（同时提供 `:v2.0.0` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入。
- **从 `v2.0.0-rc.8–rc.15` 原地升级**：保持 PostgreSQL 16.16、Valkey 8.1.13、现代 Compose 链与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（支持按提示执行 `upgrade.py --rollback` 受控回退）。
