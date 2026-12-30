# YLReader V2

**YLReader** 是一款现代化、安全隔离的自托管私人书房，支持本地 EPUB / TXT 导入、兼容阅读 3.0（Legado）书源生态、多账号数据隔离、沉浸式移动端 / PWA 阅读与跨设备进度同步。

服务端采用 **Go + Vue 3 / TypeScript + PostgreSQL 16 + 双 Valkey 8（限流/准入与正文缓存物理隔离）+ 双无网络沙箱 Worker** 架构：所有书源脚本在无网络、只读、非 root 的独立 Worker 容器中执行，内建 SSRF 防护与资源预算限制，数据库与缓存仅在容器内部私网通信。

---

## 核心特性

- **多格式与书源生态**：支持本地 EPUB（含锚点分段与卷目录去重）/ TXT 书籍导入，兼容 Legado 书源（CSS / XPath / JSONPath / 正则 / Goja JS 沙箱、`concurrentRate` 限速语义）、多源并发搜索、受控封面预览代理、换源与单章覆盖、正文净化替换规则。
- **沉浸式阅读与 PWA**：自研轻量级高性能阅读器，支持 5 套阅读主题（日间 / 书卷 / 羊皮纸 / 护眼 / 夜间）、自定义字体导入、栏宽/行距/段间距/点击翻屏定制、IndexedDB 离线章节缓存、章节身份写校验与离线翻页重定位同步、iOS / Android 主屏幕 PWA 体验。
- **多账号与安全隔离**：多账号独立书架/书签/进度/替换规则；App 非 root 只读运行，双 Worker 彻底断网（`network_mode: none`），双 Valkey 8（`valkey` `16mb/noeviction/AOF` 专职限流与准入，`valkey-cache` `64mb/allkeys-lru` 专职正文缓存）与 PG 均不暴露宿主机端口。
- **可靠运维与灾备**：内置固定镜像摘要核验、同代免参原地升级与受控回退（`--rollback`）、以及 Format 2 认证加密备份与独立空目标恢复工具。

---

## 平台兼容性矩阵（Linux / amd64）

| 目标平台 | Docker Engine / API | Docker Compose | 推荐部署方式 |
|---|---|---|---|
| **Debian 12 / 13**（物理机 / VM） | ≥ 28.0（API ≥ 1.48，推荐）或 ≥ 24.0.2（API ≥ 1.43 兼容模式） | ≥ 2.33.1（推荐）或 ≥ 2.20.0 | SSH 一键安装向导 |
| **PVE LXC Debian** | ≥ 28.0（API ≥ 1.48，实测 Docker 29.10.2 / Compose v5.8.1）或 ≥ 24.0.2 | ≥ 2.33.1 或 ≥ 2.20.0 | SSH 一键安装向导 |
| **群晖 Synology DSM 7.2 / 7.4+**（实测 SA6400 DSM 7.4.1） | **24.0.2+**（API ≥ 1.43，自动启用兼容模式） | **v2.20.1+** | **SSH 一键安装向导** 或 **Container Manager GUI 项目导入** |

> - 现代 Docker（Engine ≥ 28.0 / Compose ≥ 2.33.1）自动使用完整现代隔离链（含 `gw_priority` 与 `healthcheck.start_interval`）。
> - 群晖 DSM 等 Docker 24.0.x（API 1.43）/ Compose 2.20.x 环境由向导自动切换至兼容模式（无 `gw_priority` / `start_interval` 依赖，保留完整 PG/Valkey 私网与双无网络 Worker 隔离）。

---

## 快速安装

### 方式一：SSH 一键安装向导（推荐 · Debian / PVE LXC Debian / 群晖 SSH）

前置依赖：Linux/amd64、Python 3.9+、Bash、OpenSSL、iproute2（`ip`）与管理员 Docker 权限（`root` 或 `sudo -i`）。

