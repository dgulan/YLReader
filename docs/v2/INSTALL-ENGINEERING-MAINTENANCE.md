# YLReader V2 安装工程维护说明（`v2.0.0`）

## 1. 单一安装源与打包契约

`release/v2/install/` 是 YLReader V2 官方安装资产的唯一源，由标准库打包器 [scripts/release/package-install.py](../../scripts/release/package-install.py) 确定性组装并校验：

- **归档格式**：`ZIP_STORED`（不依赖宿主机压缩实现）、平铺排序文件名、固定时间戳、规范 Unix 权限（仅 `install-fresh.sh` 与 `maintain.sh` 具备 `0755` 执行位，其余均为 `0644`）。
- **锁定成员（23 项载荷 + 内层 `SHA256SUMS` = 24 项）**：
  - 载荷哈希锁登记于 [release/v2/install/locks/payload-sha256.tsv](../../release/v2/install/locks/payload-sha256.tsv)；
  - 固定运行镜像摘要登记于 [release/v2/install/locks/image-identities.json](../../release/v2/install/locks/image-identities.json)；
  - 外部发布五件资产：`YLReader-v2.0.0-linux-amd64-install.zip`、`ylreader-install.py`、`IMAGE-IDENTITIES.json`、`RELEASE-NOTES.md`、`SHA256SUMS`。
- **双模式 Compose 链**：
  - 现代模式（Debian / PVE LXC Debian，Docker Engine ≥ 28.0 API ≥ 1.48、Compose ≥ 2.33.1）：`compose.yaml` + 可选 `compose.public.yaml` + 可选 `compose.source-egress.yaml`；
  - 兼容模式（群晖 DSM 7.2/7.4+ 等 Docker 24.0.2 API ≥ 1.43、Compose ≥ 2.20.0）：`compose.compat.yaml` + `compose.source-egress-compat.yaml`（或 `compose.edge-compat.yaml`）+ 可选 `compose.public.yaml`，由 `setup.py` 自动识别并写入 `YLREADER_V2_COMPAT_MODE=compat`。
- **群晖 GUI 独立模板**：位于 [deploy/synology/](../../deploy/synology/README.md)，供 Container Manager 图形界面直接导入。

---

## 2. 离线构建与回归测试命令

构建候选发布提交（单父提交，父提交须精确等于 `package-install.py` 中的 `BASE`）后，在干净工作区执行：

```bash
# 1. 构建并校验 5 件确定性安装资产（输出目录须在仓库外）
python3 -B scripts/release/package-install.py build \
  --repo /path/to/YLReader-Dev \
  --commit "$CANDIDATE_COMMIT" \
  --tree "$CANDIDATE_TREE" \
  --output "$OUTPUT_DIR"

python3 -B scripts/release/package-install.py verify \
  --repo /path/to/YLReader-Dev \
  --commit "$CANDIDATE_COMMIT" \
  --tree "$CANDIDATE_TREE" \
  --output "$OUTPUT_DIR"

# 2. 运行离线打包、引导器、安装向导与升级/回退全量回归
TMPDIR=/var/tmp python3 -OB scripts/release/test-install.py \
  --commit "$CANDIDATE_COMMIT" \
  --tree "$CANDIDATE_TREE" \
  --frozen-dir "$OUTPUT_DIR" \
  --expected-sha256 "$ZIP_SHA256" \
  --expected-size "$ZIP_BYTES"

TMPDIR=/var/tmp python3 -B scripts/release/test-setup.py
TMPDIR=/var/tmp python3 -B scripts/release/test-upgrade.py
```

> 运行 Python 打包或测试脚本时务必带 `-B` 参数，避免在 `release/v2/install/payload/` 生成 `__pycache__` 触发多余输入文件拒绝门禁。

---

## 3. 发布与合入纪律

- 禁止重建已验证的公开镜像摘要；镜像晋升统一通过 `skopeo copy --preserve-digests` 从离线验证后的 OCI 归档推送至 GHCR 并执行匿名读回核验。
- 不得为绕过检查而放宽 `package-install.py` 的单父提交与载荷白名单门禁；新增产品变更须先合入 `main` 并经 CI 全绿后，再基于新的冻结源提交创建发布提交。
