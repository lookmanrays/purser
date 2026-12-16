#!/usr/bin/env python3
"""Print each package's next step and who owns it.

Reads the package briefs from this checkout, and pull requests, verdict comments,
workflow runs and frozen tags from GitHub (through the gh CLI and git). Needs
Python 3.9+, PyYAML, an authenticated gh and network access.

    python3 -I tools/ready.py           # packages with a next step
    python3 -I tools/ready.py --all     # also design backlog and blocked packages
    python3 -I tools/ready.py --json    # machine-readable, for the orchestrator

Steps and owners:
    audit         lead          contract audit before any tests are written
    write tests   test author   tests from the contract, opened as a tests PR
    review tests  lead          tests PR checked against contract and reference
    fix tests     test author   a REQUEST CHANGES verdict or a failing briefcheck
    freeze        orchestrator  push frozen/<ID> at the approved commit, close the PR
    re-freeze     orchestrator  move frozen/<ID> to the tests commit the Lead's resolution names
    build         builder       build PR from the frozen tag
    fix build     builder       a REQUEST CHANGES verdict or failing CI
    review build  reviewer      formal review; kernel builds also need lead
    merge         orchestrator  all approvals on the head commit and CI green
    escalation    lead          a contradiction note on the branch
    resume        worker        the Lead resolved the escalation; the note's author continues
    contract      lead          draft brief: contract still to be designed
    hold          lead          the manager holds the PR: no freeze, merge or resume until released
    blocked       -             waiting for dependencies. A resolution can add one, so build
                                and resume wait too: a build for every dependency to be done,
                                tests for each to be done or frozen unless the brief
                                lists it in test_resume_requires_merge

A verdict is a comment (or review) whose first line starts with APPROVE or
REQUEST CHANGES and names its author in parentheses, for example
"APPROVE (lead)". A verdict older than the head commit does not count.
"(codex-2)" counts only for codex-2, never for codex, so a builder cannot
approve a build whose reviewer is codex-2.
"(claude-code)" counts only for claude-code, which reviews nothing, so a Claude
Code builder can never pass for the Lead.
The Lead is the Codex chat that owns contracts and reviews (docs/agents/lead.md).
Verdicts and resolutions signed "(claude)" before LEAD_SINCE were that role's
and still count as the Lead's; later "(claude)" lines are the manager's and
approve or resolve nothing.
A comment whose first line starts with "HOLD (manager)" holds the PR until a
later "RELEASE (manager)": the step is "hold" and nothing else is listed for it.
A comment whose first line starts with "RESOLVED (lead)", newer than the head
commit, resolves a contradiction note. If its body says "re-freeze frozen/<ID> at
<sha>", the tag moves there before the worker resumes.
"""
import argparse
import json
import re
import subprocess
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[1]
PKG = ROOT / "docs" / "packages"
LEAD_SINCE = "2026-12-15T09:04:43Z"  # the Lead took over Claude's role (#143)

ROLES = ("lead", "codex", "codex-2", "antigravity", "claude-code")


def run(*args):
    return subprocess.run(args, cwd=ROOT, capture_output=True, text=True, check=True).stdout


def gh(path):
    return json.loads(run("gh", "api", "-H", "Accept: application/vnd.github+json", path))


def gh_all(path):
    """Every item of a paged list endpoint (100 per page)."""
    items, page = [], 1
    while True:
        batch = gh(f"{path}{'&' if '?' in path else '?'}per_page=100&page={page}")
        items += batch
        if len(batch) < 100:
            return items
        page += 1


def repo_name(arg):
    if arg:
        return arg
    url = run("git", "remote", "get-url", "origin").strip()
    m = re.search(r"github\.com[:/]([^/]+/[^/]+?)(?:\.git)?$", url)
    if not m:
        sys.exit(f"cannot read the GitHub repository from origin ({url}); pass --repo owner/name")
    return m.group(1)


