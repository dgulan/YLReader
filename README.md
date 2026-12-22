# YLReader

YLReader V2 是自托管的私人书房，支持本地 EPUB/TXT、受控书源搜索、多账号隔离、书架、阅读进度、书签和移动端阅读。服务由 Go App、Vue 3/TypeScript/PWA、PostgreSQL、Valkey 和两个无网络 Worker 组成。

## 已发布版本：v2.0.0-rc.2

[到 GitHub Release 下载 RC.2](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.2)。下载 Linux/amd64 安装 ZIP，以及同页的镜像身份、发布说明和 SHA256 清单，按 ZIP 内的 `INSTALL.md` 校验文件和固定镜像后再安装。

RC.2 是非 latest 预发行版，不是 GA。这个公开安装包仅取得限定全新安装资格，默认仅在回环地址提供 HTTPS。**不要把下面开发候选的默认行为当作 RC.2 安装包已具备的功能。** 不要直接将它暴露到局域网或公网。

## 开发中的安装工程（未随 RC.2 发布）

| 能力 | 本地候选范围 |
| --- | --- |
| 默认局域网 HTTPS | 要求显式填写可信 LAN 绑定地址、Origin 和证书。冻结 R1 已通过隔离 LAN 的实际新装、登录、阅读和维护验证；不等于任意局域网都已验收。 |
| 默认书源搜索出网 | 仅 App 使用专用 NAT 出网网络，可明确关闭；PostgreSQL、Valkey 保持私网，双 Worker 无网络。已验证启动、停启及重建后的网关选择；原生 HTTPS 搜索和安全负例仍未验证。 |
| 公网 HTTPS | 公网 IP、端口转发及独立可信证书必须正确配置；安装器不设置路由器、不自动开放公网。默认双入口和真实公网端到端仍未取得本候选的资格。 |

候选不属于公开 Release 资产。安装工程的唯一源码入口和离线复核命令见[安装工程维护说明](docs/v2/INSTALL-ENGINEERING-MAINTENANCE.md)。

## 已有数据与旧版

不要用 V1 的 `latest` 镜像、旧 JWT、三镜像 Compose 或旧脚本安装 V2。V1 用户请查看相应历史版本。已有 V2 数据先准备配对的应用备份与独立书库副本，再按相应版本的专项升级方案操作；全新安装包不是覆盖升级工具。

## 开发与维护

- [V2 开发需求与技术契约](docs/v2/requirements.md)
- [已知问题](docs/v2/known-issues.md)
- [维护说明](docs/v2/maintenance.md)
- [V2 OpenAPI 候选契约](docs/openapi-v2-candidate.yaml)
- [安全策略](SECURITY.md) · [MIT License](LICENSE)

历史架构、旧版 OpenAPI/DDL 和部署材料保留供追溯。运行与升级以固定版本及对应安装原件为准。
