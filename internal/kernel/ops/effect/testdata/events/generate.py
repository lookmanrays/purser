"""Regenerate the P1-08a fixtures from the repository root with python3 -I."""
import copy
import json
from pathlib import Path
import sys

sys.path.insert(0, "reference/python")
from purser.kernel import effectevents, effectpolicy, projector, wire


HERE = Path(__file__).parent
VECTORS = Path("testdata/vectors")
RETRY = "test_unresolved_retry_absence_and_consumption_bind_all_public_paths"
REPLACE = "test_replacing_a_proven_absent_or_undispatched_intent_reads_the_original_grant"
REVOKE = "test_invalidation_and_reassignment_fence_old_cutoff_but_preserve_observation"
MISSING = "Missing-record"
KEEP = object()


def write(name, comment, **values):
    output = dict(_comment=f"python3 -I {HERE.relative_to(Path.cwd())}/generate.py. {comment}", **values)
    (HERE / name).write_text(json.dumps(output, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")


def checkpoints():
    cases = {}
    seen = set()
    for path in sorted(VECTORS.glob("golden/*/events.jsonl")):
        projection = projector.empty_projection()
        for line in path.read_text().splitlines():
            event = wire.decode(line)
            name, data, revision = (event[k] for k in ("type", "data", "revision"))
            if name in effectevents.EVENTS:
                seen.add(name)
                assert data.keys() == {"id", "commitment", *effectevents.EVENTS[name].split()}, (path, revision)
                scenario = path.parent.name.removeprefix("test_effects.")
                if scenario in (RETRY, REPLACE, REVOKE):
                    # Keep effect-related rows, with unrelated projection collections
                    # to verify that the reducer leaves those collections alone.
                    before = dict(
                        records=[r for r in projection["records"] if r["kind"] in {
                            "Commitment", "WorkItem", "AuthorityGrant", "Effect", "EffectAttempt", "Observation"
                        }],
                        receipts=projection["receipts"][-1:],
                        edges=projection["edges"][-1:],
                    )
                    cases[scenario, revision] = (before, event)
            projection = projector.apply_event(
                projection, name, data, revision, event["batch_start"] + event["batch_size"] - 1,
                event_version=event["event_version"],
            )
    assert seen == effectevents.EVENTS.keys()
    return cases


def row(projection, identity):
    return next(r for r in projection["records"] if r["id"] == identity)


def project(projection, event):
    return effectevents.project(projection, event["type"], event["data"], event["revision"])


def positive(name, before, event):
    event = {k: event[k] for k in ("type", "event_version", "revision", "batch_start", "batch_size", "data")}
    want = project(before, event)
    prior = {r["id"]: r for r in before["records"]}
    changed = [r["id"] for r in want["records"] if r != prior.get(r["id"])]
    return dict(name=name, before=before, event=event, want=want, changed=changed, violations=[])


def violation(case, name, *, data=KEEP, record=None):
    before, event = case["before"], case["event"]
    probe = dict(name=name)
    if data is not KEEP:
        event = dict(event, data=data)
        probe["data"] = data
    if record is not None:
        identity, replacement = record
        records = [r for r in before["records"] if r["id"] != identity]
        if replacement is not None:
            records.append(replacement)
        before = dict(before, records=sorted(records, key=lambda r: r["id"]))
        probe["record"] = dict(id=identity, replacement=replacement)
    try:
        project(before, event)
    except wire.KernelError as err:
        assert (err.code, err.details) == ("integrity_error", {"revision": event["revision"]}), name
        case["violations"].append(dict(probe, want=dict(code=err.code, **err.details)))
    else:
        raise AssertionError(f"{case['name']}/{name} was accepted by the reference")


def data_cases(case, **probes):
    data = case["event"]["data"]
    for field, variants in probes.items():
        for label, value in variants.items():
            violation(case, f"{field}-{label}", data=dict(data, **{field: value}))


def field_cases(case):
    data = case["event"]["data"]
    violation(case, "null-payload", data=None)
    violation(case, "extra-key", data=dict(data, extra=None))
    for k in data:
        violation(case, f"missing-{k}", data={key: val for key, val in data.items() if key != k})
    for k in sorted(data.keys() & {"id", "commitment", "work", "slot", "repository", "assignment", "effect", "attempt"}):
        data_cases(case, **{k: {"invalid-id": data[k] + "!", "non-string": 1}})
    for k in sorted(data.keys() & {"repository_instance", "artifact_sha256"}):
        data_cases(case, **{k: {"upper-hex": "A" * 64, "short": "a" * 63, "non-string": 1}})


def reference_cases(case, label, identity):
    original = row(case["before"], identity)
    violation(case, f"{label}-missing", record=(identity, None))
    violation(case, f"{label}-wrong-kind", record=(identity, dict(original, kind="Unrelated")))
    violation(case, f"{label}-foreign-commitment", record=(identity, dict(original, commitment="C-foreign")))


def record_fields(case, name, identity, **updates):
    original = row(case["before"], identity)
    replacement = dict(original, fields=dict(original["fields"], **updates))
    violation(case, name, record=(identity, replacement))


def path_cases():
    return {
        "not-array": "src/a", "non-string-element": [1], "nul": ["src/a\0"],
        "absolute": ["/src/a"], "empty-segment": ["src//a"], "dot": ["src/./a"],
        "dot-dot": ["src/../a"], "duplicate": ["src/a", "src/a"], "unsorted": ["src/b", "src/a"],
    }


def branch_cases():
    return {
        "not-string": 1, "wrong-prefix": "refs/tags/demo", "trailing-dot": "refs/heads/demo.",
        "double-dot": "refs/heads/a..b", "reflog": "refs/heads/a@{b",
        "empty-segment": "refs/heads/team//demo", "dot-segment": "refs/heads/.hidden/demo",
        "lock": "refs/heads/team.lock/demo", "space": "refs/heads/bad name",
        "control": "refs/heads/a\u007f", "metacharacter": "refs/heads/a[",
    }


def reducers(source):
    required, issued, bound, dispatched, pending, absent, retried, happened = (
        positive(name, *source[RETRY, rev]) for name, rev in (
            ("declare-slot", 13), ("issue-grant", 18), ("bind-required-effect", 25),
            ("dispatch-ready-effect", 27), ("observe-pending", 32), ("observe-absence-from-pending", 41),
            ("retry-confirmed-absent-effect", 44), ("observe-success", 48),
        )
    )
    revoked_empty, replace_ready, replace_absent = (
        positive(name, *source[REPLACE, rev]) for name, rev in (
            ("revoke-without-in-flight-attempts", 34), ("supersede-ready-effect", 37),
            ("replace-settled-effect", 51),
        )
    )
    before, event = source[REVOKE, 56]
    base = row(before, event["data"]["in_flight"][0])
    records = before["records"] + [
        dict(base, id="T-before", fields=dict(base["fields"], state="pending")),
        dict(base, id="T-settled", fields=dict(base["fields"], state="confirmed_absent")),
        dict(base, id="T-other", fields=dict(base["fields"], grant="G-publish")),
    ]
    revoked = positive("revoke-with-sorted-unresolved-attempts", dict(before, records=sorted(records, key=lambda r: r["id"])),
                       dict(event, data=dict(event["data"], in_flight=["T-before", base["id"]])))
    before, event = source[RETRY, 25]
    bound_empty = positive("bind-with-no-measured-paths", before, dict(event, data=dict(event["data"], changed_paths=[])))

    # Add a second slot using the reference, so the valid result must keep both.
    event = required["event"]
    second_slot = positive("declare-second-slot", required["want"], dict(
        event, revision=event["revision"] + event["batch_size"],
        batch_start=event["batch_start"] + event["batch_size"],
        data=dict(event["data"], id="F-archive", slot="archive",
                  paths=["docs/archive.md", *event["data"]["paths"]]),
    ))
    # A grant may narrow the slot's allowlist and must inherit its instance.
    before, event = source[RETRY, 18]
    issue_ref = event["data"]
    work = row(before, issue_ref["work"])
    slots = work["fields"]["effect_slots"]
    slot = slots[issue_ref["slot"]]
    wider = dict(slot, paths=["docs/keep.md", *slot["paths"]])
    fields = dict(work["fields"], effect_slots=dict(slots, **{issue_ref["slot"]: wider}))
    before = dict(before, records=[
        dict(r, fields=fields) if r["id"] == work["id"] else r for r in before["records"]
    ])
    narrowed = positive("issue-grant-for-strict-path-subset", before, event)

    for case in (required, issued, bound, dispatched, pending, revoked):
        field_cases(case)
    require = required["event"]["data"]
    data_cases(required, paths=dict(path_cases(), empty=[]), resource=branch_cases(),
               id={"already-used": require["work"]})
    reference_cases(required, "commitment", require["commitment"])
    reference_cases(required, "work", require["work"])
    record_fields(required, "slot-already-declared", require["work"],
                  effect_slots={require["slot"]: {"effect": require["id"]}})

    issue = issued["event"]["data"]
    data_cases(issued, paths=dict(path_cases(), empty=[], **{"outside-slot": ["other"]}),
               slot={"undeclared": "unused-slot"}, repository={"wrong": "R-other"},
               resource={"wrong": "refs/heads/another"}, principal={"wrong": "principal:other"},
               grantee={"blank": " \t", "non-string": False}, generation={"zero": 0, "boolean": True},
               expires_at={"noncanonical": issue["expires_at"] + " ", "non-string": 1},
               id={"already-used": issue["work"]})

    revoke = revoked["event"]["data"]
    data_cases(revoked, principal={"wrong": "principal:other"}, in_flight={
        "null": None, "partial": revoke["in_flight"][:1], "out-of-order": revoke["in_flight"][::-1],
        "duplicate": revoke["in_flight"] + revoke["in_flight"][-1:],
        "includes-settled": revoke["in_flight"] + ["T-settled"],
        "includes-other-grant": [*revoke["in_flight"][:1], "T-other", *revoke["in_flight"][1:]],
    })
    reference_cases(revoked, "grant", revoke["id"])
    record_fields(revoked, "already-revoked", revoke["id"], state="revoked")

    binding = bound["event"]["data"]
    intent = binding["intent"]
    data_cases(bound, changed_paths=dict(path_cases(), **{"outside-grant": ["other"]}),
               repository_instance={"different": "0" * 64}, intent={
                   "malformed": dict(intent, purpose=" "), "effect-mismatch": dict(intent, effect="F-other"),
                   "commitment-mismatch": dict(intent, commitment="C-other"),
                   "slot-missing": dict(intent, slot="unused-slot"),
                   "repository-mismatch": dict(intent, repository="R-other"),
                   "resource-mismatch": dict(intent, resource="refs/heads/other"),
               })
    reference_cases(bound, "intent-work", intent["work"])
    reference_cases(bound, "intent-grant", intent["grant"])
    reference_cases(bound, "former-effect", binding["id"])
    record_fields(bound, "same-id-already-bound", binding["id"], state="ready")
    replacement = replace_ready["event"]["data"]
    former = intent["effect"]
    for state in ("required", *effectpolicy.UNRESOLVED):
        record_fields(replace_ready, f"cannot-replace-{state}", former, state=state)
    violation(replace_ready, "replacement-id-already-used",
              data=dict(replacement, id=intent["work"], intent=dict(replacement["intent"], effect=intent["work"])))

    dispatch = dispatched["event"]["data"]
    data_cases(dispatched, broker={"wrong": "broker:other"},
               authorized_at={"noncanonical": dispatch["authorized_at"].replace(".000000Z", "Z")},
               id={"already-used": dispatch["effect"]})
    reference_cases(dispatched, "dispatch-effect", dispatch["effect"])
    record_fields(dispatched, "dispatch-effect-required", dispatch["effect"], state="required")

    observation = pending["event"]["data"]
    data_cases(pending, observer={"wrong": "observer:other"}, state={"unknown": "dispatching"},
               reason={"blank": " \t", "non-string": 1}, id={"already-used": observation["effect"]})
    reference_cases(pending, "observed-effect", observation["effect"])
    reference_cases(pending, "observed-attempt", observation["attempt"])
    record_fields(pending, "attempt-belongs-to-another-effect", observation["attempt"], effect="F-other")
    record_fields(pending, "effect-points-to-another-attempt", observation["effect"], attempt="T-other")
    record_fields(pending, "attempt-already-settled", observation["attempt"], state="confirmed_happened")

    write("reducers.json", "Golden prefixes are replayed with projector.apply_event; exact outputs and rejection locations come from effectevents.project.",
          cases=[required, second_slot, issued, narrowed, revoked_empty, revoked, bound, bound_empty,
                 replace_ready, replace_absent, dispatched, pending, absent, retried, happened])


def policies(source):
    trace = wire.decode((VECTORS / "purser-v1/lifecycle-v1.json").read_bytes())["immutable_effect"]
    intent = trace["intent"]
    ref = "refs/purser/receipts/" + wire.digest("effect", intent)
    assert (trace["intent_digest"], trace["protected_receipt_ref"]) == (wire.digest("effect", intent), ref)
    cases = []

    def intent_case(name, value):
        cases.append(dict(name=name, intent=value, valid=effectpolicy.intent_valid(value),
                          digest=wire.digest("effect", value),
                          receipt_ref="refs/purser/receipts/" + wire.digest("effect", value)))

    intent_case("trace", intent)
    intent_case("sha256-and-non-ascii-purpose", dict(
        intent, purpose="Publier l’amélioration.\n確認", generation=wire.MAX_INTEGER,
        expected_old=dict(intent["expected_old"], algorithm="sha256", digest="1" * 64),
        target=dict(intent["target"], algorithm="sha256", digest="2" * 64),
    ))
    intent_case("minimum-generation", dict(intent, generation=1))
    intent_case("not-object", [intent])
    intent_case("extra-key", dict(intent, extra=None))
    for k in intent:
        intent_case(f"missing-{k}", {key: val for key, val in intent.items() if key != k})
    for k in ("repository", "commitment", "work", "assignment", "slot", "effect", "grant"):
        intent_case(f"{k}-invalid-id", dict(intent, **{k: intent[k] + "!"}))
    intent_case("id-max-length", dict(intent, effect="E" * 96))
    intent_case("id-over-length", dict(intent, effect="E" * 97))
    for k, variants in {
        "generation": {"zero": 0, "boolean": True, "string": "2"},
        "resource": branch_cases(),
        "purpose": {"blank": " \t\u00a0", "non-string": True},
        "capability": {"wrong": "artifact.bytes"},
    }.items():
        for label, value in variants.items():
            intent_case(f"{k}-{label}", dict(intent, **{k: value}))
    for k in ("expected_old", "target"):
        candidate = intent[k]
        for label, value in {
            "not-object": candidate["digest"], "extra-key": dict(candidate, extra=None),
            "missing-key": {key: val for key, val in candidate.items() if key != "algorithm"},
            "non-string": dict(candidate, algorithm=True), "uppercase": dict(candidate, digest="A" * 40),
            "short": dict(candidate, digest="1" * 39), "zero": dict(candidate, digest="0" * 40),
            "wrong-kind": dict(kind="artifact.bytes", algorithm="sha256", digest="1" * 64),
            "unknown-algorithm": dict(candidate, algorithm="sha512"),
        }.items():
            intent_case(f"{k}-{label}", dict(intent, **{k: value}))
    intent_case("mixed-algorithms", dict(intent, target=dict(intent["target"], algorithm="sha256", digest="2" * 64)))
    intent_case("same-old-and-target", dict(intent, target=intent["expected_old"]))

    overflow = wire.MAX_INTEGER + 1
    try:
        wire.digest("effect", dict(intent, generation=overflow))
    except wire.KernelError as err:
        hash_violation = dict(generation=overflow, code=err.code)
    else:
        raise AssertionError("overflow accepted by reference digest")

    before, event = source[RETRY, 32]
    attempt = event["data"]["attempt"]
    fields = row(before, intent["effect"])["fields"]
    assert fields["intent"] == intent
    old, target = (intent[k]["digest"] for k in ("expected_old", "target"))
    report = dict(intent_digest=fields["intent_digest"], repository_instance=fields["repository_instance"],
                  attempt=attempt, receipt_ref=ref, repository=intent["repository"], resource=intent["resource"],
                  expected_old=old, target=target, state="pending", reason=event["data"]["reason"],
                  branch_tip=None, receipt_target=None, writer_quiescent=False, history_intact=False,
                  matching_transitions=None)
    pending = report
    absent = dict(report, state="confirmed_absent", reason="quiescent_no_application", branch_tip=old,
                  writer_quiescent=True, history_intact=True, matching_transitions=0)
    happened = dict(report, state="confirmed_happened", reason="protected_receipt_verified", branch_tip=target,
                    receipt_target=target, writer_quiescent=True, history_intact=True, matching_transitions=1)
    reports = []

    def observation_case(name, value):
        assert effectpolicy.proof_valid("git_observation", value), name
        reports.append(dict(name=name, report=value, observes=effectpolicy.observes(value, fields, attempt)))

    def observation_cases(base, state, **probes):
        for k, variants in probes.items():
            for label, value in variants.items():
                observation_case(f"{state}-{k}-{label}", dict(base, **{k: value}))

    observation_case("pending-without-final-evidence", pending)
    observation_case("absent", absent)
    observation_case("happened-at-target", happened)
    observation_case("happened-after-later-advance", dict(happened, branch_tip="4" * len(target)))
    observation_cases(pending, "pending",
                      intent_digest={"mismatch": "a" * 64}, repository_instance={"mismatch": "a" * 64},
                      attempt={"mismatch": "T-other"}, receipt_ref={"mismatch": ref + "-other"},
                      repository={"mismatch": "R-other"}, resource={"mismatch": "refs/heads/other"},
                      expected_old={"mismatch": target}, target={"mismatch": old})
    for base in (absent, happened):
        observation_cases(base, base["state"], writer_quiescent={"false": False}, history_intact={"false": False},
                          reason={"wrong": pending["reason"]}, matching_transitions={"null": None, "two": 2})
    observation_cases(absent, "absent", matching_transitions={"one": 1}, receipt_target={"present": target},
                      branch_tip={"null": None, "wrong": target})
    observation_cases(happened, "happened", matching_transitions={"zero": 0},
                      receipt_target={"null": None, "wrong": old}, branch_tip={"null": None})

    write("policy.json", "The checked-in lifecycle trace seeds cases run through wire.digest, effectpolicy.intent_valid and effectpolicy.observes with trusted report shapes.",
          intents=cases, hash_violation=hash_violation, observations=dict(effect=fields, attempt=attempt, cases=reports))


if __name__ == "__main__":
    source = checkpoints()
    reducers(source)
    policies(source)
