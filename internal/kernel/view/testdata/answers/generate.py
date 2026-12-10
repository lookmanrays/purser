"""Regenerate these fixtures with python3 -I internal/kernel/view/testdata/answers/generate.py."""

import json
import sys
from copy import deepcopy
from datetime import timedelta
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[4]
sys.path.insert(0, str(ROOT / "reference/python"))
sys.dont_write_bytecode = True

from purser.kernel import effectpolicy
from purser.kernel.projector import apply_event, empty_projection
from purser.kernel.wire import format_time, parse_time
from purser.kernel.workview import WorkView
from purser.queries import status

VECTORS = ROOT / "testdata/vectors"
GOLDEN = VECTORS / "golden"
TRACE = json.loads((VECTORS / "purser-v1/lifecycle-v1.json").read_text())
LIFECYCLE = "test_effects.test_exact_m0_intent_and_all_five_outcomes_through_cold_cli"
CROSS_REF = "test_effects.test_other_commitment_on_same_ref_stales_without_disclosing_its_attempt_and_blocks_overlap"
EFFECT = TRACE["immutable_effect"]["intent"]["effect"]
REGENERATE = "Run python3 -I internal/kernel/view/testdata/answers/generate.py from the repo root."


def lines(path):
    return [json.loads(line) for line in path.read_text().splitlines()]


