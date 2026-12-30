# YLReader v2 系统架构与书源沙箱设计

> 状态：YLReader v2.0 GA（纯 V2 生产实现基线）
> 权威交付物：本文件、[docs/schema.sql](schema.sql)（与 `backend/internal/migration/v2_001_initial.sql` 逐字节同步）、[docs/openapi-v2-candidate.yaml](openapi-v2-candidate.yaml)（V2 契约权威；[docs/openapi.yaml](openapi.yaml) 为既有业务路由定义，后续计划合并）
> 相关文档：[v2/requirements.md](v2/requirements.md)、[v2/maintenance.md](v2/maintenance.md)、[v2/known-issues.md](v2/known-issues.md)

---

## 0. 阅读指南与架构约束

1. 本文件中的 **MUST / MUST NOT / SHOULD** 与 RFC 2119 同义，直接对应代码实现与回归测试基线。
2. 所有表名/列名以 [docs/schema.sql](schema.sql)（即 `backend/internal/migration/v2_001_initial.sql`）为唯一权威；所有 V2 HTTP 认证与业务字段以 [docs/openapi-v2-candidate.yaml](openapi-v2-candidate.yaml) 为权威。文档与实现或契约冲突时，**DDL 与 OpenAPI 优先于本文叙述**，并回改本文。
3. 任何接口破坏性变更、错误码新增或安全边界调整都必须同步更新 OpenAPI/Schema、通过 `scripts/release/ci-v2.sh` 门禁，并在本文件 §12 记录 ADR。
4. YLReader 为净室独立实现，兼容 Legado 书源规则生态，不复制外部项目源码。

### 0.1 一页纸决策摘要

| 编号 | 决策 | 关键参数 | 落点 |
|---|---|---|---|
| D1 | JS 沙箱 | 单次操作总墙钟 **10s**；单次 JS **3s**；输出 **1 MB（1,048,576 字节）**；`vm.Interrupt` + `ctx` 透传双保险 | §3.3 |
| D2 | 模板求值 | Fast-Path 纯算术子集，其余无条件回落 goja | §3.4 |
| D3 | SSRF | `DialContext` 先解析→全量过滤→逐 IP 回退拨号；重定向 ≤5 跳逐跳校验；`netip` 完备黑名单 | §3.5 |
| D4 | 多源书籍 | 逻辑书唯一键 `(user_id, normalized_name, normalized_author)` + `book_source_mappings` | §4.1 |
| D5 | 换源重定位 | 精确 `normalized_title`（±20）→ trigram 模糊（`%` 前置谓词走 GIN + `similarity` 二次过滤，ADR-014）→ 章节比例 | §4.2 |
| D6 | JSONB/GIN | `rules` 仅服务 `@>`/`?`/`?|`/`?&`；禁止 `->>` 等值/模糊查询后期待索引 | §4.3 |

---

## 1. 系统上下文与部署拓扑

```mermaid
flowchart LR
    subgraph Browser["浏览器（Vue 3 SPA）"]
        R["阅读器视图<br/>原生 CSS/Canvas"]
        A["管理端<br/>Element Plus"]
        IDB[("IndexedDB<br/>当前章 + 前后 3~5 章")]
    end

    subgraph App["Go 主应用（cmd/server，原生 HTTPS）"]
        API["HTTP API + BrowserAuth<br/>chi + 同源 Cookie 会话"]
        SVC["Service 层<br/>用例/事务/并发控制"]
        ENG["Engine<br/>parser / fetcher / remote sandbox client"]
        REPO["Repository<br/>pgx + Valkey"]
        WORK["后台 WorkerPool<br/>DB jobs 队列"]
    end

    SB["隔离沙箱 Worker×2<br/>cmd/sandboxworker<br/>network_mode: none"]
    PG[("PostgreSQL 16.16<br/>双角色隔离权威数据")]
    VALKEY[("Valkey 8.1.13<br/>缓存/限流/V2准入绑定")]
    STORE[("StorageProvider<br/>LocalFS 卷 + 维护租约")]

    R --> API
    A --> API
    R <--> IDB
    API --> SVC --> ENG
    ENG -- "私有 Unix Socket" --> SB
    SVC --> REPO --> PG
    SVC --> REPO --> VALKEY
    WORK --> SVC
    SVC --> STORE
```

**部署基线（见 `compose.v2.yaml`）**

| 组件 | 形态 | 说明 |
|---|---|---|
| `app` | `FROM scratch` 容器（`cmd/server`，UID `10001`） | 提供原生 HTTPS API、内嵌前端 SPA、后台 `WorkerPool` 与回环运维端口 `OPS_ADDR`（默认 `127.0.0.1:9090`） |
| `worker1` / `worker2` | 无网络 `FROM scratch` 容器（`cmd/sandboxworker`） | `network_mode: none` + 只读根文件系统，经 `0700` 目录内 `0600` Unix socket 执行书源 JS，出网经主进程 SSRF 防护代理 |
| `migrate` | 一次性初始化容器（`cmd/migrator schema-v2 up`） | 使用库属主 `ylreader_migrator` 执行幂等建表与账本校验 |
| `pg` | PostgreSQL 16.16 | 唯一权威存储；JSONB + GIN + `pg_trgm`；运行期仅开放低权限角色 `ylreader_app` |
| `valkey` | Valkey 8.1.13（`VALKEY_URL`） | 域名/书源出网限流及 V2 实例准入连续性绑定（`16mb / noeviction / AOF`）；**不是**业务权威存储 |
| `valkey-cache` | Valkey 8.1.13（`VALKEY_CACHE_URL`） | 正文缓存（TTL 7 天，`64mb / allkeys-lru / 无持久化`），与限流实例物理隔离；**不是**业务权威存储 |
| `StorageProvider` | LocalFS 持久卷 | 本地上传书源正文（EPUB/TXT）、封面与备份控制面；启动时持有排他维护租约防止与离线备份冲突 |

**MUST NOT**：书源引擎不得直接依赖 `database/sql`、Valkey 客户端或 `net/http` 的默认全局客户端；`engine` 只接受 `fetcher.Fetcher` 接口注入。

---

## 2. 分层与模块边界

### 2.1 依赖方向（单向）

```text
api (handler/middleware)
  └── service (用例编排、事务边界、权限)
        ├── repository (PostgreSQL / Redis)
        └── engine
              ├── parser   (CSS / XPath / JSONPath / regex / 组合规则)
              ├── sandbox  (goja 池、桥接、{{ }} fast-path)
              └── fetcher  (HTTP、SSRF、编码、限流、重试)
```

规则（MUST）：

1. `api` 不得出现 SQL、Redis key、书源解析逻辑；只做参数绑定、鉴权、错误映射。
2. `service` 拥有事务边界与幂等键；跨表写操作必须在同一事务内。
3. `repository` 只做数据访问，不调用 `engine`；返回领域结构体而非 `pgx.Rows`。
4. `engine` 是**纯函数式**的：输入 `(SourceSpec, RequestContext, Fetcher)`，输出 `(Result, []StepTrace, error)`；不读数据库、不写日志到 DB、不持有全局可变状态。
5. 跨层错误必须用 `errors.Is/As` 判定 sentinel（§5.3），禁止字符串匹配。

### 2.2 目录映射

```text
backend/
├── cmd/
│   ├── server/         # V2 HTTPS 主服务、TLS 热加载、静态资源托管、--v2-ready-probe / --v2-reset-password
│   ├── migrator/       # schema-v2 迁移校验与 import-legado-sources CLI
│   ├── backup/         # V2 Format 2 加密备份/恢复/完整性检查 CLI
│   └── sandboxworker/  # 无网络隔离 JS 沙箱 Worker 进程
└── internal/
    ├── api/            # HTTP Handlers、BrowserAuth/BrowserEntrance、中间件、错误映射
    ├── backup/         # Format 2 归档封装与恢复验证
    ├── service/        # books、sources、search、toc、content、progress、jobs、browser_session/accounts
    ├── repository/     # PostgreSQL 数据访问层（pgx）
    ├── migration/      # v2_001_initial.sql、V2 账本/触发器校验、维护租约
    ├── pkg/            # cache(Valkey/Memory)、crypto(AES-256-GCM 信封)、storage(LocalFS)、textnorm
    └── engine/
        ├── parser/     # 规则拆分、CSS / XPath / JSONPath / regex 求值器
        ├── sandbox/    # goja 执行器、远程 Unix Socket 隔离客户端、{{ }} fast-path
        └── fetcher/    # HTTP 客户端、DialContext SSRF 防护、编码识别、域名限流
```

---

## 3. 书源解析引擎

### 3.1 规则模型与执行管线

书源规则按 Legado 语义分为五组：`search` / `explore` / `bookInfo` / `toc` / `content`。引擎不感知业务语义，只执行 `RuleStep` 序列。

```go
// 契约示意（Stage 4 实现）
type Mode int // ModeDefault | ModeCSS | ModeXPath | ModeJSON | ModeRegex | ModeJS

type RuleStep struct {
    Mode        Mode
    Expr        string   // 去前缀后的表达式
    Put         map[string]string // @put: 变量
    Replace     string   // ## 第 1 段（正则）
    Replacement string   // ## 第 2 段
    ReplaceFirst bool    // ## 第 3 段存在时为 true
}
```

**执行顺序（MUST 与 Legado 对齐）**

```text
原始规则
  → 1. 去首尾空白
  → 2. 识别模式前缀（@css: / @XPath: / @json: / // / $./$[ / :regex / @js: / <js>）
  → 3. 分离 @put:{...}
  → 4. 按顶层分隔符切成 || / && / %% 分支（括号与引号内不切）
  → 5. 对每个分支：回填 $n / @get / {{ }} → 求值 → 应用 ## 替换
  → 6. 组合：|| 取首个非空；&& 顺序拼接；%% 按索引交错
  → 7. 统一后处理：HTML 实体还原、必要 trim
```

