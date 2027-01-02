<div align="center">

# YLReader

**现代化、安全隔离的自托管私人书房：本地 EPUB / TXT · Legado 书源生态 · 纸面沉浸阅读 · 多端同步 · 加密灾备**

Go（零 CGO · `FROM scratch` 最小镜像）+ Vue 3 / TypeScript + PostgreSQL 16 + 双 Valkey 8 + 双无网络沙箱 Worker

[![Validate](https://github.com/dgulan/YLReader/actions/workflows/v2-readonly-validation.yml/badge.svg)](https://github.com/dgulan/YLReader/actions/workflows/v2-readonly-validation.yml)
[![Release](https://img.shields.io/github/v/release/dgulan/YLReader?label=Release&color=234c3c)](https://github.com/dgulan/YLReader/releases/latest)
[![License](https://img.shields.io/github/license/dgulan/YLReader?color=4d6b5f)](LICENSE)

[快速安装](#快速安装) · [界面展示](#界面展示) · [核心能力](#核心能力) · [架构与安全边界](#架构与安全边界) · [升级与维护](#原地升级回退与日常维护) · [文档与开发](#文档与开发)

</div>

![YLReader 桌面端与移动端展示](docs/images/showcase-hero.jpg)

---

## 快速安装

### 方式一：SSH 一键安装向导（推荐 · Debian / PVE LXC Debian / 群晖 SSH）

前置依赖：`Linux/amd64`、Python 3.9+、Bash、OpenSSL、iproute2（`ip`）与管理员 Docker 权限（**请先执行 `sudo -i` 切换至 `root`**）。

从 [Releases](https://github.com/dgulan/YLReader/releases/latest) 下载同一版本的 5 件发布资产（`YLReader-v2.0.11-linux-amd64-install.zip`、`ylreader-install.py`、`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`SHA256SUMS`）到**全新空目录**，独立核对官方摘要后运行：

```bash
# 请先以 root 身份执行（例如 sudo -i）
mkdir -p /opt/ylreader-v2.0.11-download && cd /opt/ylreader-v2.0.11-download

(
  set -euo pipefail
  BASE="https://github.com/dgulan/YLReader/releases/download/v2.0.11"
  for f in \
    YLReader-v2.0.11-linux-amd64-install.zip \
    ylreader-install.py \
    IMAGE-IDENTITIES.json \
    RELEASE-NOTES.md \
    SHA256SUMS; do
    curl -fL "$BASE/$f" -o "$f"
  done
  # 核对官方 SHA-256（v2.0.11 官方 ZIP 应为 551f5efa310fe76b6c0acf01d8509d1c8ef1babd19065ad9d2863e47fff6a265）
  cat SHA256SUMS
  sha256sum -c SHA256SUMS
)

# 启动交互式全新安装向导（默认解包至 /opt/ylreader-v2-install、配置写入 /opt/ylreader-v2-config）
python3 -B ylreader-install.py
```

向导会自动完成只读环境体检、网卡/端口/无冲突容器网段探测、私有 CA 与局域网 HTTPS 证书签发（支持极速局域网、双入口公网转发、高级自定义三种模式），经最终摘要确认（输入 `y`）后拉取缺失的固定摘要镜像并原子发布私有 `0600` `.env` 完成初始化（写入失败自动回滚未发布配置目录，支持同参重试）。

> 如需在已有实例的同一宿主机上**并存部署独立测试实例**，可显式指定隔离的项目名与目录：
> `python3 -B ylreader-install.py --install-dir /opt/ylreader-test-install --project-name ylreader-test --config-dir /opt/ylreader-test-config`

安装完成后：
1. 执行只读健康自检，确认 6 个运行中服务与受管卷均健康：
   ```bash
   bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env diagnose
   ```
2. 在本机私有终端查看随机生成的初始 `admin` 密码（请勿外泄）：
   ```bash
   grep '^YLREADER_SEED_PASSWORD=' /opt/ylreader-v2-config/.env
   ```
3. 将 `/opt/ylreader-v2-config/lan-tls/ca.pem`（双入口公网模式另含 `public-tls/ca.pem`）传输到手机 / 电脑并手动开启系统根证书信任（iPhone 需前往「设置 → 通用 → 关于本机 → 证书信任设置」开启信任）。
4. 打开向导输出的 `https://<局域网IP>:18443` 登录并修改初始密码（仓库不内置书源，可在「书源」页导入 Legado JSON 或直接导入本地 EPUB / TXT）。

### 方式二：群晖 Container Manager GUI 项目导入

偏好在群晖 DSM 图形界面中管理容器的用户，可直接使用仓库内置的 [deploy/synology/](deploy/synology/README.md) 套件（默认锚定 `v2.0.11` 固定 `@sha256` 镜像摘要）：

1. 在群晖准备 `/volume1/docker/ylreader` 目录，拉取 `v2.0.11` 套件文件并初始化强随机 `.env` 与局域网 TLS 证书（通过 SSH 或 DSM「任务计划」以 `root` 执行一次）：
   ```bash
   mkdir -p /volume1/docker/ylreader && cd /volume1/docker/ylreader
   (
     set -euo pipefail
     RAW="https://raw.githubusercontent.com/dgulan/YLReader/v2.0.11/deploy/synology"
     for f in docker-compose.yml bootstrap-postgres.sh init-synology.sh .env.example; do
       curl -fL "$RAW/$f" -o "$f"
     done
   )
   sudo bash init-synology.sh <群晖局域网IP> 18443
   ```
2. 打开 DSM **Container Manager → 项目 → 新增**，项目名填 `ylreader-v2`，路径选择 `/volume1/docker/ylreader`（自动识别 `docker-compose.yml`），点击完成即可拉取镜像并启动。
3. 查看初始密码（`sudo grep '^YLREADER_SEED_PASSWORD=' /volume1/docker/ylreader/.env`）并在客户端安装信任 `/volume1/docker/ylreader/tls/ca.pem` 后访问 `https://<群晖局域网IP>:18443`。

详细图文步骤与升级排查见 [群晖 Container Manager GUI 部署指南](deploy/synology/README.md)。

### 平台兼容性矩阵（`linux/amd64`）

| 目标平台 | Docker Engine / API | Docker Compose | 推荐部署方式 |
|---|---|---|---|
| **Debian 12 / 13**（物理机 / VM） | ≥ 28.0（API ≥ 1.48，推荐）或 ≥ 24.0.2（API ≥ 1.43 兼容模式） | ≥ 2.33.1（推荐）或 ≥ 2.20.0 | SSH 一键安装向导 |
| **PVE LXC Debian** | ≥ 28.0（API ≥ 1.48，实测 Docker 29.10.2 / Compose v5.8.1）或 ≥ 24.0.2 | ≥ 2.33.1 或 ≥ 2.20.0 | SSH 一键安装向导 |
| **群晖 Synology DSM 7.2 / 7.4+**（实测 SA6400 DSM 7.4.1） | **24.0.2+**（API ≥ 1.43，自动启用兼容模式） | **v2.20.1+** | **SSH 一键安装向导** 或 **Container Manager GUI** |

> 现代 Docker 自动使用完整隔离链（含 `gw_priority` 与 `healthcheck.start_interval`）；群晖 DSM 等 Docker 24.0.x / Compose 2.20.x 环境由向导自动切换兼容模式，保留完整 PG/Valkey 私网与双无网络 Worker 隔离。

---

## 界面展示

![YLReader 桌面端展示](docs/images/showcase-desktop.jpg)

![YLReader 移动端 PWA 展示](docs/images/showcase-mobile.jpg)

---

## 核心能力

- **纸面沉浸阅读与移动端 PWA**：核心阅读器完全自研（零重型组件库弹窗），内置日间 / 书卷 / 羊皮纸 / 护眼 / 夜间 5 套主题，支持导入本机字体（TTF / OTF / WOFF / WOFF2）、字号 / 栏宽 / 行距 / 段间距 / 首行缩进 / 点击翻屏定制、设置抽屉 1:1 跟手下拉关闭、触控设备 `44×44px` 热区与减弱动态效果适配、万章虚拟目录瞬时检索，以及 iOS / Android 主屏幕 PWA 沉浸体验。
- **跨设备同步与离线阅读**：阅读进度以 `(chapter_index, char_offset, version)` 乐观锁与章节身份校验持久化；结合 IndexedDB（Dexie.js）支持离线章节缓存、离线翻页草稿保护、跨端冲突可视化裁决与后台整书预热缓存任务。
- **Legado 3.0 书源生态与本地书库**：兼容阅读 3.0 书源规则（CSS / XPath / JSONPath / 正则 / Goja JS 沙箱、`concurrentRate` 限速语义），支持多源并发流式搜索、受控封面预览代理、整书换源与单章覆盖（含 `override_revision` 防误删保护）、正文与标题净化替换规则；原生支持本地 EPUB（含锚点分段与父子卷目录去重）与 TXT（自动编码判别）导入。
- **多账号隔离与可靠运维**：多账号独立书架、进度、书签、书源与替换规则；支持设备级会话管理与撤销、同代零参数安全原地升级与受控回退（`--rollback`），以及 Format 2 认证加密备份与独立空目标恢复。

---

## 架构与安全边界

YLReader 从零净室设计，默认按生产级最小权限与纵深防御编排运行：

| 层级 | 设计与安全约束 |
|---|---|
| **无网络 JS 沙箱** | 两个独立 `sandboxworker` 容器以 `network_mode: none`、`read_only: true`、`UID 10001:10001` 运行，仅通过私有 Unix Socket 执行纯 Go `goja` 脚本并施加内存/超时/排队预算。 |
| **双 Valkey 8 物理隔离** | 控制面 `valkey`（`16mb / noeviction / AOF`）专职限流与 V2 实例准入绑定；数据面 `valkey-cache`（`64mb / allkeys-lru / 无持久化`）专职正文缓存，启动前实测双端 `run_id` 防止误混用。 |
| **PostgreSQL 16 双角色** | `ylreader_migrator` 仅在离线迁移期运行 `schema-v2 up`；运行期 `ylreader_app` 无建表权限，数据库与缓存仅限内部私网通信、不暴露宿主机端口。 |
| **会话与出网防护** | 仅接受同源 HTTPS `__Host-ylreader_sid` Cookie + 双身份请求头（`X-YLReader-Account` / `X-YLReader-Session`）+ CSRF 校验，跨标签认证锁与弱网读取均设有界超时；启动日志严控脱敏不回显数据库凭据；出网抓取经 `DialContext` DNS 解析后全量过滤私有/保留 IP（含 RFC 5737 文档网段）并逐跳校验重定向；书源 `header` 凭据采用应用层 AES-256-GCM 信封加密存储。 |

---

## 原地升级、回退与日常维护

### 从 `v2.0.0`–`v2.0.10` 原地升级至 `v2.0.11`

`v2.0.11` 与 `v2.0.0`–`v2.0.10` 保持 PostgreSQL 16.16、Valkey 8.1.13 镜像、现代/兼容 Compose 链及数据库 Schema 完全兼容，支持零参数安全原地升级（从 `v2.0.0`–`v2.0.3` 单 Valkey 升级时自动重建控制容器并保留原 `cache` 卷、补充独立无持久化 `valkey-cache` 正文缓存容器并清理旧正文键，完整保留全部 6 个数据卷、账号、密码与证书）：

```bash
mkdir -p /tmp/ylreader-v2.0.11 && cd /tmp/ylreader-v2.0.11

(
  set -euo pipefail
  BASE="https://github.com/dgulan/YLReader/releases/download/v2.0.11"
  for f in \
    YLReader-v2.0.11-linux-amd64-install.zip \
    ylreader-install.py \
    IMAGE-IDENTITIES.json \
    RELEASE-NOTES.md \
    SHA256SUMS; do
    curl -fL "$BASE/$f" -o "$f"
  done
  sha256sum -c SHA256SUMS
)

python3 -B ylreader-install.py --upgrade
```

升级前会在原配置目录保留 `.env.pre-upgrade-*.bak`；双实例版本之间如需回退，直接执行升级工具输出的 `python3 -B .../upgrade.py --rollback ...` 命令即可。

### 常用维护命令

```bash
# 查看状态 / 健康诊断（若升级至 v2.0.11，维护目录为 /opt/ylreader-v2.0.11-install）
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env status
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env diagnose

# 整栈启停或仅重建 App 容器
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env stop
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env start
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env recreate-app

# 安全卸载容器与网络（默认保留全部 6 个数据卷与 /opt/ylreader-v2-config 配置/证书）
bash /opt/ylreader-v2-install/maintain.sh ylreader-v2 /opt/ylreader-v2-config/.env uninstall --confirm-uninstall
```

---

## 文档与开发

- [系统架构与沙箱设计](docs/architecture.md) · [工程开发规范](AGENTS.md)
- [群晖 Container Manager GUI 部署指南](deploy/synology/README.md)
- [安装包内详细安装、升级与维护文档](release/v2/install/payload/INSTALL.md)
- [Format 2 加密备份与灾备恢复手册](release/v2/BACKUP-RECOVERY.md)
- [V2 OpenAPI 契约](docs/openapi-v2-candidate.yaml) · [数据库 Schema](docs/schema.sql)
- [安全策略](SECURITY.md) · [MIT License](LICENSE)