def write_lines(name, comment, rows):
    with (HERE / name).open("w", encoding="utf-8") as file:
        for row in [{"_comment": f"{REGENERATE} {comment}"}, *rows]:
            file.write(json.dumps(row, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n")


def answers_at(snapshot, at):
    view = WorkView(snapshot["projection"])
    return {
        "at": at,
        "answers": status(snapshot, at)["answers"],
        "capabilities": {
            row["id"]: view.capabilities(row["id"], at)
            for row in view.records.values()
            if row["kind"] == "WorkItem"
        },
    }


def golden_cases():
    rows = []
    for scenario in sorted(GOLDEN.glob("test_effects.*")):
        events = {event["revision"]: event["at"] for event in lines(scenario / "events.jsonl")}
        boundary_states = set()
        for snapshot in lines(scenario / "snapshots.jsonl"):
            revision = snapshot["revision"]
            at = events[revision]
            identity = {"scenario": scenario.name, "revision": revision}
            baseline = answers_at(snapshot, at)
            rows.append({**identity, **baseline})
            records = snapshot["projection"]["records"]
            effect_states = tuple(sorted({r["fields"]["state"] for r in records if r["kind"] == "Effect"}))
            for grant in baseline["answers"]["q05"]:
                key = (grant["grant"], effect_states)
                if grant["state"] != "active" or key in boundary_states:
                    continue
                expires = grant["expires_at"]
                before = format_time(parse_time(expires) - timedelta(microseconds=1))
                for boundary in (before, expires):
                    if boundary != at:
                        rows.append({**identity, **answers_at(snapshot, boundary)})
                boundary_states.add(key)
    return rows


def legacy_cases():
    wire = json.loads((VECTORS / "purser-v1/wire-v1.json").read_text())
    checkpoints = json.loads((VECTORS / "purser-v1/m2-legacy-status-v1.json").read_text())
    projection = empty_projection()
    snapshots = {0: {"revision": 0, "head_hash": wire["events"][0]["prev_hash"], "projection": projection}}
    for event in wire["events"]:
        revision = event["revision"]
        end = event["batch_start"] + event["batch_size"] - 1
        projection = apply_event(projection, event["type"], event["data"], revision, end,
                                 event_version=event["event_version"])
        if revision == end:
            snapshots[revision] = {"revision": revision, "head_hash": event["hash"], "projection": projection}
    rows = []
    for checkpoint in checkpoints:
        revision = checkpoint["revision"]
        snapshot = snapshots[revision]
        result = answers_at(snapshot, checkpoint["as_of"])
        assert all(result["answers"][key] == value for key, value in checkpoint["answers"].items())
        rows.append({"revision": revision, "projection": snapshot["projection"], **result})
    return rows


def lifecycle_cases():
    # The golden M0 scenario uses the exact outcome vectors. Replay its domain
    # events in the narrative order and add the historical verification from
    # evidence_bindings, so it is already in flight at the intervention.
    events = {event["revision"]: event for event in lines(GOLDEN / LIFECYCLE / "events.jsonl")}
    projection = empty_projection()
    revision = 0
    at = events[83]["at"]

    def apply(kind, data, at_revision=None):
        nonlocal projection, revision
        revision = at_revision if at_revision is not None else revision + 1
        projection = apply_event(projection, kind, data, revision, revision)

    def replay(*revisions):
        for number in revisions:
            event = events[number]
            apply(event["type"], event["data"])

    def verification(binding, run_event):
        data = events[run_event]["data"]
        fields = {key: binding[key] for key in data if key in binding}
        apply("RunOpened", dict(fields, id=binding["run"], definition_sha256=binding["test_definition_sha256"],
                                environment_sha256=binding["environment_sha256"]))
        apply("ObservationRecorded", dict(events[49]["data"], id=binding["observation"],
                                          run=binding["run"], observer=binding["observer"]))

    def evidence(binding):
        apply("EvidenceRecorded", dict(events[51]["data"], id=binding["evidence"], run=binding["run"],
                                       observation=binding["observation"], verifier=binding["verifier"],
                                       verdict=binding["verdict"]))

    def checkpoint():
        point = TRACE["steps"][len(rows)]["point"]
        snapshot = {"revision": revision, "head_hash": events[1]["prev_hash"], "projection": projection}
        rows.append({"name": point, "revision": revision, "projection": projection, **answers_at(snapshot, at)})

    original, revised = TRACE["evidence_bindings"]
    rows = []
    replay(1, 3, 5, 6, 9, 11, 33, 35, 37, 39, 13, 14, 15, 17, 19, 21, 23, 24)
    apply("ObligationSet", dict(events[27]["data"], observer=original["observer"], verifier=original["verifier"],
                                definition_sha256=original["test_definition_sha256"],
                                environment_sha256=original["environment_sha256"]))
    checkpoint()  # Accepted scope.
    replay(53, 55, 57, 59, 61, 63, 65, 67, 69, 71, 73, 75, 77, 79, 29)
    verification(original, 47)
    checkpoint()  # Intervention with a run in flight.
    replay(31)
    checkpoint()  # Invalidation.

    replacement = next(row["basis"]["decisions"][0]["revision"] for row in TRACE["outcome_vectors"]
                       if row["basis"]["decisions"])
    assert revision < replacement and events[replacement]["data"]["id"] == "D-revised"
    apply(events[replacement]["type"], events[replacement]["data"], at_revision=replacement)
    replay(43, 45)
    evidence(original)
    checkpoint()  # Late pass for the prior generation.
    verification(revised, 47)
    evidence(revised)
    checkpoint()  # Current verification.

    replay(81, 83)
    checkpoint()  # Durable cutoff.
    checkpoint()  # Lost acknowledgment has no new ledger facts.
    replay(85)
    checkpoint()  # Independent reconciliation.
    replay(87, 89)
    checkpoint()  # Automatic closure; the root awaits acceptance.
    replay(91, 92, 93)
    checkpoint()  # Principal acceptance.

    view = WorkView(projection)
    for vector in TRACE["outcome_vectors"]:
        work = vector["basis"]["work"]
        assert view.basis(work) == vector["basis"] and view.outcome(work) == vector["digest"]
        assert view.closed(work)
    return rows


def predicate_cases():
    snapshots = {s["revision"]: s["projection"] for s in lines(GOLDEN / CROSS_REF / "snapshots.jsonl")}
    blocked = snapshots[50]
    settled = snapshots[54]
    reference = WorkView(blocked)
    source = reference.fields(EFFECT)
    other_attempt, = effectpolicy.ref_attempts(reference, source)
    assert other_attempt["commitment"] != source["intent"]["commitment"]
    attempt = other_attempt["id"]
    at = next(event["at"] for event in lines(GOLDEN / CROSS_REF / "events.jsonl") if event["revision"] == 50)
    intent = source["intent"]
    grant_id, work, assignment, commitment, slot = (
        intent[key] for key in ("grant", "work", "assignment", "commitment", "slot")
    )
    grant = reference.fields(grant_id)
    expiry = grant["expires_at"]
    prior = format_time(parse_time(expiry) - timedelta(microseconds=1))
    after = format_time(parse_time(expiry) + timedelta(microseconds=1))

    dispatch_cases = []
    ref_cases = []

    def changes_from_base(records):
        return {key: records.get(key) for key in sorted(reference.records.keys() | records.keys())
                if records.get(key) != reference.records.get(key)}

    def dispatch_case(name, *, rows=(), fields=None, at=at, base=settled, live_only=False, extra_edges=()):
        records = deepcopy(WorkView(base).records)
        for key, changes in rows:
            if changes is None:
                del records[key]
            else:
                records[key]["fields"].update(changes)
        effect = dict(source, **(fields or {}))
        edges = [*base["edges"], *extra_edges]
        measured = WorkView(dict(base, records=list(records.values()), edges=edges))
        dispatch_cases.append({
            "name": name, "at": at, "records": changes_from_base(records),
            "effect": effect,
            "live_authority": effectpolicy.live_authority(measured, effect["intent"], effect, at) or "",
            "dispatchable": None if live_only else effectpolicy.dispatchable(measured, effect, at) or "",
            **({"extra_edges": extra_edges} if extra_edges else {}),
        })

    dispatch_case("ready after another attempt settled")
    dispatch_case("confirmed absence permits a new attempt", fields={"state": "confirmed_absent"})
    dispatch_case("same-tree measurement may have no changed paths", fields={"changed_paths": []})
    dispatch_case("state unavailable precedes unresolved ref", base=blocked, fields={"state": "dispatching"})
    dispatch_case("slot now binds another effect",
                  rows=[(work, {"effect_slots": {slot: dict(reference.fields(work)["effect_slots"][slot],
                                                           effect=other_attempt["fields"]["effect"])}})])
    dispatch_case("missing slot", rows=[(work, {"effect_slots": {}})], live_only=True)
    dispatch_case("missing grant", rows=[(grant_id, None)])
    dispatch_case("grant resolves to a different kind", fields={"intent": dict(intent, grant=assignment)})
    dispatch_case("missing assignment", rows=[(assignment, None)])
    dispatch_case("assignment resolves to a different kind", fields={"intent": dict(intent, assignment=grant_id)})
    other_scope = other_attempt["commitment"]
    for field, mismatch in {
        "work": reference.fields(other_scope)["root"],
        "slot": "other-slot",
        "assignment": reference.fields(reference.fields(other_scope)["root"])["assignment"],
        "generation": intent["generation"] + 1,
        "repository": "R-other",
        "resource": "refs/heads/other",
        "capability": "other-capability",
        "grantee": reference.fields(reference.fields(reference.fields(other_scope)["root"])["assignment"])["executor"],
    }.items():
        dispatch_case(f"grant {field} mismatch", rows=[(grant_id, {field: mismatch})])
    dispatch_case("grant belongs to another commitment", fields={"intent": dict(intent, commitment=other_scope)})
    dispatch_case("wrong measured instance", fields={"repository_instance": "9" * 64})
    dispatch_case("changed paths exceed grant", fields={"changed_paths": ["notify/delivery.py", *source["changed_paths"]]})
    dispatch_case("commitment inactive", rows=[(commitment, {"state": "satisfied"})])
    dispatch_case("assignment inactive", rows=[(assignment, {"state": "superseded"})])
    dispatch_case("work no longer names assignment", rows=[(work, {"assignment": None})])
    dispatch_case("work generation advanced", rows=[(work, {"generation": intent["generation"] + 1})])
    dispatch_case("candidate changed", rows=[(work, {"candidate": intent["expected_old"]})])
    dispatch_case("scope mismatch precedes inactive assignment",
                  rows=[(assignment, {"state": "superseded"})], fields={"repository_instance": "9" * 64})
    dispatch_case("inactive assignment precedes invalidated support",
                  rows=[(assignment, {"state": "superseded"}), (work, {"state": "stale", "causes": []})])
    dispatch_case("invalidated support precedes grant expiry", at=expiry,
                  rows=[(work, {"state": "stale", "causes": []})])
    dispatch_case("open dependency blocks an otherwise current work item",
                  extra_edges=[{"kind": "depends_on", "from_id": work, "to_id": reference.fields(commitment)["root"],
                                "changed": max(row["changed"] for row in reference.records.values()) + 1}])
    dispatch_case("grant expires exactly at expiry despite unresolved ref", at=expiry, base=blocked)
    dispatch_case("revocation supersedes expiry", rows=[(grant_id, {"state": "revoked"})], at=after)
    dispatch_case("dispatching attempt in another commitment", base=blocked)
    dispatch_case("pending attempt in another commitment", base=blocked, rows=[(attempt, {"state": "pending"})])

    for name, changes, base in (
        ("matches both across commitments", {}, blocked),
        ("instance matches with another logical repository", {"repository": "R-other"}, blocked),
        ("logical repository matches with another instance", {"repository_instance": "9" * 64}, blocked),
        ("neither repository identity matches", {"repository": "R-other", "repository_instance": "9" * 64}, blocked),
        ("different ref in same repository", {"resource": "refs/heads/other"}, blocked),
        ("retains settled attempt history", {}, settled),
        ("returns own and other commitment attempts", {}, snapshots[57]),
    ):
        records = deepcopy(WorkView(base).records)
        records[attempt]["fields"].update(changes)
        measured = WorkView(dict(base, records=list(records.values())))
        ref_cases.append({
            "name": name, "effect": source, "records": changes_from_base(records),
            "attempts": [row["id"] for row in effectpolicy.ref_attempts(measured, source)],
        })

    return {
        "_comment": f"{REGENERATE} Read-only predicate probes use golden cross-commitment snapshots at revisions "
                    "50 and 54 with explicit record or measured-input changes to isolate reference branches.",
        "projection": blocked,
        "dispatch": dispatch_cases,
        "ref_attempts": ref_cases,
        "grant_state": [
            {"name": f"{state} {instant}", "at": time, "grant": dict(grant, state=state),
             "want": effectpolicy.grant_state(dict(grant, state=state), time)}
            for state in (grant["state"], "revoked")
            for instant, time in (("before expiry", prior), ("at expiry", expiry), ("after expiry", after))
        ],
        "unresolved": [
            {"state": state, "want": state in effectpolicy.UNRESOLVED}
            for state in ("required", "ready", "dispatching", "pending", "confirmed_absent", "confirmed_happened", "superseded")
        ],
    }


if __name__ == "__main__":
    write_lines("golden.jsonl", "Each golden effect snapshot is evaluated at its batch time. Additional "
                "cases probe a microsecond before and exactly at a grant deadline.", golden_cases())
    write_lines("lifecycle.jsonl", "The ten lifecycle points are rebuilt with the Python reference projector, "
                "the matching golden M0 scenario, and the historical verification from lifecycle-v1.json.",
                lifecycle_cases())
    write_lines("legacy.jsonl", "The Python reference folds wire-v1.json and evaluates the M2 legacy checkpoints. "
                "Each published M2 answer array matches before the full current map is captured.", legacy_cases())
    (HERE / "predicates.json").write_text(json.dumps(predicate_cases(), ensure_ascii=False, sort_keys=True, indent=2) + "\n",
                                          encoding="utf-8")