**切分器契约**：必须实现「括号/引号感知的顶层切分」，输入 `div[a="x&&y"]&&span` 只能切成两段；`JSONPath` 内的 `&&`/`||` 不得被误切；括号不平衡返回 `ErrRuleSyntax`（422）。

### 3.2 求值器分工

| 规则类型 | 实现 | 失败语义 |
|---|---|---|
| 默认 / `@css:` | `goquery` | 未命中 → 空集合（不报错） |
| `@XPath:` / `//` | `antchfx/htmlquery` | 非法 XPath → `rule_execution_failed` |
| `@json:` / `$.` | `tidwall/gjson` | 非法路径 → 空结果 |
| `:regex` / `##` | Go `regexp`（RE2，天然抗 ReDoS） | 编译失败 → `rule_execution_failed` |
| `@js:` / `<js>` | §3.3 沙箱 | sentinel 见 §5.3 |
| `{{ }}` | §3.4 Fast-Path / goja | 表达式非法 → 回落 goja；仍失败 → 422 |

**MUST**：单条规则的求值必须携带 `StepTrace`（模式、输入摘要、是否命中、耗时、错误码），供调试台与 §8 观测使用；摘要不得包含正文全文（只保留前 256 字节 + sha256 前 8 位）。

### 3.3 JS 沙箱（goja）：执行隔离与资源约束

设计修订（ADR-020 / ADR-021）：本节替代原 Runtime 池化方案，每次求值新建独立 Runtime，避免全局变量、词法声明、原型与桥接修改跨调用残留；只有不可变 Program 可缓存共享。生产环境由无网络独立容器 `cmd/sandboxworker` 执行，具体实现见 [backend/internal/engine/sandbox/](../backend/internal/engine/sandbox/)。

#### 3.3.1 超时与准入

默认每个共享 Sandbox 最多 4 个并发执行，远程执行还受 worker 数限制。执行槽默认最多等待 2 秒。排队和执行共用外层 context 和默认 3 秒脚本预算，获准后不会重新计时。编译、运行、result 兜底 getter、字符串转换与结构化导出属于同一次准入；JS 执行与转换均受同一个 Interrupt 监视周期保护。监视 goroutine 完全退出、原生调用实际结束后才释放名额，不将遗留工作伪装成已取消。

goja.Compile 与原生 Go/内建函数不是可硬中断的 JS 指令；编译同步且长度受限，取消在返回后检查，不启动遗留编译 goroutine。HTTP 桥接继续透传原始调用 context 和可信书源身份，由父服务的 Fetcher 执行 SSRF、域名与源组合准入。

#### 3.3.2 数据预算与错误分类

| 资源 | 缺省约束 |
|---|---|
| JS 源码 | 256 KiB |
| 输入变量 | 32 MiB JSON 近似预算；根键最多 1024 |
| 父进程在途编码预算 | 2×输入上限（默认 64 MiB）；每次求值按 2×输入成本准入，输入校验后另有最多 2 秒的准入等待，仍受同一脚本期限约束 |
| JSON 数据树 | 深度 32、节点 65536；拒绝循环和 Go callable |
| 返回字符串/结构化 JSON | 1 MiB；数组先检查 length 再分配 |
| 调用栈 | goja SetMaxCallStackSize(1024) |
| Program 缓存 | 2048 条、32 MiB 源码权重；并非 AST 堆配额 |

执行槽或在途预算排队超时返回 `ErrSandboxQueueTimeout`，对外使用已有的 503 `service_unavailable`，不增加书源的 `failure_count`。执行超时仍返回 `ErrSandboxTimeout`，输出超限返回 `ErrSandboxOutputLimit`，脚本、输入不支持或非 JSON 导出返回 `ErrRuleExecution`，未知 Go panic 返回 `ErrSandboxPanic`。禁止用 Go panic 值拼接对外错误。上层继续按既有 OpenAPI 错误映射处理，不把超限输出截断成成功结果。

#### 3.3.3 并发与生命周期

每次创建 Runtime → 安装 java/source/book 白名单 → 注入 JSON 变量 → 执行及有界转换 → 等待监视结束 → 丢弃 Runtime → 释放准入名额。输入变量不能覆盖三个桥接全局，book 字段通过 bookName/bookAuthor/bookUrl 注入。每个 Runtime 由单 goroutine 独占；同一书源操作的多个 JS 步骤不共享隐式全局。

编译缓存使用短锁查找/发布，锁外编译；并发重复编译由执行准入限制，不能让一个编译任务长期持缓存锁阻塞已有命中。

这些约束不能给单个 JS 堆提供硬内存上限。独立 sandboxprobe 保留无网络实验用途；后续 ADR-021 提供显式启用的独立 worker 接入。正式采用仍需资源预算和部署门禁，不能用主服务 GOMEMLIMIT 或容器总限额替代独立故障域。

#### 3.3.4 桥接白名单

**允许**（全部为纯计算或受控网络，且网络桥接接收 `ctx`）：

| 命名空间 | 函数 | 说明 |
|---|---|---|
| `java` | `ajax(url)`, `get(url)`, `post(url, body)` | 走 §3.5 fetcher，受 SSRF/限流/10s 预算约束 |
| `java` | `base64Decode`, `base64Encode`, `md5`, `hexEncode` | 纯计算 |
| `java` | `aesDecodeToString`, `aesEncodeToString`, `desDecodeToString` | 纯计算 |
| `java` | `timeFormat`, `randomUUID` | 纯计算 |
| `java` | `log(msg)` | 写结构化日志，自动脱敏 |
| `source` | `getVariable(k)`, `setVariable(k,v)` | 作用域=本次操作，不落库 |
| `book` | `name`, `author`, `bookUrl` | 只读快照 |
| 全局 | `result`, `baseUrl`, `cookie`（只读串）, `page` | 由上下文注入 |

**严禁**：`file.*`、`readFile`、`writeFile`、`deleteFile`、`process`、`exec`、`require`、`importClass`、`Packages`、反射入口、`load`、任意宿主对象引用。桥接层只暴露**函数**，不暴露 Go 结构体/反射值。

> 依据：`changshengyu_reader-dev` 的 `java.getFile/readFile/deleteFile`（`JsExtensions.kt:312-355`）与 `java.ajax` 是实际 RCE 面；即使有 `ClassShutter` 黑名单也挡不住显式桥接。

### 3.4 `{{ }}` 模板求值：Fast-Path 子集

**语义目标**：与 Legado 的 `{{ }}`（等价 JS 表达式）兼容；**执行策略**：能证明等价时走 Go 原生，否则一律 goja。

#### 3.4.1 Fast-Path 语法（严格 BNF）

```bnf
expr    := term (("+" | "-") term)*
term    := factor (("*" | "/" | "%") factor)*
factor  := ["-"] primary
primary := INT | IDENT | "(" expr ")"
IDENT   := [A-Za-z_][A-Za-z0-9_]*
INT     := [0-9]+
```

