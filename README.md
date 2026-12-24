# YLReader

YLReader V2 是自托管的私人书房，支持本地 EPUB/TXT、受控在线书源搜索、多账号隔离、书架、阅读进度、书签和移动端阅读。服务由 Go App、Vue 3/TypeScript/PWA、PostgreSQL、Valkey 和两个无网络 Worker 组成。

## v2.0.0-rc.5 · 轻量、阅读体验与稳定性预发行版

[下载 RC.5 安装资产](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.5)：`YLReader-v2.0.0-rc.5-linux-amd64-install.zip`、`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`SHA256SUMS`。非 latest Pre-release，不是 GA；使用独立实测通过的新 App、Worker 固定摘要；PG 16.16 与 Valkey 8.1.13 不变。

向导默认局域网 HTTPS、App 专用书源出网，自动生成独立配置，可生成 LAN 私有 CA。可显式选择已有公网 IPv4 + 端口转发双入口；不自动修改路由器。五常驻容器自动重启，PG/Valkey 私网、双 Worker 无网络。

### 下一版本安装体验（本地候选，尚未发布）

新版候选默认 LAN HTTPS、App 专用书源出网，新增中文装前体检及单文件引导。**只有同一正式发布页提供五件资产时**才使用新入口；目前 RC.5 的四件公开资产保持原样，仍按下方旧方式安装。

Linux/amd64；默认出网需 Docker Engine ≥ 28.0（API ≥ 1.48）与 Compose ≥ 2.33.1；关闭出网至少 Engine ≥ 25.0（API ≥ 1.44），Compose 必须实际保留探活字段。需 Python 3、Bash、OpenSSL 与可信管理员 Docker 权限。将 ZIP、IMAGE-IDENTITIES.json、RELEASE-NOTES.md、SHA256SUMS、ylreader-install.py 下载至同一新目录，先独立核对官方外层清单来源及摘要，再执行：

```bash
cd /opt/ylreader-v2-download
sha256sum -c SHA256SUMS
python3 -B ylreader-install.py
```

单个合格 LAN IP 自动选中；多网卡或端口冲突须明确选择。核对摘要后输入 y/yes 开始，不确认不生成配置或拉取镜像。引导器免 unzip，仅安全解包并委托原安装向导；取消后已解包目录仍保留。已有实例请使用对应维护与备份恢复流程，禁止覆盖；真实 LXC、WAN、Safari 及新版真实新装仍未验证。

### 全新安装 · 三步

准备 Linux/amd64、Docker Engine >= 25.0（Daemon API >= 1.44）、支持 gw_priority 与 healthcheck.start_interval 的 Compose、Python 3、Bash、OpenSSL、unzip。在同一可信管理员 Bash 终端执行（root 或先 `sudo -i`），不覆盖已有实例。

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
   unzip YLReader-v2.0.0-rc.5-linux-amd64-install.zip -d /opt/ylreader-v2-install
   cd /opt/ylreader-v2-install
   python3 -B setup.py --archive /opt/ylreader-v2-download/YLReader-v2.0.0-rc.5-linux-amd64-install.zip --checksums /opt/ylreader-v2-download/SHA256SUMS
   ```

   首次联网安装输入 yes 拉取固定镜像；离线且已导入镜像输入 no。缺少 unzip 时先安装发行版官方 unzip，或依包内 INSTALL.md 的 Python 解包替代方案。不要使用包内清单自证 ZIP。

3. 按提示核对并在客户端信任 `ca.pem`，使用输出的 HTTPS 地址登录 admin。初始密码只在无日志的可信本机终端从私有配置读取；不关闭证书校验、不分享密码。

RC.5 收录 LEAN-01A/02 单源精简、PERF-02 探活降频、READER-UX-01/02 八项阅读体验改进及 WORKER-CONTRACT-01 无 Schema 迁移的任务租约回收。独占 DEBIAN3 实测向导新装 12 秒、Chrome 桌面与模拟 375px 业务和八项 UX、账号隔离及 App 停启重建后的进度/书签精确保持均限定通过；五服务空闲 CPU 6.89%→1.30%（相对下降约81.2%，同 VM 有界采样），平均内存136.88 MiB，OOM=0。单真实书源烟测为历史已验结果；本轮真实书源、真实手机/Safari、Worker 现场崩溃/断电未测。真实公网、完整出网安全矩阵、dual 向导新装、冷启动及通用原地升级未验证，`NOT_GA_READY`。已有实例按对应版本备份、独立恢复后切换；不要裸 compose up 或覆盖现有配置。详细维护与恢复见安装包内 INSTALL.md、BACKUP-RECOVERY.md。

## 历史预发行版：v2.0.0-rc.4

[下载 RC.4](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.4)。原公开资产不变，使用 RC.2 固定运行镜像及简化安装向导。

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
