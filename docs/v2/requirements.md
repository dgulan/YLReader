# YLReader V2 · 产品需求与技术契约（`v2.0.0`）

## 1. 定位与基线

- **产品定位**：自托管私人书房，净室独立实现，兼容合法阅读 3.0（Legado）书源生态，严禁复制外部参考仓库代码或捆绑第三方书源与盗版内容。
- **正式基线**：**`v2.0.0` GA（Latest）**，Linux/amd64。不再以历史 V1 架构、旧 JWT 或散落 JSON 存储作为 V2 契约。
- **核心文档入口**：
  - 系统架构：[docs/architecture.md](../architecture.md)
  - V2 OpenAPI 契约：[docs/openapi-v2-candidate.yaml](../openapi-v2-candidate.yaml)
  - 数据库 Schema：[docs/schema.sql](../schema.sql)
  - 运维与已知边界：[maintenance.md](maintenance.md) · [known-issues.md](known-issues.md)

---

## 2. 产品功能与验收标准

| 编号 | 模块 | 契约要求 |
|---|---|---|
| `V2-P01` | 账号与多用户隔离 | PostgreSQL 为权威用户/会话存储；支持登录、退出、改名、改密、会话撤销、账号切换及 `last-admin` 角色门禁；严禁跨账号读写；改名改密后容器重启/升级保持用户 ID 与业务数据不变。 |
| `V2-P02` | 会话与安全边界 | PG-backed opaque session；生产环境强制 `Secure`、`HttpOnly`、`SameSite=Lax`、`__Host-` Cookie、严格 CSRF 校验与可信 HTTPS Origin；支持临时会话（24h）与记住登录（默认 30 天，1–90 天可配）。 |
| `V2-P03` | 书源搜索与管理 | 支持合法 Legado 规则（CSS / XPath / JSONPath / 正则 / Goja JS 沙箱）与编码自动识别；显式选源去重后上限 200 个；实时流式回报探测进度、区分无匹配/失败/停止/断流；支持书源健康检查与受控禁用。 |
| `V2-P04` | 书架与阅读器 | 支持本地 EPUB/TXT 导入与在线书源阅读；保留书架分组/置顶/排序/批量检查更新、跨设备进度同步与乐观并发冲突解决、书签管理（含换源冲突保护）、整本换源、单章换源覆盖及正文净化替换规则。 |
| `V2-P05` | 封面缓存与代理 | 按账号隔离的独立派生封面缓存卷（64 MiB 单账号配额与淘汰），在线封面缓存键去抖避免刷新/换源闪屏；搜索结果提供受鉴权、SSRF 防护与独立并发/控频池保护的封面预览代理（`GET /api/v1/search/cover`）。 |
| `V2-P06` | 移动端与 PWA | 响应式移动端界面（4 列紧凑手机书架、紧凑工具栏、44dvh 阅读设置抽屉、沉浸阅读顶部半透明悬浮章名）；支持日间 / 书卷（`#EAE4DA` / `#313131`）/ 羊皮纸 / 护眼 / 夜间 5 套主题及 iOS/Android PWA 状态栏同步；支持单设备按账号导入自定义字体（上限 50 MiB）与 IndexedDB 离线章节缓存。 |
| `V2-P07` | 后台任务 | 受控并行、超时、取消、重试与故障隔离；账号切换与会话变更围栏防止串读；停机时与 HTTP 共用优雅排空窗口。 |

---

## 3. 技术架构与部署契约

- **技术栈**：Go 后端（静态编译，工具链 Go 1.27.5）+ Vue 3 / TypeScript / Vite / Pinia / Dexie 前端（Node 22.23.5）+ PostgreSQL 16.16 + Valkey 8.1.13。
- **双镜像与零网络沙箱**：
  - App 镜像（`ghcr.io/dgulan/ylreader`）包含 `yreader`、`migrator`、`backup` 与静态前端，非 root（`10001:10001`）、只读根文件系统、`cap_drop: [ALL]`；
  - 双 Worker 镜像（`ghcr.io/dgulan/ylreader-worker`）运行于 `network_mode: none`、只读、非 root 与独立内存/PID/CPU 限额下，通过 Unix socket 与 App 通信；
  - PG 与 Valkey 仅挂接 `internal: true` 内部私网，不暴露宿主机端口。
- **三平台部署支持**：
  - **Debian / PVE LXC Debian**：默认现代模式（Docker Engine ≥ 28.0 / Compose ≥ 2.33.1），支持 `ylreader-install.py` 全新安装、`--upgrade` 同代原地升级与 `--rollback` 回退；
  - **群晖 Synology DSM 7.2 / 7.4+**：支持 Docker 24.0.2（API 1.43）/ Compose v2.20.1+，同时提供 SSH 向导自动兼容模式（`YLREADER_V2_COMPAT_MODE=compat`）与 `deploy/synology/` Container Manager GUI 项目导入模板。
- **数据迁移与灾备**：版本化有序迁移与严格库目标确认；Format 2 认证加密备份（默认 `--max-stage-bytes` 4 GiB）配合独立书库副本实现空目标灾备恢复。

---

## 4. 安全与工程红线

- 任何功能迭代、重构或兼容适配均不得放宽既有安全边界：跨账号隔离、TLS/CSRF/Cookie 安全属性、SSRF 内网 IP/重定向拦截、Worker 无网络隔离、正则/DOM/上传/图像解析预算、Format 2 恢复表锁与根目录句柄安全删除。
- 保持固定依赖锁、可复现离线构建、不可变镜像摘要晋升与 GitHub Actions 只读 CI 门禁。
