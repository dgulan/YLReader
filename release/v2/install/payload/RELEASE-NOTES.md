# YLReader v2.0.10 · 全仓多轮深度审计收口与部署安全加固版

**YLReader v2.0.10（Latest）** 基于 `v2.0.9` 完成连续多轮独立全仓审计（`NEW-31` ~ `NEW-45`）全部闭环，覆盖并发一致性、OpenAPI 双向契约、启动与会话弱网健壮性、阅读器触摸交互及群晖/Linux 原子安装与证书预检加固，同时保持 PostgreSQL 16.16、Valkey 8.1.13、冻结数据库 Schema 与同代原地升级完全兼容。

## 本版核心更新（相对 `v2.0.9`）

- **后端安全、并发一致性与 OpenAPI 双向契约闭环（PR #138、#140）**：
  - **NEW-36 / NEW-37**：新书创建分支在事务内按 `source -> book` 锁序加共享锁复核书源启用与归属状态，阻断封面抓取期间并发禁用书源产生失效映射；`fillDeferredOffset` 持锁复核章节 URL 与活动单章覆盖，防止迟到旧正文污染阅读进度锚点。
  - **NEW-38 / NEW-39**：将 `GET /books/{bookId}/cover` 与 `GET /search/cover` 纳入权威 OpenAPI 契约并新增双向路由覆盖门禁；出网 SSRF 拦截器补齐 RFC 5737 IPv4 文档保留网段（`192.0.2.0/24`、`198.51.100.0/24`、`203.0.113.0/24`）。
  - **NEW-40**：拆分服务端启动 PostgreSQL `parse / connect / ping` 三阶段，仅记录固定安全原因及标准库上下文哨兵错误，杜绝手工 query-form / userinfo / KV DSN 解析失败时密码回显日志。
- **前端阅读器交互、弱网超时与会话锁加固（PR #135、#137、#140、#141）**：
  - **NEW-32 ~ NEW-34 / NEW-36 / NEW-39**：完善设置抽屉指针释放、失捕、失焦与触摸捕获交接清理，下拉关闭严格限定于手柄/标题区并保留滚动区原生滚动；粗指针触控目标补齐 `44×44px`；单章覆盖弹窗标题元数据支持 `overflow-wrap: anywhere` 消除窄屏长章名横向溢出。
  - **NEW-42 / NEW-44**：浏览器认证 Cookie 的跨标签 Web Locks 等锁阶段增加原生 `{ signal }` 有界超时（默认 10s，超时原生取消排队请求并阻断迟到回调）；登录设备列表 `devices()` 统一纳入 `withDeadline` 有界等待与代际守卫；修复 `SourceEditorView` 卸载时同步 watcher 误发 `/api/v1/sources/undefined` 的边界问题。
  - **NEW-45**：全面清理 Playwright E2E 遗留 V1 凭据夹具，统一至纯 V2 Cookie + 双身份头契约。
- **部署、安装原子性与群晖套件加固（PR #136、#139、#140、#141）**：
  - **NEW-31 / NEW-35 / NEW-37**：群晖模板与初始化脚本统一锚定冻结 `@sha256` 镜像摘要并纳入一致性门禁；`setup.py` 与 `init-synology.sh` 采用同目录私有临时文件 + 禁止覆盖硬链接原子发布 `.env`，未发布 `.env` 前异常自动回滚新建配置目录以支持同参重试。
  - **NEW-38 / NEW-41 / NEW-43**：群晖已有证书复用前强制执行非交互 `openssl verify -purpose sslserver`（同时核验 `$LAN_IP` 与 `127.0.0.1` SAN 及 CA 链）并显式拒绝加密 PEM 私钥，且绝不覆盖或删除既有私有 CA。

## 固定运行镜像摘要（linux/amd64）

- **App**：`ghcr.io/dgulan/ylreader@sha256:9cdf4aaad9c1a3f24803958d4388bd55b1f908f55a4ee70d96f312a0aec21cfd`（同时提供 `:v2.0.10` / `:latest` 标签）
- **Worker**：`ghcr.io/dgulan/ylreader-worker@sha256:963a7d2c9bb0a4f10a93088af4040a19b201a9e12fd744ffd4cae24aa95ad58f`（同时提供 `:v2.0.10` / `:latest` 标签）
- **PostgreSQL 16.16**：`docker.io/library/postgres@sha256:e8a7960781a4aeb21928aa4565124f0e469bd27e0bcc4321d8b9102145312f84`
- **Valkey 8.1.13**：`docker.io/valkey/valkey@sha256:714a930c76d0122f7233ef9a8a86341156e08db5cbeecb3ba8ca745d4e41d7cf`

## 安装与原地升级

- **全新安装（Debian / PVE LXC Debian / 群晖 SSH）**：下载本页五件资产，核对 `sha256sum -c SHA256SUMS` 后运行 `python3 -B ylreader-install.py`。
- **群晖 Container Manager GUI 安装**：按仓库 `deploy/synology/README.md` 准备项目目录并在 Container Manager「项目 → 新增」导入（内置 `v2.0.10` 固定摘要镜像与双 Valkey 编排，全新建库自动启用改名权限）。
- **从 `v2.0.0`–`v2.0.9` 原地升级至 `v2.0.10`**：保持 PostgreSQL 16.16、Valkey 8.1.13 镜像与数据库 Schema 完全不变，核验五件资产后直接运行 `python3 -B ylreader-install.py --upgrade`（保留全部 6 个数据卷、账号与证书；双实例之间升级支持按提示执行 `upgrade.py --rollback` 受控回退）。
