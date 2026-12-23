# YLReader

YLReader V2 是自托管的私人书房，支持本地 EPUB/TXT、受控在线书源搜索、多账号隔离、书架、阅读进度、书签和移动端阅读。服务由 Go App、Vue 3/TypeScript/PWA、PostgreSQL、Valkey 和两个无网络 Worker 组成。

## v2.0.0-rc.4 · 简化安装预发行版

[下载 RC.4 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.4)：`YLReader-v2.0.0-rc.4-linux-amd64-install.zip`、`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`SHA256SUMS`。非 latest Pre-release，不是 GA；继续使用 RC.2 的四个固定镜像，不新增镜像标签。

向导默认局域网 HTTPS、App 专用书源出网，自动生成独立配置，可生成 LAN 私有 CA。可显式选择已有公网 IPv4 + 端口转发双入口；不自动修改路由器。五常驻容器自动重启，PG/Valkey 私网、双 Worker 无网络。

### 全新安装 · 三步

准备 Linux/amd64、Docker Engine、支持 gw_priority 的 Compose、Python 3、Bash、OpenSSL、unzip。在同一可信管理员 Bash 终端执行（root 或先 `sudo -i`），不覆盖已有实例。

1. 将发布页四件资产下载到新的 `/opt/ylreader-v2-download`，独立核对可信外层 SHA256SUMS 的来源和摘要，再校验：

   ```bash
   set -e
   cd /opt/ylreader-v2-download
   sha256sum -c SHA256SUMS
   ```

2. 解包到新目录，运行向导，不手填 .env：

   ```bash
   umask 077
   mkdir /opt/ylreader-v2-install
   unzip YLReader-v2.0.0-rc.4-linux-amd64-install.zip -d /opt/ylreader-v2-install
   cd /opt/ylreader-v2-install
   python3 -B setup.py --archive /opt/ylreader-v2-download/YLReader-v2.0.0-rc.4-linux-amd64-install.zip --checksums /opt/ylreader-v2-download/SHA256SUMS
   ```

   首次联网安装输入 yes 拉取固定镜像；离线且已导入镜像输入 no。缺少 unzip 时先安装发行版官方 unzip，或依包内 INSTALL.md 的 Python 解包替代方案。不要使用包内清单自证 ZIP。

3. 按提示核对并在客户端信任 `ca.pem`，使用输出的 HTTPS 地址登录 admin。初始密码只在无日志的可信本机终端从私有配置读取；不关闭证书校验、不分享密码。

独占 DEBIAN3 真实向导新装、LAN Chrome 业务7/7、账号持久性与 App 停启重建已限定通过；单真实书源烟测为历史已验结果。真实公网、完整出网安全矩阵、dual 向导新装、冷启动及通用原地升级未验证，`NOT_GA_READY`。已有实例按对应版本备份、独立恢复后切换；不要裸 compose up 或覆盖现有配置。详细维护与恢复见安装包内 INSTALL.md、BACKUP-RECOVERY.md。

## 历史预发行版：v2.0.0-rc.3

[下载 RC.3](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.3)。原资产不变，遵循其包内 INSTALL.md；RC.3 未包含本次新向导。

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
