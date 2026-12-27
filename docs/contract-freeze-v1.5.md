# v1.5 设计冻结记录

日期：2026-11-12。状态：Frozen v1.5；OpenAPI info.version 保持 1.0.0。本次为现有设计基线冻结，不是发布批准。适用的研发约定由 ADR-016 记录，后续开发不改变冻结端点和数据语义。

## 范围和证据

研究六仓行为及汇总、architecture、schema 和 43 个 API 操作。前端按现有契约实现；BookCreate 的 name 与实际校验统一为必填，客户端必须传入名称，readyz 说明改为实际 PG/可选 Redis 探针。

既有隔离数据库及 Linux race：171 个顶层测试全部通过，0 失败/跳过；生产容器与在途请求排空、文件卷持久化、旧视图升级通过，详见 [verification-2026-11-12.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/verification-2026-11-12.md)。补齐 40 处接口说明后 Spectral 为 0 error/0 warning，生成类型同步；这一轮名称字段类型调整另经后端编译与回归验证。此前完整 race 是说明/必填字段同步前的证据，不声称重新执行。

## 执行约定

前端使用 strict TypeScript、生成类型、Vitest 和 Playwright；核心阅读器不引入 Element Plus 布局/弹窗。按垂直流程交付并运行对应测试；API/实现/验证分组组织变更，不自动提交或发布。

## 独立延期

- A2 删除历史 chapter_cache 表：未授权，继续不执行，不列为已闭环。
- S3 驱动、旧版数据迁移 CLI、完整前端与全产品性能/兼容性验收：开发及发布待办。
- GitHub Actions 首次日志：已有本机 Linux race 证据，不冒充 CI 已执行。
- 依赖审计：历史三项 moderate 已随前端工具链修订消除，当前 audit 为 0 漏洞；未执行强制依赖修复。

## 冻结文件摘要

摘要不包含本记录；后续更改冻结文件须记录原因及验证。

| 文件 | SHA-256 |
|---|---|
| docs/architecture.md | 8818fd6c0d043c26615b4bf0f5ff43393e3521cc2be74ecc7524ce3834ffd464 |
| docs/schema.sql | fa26a8e596a4f2c89bd2ef9713ff1028aeb42925377c25ae26f957a165ba07b0 |
| docs/openapi.yaml | ed548fd38eae938c910eeaa74993f990d67e72eece376f477b3e3f08a5ab606d |
| [docs/research/1432433gg_reader-next.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/research/1432433gg_reader-next.md) | f47d1e87516b6980d86ed7a4b84f3db526770f422c4786b7aa1df5a2c65cb678 |
| [docs/research/changshengyu_openreader.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/research/changshengyu_openreader.md) | 909606b90fe636aeac64ac0cd2e745d960915bba534a5bcae0c2e248778bcde8 |
| [docs/research/changshengyu_reader-dev.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/research/changshengyu_reader-dev.md) | eaf8a857590c548a3a835c45309f5615f0c6d711afc8bb1649ef8caa8256d9fa |
| [docs/research/givenge_reader-rust.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/research/givenge_reader-rust.md) | 28329b84333a1788eeaaea9418630ea6705c016d9a3d569f6973dfefe658ceb7 |
| [docs/research/kukume_legado-web.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/research/kukume_legado-web.md) | beb9abf848cce686a0a610dd618501acfd165977fcd287e231eb1b1ddfd9013b |
| [docs/research/summary.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/research/summary.md) | 891befc65a48d99cff966ee176353ee8b3b1ad12c5934bd0df936b311ddf09aa |
| [docs/research/warpdotsys_reader-dev.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/research/warpdotsys_reader-dev.md) | 1e023d2ec33a6d00d8073ba633d2c639db7d55eaffbf4d91598c20af586fe6fe |


## ADR-017 修订 1（2026-11-13）

版本化迁移设计先冻结后实现；新增账本及基线登记，readyz 增加版本/校验和要求，API 43 个操作保持不变。以上摘要中三份核心契约更新为本修订；研究未改，发布仍未封板。依据 migration-design.md，验证见 migration-verification.md。


## ADR-018 修订 2（2026-11-13）

同步导入预算设计先冻结后实现；新增 import_timeout/504 与预算配置，默认90s保持不变。DDL、数据库版本1及已发布迁移基线校验和不变；schema.sql 仅登记无DDL变化注释。API仍43个操作，见 import-budget-design.md 和 import-budget-verification.md。