从 [Releases](https://github.com/dgulan/YLReader/releases/latest) 下载同一版本的 5 件发布资产（`YLReader-v2.0.6-linux-amd64-install.zip`、`ylreader-install.py`、`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`SHA256SUMS`）到新目录，核对官方摘要后运行：

```bash
set -euo pipefail
mkdir -p /opt/ylreader-v2-download && cd /opt/ylreader-v2-download

BASE="https://github.com/dgulan/YLReader/releases/download/v2.0.6"
for f in \
  YLReader-v2.0.6-linux-amd64-install.zip \
  ylreader-install.py \
  IMAGE-IDENTITIES.json \
  RELEASE-NOTES.md \
  SHA256SUMS; do
  curl -fL "$BASE/$f" -o "$f"
done

sha256sum -c SHA256SUMS
python3 -B ylreader-install.py
```

向导会自动完成只读环境体检、网卡/端口/无冲突容器网段探测、私有 CA 与局域网 HTTPS 证书签发（支持极速局域网、双入口公网转发、高级自定义三种模式），确认后拉取缺失的固定摘要镜像并完成初始化。

安装完成后：
1. 在本机私有终端查看初始 `admin` 密码（请勿外泄）：
   ```bash
   grep '^YLREADER_SEED_PASSWORD=' /opt/ylreader-v2-config/.env
   ```
2. 将 `/opt/ylreader-v2-config/lan-tls/ca.pem` 传输到手机 / 电脑并手动开启系统根证书信任（iPhone 需前往「设置 → 通用 → 关于本机 → 证书信任设置」开启信任）。
3. 访问向导输出的 `https://<局域网IP>:18443` 登录并修改初始密码。

---

### 方式二：群晖 Container Manager GUI 项目导入

如果你更习惯在群晖 DSM 图形界面中管理容器，可直接使用仓库内置的 [deploy/synology/](deploy/synology/README.md) 套件：

1. 将 [deploy/synology/](deploy/synology/) 中的 `docker-compose.yml`、`bootstrap-postgres.sh`、`init-synology.sh` 放入群晖 `/volume1/docker/ylreader`。
2. 在 SSH（或任务计划以 root 执行一次）运行初始化脚本生成强随机 `.env` 与局域网 TLS 证书：
   ```bash
   cd /volume1/docker/ylreader
   sudo bash init-synology.sh <群晖局域网IP> 18443
   ```
3. 打开 DSM **Container Manager → 项目 → 新增**，项目名填 `ylreader-v2`，路径选择 `/volume1/docker/ylreader`（自动识别现有 `docker-compose.yml`），点击完成即可自动拉取镜像并启动。

详细图文步骤与升级排查见 [群晖 Container Manager GUI 部署指南](deploy/synology/README.md)。

---

## 原地升级、回退与日常维护

### 从 `v2.0.0` / `v2.0.1` / `v2.0.2` / `v2.0.3` / `v2.0.4` / `v2.0.5` 原地升级至 `v2.0.6`

`v2.0.6` 与 `v2.0.0`–`v2.0.5` 保持 PostgreSQL 16.16、Valkey 8.1.13 镜像、现代/兼容 Compose 链及数据库 Schema 完全兼容，支持零参数安全原地升级（从 `v2.0.0`–`v2.0.3` 升级时自动补充独立无持久化 `valkey-cache` 正文缓存容器并清理旧 Valkey 正文键，保留全部 6 个数据卷、密码与证书）：

```bash
set -euo pipefail
mkdir -p /tmp/ylreader-v2.0.6 && cd /tmp/ylreader-v2.0.6

BASE="https://github.com/dgulan/YLReader/releases/download/v2.0.6"
for f in \
  YLReader-v2.0.6-linux-amd64-install.zip \
  ylreader-install.py \
  IMAGE-IDENTITIES.json \
  RELEASE-NOTES.md \
  SHA256SUMS; do
  curl -fL "$BASE/$f" -o "$f"
done

sha256sum -c SHA256SUMS
python3 -B ylreader-install.py --upgrade
```

升级前会在原配置目录保留 `.env.pre-upgrade-*.bak`，如需回退直接执行升级工具输出的 `python3 -B .../upgrade.py --rollback ...` 命令即可。

### 常用维护命令

```bash
# 查看状态 / 健康诊断
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env status
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env diagnose

# 启停或重建 App 容器
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env stop
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env start
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env recreate-app
```

> 若升级至 `v2.0.6`，维护目录为 `/opt/ylreader-v2.0.6-install`。

---

## 文档与开发

- [系统架构说明](docs/architecture.md)
- [群晖 Container Manager GUI 部署指南](deploy/synology/README.md)
- [安装包内详细安装与维护文档](release/v2/install/payload/INSTALL.md)
- [Format 2 加密备份与灾备恢复手册](release/v2/BACKUP-RECOVERY.md)
- [V2 OpenAPI 契约](docs/openapi-v2-candidate.yaml) · [数据库 Schema](docs/schema.sql)
- [安全策略](SECURITY.md) · [MIT License](LICENSE)
