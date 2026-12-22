# V2 installation engineering maintenance

Use **one installation source**: `release/v2/install/` and the explicit input mapping of `scripts/release/package-install.py`. The selected shared assets stay at their mapped paths. Do not apply the old PR #3 overlay on this tree and do not copy this candidate over the public RC.2 archive. The independently accepted R1 archive remains the reference, not a new public deliverable.

Run the bounded offline maintenance regression from a clean, independently reviewed, single-parent candidate checkout:

```bash
python3 scripts/release/test-install.py \
  --commit "$REVIEWED_CANDIDATE_COMMIT" \
  --tree "$REVIEWED_CANDIDATE_TREE" \
  --frozen-dir "$PRIVATE_R1_ARTIFACT_DIRECTORY"
```

The last directory contains exactly the original ZIP, IMAGE-IDENTITIES.json, RELEASE-NOTES.md and SHA256SUMS. Use the full approved IDs, not values picked from an unreviewed workspace. Requires Python 3, Git, Bash and Docker Compose. Compose only renders with a nonexistent daemon socket; collision and chain-refusal entry-point tests use a synthetic Docker boundary. No container startup, pulls, real address bind, DNS lookup, or external resource is required. The suite checks the canonical archive and sidecars, source/mode/identity guards, the relevant Origin rules, detailed IP inventory, saved selectors and gateway priorities, subnet conflict, and installer/maintenance refusals. It is not the full historical matrix or a dynamic gate.

The accepted LAN-only dynamic evidence is valid only for the byte-identical R1 payload. Default source-egress route persistence does not qualify native HTTPS book-source requests. Public forwarding, simulated WAN, cold start, upgrades and recovery retain their separate qualification boundaries. No changes to the package input list, CI workflows, product runtime, or branch rules are implied by this test entry point.

For a future ordinary merge, compare the actually reviewed PR head against its exact frozen sole parent, record all parents and the resulting merge Tree, and compare the full mapped source and archive metadata against the approved candidate. Do not loosen the current single-parent assembly guard to make a merge commit pass. A change to post-merge assembly admission must be independently reviewed first.
