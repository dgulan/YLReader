# AGENTS.md — YLReader v2 架构与工程开发规范

> 本文档面向协作开发与自动化审计工具，约定 YLReader v2（纯 V2 自托管阅读器，兼容 Legado 阅读 3.0 书源生态）的架构红线、目录边界、安全约束与验证基线。

---

## 1. 产品定位与核心原则

- **净室独立实现**：YLReader 从零设计并独立实现，兼容 Legado 书源规则生态，不复制外部项目源码。
- **契约与数据库单一权威**：
  - 数据库 Schema 权威定义：[backend/internal/migration/v2_001_initial.sql](backend/internal/migration/v2_001_initial.sql)（与 [docs/schema.sql](docs/schema.sql) 保持逐字节同步，由单元测试锁定）。
  - V2 API 权威契约：[docs/openapi-v2-candidate.yaml](docs/openapi-v2-candidate.yaml)（由 `scripts/release/ci-v2.sh api` 逐字节校验 Go `browsercontract` 与前端 `schemaV2.d.ts` 生成物）。
  - 系统架构与沙箱设计：[docs/architecture.md](docs/architecture.md)；V2 运维与需求说明见 [docs/v2/](docs/v2/)。
- **纯 V2 运行时（无 V1 回退）**：系统仅保留 V2 浏览器同源 HTTPS 会话认证、`schema-v2` 数据库迁移与 Format 2 加密备份恢复路径；不存在旧版 V1 JWT Bearer 认证、V1 迁移或 V1 备份路径。

---

## 2. 技术栈与架构红线

### 2.1 前端（`frontend/`）

- **核心框架**：Vue 3（`<script setup lang="ts">` Composition API）+ TypeScript（`strict: true`）+ Vite + Pinia。
- **双层 UI 策略（严禁混用）**：
  1. **管理与外围视图**（书架管理、书源列表与编辑器、账号/会话管理、系统设置）：使用 **Element Plus**，大列表按需虚拟化或分页。
  2. **核心阅读器视图**（[ReaderView.vue](frontend/src/views/reader/ReaderView.vue) 正文排版、翻页手势、移动端沉浸式交互抽屉与 5 套主题切换）：禁用重型 Element Plus 弹窗/布局，采用原生 CSS Grid/Flex + CSS Variables 自研，确保移动端 PWA 沉浸式体验与高帧率翻页。
- **本地离线缓存**：Pinia 仅管理运行时 UI 与会话状态；章节离线缓存与阅读偏好持久化结合 **IndexedDB（Dexie.js）** 实现。

### 2.2 后端（`backend/`）

- **开发语言与分层**：Go（纯静态编译，零 CGO），单向分层 `api -> service -> repository / engine`。
- **认证与安全边界**：
  - 仅允许同源 HTTPS 浏览器会话认证（`__Host-ylreader_sid` HttpOnly/Secure/SameSite=Lax Cookie）。`POST /api/v1/auth/login` 建立会话、`GET /api/v1/auth/me` 凭 Cookie 恢复会话，均无需账号头和设备会话头，成功时返回 `200` 和唯一的 `X-YLReader-Session` 设备会话 UUID。健康探针和独立运维端口不使用这两个请求头。
  - 其他受保护请求（含有效 Cookie 的 `POST /api/v1/auth/logout`）须各携带一次 `X-YLReader-Account` 和 `X-YLReader-Session`，分别精确匹配 Cookie 对应的用户 UUID 与设备会话 UUID。认证成功后任一头缺失、重复或不匹配均返回 `409 session_account_changed`。无有效 Cookie 的注销仍清除 Cookie 并返回 `204`。
  - 除 `GET/HEAD/OPTIONS` 外均须校验同源 `Origin`（仅缺失时回退至 `Referer`）及 `X-YLReader-CSRF: 1`，包括登录和注销。
  - 严禁接受 Bearer token 或 URL query 凭据；`/metrics` 与 `/debug/pprof/*` 仅暴露于回环运维端口（`OPS_ADDR`，默认 `127.0.0.1:9090`），公开 HTTPS 入口恒返回 `404`。
  - 书源 `header` 凭据由应用层 AES-256-GCM 信封加密（`YREADER_HEADER_KEY_<KID>`），日志/错误体严格脱敏。
