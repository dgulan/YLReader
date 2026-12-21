# YLReader v2 installation candidate (E-01)

**NOT RELEASE READY; linux/amd64 only.** No approved registry digests or deployment authorization. Do not use the old v1 workflows, images, Compose or volumes. Real Debian and Synology installation, approved public book-source access, 2/4 GiB capacity, and Safari UAT remain distinct gates.

## Before install

- Debian: supported Docker Engine and Compose v2 plugin. Synology: supported amd64 Container Manager with equivalent Compose behavior (including init dependency conditions, IPC, tmpfs, limits and host loopback binding). Prefer Compose CLI with explicit project name and .env; if the UI drops any constraints, stop. DSM reverse proxy and platform capacities require site verification.
- Choose a new private directory and a unique project name. Use entirely new PostgreSQL, Valkey, storage and IPC volumes with no existing or nonempty incompatible database. Never clear a database to make install pass. v1 cannot be upgraded in place or restored into v2; retain all prior volumes and archives, intact.
- Verify approved source/artifact identity, archive SHA256, four preloaded image identities and linux/amd64 platform. Expected names: ghcr.io/dgulan/ylreader and ghcr.io/dgulan/ylreader-worker; separate PG16/Valkey8. A local config ID and archive SHA256 are not registry OCI manifest digests. Pin published images only to authorized immutable repository@manifest digests when available; in local trials require exact IDs or verify the local tag's ID. This Compose never pulls.
- Measure actual storage, file count, scratch, host RAM, and throughput. App, PG, Valkey and both Workers have combined 2,240 MiB memory ceilings, excluding host/engine overhead; neither 2 GiB nor 4 GiB field capacity is implied. Pick an unused RFC1918 subnet, distinct PG/Valkey IPs in it and an unused loopback HTTPS port. Keep the default two independent networkless Workers and no PG/Valkey host ports. Do not loosen SSRF/DNS/TLS to obtain external access.

## Credentials and TLS

Create .env from the example using umask 077; keep it mode 0600. Do not share Docker rights or echo rendered environment/configuration. Use unique random URL-safe DB/Valkey credentials of at least 24 characters (letters, digits, underscore, hyphen). Supply a unique strong seed password; use a separate valid Base64-encoded 32-byte book-source header key and retain it independently for recovery. Admins with access to the Docker daemon can inspect environment values. The App connects using the restricted app role; maintenance alone uses migrator credentials.

Set YLREADER_V2_ORIGIN to the exact external HTTPS scheme, host and optional port, with no path. The TLS directory provides fullchain.pem, key.pem and ca.pem: the readiness probe verifies trust and certificate SAN IP:127.0.0.1. Protect the key while allowing container UID/GID 10001 to read it. Keep the host binding at 127.0.0.1. An independently approved same-host reverse proxy can connect to the local HTTPS listener with certificate verification and exact original Host; do not disable TLS checks or treat HTTP as secure via forwarding headers. Preserve same-origin cookies and CSRF behavior. Disable shared caching of private routes and unnecessary response buffering for streaming; verify upload/stream timeout boundaries. Do not expose operations endpoints. No LAN route is opened by this template.

## Start (only on a separately approved host)

Keep bootstrap-postgres.sh byte-identical and readable by the PG container (0444 or 0644; no secrets in that file). It only initializes role permissions on a new PostgreSQL volume. The short permissions helper only manages this instance's new dedicated volumes.

    docker compose --project-name PROJECT_UNIQUE --env-file .env -f compose.yaml config -q
    docker compose --project-name PROJECT_UNIQUE --env-file .env -f compose.yaml up -d --wait --no-build --pull never
    docker compose --project-name PROJECT_UNIQUE --env-file .env -f compose.yaml ps

Before any authorized traffic switch, verify successful migration, App HTTPS readiness, private dependency listeners, two isolated Workers and correct first account/session. Stop the new project on failure and preserve its evidence and volumes. Never clear a pending marker, database or Valkey to force startup.

## Backup, recovery and rollback

See BACKUP-RECOVERY.md for Format 2 application archive and matching independent LocalFS library, snapshot identity, restore preflight and CLI. Back up before upgrade, retain previous verified artifacts, and qualify a same-version restore into separate resources first. Do not run an old binary against the upgraded database or roll back only Valkey. If cutover has not occurred, stop only the new project without removing volumes. After cutover, isolate new writes, preserve new and old instances and decide which verified data cut to restore before traffic changes; reverting to an earlier cut does not retain later writes. Only separately authorized operators may switch traffic.