## 跨平台换行补记（2026-11-13）

发布前验证发现Windows工作树中的冻结文档含CRLF，而Git自动转换会令Linux检出摘要不同。仅将冻结研究/架构/OpenAPI文档统一为LF，并更新上表摘要；.gitattributes约束文档换行。内容、Frozen v1.5修订2语义、API 1.0.0、数据库版本1及已发布SQL迁移基线均不变。

## 项目更名补记（2026-11-13）

按用户指定，将项目展示名、文档和路径改为YLReader（D:\YLReader），远端为https://github.com/dgulan/YLReader。仅展示名称和文档注释变化，更新本记录摘要；API操作、DDL、数据库版本不变。已发布001_baseline.sql字节与校验和保持不可变，其历史产品标签保留；基线对照测试只归一化这一处标签注释。Go模块、IndexedDB、环境变量、数据库/存储标识保留兼容名；Compose显式name: yreader，避免目录改名误建空卷。

## ADR-019 修订 3（2026-11-13）

新增 LocalFS 隔离备份恢复设计 v1，独立冻结记录为 backup-contract-freeze-v1.md。architecture 登记设计修订并更新上表摘要；OpenAPI、schema.sql、研究、数据库版本 1 及已发布迁移字节不变。新增命令仍待业务实现，不是生产恢复、试用数据安全或部署批准。独立协议文件的 6 份摘要及原型证据见新冻结记录。

## 2026-11-14：沙箱执行约束修订（ADR-020）

独立资源契约先于本轮代码编写；architecture §3.3 取消 Runtime 池化并登记最终转换监视、有界准入和 JSON 数据预算，修正单实例内存条目的未实测推断。上表 architecture 摘要同步；OpenAPI 43 操作、SQL DDL、数据库版本、研究摘要及备份独立冻结文件不变。sandboxprobe 是无网络隔离实验入口，不是正式生产 worker 或部署批准。验证见 sandbox-resource-verification-2026-11-14.md。

## 2026-11-14：独立沙箱 worker 内部协议（ADR-021）

sandbox-worker-design 在实现前冻结。新增受限独立 worker、有界 IPC、父进程 HTTP 代理、异常终止/恢复与显式配置，默认不切换模式；readyz 的已有可扩展检查表纳入可选 worker，只修改 OpenAPI 说明，43 操作及结构/错误码不变。上表 architecture 和 openapi 说明摘要同步，研究、DDL、数据库版本和备份冻结文件均不改。不代表部署/发布批准，验证见 [sandbox-worker-verification-2026-11-14.md](https://github.com/dgulan/YLReader/blob/v2.0.0-rc.12/docs/sandbox-worker-verification-2026-11-14.md)。

## 2026-11-15：补登记阶段2父进程在途预算

对照2026-11-14 22:41源码快照，architecture仅新增§3.3.2父进程在途编码预算行，并将预算饱和加入既有ErrSandboxTimeout映射。默认64MiB、两倍输入成本、250ms准入来自本轮前已完成的阶段2设计/实现；补齐此前遗漏的摘要登记。其余9份主冻结文档及6份备份协议字节不变，公开API/DDL、数据库版本及迁移基线不变。摘要一致性校验不等于提交后的人工冻结评审或发布批准。

2026-11-23：书源导入新增可选 conflict_mode 和重复摘要字段。原 overwrite、统计字段及 dry_run 语义继续兼容。数据库与备份格式沿用原契约。

2026-11-24：在线书源导入沿用 JSON 导入的可选 conflict_mode，默认跳过重复，保留 overwrite 兼容字段。更新 OpenAPI 摘要，数据库与备份协议未变。

2026-11-24：章节正文 GET 新增可选 refresh 参数，成功重抓后更新在线缓存。默认读取行为、数据库和备份契约保持兼容。

## 2026-11-24 搜索流式响应

现有 GET /api/v1/search 可由客户端明确请求 NDJSON 渐进响应，JSON 默认响应兼容既有客户端，搜索分组和换源绑定新增可选的书源主机名。操作数及备份契约保持原样。同步更新上表 OpenAPI 摘要。

## ADR-022 书籍简介与换源扫描（2026-11-24）

现有 PATCH /books/{bookId} 支持显式回填空简介。换源在既有搜索流上增加可选的逐源探测进度，并在搜索与映射输入中增加可选目录地址。同步更新 OpenAPI 和架构摘要。公开操作数、数据库及备份契约保持不变。