- 仅允许上述记号与空白；出现任何其它字符（`.`、`[`、`]`、`?`、`:`、`"`、`'`、`` ` ``、`!`、`=`、`<`、`>`、`&`、`|`、`,`、`;`、函数调用形式 `f(`）→ **立即回落 goja**。
- **无条件回落的显式清单**：函数调用、对象属性访问（`$.`/`$[` JSONPath 除外）、三元运算符 `? :`、字符串拼接、任意比较/逻辑运算符、数组下标、正则字面量。不得为这些形式在 Fast-Path 里「顺手实现」子集语义。
- 变量来自本次操作的上下文；缺失标识符按空串处理，算术时按 Go `strconv.Atoi` 解析，失败即**回落 goja**（不在 Fast-Path 内自造 JS 语义）。
- 除零、溢出、非数字参与运算 → **回落 goja**。
- 显式规则前缀（`@css:`、`@XPath:`、`@json:`、`$.`、`$[`）→ 不作为 JS，直接交给 §3.2 对应解析器（Fast-Path 的「规则引用」分支）。

#### 3.4.2 决策流程

```text
{{ body }}
  ├─ 以 @css:/@XPath:/@json:/$. 开头 ──► 规则解析器（Fast-Path，不启 goja）
  ├─ 匹配 BNF 且变量均可安全转数字 ──► Go 算术求值（Fast-Path）
  └─ 其它 ──► 当前请求独占的 goja.Runtime（3s / 1 MB 约束不变）
```

**MUST**：Fast-Path 与 goja 对同一表达式的输出必须一致；Stage 4 需为每个 BNF 产生式写对照测试（`{{a+b*c}}`、`{{-a%3}}`、`{{(a+1)*2}}`）。任何不一致以 goja 为准并修正 Fast-Path。

### 3.5 Fetcher 与 SSRF 纵深防御

#### 3.5.1 总原则

- 所有出站请求（规则抓取、`java.ajax`、封面下载、登录）走**同一个** `fetcher.Client`；禁止业务代码直接用 `http.Get`。
- 每次请求必须带 `context`（10s 总预算的子 deadline）。
- 代理：书源 fetcher **默认禁用环境代理**（`Transport.Proxy = nil`），否则代理拨号会绕过 `DialContext` 校验；如未来支持显式代理，必须对代理端点同样做 IP 校验。

#### 3.5.2 `DialContext`：先解析 → 全量过滤 → 逐 IP 回退

```text
DialContext(ctx, "tcp", "host:port")
  ├─ 1. host 若已是 IP → 直接校验
  ├─ 2. 否则 LookupNetIP(ctx, "ip", host) 取全部候选（IPv4+IPv6）
  ├─ 3. 对每个 IP 执行 IsBlockedIP(ip.Unmap())；全部被拦 → ErrSSRFBlocked
  ├─ 4. 对通过校验的 IP 依次 DialContext（每个用剩余 ctx 预算）
  │      └─ 任一成功即返回；全部失败 → 返回聚合错误（含最后一个原因）
  └─ 5. 连接目标始终是「已校验 IP」，绝不再按域名二次解析（防 DNS rebinding）
```

**MUST NOT**：只拨第一个 IP 就放弃（多 IP CDN 会误伤）；也不得先拨号再校验（TOCTOU）。

#### 3.5.3 `IsBlockedIP(addr netip.Addr) bool`

```text
addr = addr.Unmap()                       // ::ffff:127.0.0.1 → 127.0.0.1
拦截：!IsValid | IsUnspecified | IsLoopback | IsPrivate |
      IsLinkLocalUnicast | IsLinkLocalMulticast | IsMulticast | !IsGlobalUnicast
额外网段（netip.Prefix 常量表）：
  100.64.0.0/10     CGNAT
  198.18.0.0/15     基准测试
  169.254.0.0/16    链路本地（含云元数据 169.254.169.254）
  240.0.0.0/4       保留
  64:ff9b::/96      NAT64
  64:ff9b:1::/48    NAT64 本地
  2002::/16         6to4
  2001::/32         Teredo
  2001:db8::/32     文档示例（额外防御）
```

**MUST**：`IsBlockedIP` 是唯一判定入口，单元测试需覆盖 IPv4-mapped、NAT64、6to4、Teredo、`0.0.0.0`、`::`、`fe80::1`、`fd00::1`、`100.64.0.1`、`198.18.0.1`、`240.0.0.1`。

#### 3.5.4 重定向逐跳校验

- `CheckRedirect`：`len(via) > 5` → `ErrRedirectLimit`；每跳校验 scheme ∈ {http, https}；跨 host 时剥离 `Authorization`/`Cookie` 敏感头。
- 因为每一跳都是新的 Request，`Transport` 会对新 host **重新执行** §3.5.2；`302 → http://127.0.0.1` 会在拨号阶段被 `ErrSSRFBlocked` 拦截。
- `Location` 为相对路径时按当前 URL 解析；禁止 `file://`、`gopher://`、`data:`。

#### 3.5.5 编码、限流、重试

| 关注点 | 契约 |
|---|---|
| 编码 | 优先级：响应头 `charset` → HTML `<meta>` → BOM → ICU 探测（`golang.org/x/text/encoding` + 探测库）；统一转 UTF-8 后交给解析器 |
| 超时 | 连接 5s、TLS 握手 5s、响应头 8s、读 body 受 10s 总预算约束 |
| 分页目录 | 每页（抓取 + 解析）仍受 10s 约束，最多 100 页；整本目录总预算为交互请求 60s、后台任务 100s。任一页失败或超出预算即整体失败，不落部分目录 |
| 响应体 | 16 MiB 上限；超限 → `response_too_large`（502）且不读入内存 |
| 重试 | 仅对幂等失败（连接错误、502/503/504）重试 **2 次**（共 3 attempts），指数退避 200ms/600ms + 抖动；4xx 不重试 |
| 限流 | Legado `concurrentRate` 原样保存为 `concurrent_rate`。纯数字 `N` 等同 `1/N`，即每 N 毫秒一次。`c/ms` 按每 ms 毫秒 c 次补充令牌，容量最多 256，窗口最多 600000 毫秒。空串、零次数或零间隔不限制书源，格式异常时仅记录脱敏警告。域名限流及 SSRF 校验始终生效 |
| Cookie | 结构化（domain/path/secure/httpOnly/sameSite/expires），按 source 隔离；不落明文日志 |

---

## 4. 数据模型

### 4.1 逻辑书唯一 + 多源绑定

```mermaid
erDiagram
    users ||--o{ book_sources : owns
    users ||--o{ books : owns
    book_sources ||--o{ source_failures : records
    books ||--o{ book_source_mappings : binds
    book_sources ||--o{ book_source_mappings : serves
    books ||--o{ chapters : has
    book_sources ||--o{ chapters : provides
    books ||--o| reading_progress : tracks
    books ||--o{ bookmarks : contains
    users ||--o{ replace_rules : owns
    users ||--o{ jobs : queues
```

**核心规则（MUST）**

1. **一本书 = 一条 `books` 记录**，唯一键 `(user_id, normalized_name, normalized_author)`；书名/作者必须先经 `pkg/textnorm` 归一化（NFKC → 小写 → 去空白/标点），DB 触发器仅在应用未传时兜底。
2. 同一逻辑书在每个书源下的详情页/目录地址存 `book_source_mappings`，唯一键 `(book_id, source_id, book_url)`；允许同一 `(book_id, source_id)` 存在多条（源站换域名），但同一时刻只有一条 `sync_status='active'`。
3. `books.active_source_id + active_book_url` 指向当前阅读源；**换源只更新这两个字段 + 进度，不新建书**。
4. `chapters` 属于 `(book_id, source_id)`：每个源一套目录；`chapter_index` 只对 `is_volume=false` 的可读章节连续编号（0..N-1），卷名行 `chapter_index = NULL`、靠 `sort_order` 保持目录展示顺序（详情表见 `schema.sql` 的 `ck_chapters_volume_index`）。
5. 删除书源：`books.active_source_id` 置空（`ON DELETE SET NULL`），书保留为「待换源」；`book_source_mappings` 与对应 `chapters` 级联删除。service 层必须在书架返回 `needs_source=true`。
6. 删除书：级联删除映射/章节/进度/书签/缓存元数据；对象存储文件通过异步 `full_cache` 清理任务删除（DB 事务不覆盖对象存储）。

### 4.2 阅读进度与三级换源重定位

#### 4.2.1 进度模型

`reading_progress` 一行对应 `(user_id, book_id)`，**同时保存三套定位信息**：

| 字段 | 用途 |
|---|---|
| `chapter_index` | 当前源内的章序号（主定位） |
| `chapter_title` + `normalized_title` | 换源后原章可能不存在，用标题重定位 |
| `chapter_ratio` (0–1) | 章内比例；换源后用于换算新章 `char_offset` |
| `char_offset` | 当前章内的字符偏移（快速恢复，不跨源信任） |
| `version` | 乐观锁；每次 UPDATE 由触发器 +1 |

**并发规则**：`PUT /books/{id}/progress` 必须携带 `If-Match: "<version>"`；缺失 → 428，版本不匹配 → 409 并返回双方进度（`details.current` / `details.incoming`）。服务端**不采用**「新者胜」启发式——参考仓库的 `preserve_newer_reading_progress` 在用户回翻场景会丢进度。

**保存结果未知**：超时、断网或 5xx 后，前端保留本机记录和原版本，不直接重放 `PUT`，而是按 5、15、30、60 秒间隔（之后每 60 秒）只读核对，网络恢复约 1 秒后也会核对。版本未变时用原版本重试一次，由版本锁拒绝重复写入；服务器记录与本页提交过的完全一致（版本加一、章节、偏移、客户端时间戳均相同）时以其为新基线继续；其他版本升高一律交由用户选择。

**version 维护责任归属（MUST）**：

- `version` 的递增**只归应用层**，DB 触发器**绝不自增**（`touch_progress_updated_at` 仅刷新 `server_updated_at`）。
- 应用层在**同一条 UPDATE** 里完成乐观锁判断与自增，防止「先读后写」竞态：
  ```sql
  UPDATE reading_progress
     SET chapter_index = $1, char_offset = $2, chapter_title = $3,
         normalized_title = $4, chapter_ratio = $5, client_updated_at = $6,
         device_id = $7, version = version + 1
   WHERE user_id = $8 AND book_id = $9 AND version = $10;
  ```
  影响行数为 0 → 版本冲突，返回 409；影响 1 行 → 成功并回读新 `version`。
- 禁止在 service 层「先 `SELECT version`，再 `UPDATE ... version = 旧值 + 1`」，那会在并发下双重递增或丢失更新。

#### 4.2.2 三级重定位算法（换源时执行）

输入：`old_index`、`old_title`、`old_normalized_title`、`old_ratio`、`old_total`、目标源目录 `chapters[0..N-1]`（`is_volume=false`）。

```text
1) 目标目录为空（N=0）           → 422 relocation_failed（提示先同步目标源目录）
2) Level 1 精确匹配
   window = [max(0, old_index-20), min(N-1, old_index+20)]
   在 window 内找 normalized_title 完全相等者
   多个候选：取 |index-old_index| 最小 → 再取 title 字符串完全相等 → 再取 index 最小
   命中 → strategy="exact", confidence=1.0
3) Level 2 模糊匹配（pg_trgm，ADR-014）
   window = ±100
   WHERE c.normalized_title % old_normalized_title                        -- GIN 前置谓词
     AND similarity(c.normalized_title, old_normalized_title) >= 0.6      -- 二次过滤保精度
   前提（对每次调用）：pg_trgm.similarity_threshold <= p_threshold（当前生产 0.6）
   取 similarity 最高 → 同分取距离最近
   命中 → strategy="fuzzy", confidence=similarity
4) Level 3 比例回退
   ratio = old_index / max(old_total, 1)
   new_index = clamp(round(ratio * N), 0, N-1)
   strategy="ratio", confidence=0.3
5) 章内偏移
   chapter_index 定位后用 chapter_ratio 换算新章内偏移：
   char_offset = floor(chapter_ratio * new_chapter_char_count)
   首次拉取新章正文后回写该 char_offset（同版本号递增）
6) 落库（单事务）
   books.active_source_id / active_book_url
   reading_progress.chapter_index / chapter_title / normalized_title / chapter_ratio
   mapping.sync_status / last_synced_at
   version++（触发器）
```

**MUST**：`strategy` 与 `confidence` 必须在 API 响应中返回，前端在 `ratio` 回退时提示「章节可能不精确」；`dry_run=true` 时只计算不落库。

**边界**：
- 重名章节（大量「第1章」重复）→ Level 2 阈值 0.6 会全部命中，必须用「距离最近」打破平局。
- 目标源章节数远少于旧源 → Level 3 可能落到最后一章，允许但标记低置信度。
- 旧进度 `normalized_title` 为空（历史数据）→ 跳过 Level 1，直接 Level 2/3。
- 换源时，非冲突书签同步迁移 `chapter_index` 与 `chapter_title` 并保留备注；若多条书签映射到同一目标 `(chapter_index, char_offset)` 产生碰撞，预览（`dry_run=true`）与正式换源均拒绝（`relocation_failed`），不执行有损合并。

### 4.3 JSONB + GIN 访问契约

`book_sources.rules` 使用 `jsonb_ops` GIN。**索引能服务的谓词仅四类**：

```sql
-- ✅ 包含
SELECT id FROM book_sources
 WHERE user_id = $1 AND rules @> '{"search":{"bookList":"..."}}';

-- ✅ 键存在
SELECT id FROM book_sources
 WHERE user_id = $1 AND rules ? 'toc';

-- ✅ 多键任一 / 全部
SELECT id FROM book_sources
 WHERE user_id = $1 AND rules ?| ARRAY['search','explore'];
SELECT id FROM book_sources
 WHERE user_id = $1 AND rules ?& ARRAY['toc','content'];
```

**MUST NOT**（这类写法不会走 GIN，且容易误以为走索引）：

```sql
-- ❌ 路径提取后等值：全表扫描
WHERE rules->>'bookSourceName' = '...'
-- ❌ 深层路径 LIKE：全表扫描
WHERE rules->'content'->>'content' LIKE '%正文%'
-- ❌ 对 jsonb 整体做 text 转换
WHERE rules::text ILIKE '%ruleToc%'
```

**替代方案**（按优先级）：
1. 检索字段提升为真实列（`book_source_name/group/enabled/weight` 已提升）。
2. 确需按规则内部字段查 → 建表达式索引或生成列（必须 `user_id` 前缀），例如
   `CREATE INDEX ... ON book_sources (user_id, (rules->'toc'->>'chapterList'));`
3. 仅调试场景 → 按 `id` 点查后再在应用层判断，不参与检索。

**CI 门禁**：`repository` 层 SQL 中出现 `rules->>` / `rules#>>` / `rules::text` 时，必须同时在同目录 `*.sql` 注释里写明「表达式索引名」或「允许全表扫描的理由」，否则 Lint 失败。Stage 5 用 10k 行书源执行 `EXPLAIN (ANALYZE)` 断言 `Bitmap Index Scan on ix_book_sources_rules_gin`。

**GIN 扩展与 URL 前缀评估**：

- MVP 阶段单实例用户数有限，`book_sources.rules` 的 GIN 全表可接受；若 Stage 5 压测发现 GIN 选择率低，后续改为 `(user_id, rules)` 复合表达式索引或分区表。
- 若后续发现 URL 模糊检索慢，可按需补充 `CREATE INDEX ix_book_sources_url_prefix ON book_sources (book_source_url text_pattern_ops);` 用于 `LIKE 'https://...'` 前缀匹配。

### 4.4 文本归一化（`pkg/textnorm`，唯一实现）

| 函数 | 规则 | 示例 |
|---|---|---|
| `NormalizeBook(name)` | NFKC → 去零宽 → 小写 → 去空白与标点 | `《斗 破苍穹》` → `斗破苍穹` |
| `NormalizeChapter(title)` | 先抽章节号：`第N章/节/回/话`、`N章`、独立数字；N 支持中文数字（一…九千九百九十九）；**三段式输出**：有剩余标题 → `n:<int>:<clean_title>`，无标题 → `n:<int>`，无序号 → 走书名归一化 | `第120章 风起` → `n:120:风起`；`第一百零八回` → `n:108`；`序章` → `序章` |
| `NormalizeAuthor` | 同书名；剥「作者[:：]」前缀与末尾「著」 | `天蚕土豆 著` → `天蚕土豆` |

**MUST**：SQL 的 `chapter_title_key_fallback` 只处理阿拉伯数字，**不得**作为主实现；Stage 4 的写入路径必须调用 Go 归一化，SQL 函数仅用于回填与索引兜底。归一化函数需有 ≥30 条黄金用例（含全角数字、罗马数字、`正文`、`番外`）。

**归一化边界清单（MUST）**：

1. 标题含多个数字时，**取第一个数字**作为章节序号。
2. 罗马数字（如《第XIV章》）**暂不解析**，fallback 到纯标题归一化。
3. 卷名行（`is_volume=true`）由应用层 `NormalizeChapter` 依据 `is_volume` **单独处理**；SQL 兜底函数不感知 `is_volume`，仅处理普通章节。

### 4.5 数据保留与级联

| 数据 | 保留策略 |
|---|---|
| `jobs` | 完成 30 天后归档/删除（`expires_at`） |
| `source_failures` | `expires_at` 到期后由清理任务删除；`resolved_at` 仅作审计 |
| `browser_sessions` | 过期或已吊销会话由 `BrowserSessions.RunPruning` 每 5 分钟后台自动清理 |
| `books` 删除 | 级联 DB 行 + 清理本地对象存储前缀 `local/{book_id}/` |

### 4.6 章节级源覆盖（Chapter-level Source Override）

#### 4.6.1 语义与边界

override **只影响该章正文来源**，不改变 `books.active_source_id`、不改变 `chapters` 目录结构、不改变 `reading_progress.chapter_index` 语义；同一章重复设置采用 `ON CONFLICT (book_id, chapter_index) DO UPDATE` Upsert 语义。

#### 4.6.2 URL → 源匹配算法

若未显式传入 `source_id`，提取 `chapter_url` 的 host 并规范化（转小写、剥离 `www.` 前缀、去端口），在当前用户 `book_sources` 中匹配规范化后的 `book_source_url` host；多源同 host 时取 `enabled=true` 且 `weight` 最高者（同权重取 `updated_at` 最新）；无匹配返回 **422 `no_matching_source`**。显式传入 `source_id` 时跳过 host 匹配校验（用于镜像站域名不同但规则通用的场景），但仍强制校验该 `source_id` 属于当前用户且 `enabled=true`（不满足则返回 **404 `not_found`** 或 **409 `source_disabled`**）。

#### 4.6.3 拒绝盲提降级

严禁用通用 HTML 正文盲提算法兜底；无匹配源时必须报错引导用户先添加对应书源；即使显式传入了 `source_id` 或自动匹配到了书源，若试抓正文失败（`rule_execution_failed` / `source_request_failed` / `sandbox_timeout` 等，其中 URL 的 SSRF 命中属于前置入参校验层并返回 **403 `blocked_private_address`**），一律返回对应错误码，同样绝不降级到通用盲提，确保 `ruleContent`、分页拼接与替换净化规则完整执行。

#### 4.6.4 生命周期

整本换源（`switch-source` 且 `dry_run=false`）在同一事务内清空该书所有覆盖。删除书源会级联删除对应覆盖，用户也可手动重置单条覆盖。

活跃源目录刷新时跳过空标题占位节点，按阅读顺序为每个可读章节 URL 保留最后一条及其完整元数据。卷标不参与去重。没有可读章节、分页失败、目标索引不连续或抓取期间目录绑定变化时，禁止发布部分结果。

进度、书签和覆盖先按原索引同 URL、唯一 URL 定位，URL 消失后才尝试在新旧目录中均唯一的非空归一化标题。已被其他旧章节按 URL 命中的目标不参与标题匹配。所有变更与目录在同一事务内提交。

- 能定位的覆盖跟随章节移动，包括连续移位和互换。无法定位或目标被占用的覆盖在原位标为 `stale`，保留审计信息。已有 `stale` 记录不会自动激活。
- 书签无法定位时钳位到有效索引，保留原标题、摘录和笔记。同位置冲突优先保留 URL 命中项，其次是标题命中项，其余在同章取空闲字符偏移。
- 进度无法定位时将原索引钳位到新目录范围，从该章开头继续，重算进度百分比。预览非活跃源目录不移动阅读状态。

#### 4.6.5 GET /content 读取顺序与缓存隔离规则

`GET /content` 的实际处理顺序（实现见 `backend/internal/service/content.go`）：

1. **归属校验**：Service 首行执行 `books.Get(ctx, pool, user_id, book_id)`（SQL `WHERE user_id = $1 AND id = $2`），失败直接 404，**不读取任何缓存或外部资源**。
2. **章节元数据**：始终取自活跃源（`GetByIndex`/`GetByID` 均带 `active_source_id` 约束），保证目录高亮、标题与翻页位点一致；卷名行返回 400。
3. **本地书分流**：`book_type='local'` 直接经 `StorageProvider.Get(ctx, local/<book_id>/<chapter_index>.txt)` 读取，只应用用户替换规则与基础整理；**不写缓存**，响应 `cached=false`、`trace_id=null`。
4. **覆盖路由**：仅当该章存在 `status='active'` 的 override 时，正文源切换为 `override.source_id`、URL 取 `override.chapter_url`；`status='stale'` 不被采用，自动回退到 `books.active_source_id`。
5. **缓存键**：`yreader:cache:content:<book_id>:<target_source_id>:<chapter_index>`，其中 `target_source_id` 为第 4 步选出的实际正文源——因此不同源的同章缓存天然隔离（A/B 源互不覆盖）。
6. **命中/未命中**：命中直接装配响应（`cached=true`）；未命中经 fetcher 抓取、parser 规则求值、用户替换规则净化后写入缓存（TTL 7 天，`cached=false`）。

**单章覆盖与缓存**

- 生产入口将正文服务注入 `OverrideService`。`POST /books/{bookId}/chapters/{chapterIndex}/override` 先试抓正文，返回最多 512 个 Unicode 码点的预览。事务内复核书源和章节身份，提交成功后才尝试写入正文缓存。阅读器绕过本机旧副本，用普通 `GET /content` 读取，允许命中试抓结果。缓存缺失或校验不符时重新抓取。
- `DELETE .../override` 只删除 DB 行，**不删除任何缓存键**；B 源缓存行按其 TTL 自然过期。
- 换源（`switch-source`）改变 `books.active_source_id` 并清空该书 override，但**不主动清理缓存**；旧源缓存键保留至 TTL 过期。

#### 4.6.6 stale 的 UI 语义与性能演进备注

目录中 `override_status='stale'` 时，`is_overridden=false`，保留覆盖身份供查看与清除。生效的覆盖在正文嵌套章节中同时返回逻辑 URL 和覆盖 URL。IndexedDB 复用时比对当前目录中的实际书源、配置版本和目标 URL。无版本的历史离线副本可在原目录下继续读取，联网获取带版本的目录后再更新。

服务端按用户的 `order_index, id` 顺序将 title/all 规则用于非卷章节展示名，按 RE2 执行。输出空白时保留原标题。输入超过 4096 字节时使用原标题，替换结果超限时跳过该条规则。目录新增展示文本总计最多 8 MiB。可选的 `display_title` 仅用于展示和目录搜索，原始标题、归一化标题与进度定位保持不变。正文仅应用 content/all，读取本地书规则失败时返回错误。

同时注明（或同步记入 §9）：`v_bookshelf.override_count` 在 MVP 阶段用相关子查询（含 `o.user_id = b.user_id AND o.book_id = b.id`，直接命中 `ix_chapter_overrides_user_book` 复合索引）实现，若 Stage 5 压测发现 500 本书架列表 p95 超 300ms，则改为 `LEFT JOIN + GROUP BY` 聚合或独立批量查询。

#### 4.6.7 多源缓存预热与目录归属（v1.4，DEF-OAS-08）

- 预热目标源由 `POST /books/{bookId}/cache` 的 `CacheBookRequest.source_id` 指定，缺省为 `books.active_source_id`；显式传入时必须属于该书 `book_source_mappings` 中已绑定的源，且目标源 chapters 存在至少一条可读章节记录，否则返回 422 relocation_failed。
- 预热只写正文缓存键 `yreader:cache:content:<book_id>:<source_id>:<chapter_index>`（Redis 或内存），同书不同源缓存键相互隔离，**不改变** `books.active_source_id`，**不改变** `chapters` 表；目标源 `chapter_url` 一律取自 `chapters` 表 `(book_id, target_source_id, chapter_index)` 记录，严禁借用活跃源 URL。
- 锁粒度按书+源：`pg_advisory_xact_lock(hashtextextended('cache:' || book_id || ':' || source_id, 0))`；同书不同源可并行预热，同书同源仍返回 409。

---

## 5. API 契约

### 5.1 通用约定

| 项 | 约定 |
|---|---|
| Base | `/api/v1`；存活与就绪探针在 `/healthz`、`/readyz`（同时兼容 `/api/v1/healthz`、`/api/v1/readyz`） |
| 认证（V2 唯一路径） | 同源 HTTPS 浏览器会话 `__Host-ylreader_sid` Cookie（`Secure; HttpOnly; SameSite=Lax; Path=/`）。`POST /auth/login` 建立会话，`GET /auth/me` 凭 Cookie 恢复会话，两者均无需账号头和设备会话头，成功时返回 `200` 及一个 `X-YLReader-Session` 设备会话 UUID。健康探针和独立运维端口无需双头。**绝不接受** Bearer Token 或 URL query 凭据 |
| 账号和设备会话校验 | 其他受保护请求（含有效 Cookie 的 `POST /auth/logout`）须各携带一次 `X-YLReader-Account` 和 `X-YLReader-Session`，分别精确匹配当前用户 UUID 和设备会话 UUID。即使同一账号再次登录，旧标签页也不能注销新会话。注销时 Cookie 缺失或失效则清除 Cookie 并返回 `204`。 |
| 内容类型 | 请求/响应 `application/json; charset=utf-8`（本地书导入为 `application/octet-stream`，搜索流为 `application/x-ndjson`） |
| 命名 | JSON 一律 `snake_case`（与 DB 对齐，减少映射歧义） |
| 分页 | `page`（1 起）+ `page_size`（默认 20，最大 100）；响应 `{items,total,page,page_size}` |
| 幂等 | 创建类 POST 接口预留 `Idempotency-Key` 头（8–128 字符格式校验与日志记录）；业务防重依赖端点自身原子机制（如 `POST /books/{bookId}/cache` 的咨询锁与在途任务拦截） |
| 并发 | 进度写用 `If-Match`；书源/书籍更新使用 `version` 乐观锁字段 |
| 时间 | 全部 RFC 3339 UTC（`2026-01-01T00:00:00Z`） |
| 请求追踪 | 响应头 `X-Request-Id`；错误体带 `request_id` |

### 5.2 端点总览

| 分组 | 方法与路径 | 说明 |
|---|---|---|
| 认证与会话 | `POST /auth/login`、`POST /auth/logout`、`GET /auth/me`、`GET/DELETE /auth/sessions`、`DELETE /auth/sessions/{deviceSessionId}` | V2 同源 Cookie 会话登录/登出/多设备会话管理（`POST /auth/refresh` 固定返回 `404`） |
| 账号管理 | `POST /auth/password`、`POST /auth/username`、`POST /auth/credentials`、`GET/POST /auth/users`、`PATCH /auth/users/{userId}` | 本人密码/用户名修改与管理员用户管理 |
| 书源 | `GET/POST /sources`、`GET/PUT/DELETE /sources/{id}` | 列表分页/过滤；写操作带 `version` |
| 书源 | `POST /sources/import`、`GET /sources/export` | Legado JSON 导入导出（`dry_run`） |
| 书源 | `POST /sources/{id}/debug` | 规则调试：返回逐级 `StepTrace` |
| 搜索 | `GET /search?keyword=` | 多源并行搜索，返回分组结果 + 失败源 |
| 书架 | `GET/POST /books`、`GET/PATCH/DELETE /books/{id}` | 书架 CRUD；`POST` 入参 `source_id + book_url` |
| 目录 | `GET /books/{id}/chapters` | 支持 `source_id`、`refresh=true` |
| 正文 | `GET /books/{id}/content` | `chapter_index` 或 `chapter_id`；返回正文 + 下一章 |
| 章节覆盖 | `POST/DELETE /books/{id}/chapters/{chapterIndex}/override` | 单章源覆盖（Upsert 试抓；Delete 重置） |
| 进度 | `GET/PUT /books/{id}/progress` | `PUT` 必须 `If-Match`，冲突 409 |
| 换源 | `POST /books/{id}/switch-source` | 三级重定位；返回 `strategy/confidence` |
| 映射 | `GET/POST /books/{id}/mappings`、`DELETE /books/{id}/mappings/{mapping_id}` | 备用源管理 |
| 书签 | `GET/POST /books/{id}/bookmarks`、`DELETE /bookmarks/{id}` | 章节内书签 |
| 净化 | `GET/POST /replace-rules`、`PUT/DELETE /replace-rules/{id}` | 替换规则 CRUD |
| 任务 | `POST /books/{id}/cache`、`GET /jobs/{id}`、`DELETE /jobs/{id}` | 整本缓存等异步任务 |
| 设置 | `GET/PATCH /settings` | 用户级设置（合并语义） |

### 5.3 错误模型与错误码

统一错误体：

```json
{
  "error": {
    "code": "sandbox_timeout",
    "message": "书源 JS 执行超过 3s，已中断",
    "request_id": "req_01J...",
    "details": {"source_id": "...", "rule": "toc", "elapsed_ms": 3001}
  }
}
```

| `code` | HTTP | 触发条件 | 是否熔断书源 |
|---|---|---|---|
| `validation_error` | 400 | 参数/JSON 结构错误 | 否 |
| `unauthorized` | 401 | 无有效 V2 会话 Cookie / 会话已过期或被吊销 / 账号已禁用 | 否 |
| `forbidden` | 403 | 越权访问他人资源或跨源写请求未通过 CSRF/Origin 校验 | 否 |
| `session_account_changed` | 409 | 认证成功后，`X-YLReader-Account` 或 `X-YLReader-Session` 缺失、重复或与当前 Cookie 对应身份不匹配 | 否 |
| `not_found` | 404 | 资源不存在 | 否 |
| `conflict` | 409 | 唯一键/状态冲突（非进度） | 否 |
| `progress_conflict` | 409 | `If-Match` 版本不匹配 | 否 |
| `source_disabled` | 409 | 目标书源被禁用或熔断中 | 否 |
| `precondition_required` | 428 | 写进度未带 `If-Match` | 否 |
| `unsupported_rule` | 422 | 规则需要尚未实现的能力（附 `feature`） | 否 |
| `rule_execution_failed` | 422 | 选择器/正则/JS 逻辑错误 | 否 |
| `sandbox_output_limit` | 422 | JS 输出 > 1 MB（1,048,576 字节） | 否 |
| `relocation_failed` | 422 | 目标源无目录或无法定位 | 否 |
| `no_matching_source` | 422 | chapter_url 的 host 未匹配到用户启用书源 | 否 |
| `override_not_found` | 404 | 章节级源覆盖不存在 | 否 |
| `payload_too_large` | 413 | 请求体超限（导入包 32 MiB） | 否 |
| `rate_limited` | 429 | 用户级/书源级限流 | 否 |
| `source_request_failed` | 502 | 目标站网络错误/非 2xx | 是（`network`） |
| `response_too_large` | 502 | 响应体 > 16 MiB | 是（`network`） |
| `redirect_limit` | 502 | 重定向 > 5 跳 | 是（`network`） |
| `source_timeout` | 504 | 单次操作 > 10s | 是（`timeout`） |
| `sandbox_timeout` | 504 | 单次 JS > 3s | 是（`timeout`） |
| `unsafe_url` | 403 | 非 http/https、含 userinfo、非法端口 | 否 |
| `blocked_private_address` | 403 | 命中 `IsBlockedIP` | 否（安全事件，记审计） |
| `sandbox_panic` | 500 | goja panic（已 recover） | 否 |
| `internal_error` | 500 | 未分类内部错误 | 否 |

**MUST**：`sandbox_timeout` 与 `rule_execution_failed` **不得**合并——前者触发书源降权/熔断，后者只记录规则缺陷。二者靠 `errors.Is` 判定，禁止用错误字符串。

### 5.4 关键响应示例

**换源（精确命中）**

```json
{
  "book_id": "b_01J...",
  "strategy": "exact",
  "confidence": 1.0,
  "chapter_index": 118,
  "chapter_title": "第118章 风起",
  "chapter_ratio": 0.42,
  "char_offset": 0,
  "source_id": "s_01J...",
  "dry_run": false
}
```

**进度冲突（409）**

```json
{
  "error": {
    "code": "progress_conflict",
    "message": "阅读进度已被其他设备更新",
    "request_id": "req_01J...",
    "details": {
      "current":  {"chapter_index": 120, "char_offset": 300, "version": 8, "server_updated_at": "..."},
      "incoming": {"chapter_index": 118, "char_offset": 20,  "version": 7}
    }
  }
}
```

**规则调试（`POST /sources/{id}/debug`）**

```json
{
  "steps": [
    {"index": 1, "mode": "css", "expr": ".book-list > li", "hit": true,
     "output_preview": "12 items", "elapsed_ms": 4},
    {"index": 2, "mode": "template", "expr": "{{page+1}}", "hit": true,
     "output_preview": "2", "elapsed_ms": 0},
    {"index": 3, "mode": "js", "expr": "java.ajax(...)", "hit": false,
     "error_code": "sandbox_timeout", "elapsed_ms": 3001}
  ],
  "result_preview": "…",
  "trace_id": "tr_01J..."
}
```

### 5.5 OpenAPI 与实现的映射

- [docs/openapi-v2-candidate.yaml](openapi-v2-candidate.yaml) 是 V2 认证与前后端契约的权威来源；CI（`scripts/release/ci-v2.sh api`）用 `oapi-codegen` 与 `openapi-typescript` 逐字节校验 `backend/internal/api/browsercontract/generated.gen.go` 与 `frontend/src/api/schemaV2.d.ts`。
- 业务路由适配器仍由 [docs/openapi.yaml](openapi.yaml) 生成 `backend/internal/api/generated.gen.go`（计划后续合并为单一 OpenAPI 文件）。
- `api` 层只做：参数绑定 → 校验 → 调 service → `errors.Is` 映射错误码 → 写响应。

---

## 6. 缓存、异步任务与一致性

### 6.1 Valkey（Redis 协议兼容）用途与边界

生产环境采用双实例物理隔离控制面与数据面（开发模式未配置时回退进程内内存实现）：

- **控制面 `valkey`（`VALKEY_URL`）**：`--maxmemory 16mb --maxmemory-policy noeviction --appendonly yes --appendfsync always`，仅承载：
  - **域名/书源级出网限流**：`fetcher.NewDomainLimiter` 基于共享限流存储实现按目标域名与书源限速。
  - **V2 准入连续性绑定**：启动时通过 `BindV2Admission(instance_id, pristine)` 绑定数据库实例 ID，防止误连旧实例缓存或跨实例串库；`/readyz` 探针同步校验 `CheckV2Admission`；启动时幂等清理旧版遗留的 `yreader:cache:content:*` 键以实现旧单实例平滑自愈。
- **数据面 `valkey-cache`（`VALKEY_CACHE_URL`）**：`--maxmemory 64mb --maxmemory-policy allkeys-lru --save "" --appendonly no`，仅承载正文缓存（`yreader:cache:content:<book_id>:<source_id>:<chapter_index>`，TTL 7 天，见 §6.3），淘汰或重启不影响出网限流与 V2 准入身份。

**MUST**：两个 Valkey 实例都只做缓存、限流与准入保护，**不得**作为任何业务数据的唯一副本；Valkey 重启或清空后业务数据仍以 PostgreSQL 为唯一权威。

### 6.2 异步任务（DB 队列，非 Redis 队列）

`jobs` 表是队列权威。认领、续租与回收见 `backend/internal/repository/jobs.go`，调度见 `backend/internal/service/worker_pool.go`。

### 6.2.3 任务防重与多实例租约

缓存任务入队时按书籍和书源组合获取事务级咨询锁（`pg_advisory_xact_lock`），在同一事务内检查重复任务并入队。

1. **认领**。每个 WorkerPool 使用独立 UUID。通过 `FOR UPDATE SKIP LOCKED` 按创建时间和 ID 选取已到期且允许执行的排队任务，原子写入 `running`、`worker_id`、开始时间和到期时间，递增 `attempts`。达到 32767 次的记录留待人工检查。
2. **续租**。默认租约 2 分钟，按数据库时间计算。心跳周期为租约的三分之一，默认 40 秒，下限 50 毫秒。续租检查任务 ID、运行状态、`worker_id` 和 `attempts`。确认失去所有权后取消执行，其他续租错误记录告警。
3. **巡检**。启动时同步回收并观察一次，随后每 1 分钟巡检。运行中的任务到期、缺少 worker_id，或无到期时间且启动超过 2 小时，均进入回收范围。同机与跨机适用相同条件。
4. **结果**。幂等的 `cleanup_local_book` 任务重新排队并标记 `storage_cleanup_pending`。其他被回收任务转为 `failed` 并标记 `worker_lease_expired`。关闭时取消派生上下文，按关闭期限等待协程退出。

### 6.3 缓存失效矩阵

| 变更 | 失效动作 |
|---|---|
| 书源更新 | 服务端校验正文规则与请求头指纹、字符集、目标 URL 及相关分页边界。客户端按目录书源或覆盖书源版本比对正文 |
| 目录刷新成功 | 更新目录与同步时间。阅读器按逻辑 URL 和覆盖状态检查本机副本 |
| 换源成功 | 更新激活源和进度，阅读器使用书源 ID、书籍版本和正文规则版本区分本机副本 |
| 章节级源覆盖 POST（`POST /override`） | 试抓成功且事务提交后尝试写入目标源缓存（§4.6.5） |
| 章节级源覆盖 DELETE（`DELETE /override`） | 不删除缓存；B 源键保留至 TTL（7 天）自然过期 |
| 替换规则变更 | 服务端重新比对正文指纹，客户端按启用的正文规则版本选择本机副本，展示标题取自目录 |

> 搜索 key 的 user 前缀清理代价高，因此 key 中混入 `sources_version`（用户书源集合的单调版本），书源变更时 `INCR` 即可整体失效。

> 正文缓存（`yreader:cache:content:*`）的失效能力边界（依据实现）：`Cache` 接口仅提供 `Get` / `SetEX`，服务层没有任何删除或扫描调用；Memory 实现仅在 `Get` 时惰性清除过期项，Redis 实现依赖 `SETEX` 的 TTL（`contentCacheTTL` = 7 天）。因此**不存在按 Key 模式扫描清理，也不存在按 Key 集合删除**；正文缓存的所有失效都等价于 TTL 到期，或被同键覆盖写入。

---

## 7. 安全模型

| 面 | 控制 |
|---|---|
| 认证 | 密码 Argon2id（`m=64MiB,t=3,p=2`）；V2 同源 HTTPS 会话 Cookie（`__Host-ylreader_sid`，数据库仅存 SHA-256 摘要，永不落盘明文令牌），配合登录并发/账号/IP 限流预算与恒定时间防枚举校验 |
| CSRF 与切号隔离 | 除 `GET/HEAD/OPTIONS` 外，所有请求（包括登录和注销）均校验 `X-YLReader-CSRF: 1` 与同源 `Origin`，仅当 `Origin` 缺失时核对 `Referer`。受保护请求同时校验账号和设备会话，详见认证约定。 |
| 授权 | 所有查询强制 `user_id = $current_user`；`admin` 仅可管理账号，不跨租户读取书籍。`GET /content` 在读取缓存、对象存储或网络回源前，必须在 Service 首层执行 `books.Get(ctx, pool, user_id, book_id)` 校验归属 |
| 传输 | 主服务原生 TLS 1.2+（支持证书热加载，禁用 Session Tickets）；支持主入口与可选公网入口双监听 |
| SSRF | §3.5；`blocked_private_address` 记安全审计与 Prometheus 指标 |
| 沙箱 | §3.3；生产环境由无网络独立容器 `cmd/sandboxworker` 经 Unix socket 隔离执行，无文件/进程/反射权限 |
| 数据库与运维隔离 | PostgreSQL 双角色最小权限隔离（`ylreader_migrator` vs `ylreader_app`）；`/metrics` 与 `/debug/pprof/*` 仅绑定回环 `OPS_ADDR` |
| 日志 | header/query/cookie/token 一律脱敏，仅记录路由模板路径与安全摘要 |
| 导入 | Legado JSON 仅当数据解析；限制 32 MiB / 5000 源；**导入不执行任何规则**；未知键透传 |
| 密钥 | 环境变量注入；书源 `header` 由应用层 AES-256-GCM 信封加密（`v1:<kid>:<base64(nonce||ct||tag)>`，AAD=`user_id\|source_id`，`YREADER_HEADER_KEY_<KID>`），Repository 读路径透明解密；非 `development` 环境缺失密钥拒绝启动 |
| 反爬合规 | 遵守目标站限流；`User-Agent` 可配置；不实现验证码破解 |

---

## 8. 可观测性

### 8.1 追踪（Trace）

每次书源操作生成 `trace_id`，`StepTrace` 结构：

```json
{"step": 3, "phase": "toc", "mode": "xpath", "expr_sha8": "a1b2c3d4",
 "input_bytes": 48213, "hit": true, "output_items": 812,
 "elapsed_ms": 37, "error_code": null}
```

- 默认只保留摘要与哈希；调试模式（`POST /sources/{id}/debug`）才返回前 512 字节预览。
- 前端调试台按 `trace_id` 回放；正文接口可选返回 `trace_id` 供用户反馈。

`DebugStep`（openapi.yaml）是 API 输出的完整结构；本节字段是同一数据在结构化日志中的简化投影（`step↔index`、`expr_sha8+input_bytes↔input_digest`）。实现时以 `DebugStep` 为准。

### 8.2 指标（Prometheus 命名）

| 指标 | 类型 | 标签 |
|---|---|---|
| `yreader_source_requests_total` | counter | `source_id`,`phase`,`outcome` |
| `yreader_source_request_duration_seconds` | histogram | `phase`（p50/p95/p99） |
| `yreader_sandbox_executions_total` | counter | `outcome`（ok/timeout/error/panic） |
| `yreader_sandbox_duration_seconds` | histogram | — |
| `yreader_ssrf_blocked_total` | counter | `reason`（private/loopback/mapped/nat64/...） |
| `yreader_jobs_total` | counter | `type`,`status` |
| `yreader_progress_conflicts_total` | counter | — |

`/metrics` 仅挂载于回环运维路由 `OpsHandler`（`OPS_ADDR`，默认 `127.0.0.1:9090`，启动时校验必须为回环地址），公开 HTTPS 入口对该路径恒返回 `404`，不纳入 OpenAPI 公开 `operationId`；
`/debug/pprof/*` 仅在 `PPROF_ENABLED=true` 时挂载于 `OpsHandler`，同样不纳入 `operationId`。

### 8.3 日志字段（结构化 JSON）

`ts, level, msg, request_id, trace_id, user_id, source_id, book_id, phase, elapsed_ms, error_code`。
**MUST NOT** 记录正文、Cookie、Authorization、完整 URL query（只记 host + path 模板）。

---

## 9. 性能与容量预算

| 场景 | 目标（p95） | 约束 |
|---|---|---|
| 搜索（10 源并发） | ≤ 3s | 单源 10s 总预算，先返回者优先（SSE 可选） |
| 目录拉取（单源，≤3000 章） | ≤ 2s | 解析 + 归一化 ≤ 300ms/千章 |
| 正文拉取（含 1 次分页） | ≤ 1.5s | 缓存命中 ≤ 100ms |
| 书架列表（500 本） | ≤ 300ms | 走 `v_bookshelf`，单查询 |
| 换源重定位 | ≤ 200ms | Level 2 依赖 trigram 索引 |
| JS 单次 | ≤ 3s（硬上限） | 超时即 504 |
| 单实例内存 | ≤ 512MiB 基线 | 默认最多 4 个并行执行；512MiB 仍须实测，不由 Runtime 数量推导 |

**容量假设**：单用户 ≤ 5000 书源、≤ 5000 本书、单书 ≤ 10000 章；Stage 5 需按此压测。

---

## 10. 阶段映射与交付边界

| 模块 | Stage 4 优先级 | 本契约覆盖 |
|---|---|---|
| M1 书源解析核心 | 最高 | parser / sandbox / fetcher / sources / debug / import-export |
| M2 阅读器与书架 | 次之 | books / chapters / content / progress / switch-source / bookmarks |
| M3 本地书库与外围同步 | 最后 | local books、StorageProvider、jobs、settings；RSS/TTS 延后 |

### 10.1 本地书库（M3a，v1.2 冻结）

**虚拟源（每用户一条）**

- `book_sources` 中固定 `book_source_url = "local://" + user_id`、`book_source_name = "本地书库"`、`book_source_type = 3`、`enabled = true`。
- **必须是 `enabled = true`**：M2c 正文链路会对禁用源直接 400，用 `enabled=false` 做“隐藏”会自断阅读。
- 并发自愈：`EnsureLocalSource` 先查后建，唯一键冲突（23505 on `uq_book_sources_user_url`）时重新查询并返回既有行，保证并发首触发只有一条。
- 隔离：`GET /sources` 与 `GET /search` 一律 `ExcludeLocal=true`（`book_source_type <> 3`）；`SourceRepository.Get` 不过滤，供正文/目录链路内部使用。

**书籍与目录**

- `books.book_type = 'local'`、`books.file_hash = sha256(文件字节)`；`(user_id, file_hash)` 部分唯一索引保证同文件幂等。
- `books.active_source_id = 虚拟源 id` 且 `active_book_url = "local:" + book_id`，两者同时非空以满足 `ck_books_active_source_url_pair`。
- `chapters` 复用同一套表结构，`source_id` 指向虚拟源：
  - 卷名行：`chapter_index = NULL`、`is_volume = true`、`url = "local:{book_id}:volume:{sort_order}"`；
  - 正文行：`url = "local:{book_id}:{chapter_index}"`；
  - `url_hash = sha256(上述内部标识符)`。
- `v_bookshelf.needs_source` 对本地书天然为 `false`（`book_type='online' AND active_source_id IS NULL`）。

**导入与读取**

- 上传协议：`POST /api/v1/books/import`，`application/octet-stream` 原始字节 + query 元数据（`filename`/`title`/`author`），免 multipart 绑定；上限 100 MiB（超出 413）。
- 文件类型判定：**魔数优先**（`PK\x03\x04` → EPUB；UTF-16 BOM → TXT；512B 内无 NUL → TXT），扩展名严格白名单 `.epub` / `.txt`；`.docx` 等含 PK 魔数但不在白名单一律 400。
- `filename` 已由 oapi-codegen 解码，禁止二次 `url.QueryUnescape`；统一把 `\` 归一为 `/` 后取 `path.Base`，拒绝空、`.`、`..` 及含 `/`、`\`、NUL 的结果。
- 文本解码顺序：BOM → UTF-16 → UTF-8 抽样 → GBK → Big5 → ISO-8859-1；正则匹配前统一换行。
- 分章：多种标题正则投票，命中最多且 ≥2 次采信；不足 2 次时 ≤5 万字整本单章、超 5 万字按 5 万字符切块，并写入 `warnings`。
- 落盘：正文按章并发写入 `local/{book_id}/{chapter_index}.txt`（errgroup，8 并发）；任一失败即 `DeletePrefix("local/{book_id}/")` 并回滚事务。清理使用**独立的 `context.Background()` + 30s 超时**，避免业务请求取消后清理被连带取消。
- 正文读取：本地书直接 `StorageProvider.Get`，仅执行用户替换规则与段落标准化；**严禁走 fetcher / parser / Redis**；`trace_id` 显式输出 `null`，`source_id` 为虚拟源 id，`is_overridden=false`。
- 本地书对 `switch-source` 与单章覆盖端点返回 400（`validation_error`）；删除书籍时级联清理 `local/{book_id}/` 前缀。

**明确不在 MVP**（必须返回 `unsupported_rule`，不得静默失败）：

| 能力 | 处理 |
|---|---|
| `webJs` / 浏览器渲染 / `loginUi` | 422 `unsupported_rule`，`feature="webview"` |
| `sourceRegex` 加密书源自动解密 | 422 `unsupported_rule`，`feature="encrypted_source"` |
| 段评 `ruleReview` | 保留字段、不执行（导入导出不丢） |
| RSS / TTS / 阅读统计 | Stage 4 后评估 |

---

## 11. 验收基线（Stage 4/5 直接转测试）

### 11.1 契约测试清单（MUST）

1. **规则语义**：40 条黄金规则（CSS/XPath/JSONPath/正则/`||`/`&&`/`%%`/`##`/`@put`/`@get`/索引语法）与 Legado 行为逐字对齐。
2. **沙箱超时**：`@js:while(true){}` → 3s ± 300ms 返回 `sandbox_timeout`；Runtime 每次新建并丢弃，执行名额回收。
3. **阻塞 I/O 取消**：`java.ajax` 指向 10s 才响应的测试服务器 → 3s 时返回，且服务端连接被关闭。
4. **输出上限**：构造 1.1 MB 字符串 → `sandbox_output_limit`。
5. **Fast-Path 等价**：`{{a+b*c}}` 等 12 条表达式，Fast-Path 与 goja 输出一致。
6. **SSRF 矩阵**：`::ffff:127.0.0.1`、`64:ff9b::7f00:1`、`2002:7f00:1::`、`2001:0::1`、`100.64.0.1`、`198.18.0.1`、`169.254.169.254`、`240.0.0.1`、`0.0.0.0`、`::` → 全部 `blocked_private_address`。
7. **重定向绕过**：`302 → http://127.0.0.1` → 403，且未发出内网请求。
8. **多 IP 回退**：DNS 返回 [坏 IP, 好 IP] → 连接成功（验证不是只试第一个）。
9. **换源三级**：精确/模糊/比例各 3 例；重名章节取最近；`dry_run` 不落库。
10. **进度冲突**：并发两个 `PUT` 同版本 → 一个 200、一个 409，且 409 含双方进度。
11. **JSONB 索引**：10k 行 `EXPLAIN` 断言 `Bitmap Index Scan`；`rules->>` 查询被 Lint 拦截。
12. **导入导出**：1000 条 Legado 书源 round-trip，未知键 100% 保留。
13. **OpenAPI**：`spectral lint` 0 error；生成的 Go client 编译通过。

### 11.2 非功能

- 10 万章目录导入 ≤ 60s；单书 3000 章目录刷新 ≤ 2s。
- 100 并发正文请求，p95 ≤ 1.5s，无 goroutine 泄漏（`goleak`）。
- 沙箱 1000 次执行无内存增长（pprof 对比）。

---

## 12. 决策记录（ADR）

| ADR | 决策 | 理由 | 代价 |
|---|---|---|---|
| ADR-001 | Go 单体 + PG + Redis，不上微服务 | 单人/小团队维护，模块边界靠包约束 | 单进程故障域；Stage 3 加健康检查与优雅退出 |
| ADR-002 | goja 双超时（10s 操作 + 3s JS）+ `ctx` 透传 | `vm.Interrupt` 不能打断阻塞 Native | 桥接层必须处处传 ctx，易漏 |
| ADR-003 | `{{ }}` Fast-Path 仅纯算术，其余 goja | 减少 80% 模板的 JS 开销，语义以 goja 为准 | 需维护等价性测试 |
| ADR-004 | SSRF 在 `DialContext` 解析后按 IP 拨号 | 防 DNS rebinding 与 TOCTOU | 失去 Happy Eyeballs；多 IP 需顺序试拨 |
| ADR-005 | 逻辑书唯一 + 多源映射表 | 支持换源且不产生重复书 | 书名+作者归一化误合并风险，需人工拆分入口 |
| ADR-006 | DB 队列（`SKIP LOCKED`）而非 Redis 队列 | 任务不丢、可审计、事务一致 | 高频轮询增加 DB 负载（已用索引与退避缓解） |
| ADR-007 | 检索列提升 + 规则 JSONB + GIN | 兼容 Legado 全量字段且可检索 | GIN 只服务包含/存在性；复杂查询需表达式索引 |
| ADR-008 | OpenAPI 驱动生成 DTO | 前后端契约单一来源 | 生成代码需纳入 Lint |
| ADR-009 | 章节级源覆盖用独立表 `chapter_source_overrides` 而非 `chapters` 增加列 | 避免污染 `chapters`、支持级联删除语义清晰 | 多一次 JOIN 查询 |
| ADR-010 | 书源 header 采用应用层 AES-256-GCM 信封加密 | 数据库/备份/日志不再含明文凭据；加密在 Service 层完成、Repository 透明解密、engine 不接触密钥 | 密钥管理成本；dry_run 与迁移需显式路径；旧 kid 退役：存量迁移完成后保留 ≥30 天且 `SELECT count(*) FROM book_sources WHERE header->>'__enc' LIKE 'v1:<old_kid>:%'` 为 0 才可移除；密钥丢失：迁移前 pg_dump 快照 + 启动校验至少一个 kid 可解 |
| ADR-011 | 多源缓存预热按「书 + 目标源」独立锁与独立目录 | 同书多源预热可并行，且不污染活跃源目录归属 | 缓存行按 source_id 分裂，需按源清理；锁键 `cache:<book_id>:<source_id>`；`target_source_id` 不落库仅由 payload 解析 |
| ADR-012 | WorkerPool 常驻巡检：启动同步初检，默认每 1 分钟巡检；全部 worker/巡检统一派生 ctx；Shutdown 取消派生 ctx 后双通道 `wg.Wait()` | 跨节点宕机残留任务脱离仅靠重启自愈的局限；消灭停机等待死锁风险；`reaperInterval` 可注入便于测试 | 每节点多一个常驻 goroutine；巡检占用连接，受 `MaxConns` 预算约束 |
| ADR-013（正式裁定，批准日期 2026-11-11） | 废弃 `chapter_cache` 物理表（**方案 A**）：正文缓存统一由 `pkg/cache` 的 Redis / 内存实现承载，本地书正文由 `StorageProvider` 承载 | 该表自 M2c 起无任何写入路径，契约与实现长期分叉（DEF-CODE-09）；保留表将引入第二套缓存与一致性成本 | A1 仅做契约文本修订；A2 物理清理（`DROP TABLE IF EXISTS chapter_cache;`）需单独授权，且禁止在任何持久库预演；缓存容量与清理责任完全落在 Redis/内存的 TTL 机制（无主动删除、无前缀扫描） |
| ADR-014 | `relocate_fuzzy` 采用 `normalized_title % p_normalized_title` 前置谓词 + `similarity(...) >= p_threshold` 二次过滤 | `%` 是 GIN（`ix_chapters_title_trgm`）被规划器采用的必要条件；`%` 默认阈值 0.3 是相似度下限，候选集 ⊇ `similarity >= p_threshold` 结果集，二次过滤保持 0.6 精度不变 | 宽窗口下 GIN 成为最优路径；默认 ±100 窗口只有约 200 行，规划器仍可能优先选 `(book_id, source_id, chapter_index)` 唯一索引（两者均不走 Seq Scan，GIN 的价值在宽窗口与大目录回退）。硬约束：**对每次调用**，运行环境必须保证 `pg_trgm.similarity_threshold <= p_threshold`（当前生产固定 `p_threshold=0.6`，默认 GUC `0.3 ≤ 0.6`）；若调用者传入更低 `p_threshold`，必须同步确认 GUC 不高于该值，否则 `%` 前置谓词提前截断候选集，语义等价失效。 |

### ADR-022：书籍简介回填与换源扫描（2026-11-24）

书籍详情 GET 仍读取已保存的数据。用户显式重新加载且在线书简介为空时，PATCH `refresh_intro` 使用当前源详情规则和已有安全抓取器，按书籍版本保存非空简介。缺少规则或规则无匹配时返回原书籍，已有简介不被覆盖。抓取不占用写事务。

换源继续使用并发搜索的 NDJSON 响应。`scan=true` 增加逐源探测进度，结果随每个源完成即推送，浏览器断开时取消剩余探测。候选的目录地址来自源规则或已有书籍抓取地址，通过备用源绑定保存独立目录地址。默认 JSON 响应和默认流式事件兼容既有客户端。

### 12.1 ADR-013 架构决策：废弃 `chapter_cache` 物理表（方案 A）

- **状态**：已在 V2 基线（`v2_001_initial.sql` / [docs/schema.sql](schema.sql)）彻底落实；V2 数据库从未创建 `chapter_cache` 物理表。
- **决策**：正文缓存统一由 `pkg/cache`（Valkey / 内存，key `yreader:cache:content:<book_id>:<source_id>:<chapter_index>`，TTL 7 天）承载，本地书正文由 `StorageProvider` 承载；不再维护双套缓存。

### 12.2 V2 架构演进补充记录（ADR-017 – ADR-023）

- **ADR-017（版本化数据库迁移，V2 演进）**：V2 统一使用 `backend/internal/migration/v2_001_initial.sql` 与 `cmd/migrator schema-v2 check|up`；借助事务、咨询锁与校验和账本验证完整性，拒绝接管非空未知库，应用运行期不自动迁移。
- **ADR-018（同步导入预算与超时）**：本地书导入默认超时 90s（`LOCAL_IMPORT_TIMEOUT` 可配 `1s–10m`），超时返回 `504/import_timeout` 与 `Retry-After: 10`，V2 启用有界暂存信号量控制临时盘峰值。
- **ADR-019（V2 Format 2 加密备份与恢复）**。生产 `cmd/backup` 通过 `AppBackup` 与 `AppRestore` 处理 Format 2。独立归档密钥文件包含 32 个随机原始字节。归档流使用 AES-256-GCM 分帧认证，检查帧顺序与结束标记。书源 header 密钥环和配套书库快照、清单需另行保管。维护租约、目标实例和恢复条件见 [备份恢复手册](../release/v2/BACKUP-RECOVERY.md)。
- **ADR-020 / ADR-021（沙箱资源边界与无网络隔离 Worker）**：不再复用可变 goja Runtime，单次执行有界输入/输出与并发预算；生产环境强制通过无网络容器 `cmd/sandboxworker` 经私有 Unix socket 隔离执行，出网请求由主进程 SSRF 代理转发。
- **ADR-022（书籍简介回填与换源扫描）**：`PATCH /books/{id}` 支持 `refresh_intro` 在简介为空时按书籍版本回填简介（不覆盖已有简介、不占用写事务）；并发搜索支持 NDJSON `scan=true` 逐源流式探测并在客户端断开时及时取消。
- **ADR-023（纯 V2 浏览器会话认证与遗留清理）**：移除所有 V1 JWT Bearer 认证、V1 迁移路径与历史服务端模式；`cmd/server` 仅运行 V2 同源 HTTPS Cookie 会话模型，详见 [docs/v2/requirements.md](v2/requirements.md)。

---

## 13. 风险与持续关注项

| # | 风险 | 缓解 |
|---|---|---|
| R1 | Legado 规则边角语义（`$n` 非正则分组、`getStringList` 按 `\n` 切分、`Entities.unescape`）实现偏差 | 持续扩充黄金测试集与回归测试 |
| R2 | goja 与 Rhino 的 JS 差异（ES 版本、`importClass`） | 白名单桥接 + 明确 `422 unsupported_rule` |
| R3 | trigram 模糊匹配对「第1章」类同质标题失效 | 距离窗口 + 同分取最近 + 允许手动选章 |
| R4 | 书源 header 凭据保护 | 已闭环：应用层 AES-256-GCM 信封加密 + `YREADER_HEADER_KEY_<KID>` 轮换（ADR-010） |
| R5 | `rules` JSONB 被误用于非索引检索 | §4.3 规范与查询审查 |
| R6 | 双份 OpenAPI 规范维护成本 | V2 契约以 `openapi-v2-candidate.yaml` 为准，后续计划合并 `openapi.yaml` 消除冗余 |
