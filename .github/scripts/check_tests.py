"""Run the full Go suite and match reviewed differences from docs/known-quirks.md."""

import hashlib
import json
import re
import subprocess
import sys
from collections import defaultdict
from pathlib import Path


def fingerprint(diagnostic):
    # Keep both sides of every assertion, independent of source line numbers.
    text = re.sub(r"^    [^:\n]+\.go:\d+: ", "", diagnostic, flags=re.MULTILINE)
    return hashlib.sha256(text.encode()).hexdigest()


def check(events, known):
    errors = defaultdict(str)
    failed = set()
    passed = set()
    running = set()
    problems = []
    for event in events:
        action = event["Action"]
        pkg = event.get("Package", "").removeprefix("github.com/XiaoMengXinX/Floway-Go/")
        test = event.get("Test", "")
        key = (pkg, test)
        output = event.get("Output", "")
        if action == "build-output":
            print(output, end="")
        elif action == "build-fail":
            problems.append(f"Build failed: {event['ImportPath']}")
        elif action == "start":
            running.add(pkg)
        elif action == "output":
            if event.get("OutputType") in ("error", "error-continue"):
                errors[key] += output
            elif output.startswith(("panic:", "fatal error:", "FAIL\t", "signal:")):
                print(output, end="")
                if not output.startswith("FAIL\t"):
                    problems.append(f"{pkg} {test}: {output.strip()}")
        elif action in ("fail", "pass", "skip"):
            if not test:
                running.discard(pkg)
            if action == "fail":
                failed.add(key)
            elif action == "pass":
                passed.add(key)
            elif test:
                problems.append(f"Skipped test: {pkg} {test}")

    # Go reports a failure for each enclosing subtest and for the package.
    expected = set()
    for key, digest in known.items():
        pkg, test = key
        if key in passed:
            print(f"::notice::Now passing, remove from known failures: {pkg} {test}")
            continue
        if key not in failed:
            problems.append(f"Missing test: {pkg} {test}")
            continue
        actual = fingerprint(errors[key])
        if actual != digest:
            problems.append(f"Changed failure: {pkg} {test} ({actual})\n{errors[key]}")
        else:
            print(f"::warning::Known difference: {pkg} {test}")
        while test:
            expected.add((pkg, test))
            test = test.rpartition("/")[0]
        expected.add((pkg, ""))

    for pkg, test in sorted((failed - expected) | (errors.keys() - known.keys())):
        problems.append(f"Unexpected failure: {pkg} {test}\n{errors[pkg, test]}")
    if running or not passed or expected - failed:
        problems.append(f"Incomplete test run. Unfinished packages: {sorted(running)}")
    return problems, bool(failed)


def main():
    baseline = json.loads(Path(__file__).with_name("known-failures.json").read_text())
    known = {tuple(key.split(" ", 1)): digest for key, digest in baseline.items()}
    with subprocess.Popen(
        ["go", "test", "-p=1", "-count=1", "-json", "./..."], stdout=subprocess.PIPE
    ) as proc:
        problems, failed = check(map(json.loads, proc.stdout), known)
    if proc.returncode != int(failed):
        problems.append(f"Unexpected go test exit status: {proc.returncode}")
    for problem in problems:
        print(problem, file=sys.stderr)
    return int(bool(problems))


if __name__ == "__main__":
    sys.exit(main())
