# NET-DEFAULT-01 R1 · Static installer source candidate

**STATIC CANDIDATE — NOT INSTALL QUALIFIED / DO NOT MERGE.** This directory is an isolated review overlay, not a release asset, not the active installer, and not an upgrade route. It does not change published RC.2 or its installation instructions.

The proposal defaults to LAN HTTPS and App-only source egress. A separate public HTTPS listener is enabled only when a public IPv4 Origin, port-forward target, trusted certificate, and network boundary are configured. Users may explicitly select LAN-only and/or disable source egress. No router, firewall, NAT, Docker daemon, application runtime, or trust policy is changed by this patch. Binding to a LAN address alone is not an access-control boundary.

## Reproduce the reviewed source (do not install)
1. Obtain the official [RC.2 installation ZIP](https://github.com/dgulan/YLReader/releases/download/v2.0.0-rc.2/YLReader-v2.0.0-rc.2-linux-amd64-install.zip), **21,607 bytes**, SHA-256 `5cd6fae75d42147b4b5d7dc4bc1490a779515c5bc0319d7cdab78669fbb4110c`. Verify its external digest first, then extract to a disposable directory and verify its original `SHA256SUMS`.
2. Set `REVIEW_DIR` to the absolute path of this directory and `UNPACKED` to the disposable directory. Use official Git to check/apply the patch, then validate the new member checksums and run the targeted offline test. The patch is a source overlay relative to the existing **public archive**, not to main's `release/v2/compose.yaml`. No other inputs are required.
   ```sh
   (
     cd "$UNPACKED"
     sha256sum -c SHA256SUMS &&
       git apply --check "$REVIEW_DIR/rc2-to-net-default-r1.patch" &&
       git apply "$REVIEW_DIR/rc2-to-net-default-r1.patch" &&
       sha256sum -c SHA256SUMS &&
       python3 "$REVIEW_DIR/test-lan-origin.py" preflight.py
   )
   ```
3. To verify reversibility in the same disposable directory: `git apply --reverse --check` and `git apply --reverse` using the same patch path, then validate the original `SHA256SUMS`.

The installer patch contains exactly the reviewed R1 package member changes; the four pinned image identities and PostgreSQL bootstrap bytes are inherited from the public archive. R1 aligns the LAN DNS suffix check with the frozen App's `browserAuthority` check: numeric or `0x`-prefixed final DNS labels are refused. Only candidate source, checksums, and a synthetic test are published. No installation ZIP, runtime artifact, or private evidence is included.

## Evidence boundaries
- Static Compose rendering and local certificate checks are not a deployment. Existing V2 CI remains unchanged and does not exercise a real installation of this overlay.
- **NOT_RUN:** independent LAN client and boundary checks; real App-only HTTPS source search, shutoff and rebuild; isolated WAN forwarding and login/reading/progress; independently authorized real public IPv4 witness. No host reboot qualification. Preserve `LAN_PARTIAL / EGRESS_DELIVERY_BLOCKED / WAN_NAT_NOT_RUN / WAN_E2E_NOT_RUN / NOT_GA_READY`.
- Existing cold same-domain cover/search contention and assisted-only Firefox PWA rollback evidence remain scoped. This PR must remain **Draft** pending independent review, dynamic qualification, and separate authorization.