def load_briefs():
    briefs = {}
    for path in sorted(PKG.glob("P*.md")):
        if path.stem.endswith(".contradiction") or "." in path.stem:
            continue
        text = path.read_text()
        if not text.startswith("---\n"):
            continue
        fm = yaml.safe_load(text[4:text.index("\n---\n", 4)]) or {}
        deps = fm.get("depends_on") or []
        if isinstance(deps, str):
            deps = re.findall(r"P\d-\d+[a-z]?", deps)
        fm["depends_on"] = [d for d in deps if re.fullmatch(r"P\d-\d+[a-z]?", str(d))]
        briefs[str(fm.get("id", path.stem))] = fm
    return briefs


def all_pulls(repo):
    pulls, page = [], 1
    while True:
        batch = gh(f"repos/{repo}/pulls?state=all&per_page=100&page={page}")
        pulls += batch
        if len(batch) < 100:
            return pulls
        page += 1


def frozen_tags():
    tags = {}
    for line in run("git", "ls-remote", "--tags", "origin", "refs/tags/frozen/*").splitlines():
        sha, ref = line.split("\t")
        name = ref.removeprefix("refs/tags/frozen/")
        peeled = name.endswith("^{}")
        name = name.removesuffix("^{}")
        if peeled or name not in tags:
            tags[name] = sha
    return tags


def owner_of(value):
    value = str(value or "")
    return {"antigravity-2": "antigravity", "you": "lead"}.get(value, value)


def verdicts(repo, number, default_role):
    """Latest verdict per role: role -> (time, "APPROVE" | "REQUEST CHANGES")."""
    items = [(c["created_at"], c["body"] or "") for c in gh_all(f"repos/{repo}/issues/{number}/comments")]
    items += [(r["submitted_at"], r["body"] or "") for r in gh_all(f"repos/{repo}/pulls/{number}/reviews")
              if r.get("submitted_at")]
    latest = {}
    for when, body in sorted(items):
        first = body.strip().splitlines()[0] if body.strip() else ""
        m = re.match(r"(APPROVE|REQUEST CHANGES)\b", first)
        if not m:
            continue
        r = re.search(r"\b(claude-code|claude|lead|codex-2|codex|antigravity)\b", first, re.I)
        role = r.group(1).lower() if r else default_role
        if role == "claude":
            if when >= LEAD_SINCE:
                continue
            role = "lead"
        latest[role] = (when, m.group(1))
    return latest


def head_time(repo, sha):
    return gh(f"repos/{repo}/commits/{sha}")["commit"]["committer"]["date"]


def workflow_state(repo, sha):
    """Workflow name -> conclusion (or status while running) for the head commit."""
    runs = gh(f"repos/{repo}/actions/runs?head_sha={sha}&per_page=100")["workflow_runs"]
    state = {}
    for r in sorted(runs, key=lambda r: r["created_at"]):
        state[r["name"]] = r["conclusion"] or r["status"]
    return state


def resolution(repo, number, pid, since):
    """None if the note is unresolved, else the tests commit to re-freeze at ("" for none)."""
    found = None
    for c in gh_all(f"repos/{repo}/issues/{number}/comments"):
        body = (c["body"] or "").strip()
        signed = re.match(r"RESOLVED \((lead|claude)\)", body)
        if c["created_at"] < since or not signed or (signed.group(1) == "claude" and c["created_at"] >= LEAD_SINCE):
            continue
        m = re.search(rf"re-freeze frozen/{re.escape(pid)} at ([0-9a-f]{{40}})", body)
        found = m.group(1) if m else ""
    return found


def hold(repo, number):
    """The reason of the manager's active hold on a PR, or None."""
    reason = None
    for c in sorted(gh_all(f"repos/{repo}/issues/{number}/comments"), key=lambda c: c["created_at"]):
        first = (c["body"] or "").strip().splitlines()[0] if (c["body"] or "").strip() else ""
        if m := re.match(r"HOLD \(manager\)\W*(.*)", first):
            reason = m.group(1).strip() or "see the PR"
        elif re.match(r"RELEASE \(manager\)", first):
            reason = None
    return reason


