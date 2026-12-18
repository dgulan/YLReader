# YLReader v2 platform compatibility review candidate (linux/amd64)

Not RC.2 or production ready. The four images are the exact RC.1 manifests in IMAGE-IDENTITIES.json. This package changes deployment tooling, not the image build or database.

Use a trusted local Docker CLI/daemon, Compose v2, Python 3 and OpenSSL. Verify the candidate archive digest against the separately reviewed value, not the RC.1 digest. Use a new project name and dedicated directory, free RFC1918 subnet and loopback port, with a 0600 configuration outside the package based on env.example. Preserve six distinct secrets. Do not share rendered Compose or full Docker inspect output. Existing RC.1 resources and secrets must stay untouched.

Supply a trusted chain, CA and a noninteractive key readable by container UID/GID 10001. SANs must match the exact HTTPS origin and loopback readiness IP. Configure the origin without a trailing slash. Do not disable certificate, Host or Origin checks.

    python3 preflight.py --archive "$ZIP" --sha256 "$SHA" --env-file "$ENV_FILE" --project-name "$PROJECT" --profile standard --check-loaded

For an alternate system-installed Docker CLI, pass its trusted absolute path via --docker-cli. The preflight never pulls or starts containers. On an authorized test host only, obtain the four fixed image references in IMAGE-IDENTITIES.json via official Docker. The legacy image check avoids --platform and compares the exact single-platform repository digest, config ID, OS/architecture and ordered DiffIDs. That change alone does not admit an older host.

- Debian KVM/modern Linux: standard profile retains both one-CPU Worker quotas, existing PIDs, memory/swap, separate IPC and no Worker network. Use the complete compose.yaml. Never merge it with the CPUSet configuration.
- Debian LXC: use the same standard files only when actual inherited controls support them. The observed RC.1 4 GiB field pass is not a new candidate pass.
- CPUSet profile: supplemental affinity only; the fixed RC.1 Worker also requires finite CFS quota, memory/swap, PIDs and private cgroup v2. A quota-less test on real Docker was rejected by both Workers. Use --profile cpuset --worker-cpus A,B, and identical WORKER1_CPU/WORKER2_CPU values at Compose invocation with compose.cpuset.yaml. Affinity is not CPU reservation.
- Observed SA6400: blocked for deployment. PIDs and CFS unavailable, cgroup v1 is not the fixed Worker runtime ABI, and Docker 24 loopback network exposure is not qualified. No local-library-only profile is shipped.
- 2 GiB: not qualified. Keep the standard-capacity gate pending representative peak and recovery tests.

Only after a loaded preflight pass and separate test authorization:

    docker compose --project-name "$PROJECT" --env-file "$ENV_FILE" -f compose.yaml up -d --wait --no-build --pull never

Check two successful initialization exits and five running/healthy services. Verify all caps, independent Worker IPC and no network. Manual-update labels cover Watchtower; exclude the project in any other updater. This profile preserves loopback-only HTTPS and default no-masquerade; it does not claim arbitrary external book-source access. See FIELD-AND-ROLLBACK.md.

See SOURCE-MIGRATION.md for the V1 author-rule migration and the evidence needed for SOURCE-01.
