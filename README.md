# YLReader

YLReader V2 是自托管的私人书房，支持本地 EPUB/TXT、受控在线书源搜索、多账号隔离、书架、阅读进度、书签和移动端阅读。服务由 Go App、Vue 3/TypeScript/PWA、PostgreSQL、Valkey 和两个无网络 Worker 组成。

## v2.0.0-rc.3 · 安装预发行版

[下载 RC.3 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.3)。下载 `YLReader-v2.0.0-rc.3-linux-amd64-install.zip`、`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md` 和 `SHA256SUMS`；以对应 GitHub Release 的实际公开资产为准。RC.3 为非 latest 的 Pre-release，不是 GA，不新增镜像标签。

统一安装工程基于已合并 main，继续使用 RC.2 的固定 App、Worker、PG、Valkey 镜像。RC.3 安装包默认局域网 HTTPS 和 App 专用书源出网；配置齐全时默认 dual 支持公网 IP+端口转发 HTTPS，可明确选择 LAN-only；安装器不自动配置路由器。五常驻容器保留 `unless-stopped`，保留账号、书架、进度、书签等数据持久化；PG、Valkey 仅私网，两个 Worker 无网络。

正常安装：取得可信四件资产并校验 → 解压到新目录 → 按包内 `INSTALL.md` 配置独立 `.env`、证书和网络 → `preflight.py` → `install-fresh.sh` → `maintain.sh status`。导入合法书源后主动搜索阅读。默认出网可显式关闭；无公网需求明确设 LAN-only。安装、日常维护及保留数据卸载共用原项目、私有配置和有序 Compose 链；版本匹配的 Format 2 备份/恢复按同包 `BACKUP-RECOVERY.md`。旧实例不覆盖安装，须配对备份并在独立恢复目标验证后切换。没有通用自动原地升级资格。

R1 已通过独立隔离新装、LAN 阅读/账号、App 停启重建及出网路由持久性，单一真实 HTTPS 书源速读谷搜索、目录和非缓存正文通过限定外审；并非完整书源矩阵。真实公网入站、冷启动及通用原地升级仍未验证。RC.3 是独立安装发行资产，原 RC.2 下载资产不变。

## 历史预发行版：v2.0.0-rc.2

[下载 RC.2](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.2)。下载 Linux/amd64 安装 ZIP 及同页镜像身份、发布说明和 SHA256 清单，按该 ZIP 内的 `INSTALL.md` 校验并安装。RC.2 是非 latest 预发行版，**不是 GA**；其原公开安装包默认仅回环 HTTPS，未随开发成果自动更新。

## 开发与维护

- [统一安装工程维护说明](docs/v2/INSTALL-ENGINEERING-MAINTENANCE.md)
- [V2 开发需求与技术契约](docs/v2/requirements.md)
- [已知问题](docs/v2/known-issues.md)
- [维护说明](docs/v2/maintenance.md)
- [V2 OpenAPI 候选契约](docs/openapi-v2-candidate.yaml)
- [安全策略](SECURITY.md) · [MIT License](LICENSE)

历史 V1、旧版 API/DDL 和部署材料仅用于追溯。不要用 V1 latest、旧 JWT 或历史 Compose 安装 V2。固定镜像身份与对应已获准安装 ZIP 为实际安装依据。
