# YLReader V2 安装后维护手册（`v2.0.0`）

## 1. 运维原则

- **固定解包目录操作**：始终在当前版本对应的安装解包目录（全新安装默认 `/opt/ylreader-v2-install`，从 RC 原地升级至 `v2.0.0` 为 `/opt/ylreader-v2.0.0-install`）执行维护脚本，不要手工混拼 Compose 文件或覆盖原 `.env`。
- **保护 6 个持久化数据卷**：`pg`、`cache`、`storage`、`cover_cache`、`ipc1`、`ipc2`。严禁通过删卷或重跑初始化脚本解决登录、证书或网络问题。
- **跨进程互斥锁**：`install-fresh.sh`、`upgrade.py` 与变更类 `maintain.sh` 共享项目级 `flock` 锁；若存在未完成的 `.upgrade-state.json`，变更类维护操作会被拒绝，需先续跑升级或执行 `--rollback`。

---

## 2. 日常状态、诊断与启停

以下示例使用默认路径（自定义安装请替换为实际项目名与 `.env` 路径）：

```bash
INSTALL_DIR=/opt/ylreader-v2-install
PROJECT=ylreader-v2
CONFIG=/opt/ylreader-v2-config/.env

# 查看服务状态与完整只读诊断（含 23 项包文件校验、Compose 链、健康态、重启计数与 OOM 标记）
bash "$INSTALL_DIR/maintain.sh" "$PROJECT" "$CONFIG" status
bash "$INSTALL_DIR/maintain.sh" "$PROJECT" "$CONFIG" diagnose

# 单独启停或重建 App
bash "$INSTALL_DIR/maintain.sh" "$PROJECT" "$CONFIG" stop-app
bash "$INSTALL_DIR/maintain.sh" "$PROJECT" "$CONFIG" start-app
bash "$INSTALL_DIR/maintain.sh" "$PROJECT" "$CONFIG" recreate-app

# 按序启停全部常驻服务（pg → valkey → worker1/worker2 → app）
bash "$INSTALL_DIR/maintain.sh" "$PROJECT" "$CONFIG" stop
bash "$INSTALL_DIR/maintain.sh" "$PROJECT" "$CONFIG" start
```

> 群晖 Container Manager GUI 部署用户可直接在 DSM **Container Manager → 项目 → `ylreader-v2`** 中执行停止、启动、清理并重新构建操作，详见 [deploy/synology/README.md](../../deploy/synology/README.md)。

---

## 3. 账号、初始化密码与 TLS 证书

- **Seed 仅用于首次建库**：`.env` 中的 `YLREADER_SEED_USER` / `YLREADER_SEED_PASSWORD` 仅在空库首次启动时创建初始管理员；用户在页面改名或改密后，数据库即为唯一权威，不要把新密码写回 `.env`，重启/升级也不会用旧 seed 覆盖账号。
- **证书与信任**：局域网默认自动签发私有 CA（825 天叶证书）与可选公网私有 CA（397 天叶证书），私钥位于 `private-ca/`（`0700`/`0600`，不挂载进容器），挂载目录 `lan-tls/` 权限为 `0750`、文件 `0640` 且属组 `10001`。客户端务必手动导入并信任 `ca.pem`，禁止通过关闭 HTTPS 证书校验绕过告警。
- **PWA 更新**：版本升级后若手机主屏幕 PWA 仍停留在旧版前端壳层，彻底上滑关闭 PWA 并重新打开即可让新 Service Worker 生效，无需清空站点数据或 Cookie。

---

## 4. 原地升级、回退与 Format 2 灾备恢复

### 同代原地升级与回退

从 `v2.0.0-rc.8–rc.15`（或后续同代 `v2.0.x` 补丁）升级时，先完成备份与外层 `SHA256SUMS` 校验，再运行：

```bash
python3 -B ylreader-install.py --upgrade
```

升级工具仅替换 App / Worker 镜像并保留原配置备份（`.env.pre-upgrade-*.bak`）。如需回退，直接执行升级工具输出的精确 `python3 -B .../upgrade.py --rollback ...` 命令（回退仅恢复 App/Worker 与配置，不回滚业务数据）。

### Format 2 加密备份与恢复

完整步骤见 [release/v2/BACKUP-RECOVERY.md](../../release/v2/BACKUP-RECOVERY.md)：
1. 在同一维护切面停写并导出经认证加密的 Format 2 应用归档（默认 `--max-stage-bytes` 为 4 GiB）及配对书库副本/清单；
2. 恢复时务必使用独立空目标（全新项目名与空数据卷），通过 `v2-inspect` 与空库恢复校验后再切换流量。

---

## 5. 问题反馈脱敏规范

提交 Issue 或日志前，请务必删除：所有密码、Cookie、Session Token、`YLREADER_HEADER_KEY`、公网地址、私人书源 URL 与完整 `.env` 内容；仅保留版本号、`maintain.sh diagnose` 输出、HTTP 状态码、错误摘要与复现步骤。