- **书源解析与沙箱隔离**：
  - HTML/CSS：`PuerkitoBio/goquery`；XPath：`antchfx/htmlquery`；JSONPath：`tidwall/gjson`；JS 沙箱：纯 Go `dop251/goja`。
  - 生产环境通过独立无网络沙箱 worker 容器（`cmd/sandboxworker`，`network_mode: none`，`read_only: true`，UID `10001:10001`）经私有 Unix socket 隔离执行 JS 规则。
  - 出网抓取强制经过 `DialContext` DNS 解析后全量私有/保留 IP 过滤（防 SSRF / DNS rebinding）与重定向逐跳校验。

### 2.3 数据、缓存与存储

- **PostgreSQL 16.16**：最低权限双角色隔离——`ylreader_migrator`（库属主，仅迁移时运行 `cmd/migrator schema-v2 up`）与 `ylreader_app`（运行期无建表权限）。书源检索列提升为关系列，规则存 `JSONB` 并建 GIN 索引；阅读进度精确到 `(chapter_index, char_offset, version)` 乐观锁。
- **Valkey 8.1.13（双实例物理隔离）**：`valkey`（`16mb / noeviction / AOF`）专职域名/书源出网限流及 V2 实例准入连续性绑定；`valkey-cache`（`64mb / allkeys-lru / 无持久化`）专职正文缓存（TTL 7 天），二者互不抢占内存；均不作为业务权威存储。
- **文件存储（`StorageProvider`）**：统一接口抽象，当前生产部署基于 LocalFS 卷并持有维护租约锁，禁止硬编码裸路径绕过抽象层。

---

## 3. 仓库目录结构

```text
.
├── AGENTS.md                 # 本工程规范
├── README.md                 # 产品说明与多平台安装入口
├── SECURITY.md               # 安全策略与漏洞上报流程
├── Makefile                  # 统一构建、测试、Lint 与迁移快捷命令
├── compose.v2.yaml           # V2 权威 Compose 编排模型
├── backend/                  # Go 后端主工程
│   ├── cmd/
│   │   ├── server/           # V2 HTTPS Web API + 后台任务主入口
│   │   ├── migrator/         # V2 schema-v2 迁移与 Legado 书源导入 CLI
│   │   ├── backup/           # V2 Format 2 加密备份/恢复/巡检 CLI
│   │   └── sandboxworker/    # 无网络隔离 JS 沙箱 Worker
│   ├── internal/
│   │   ├── api/              # HTTP Handlers、BrowserAuth、中间件、路由
│   │   ├── backup/           # Format 2 归档封装与恢复验证
│   │   ├── engine/           # Legado 书源解析器、goja 沙箱、SSRF 防护抓取器
│   │   ├── migration/        # v2_001_initial.sql 与 V2 迁移账本校验
│   │   ├── pkg/              # cache(Valkey/Memory)、crypto(信封加密)、storage、textnorm
│   │   ├── repository/       # PostgreSQL 数据访问层
│   │   └── service/          # 业务逻辑（书架、书源、搜索、正文、进度、任务、会话）
│   └── go.mod
├── frontend/                 # Vue 3 + TypeScript + Vite 前端工程
│   └── src/
│       ├── api/              # V2 浏览器会话客户端与 schemaV2.d.ts
│       ├── db/               # IndexedDB 本地章节离线缓存
│       ├── stores/           # Pinia 状态管理
│       └── views/            # admin / bookshelf / reader 视图
├── deploy/synology/          # 群晖 Container Manager GUI 独立部署套件
├── release/v2/install/       # Linux / LXC / 群晖 SSH 一键安装与升级载荷
├── scripts/                  # 数据库目标门禁与 release/CI 验证脚本
└── docs/                     # 架构设计、Schema、OpenAPI 契约与 V2 运维文档
```

---

## 4. 变更与验证基线

所有代码或配置修改在合并入 `main` 前，均须满足以下验证门禁（见 [scripts/release/ci-v2.sh](scripts/release/ci-v2.sh)）：

- **后端**：`bash scripts/release/ci-v2.sh go`（含 V2 backup 核心门禁、全量单测、`-tags integration` 编译校验）与 `go vet ./...`。
- **前端**：`bash scripts/release/ci-v2.sh frontend`（`vue-tsc --noEmit`、`vitest run`、`vite build`）。
- **契约与编排**：`bash scripts/release/ci-v2.sh api`、`compose`、`layout` 及 `python3 -B scripts/test-db-guard.py`。
- **安装/升级脚本变更**：`TMPDIR=/var/tmp python3 -B scripts/release/test-setup.py`、`test-upgrade.py`、`test-install.py`。
- **提交与安全纪律**：严禁提交任何密钥、证书私钥或真实凭据；生产镜像仅以非特权用户（`10001:10001`）在 `FROM scratch` 上运行。
