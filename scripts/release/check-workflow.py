#!/usr/bin/env python3
"""Static, read-only validation of the sole v2 CI workflow. No remote actions are executed."""
import argparse
from copy import deepcopy
from pathlib import Path
import re
import sys

try:
    import yaml
except ImportError:
    sys.exit("PyYAML is required for local structural validation; no fallback or automatic install")

ROOT = Path(__file__).resolve().parents[2]
PATH = ROOT / ".github/workflows"
REQUIRED_RUNS = [
    "python3 scripts/release/check-workflow.py",
    "dependency-preparation",
    "bash scripts/release/ci-v2.sh api",
    "bash scripts/release/ci-v2.sh go",
    "bash scripts/release/ci-v2.sh frontend",
    "bash scripts/release/ci-v2.sh compose",
    "bash scripts/release/ci-v2.sh layout",
]
EXPECTED_ACTIONS = ["actions/checkout@11d5960a326750d5838078e36cf38b85af677262", "actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff", "actions/setup-node@49933ea5288caeca8642d1e84afbd3f7d6820020"]


class WorkflowError(ValueError):
    pass


class UniqueLoader(yaml.SafeLoader):
    """Reject ambiguous duplicate keys before contract checking."""

    def construct_mapping(self, node, deep=False):
        out = {}
        for key_node, val_node in node.value:
            key = self.construct_object(key_node, deep=deep)
            if key in out:
                raise WorkflowError(f"Duplicate YAML key: {key!r}")
            out[key] = self.construct_object(val_node, deep=deep)
        return out


def check(ok, reason):
    if not ok:
        raise WorkflowError(reason)


def validate(model):
    check(set(model) == {"name", "on", "permissions", "jobs"}, "unexpected workflow keys")
    check(model["on"] == {"pull_request": None}, "unexpected trigger; no tag, schedule, or manual entry")
    check(model["permissions"] == {"contents": "read"}, "only contents:read is allowed")
    check(set(model["jobs"]) == {"validate"}, "no publish or downstream job exists")
    job = model["jobs"]["validate"]
    check(set(job) == {"runs-on", "timeout-minutes", "steps"}, "unexpected job settings, privileges, services or bypass")
    check(job["runs-on"] == "ubuntu-24.04" and job["timeout-minutes"] == 35, "requires dedicated GitHub-hosted runner")
    positions = []
    existing = []
    for step in job["steps"]:
        check(set(step) <= {"name", "uses", "with", "run", "shell"}, "unexpected condition, input, or permission")
        check(("uses" in step) ^ ("run" in step), "step must contain exactly one command or action")
        if "uses" in step:
            existing.append(step["uses"])
            check(step.get("with"), "action requires explicit settings")
            continue
        run = step["run"]
        check(not re.search(r"\$\{\{|\b(?:docker\s+(?:push|login)|gh\s+|git\s+push|curl\s+|wget\s+)", run), "unexpected outgoing command or interpolated context")
        if "\n" in run:
            statements = [
                'test "$(go version)" = "go version go1.27.5 linux/amd64"',
                'test "$(node --version)" = "v22.23.5"',
                'test "$(npm --version)" = "10.9.9"',
                'export GOTOOLCHAIN=local GOENV=off GOTELEMETRY=off',
                '(cd backend && go mod download && go mod verify)',
                'install -d -m 0700 "$RUNNER_TEMP/ylreader-tools"',
                'GOBIN="$RUNNER_TEMP/ylreader-tools" go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.4.1',
                "printf '%s\\n' \"$RUNNER_TEMP/ylreader-tools\" >> \"$GITHUB_PATH\"",
                'npm --prefix frontend ci --ignore-scripts --no-audit --no-fund',
            ]
            check(run.splitlines() == statements and step.get("shell") == "bash", "dependency preparation drift")
            run = "dependency-preparation"
        positions.append(run)
    check(existing == EXPECTED_ACTIONS and positions == REQUIRED_RUNS, "required validation entrance or order missing")
    actions = [step for step in job["steps"] if "uses" in step]
    check([step["with"] for step in actions] == [
        {"persist-credentials": False}, {"go-version": "1.27.5", "cache": False}, {"node-version": "22.23.5"},
    ], "credentials, cache or setup version drift")
    check([step.get("uses") for step in job["steps"][:4]] ==
          ["actions/checkout@11d5960a326750d5838078e36cf38b85af677262", None, "actions/setup-go@40f1582b2485089dde7abd97c1529aa768e1baff", "actions/setup-node@49933ea5288caeca8642d1e84afbd3f7d6820020"], "tool setup order drift")


def negative_cases(model):
    def rejected(label, modify):
        sample = deepcopy(model)
        modify(sample)
        try:
            validate(sample)
        except WorkflowError:
            print("rejected:", label)
        else:
            raise WorkflowError("false acceptance: " + label)

    rejected("tag trigger", lambda m: m["on"].update(push={"tags":["v*"]}))
    rejected("branch push trigger", lambda m: m["on"].update(push={"branches":["**"]}))
    rejected("manual trigger", lambda m: m["on"].update(workflow_dispatch={}))
    rejected("token write", lambda m: m["permissions"].update(packages="write"))
    rejected("downstream publisher", lambda m: m["jobs"].update(publish={"needs": "validate"}))
    rejected("self-hosted privileged context", lambda m: m["jobs"]["validate"].update({"runs-on": "self-hosted"}))
    rejected("persist checkout credentials", lambda m: m["jobs"]["validate"]["steps"][0]["with"].update({"persist-credentials": True}))
    rejected("missing build layout gate", lambda m: m["jobs"]["validate"]["steps"].pop())
    rejected("test failure bypass", lambda m: m["jobs"]["validate"]["steps"][-1].update({"continue-on-error": True}))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--self-test", action="store_true")
    args = parser.parse_args()
    try:
        files = sorted(p.name for p in PATH.iterdir() if p.suffix in {".yml", ".yaml"})
        check(files == ["v2-readonly-validation.yml"], "unexpected extra workflow route")
        model = yaml.load((PATH / "v2-readonly-validation.yml").read_text(encoding="utf-8"), Loader=UniqueLoader)
        validate(model)
        print("One read-only validation job; PR only; no publication edge.")
        if args.self_test:
            negative_cases(model)
    except (TypeError, ValueError, KeyError, yaml.YAMLError) as error:
        sys.exit(str(error))


if __name__ == "__main__":
    main()

