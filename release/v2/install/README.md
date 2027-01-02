# YLReader V2 Installation Engineering

This directory contains the reproducible **YLReader v2.0.11** installation payload and lock files.

- **Builder & Verifier**: `scripts/release/package-install.py` (`build` / `verify` for single-parent candidate commits; `verify-release` for official merged release tags) builds and verifies a canonical `ZIP_STORED` archive with fixed metadata, flat sorted members (23 locked payload files + inner `SHA256SUMS` = 24 members), and an outer `SHA256SUMS` covering the 5 public release assets (`YLReader-v2.0.11-linux-amd64-install.zip`, `ylreader-install.py`, `IMAGE-IDENTITIES.json`, `RELEASE-NOTES.md`, `SHA256SUMS`).
- **Platform Modes**:
  - **Modern mode** (Debian / PVE LXC Debian with Docker Engine ≥ 28.0 / API ≥ 1.48 and Compose ≥ 2.33.1): uses `compose.yaml` + optional `compose.public.yaml` + optional `compose.source-egress.yaml`. Preserves byte-for-byte compatibility with `v2.0.0-rc.8–rc.15` for zero-argument `ylreader-install.py --upgrade` and `upgrade.py --rollback`.
  - **Compat mode** (Synology DSM 7.2 / 7.4+ with Docker Engine ≥ 24.0.2 / API ≥ 1.43 and Compose ≥ 2.20.0, e.g. SA6400 `v2.20.1-6047-g6817716`): automatically selected by `setup.py` via `YLREADER_V2_COMPAT_MODE=compat`, using `compose.compat.yaml` + `compose.source-egress-compat.yaml` (or `compose.edge-compat.yaml`) + optional `compose.public.yaml` while preserving PG/Valkey internal-network isolation and no-network Worker sandboxes.
  - **Synology Container Manager GUI**: standalone GUI project template lives in `deploy/synology/`.
- **Image Identities**: `locks/image-identities.json` records the verified `linux/amd64` App, Worker, PostgreSQL 16.16, and Valkey 8.1.13 immutable digests promoted via `skopeo copy --preserve-digests`.
