# YLReader

YLReader V2 是自托管的私人书房，支持本地 EPUB/TXT、受控书源规则、搜索、账号隔离、书架、进度、书签和移动端阅读。采用 Go App、Vue 3/TypeScript/PWA、PostgreSQL、Valkey 和双隔离 Worker。

## 从哪里安装

[下载正式公开的 v2.0.0-rc.2](https://github.com/dgulan/YLReader/releases/tag/v2.0.0-rc.2)，选择 Linux/amd64 安装 ZIP，连同三个同页校验/说明资产下载。按包内 `INSTALL.md` 核验内外 SHA256、固定镜像和预检。RC.2 是非 latest 预发行版本，仅支持经限定验证的全新安装，默认回环 HTTPS；没有已验的公开书源出网流程，不建议把它直接用于 LAN 或公网部署。

| 名称 | 范围 |
|---|---|
| 正式 RC.2 | 只有上述 Release 原始资产；本地首装受限资格，非 GA |
| 后续首装修复候选 | 安装工程限定验证，不属于 Release 资产，不代表现场老实例已修复 |
| 后续网络候选 | 仅静态接受；LAN 真客户端、访问边界及出网运行未验，不是可正式交付的安装包 |

不要按 V1 的 `latest` 镜像、旧 JWT、三镜像 Compose 或旧部署脚本安装 V2。V1 用户请查对应历史版本；已有 V2 数据须先建立匹配的应用备份和独立书库副本，由对应版本与专门升级方案决定，不直接覆盖安装。

## 开发与维护

- [V2 开发需求与技术契约](docs/v2/requirements.md)
- [已知问题](docs/v2/known-issues.md)
- [维护说明](docs/v2/maintenance.md)
- [V2 OpenAPI 候选契约](docs/openapi-v2-candidate.yaml)
- [安全策略](SECURITY.md) · [MIT License](LICENSE)

历史架构、旧版 OpenAPI/DDL 和部署材料保留以供追溯；V2 运行与操作以固定版本和它的安装原件为准。不要将历史审计计数理解为全部缺陷已关闭。
