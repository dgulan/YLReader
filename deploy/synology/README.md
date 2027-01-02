# YLReader V2 · 群晖 DSM Container Manager GUI 部署指南

本模板专为 **Synology DSM 7.2 / 7.4+（实测对齐 SA6400 DSM 7.4.1 / Docker 24.0.2 / Compose v2.20.1）** 定制，无需降级安全隔离，完整保留 PostgreSQL 私网隔离、无网络 Worker 沙箱、只读根文件系统与非 root 运行。

> 若希望使用全自动校验与原地升级/回退工具，也可以在群晖 SSH（`sudo -i`）中直接运行官方发布页的 `python3 -B ylreader-install.py` 一键安装向导（已原生兼容 Docker 24.0.2 / Compose v2.20.1）。

---

## 一、准备项目目录（推荐 1 分钟自动初始化）

1. 在群晖 **File Station** 中新建共享目录：`/volume1/docker/ylreader`。
2. 将本目录的 4 个文件放到 `/volume1/docker/ylreader/`：
   - `docker-compose.yml`
   - `bootstrap-postgres.sh`
   - `init-synology.sh`
   - `.env.example`（参考用）
3. 通过 SSH 登录群晖（或使用 DSM「任务计划」以 `root` 运行一次），生成 `.env` 强随机密钥与局域网 HTTPS 证书：

```bash
cd /volume1/docker/ylreader
sudo bash init-synology.sh 192.168.1.10 18443
```
*(请将 `192.168.1.10` 替换为你的群晖 NAS 局域网 IPv4，端口默认 `18443`。)*

> 如不使用 `init-synology.sh`，可复制 `.env.example` 为 `.env`（`chmod 600 .env`），填写 6 个独立强密钥并将你的 `fullchain.pem`、`key.pem`、`ca.pem` 放入 `./tls`（执行 `chown :10001 tls tls/* && chmod 750 tls && chmod 640 tls/*`）。

---

## 二、在 Container Manager GUI 导入项目

1. 打开 DSM **Container Manager** → 左侧 **项目** → 点击 **新增**。
2. **项目名称**：输入 `ylreader-v2`。
3. **路径**：选择 `/volume1/docker/ylreader`（Container Manager 会自动检测到目录中已有的 `docker-compose.yml` 并选择「使用现有 docker-compose.yml」）。
4. 点击 **下一步** → **完成**，等待拉取镜像并按序启动 `pg` → `permissions` → `migrate` → `valkey` / `valkey-cache` / `worker1` / `worker2` → `app`。
5. 在 **容器** 列表确认 `app`、`pg`、`valkey`、`valkey-cache`、`worker1`、`worker2` 为运行中（`migrate`、`permissions` 执行完毕自动退出码 `0` 属正常）。

---

### 确认改名权限

模板默认使用 `v2.0.11` 固定摘要镜像，支持 `YLREADER_V2_FRESH_USERNAME_ACL=1`，首次空库初始化事务会自动授予应用角色 `UPDATE (username)`（重跑迁移不会恢复管理员撤销的授权）。若你从 `v2.0.0` 升级或已有实例需要显式开启/关闭改名权限，可按以下步骤执行：

在项目目录运行以下命令，核对输出的实例 UUID 和项目记录或首次迁移日志。若不一致、未完成初始化或处于恢复状态，停止操作。将第二条命令的占位符替换为核对过的 UUID。需要撤销时将 `username-acl-enable` 换为 `username-acl-disable`，其余参数不变。

```bash
sudo docker compose -p ylreader-v2 run --rm --no-deps -T migrate schema-v2 check
sudo docker compose -p ylreader-v2 run --rm --no-deps -T migrate schema-v2 username-acl-enable --instance='已核对的UUID' --production-confirm-db=ylreader_v2
```

如果旧初始化脚本失败，PostgreSQL 不会在非空数据目录重放脚本。先保留卷并核实初始化状态，禁止删除卷后重试。

## 三、登录与客户端证书信任

1. 在 SSH 终端查看随机生成的初始 `admin` 密码（勿复制到聊天或日志）：
   ```bash
   sudo grep '^YLREADER_SEED_PASSWORD=' /volume1/docker/ylreader/.env
   ```
2. 从 File Station 下载 `/volume1/docker/ylreader/tls/ca.pem` 到手机/电脑并安装信任：
   - **iPhone / iPad**：安装描述文件后，务必前往「设置 → 通用 → 关于本机 → 证书信任设置」开启对 `YLReader Private LAN CA` 的完全信任。
   - **Android / macOS / Windows**：将 `ca.pem` 导入系统/浏览器受信任根证书颁发机构。
3. 打开 `https://<你的NAS局域网IP>:18443` 使用 `admin` 登录，并在「设置 → 账号」修改密码。

---

## 四、升级与网段冲突排查

**禁止使用「清理」、删除项目或带 `-v` 的下线命令升级。** 模板的具名卷由项目管理。先验证可恢复的 Format 2 备份，另存原版本、配置、密钥、证书和项目卷清单。只在目标版本明确支持原地升级时继续。保持原目录、项目名称和卷映射，核对镜像摘要并同步更新 App 与 Worker。在原项目目录执行以下命令，每一步成功再继续。

```bash
sudo docker compose -p ylreader-v2 config --quiet
sudo docker compose -p ylreader-v2 pull app worker1 worker2
sudo docker compose -p ylreader-v2 stop app worker1 worker2
sudo docker compose -p ylreader-v2 up -d
sudo docker compose -p ylreader-v2 ps -a
```

确认迁移与权限容器退出码为 0、应用健康、原账号和本地书可读。失败时保留卷和日志，按该版恢复说明处理。只有确认数据库兼容才可回切镜像。

- **网段冲突**：如果 NAS 已有 `172.30.88.0/24` 或 `172.30.89.0/24` 网段，在 `.env` 中将 `YLREADER_V2_SUBNET`、`YLREADER_V2_PG_IP`、`YLREADER_V2_VALKEY_IP`、`YLREADER_V2_VALKEY_CACHE_IP`、`YLREADER_V2_EGRESS_SUBNET` 调整为其他空闲网段后重建项目。