def has_contradiction(repo, number, pid):
    files = gh(f"repos/{repo}/pulls/{number}/files?per_page=100")
    return any(f["filename"] == f"docs/packages/{pid}.contradiction.md" and f["status"] != "removed" for f in files)


def branch_of(pid, ref, kind):
    return re.fullmatch(rf"{kind}/{re.escape(pid)}(-[\w.-]+)?", ref) is not None


def assess(repo, briefs, pulls, tags):
    done = {pid for pid, b in briefs.items() if b.get("status") == "done"}
    for pid in briefs:
        if any(p["merged_at"] and branch_of(pid, p["head"]["ref"], "build") for p in pulls):
            done.add(pid)
    open_by = {}
    for p in pulls:
        if p["state"] != "open":
            continue
        for pid in briefs:
            for kind in ("tests", "build"):
                if branch_of(pid, p["head"]["ref"], kind):
                    open_by[(pid, kind)] = p
    in_flight = {pid for pid in briefs if pid in tags or (pid, "tests") in open_by or (pid, "build") in open_by}

    rows = []
    for pid, b in briefs.items():
        if pid in done:
            continue
        row = {"id": pid, "title": b.get("title", ""), "pr": None, "sha": None, "detail": ""}
        builder, author = owner_of(b.get("builder")), owner_of(b.get("test_author"))
        reviewer = owner_of(b.get("reviewer"))
        build_pr, tests_pr = open_by.get((pid, "build")), open_by.get((pid, "tests"))
        unmet = [d for d in b["depends_on"] if d not in done]
        waiting = {"step": "blocked", "owner": "-", "detail": "waiting for " + ", ".join(unmet)}
        if build_pr:
            sha, num = build_pr["head"]["sha"], build_pr["number"]
            row.update(pr=num, sha=sha)
            if (why := hold(repo, num)) is not None:
                rows.append({**row, "step": "hold", "owner": "lead", "detail": "manager hold: " + why})
                continue
            if has_contradiction(repo, num, pid):
                res = resolution(repo, num, pid, head_time(repo, sha))
                if res is None:
                    rows.append({**row, "step": "escalation", "owner": "lead", "detail": "contradiction note on the build branch"})
                elif res and tags.get(pid) != res:
                    rows.append({**row, "step": "re-freeze", "owner": "orchestrator",
                                 "detail": f"move frozen/{pid} to {res[:7]}, then resume the builder"})
                elif unmet:
                    rows.append({**row, **waiting, "detail": waiting["detail"] + "; escalation resolved by the lead"})
                else:
                    rows.append({**row, "step": "resume", "owner": builder, "detail": "escalation resolved by the lead"})
                continue
            needed = {reviewer} | ({"lead"} if pid.startswith("P1-") else set())
            latest, since = verdicts(repo, num, reviewer), head_time(repo, sha)
            fresh = {role: v for role, (when, v) in latest.items() if when >= since}
            ci = workflow_state(repo, sha)
            failing = [n for n, c in ci.items() if c in ("failure", "cancelled", "timed_out")]
            if any(v == "REQUEST CHANGES" for v in fresh.values()):
                rows.append({**row, "step": "fix build", "owner": builder,
                             "detail": "REQUEST CHANGES from " + ", ".join(r for r, v in fresh.items() if v == "REQUEST CHANGES")})
            elif failing:
                rows.append({**row, "step": "fix build", "owner": builder, "detail": "failing: " + ", ".join(failing)})
            elif all(fresh.get(r) == "APPROVE" for r in needed) and all(c in ("success", "skipped") for c in ci.values()):
                rows.append({**row, "step": "merge", "owner": "orchestrator", "detail": "approved by " + ", ".join(sorted(needed))})
            else:
                missing = sorted(r for r in needed if fresh.get(r) != "APPROVE")
                running = [n for n, c in ci.items() if c not in ("success", "skipped")]
                detail = ("CI running: " + ", ".join(running) + "; ") if running else ""
                rows.append({**row, "step": "review build", "owner": missing[0], "detail": detail + "needs " + ", ".join(missing)})
            continue
        if pid in tags:
            if unmet:
                rows.append({**row, **waiting, "sha": tags[pid]})
            else:
                rows.append({**row, "sha": tags[pid], "step": "build", "owner": builder, "detail": f"from frozen/{pid}"})
            continue
        if tests_pr:
            sha, num = tests_pr["head"]["sha"], tests_pr["number"]
            row.update(pr=num, sha=sha)
            if (why := hold(repo, num)) is not None:
                rows.append({**row, "step": "hold", "owner": "lead", "detail": "manager hold: " + why})
                continue
            if has_contradiction(repo, num, pid):
                require_merge = b.get("test_resume_requires_merge", [])
                waiting_for = [
                    f"{dep} to merge" if dep in require_merge else f"frozen/{dep}"
                    for dep in unmet
                    if dep in require_merge or dep not in tags
                ]
                if resolution(repo, num, pid, head_time(repo, sha)) is None:
                    rows.append({**row, "step": "escalation", "owner": "lead", "detail": "contradiction note on the tests branch"})
                elif waiting_for:
                    rows.append({**row, **waiting,
                                 "detail": "waiting for " + ", ".join(waiting_for) + "; escalation resolved by the lead"})
                else:
                    rows.append({**row, "step": "resume", "owner": author, "detail": "escalation resolved by the lead"})
                continue
            latest, since = verdicts(repo, num, "lead"), head_time(repo, sha)
            when, v = latest.get("lead", ("", None))
            ci = workflow_state(repo, sha)
            if ci.get("briefcheck") in ("failure", "cancelled", "timed_out"):
                rows.append({**row, "step": "fix tests", "owner": author, "detail": "briefcheck failing"})
            elif v == "REQUEST CHANGES" and when >= since:
                rows.append({**row, "step": "fix tests", "owner": author, "detail": "REQUEST CHANGES from lead"})
            elif v == "APPROVE" and when >= since:
                rows.append({**row, "step": "freeze", "owner": "orchestrator", "detail": f"tag frozen/{pid} at {sha[:7]}, close #{num}"})
            else:
                rows.append({**row, "step": "review tests", "owner": "lead", "detail": "verdict missing or older than the head commit"})
            continue
        if b.get("status") == "draft":
            rows.append({**row, "step": "contract", "owner": "lead", "detail": "draft brief"})
        elif not b.get("audited") and all(d in done or d in in_flight for d in b["depends_on"]):
            rows.append({**row, "step": "audit", "owner": "lead",
                         "detail": "deps done" if not unmet else "deps in flight: " + ", ".join(unmet)})
        elif unmet:
            rows.append({**row, "step": "blocked", "owner": "-", "detail": "waiting for " + ", ".join(unmet)})
        else:
            rows.append({**row, "step": "write tests", "owner": author, "detail": "deps done, audited"})
    return rows, done


def main():
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--all", action="store_true", help="include the design backlog and blocked packages")
    ap.add_argument("--json", action="store_true", help="print JSON")
    ap.add_argument("--repo", help="owner/name (default: from the origin remote)")
    args = ap.parse_args()
    repo = repo_name(args.repo)
    briefs = load_briefs()
    rows, done = assess(repo, briefs, all_pulls(repo), frozen_tags())
    if not args.all:
        rows = [r for r in rows if r["step"] not in ("contract", "blocked")]
    if args.json:
        print(json.dumps({"done": sorted(done), "next": rows}, indent=2))
        return
    order = ["hold", "merge", "freeze", "re-freeze", "resume", "escalation", "fix build", "fix tests", "review build", "review tests",
             "build", "write tests", "audit", "contract", "blocked"]
    rows.sort(key=lambda r: (order.index(r["step"]), r["id"]))
    print(f"done: {len(done)} of {len(briefs)}")
    for r in rows:
        pr = f"#{r['pr']}" if r["pr"] else ""
        print(f"{r['id']:<8} {r['step']:<13} {r['owner']:<13} {pr:<5} {r['detail']}")


if __name__ == "__main__":
    main()
