"""Regenerate the decision admission and reducer fixtures from the repository root."""
import json
from pathlib import Path
import re
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[5]
sys.path.insert(0, str(ROOT / "reference/python"))
sys.dont_write_bytecode = True

from purser.kernel.artifacts import MAX_WITNESS_BYTES
from purser.kernel.decisionevents import EVENTS
from purser.kernel.gate import admit
from purser.kernel.projector import apply_event, empty_projection
from purser.kernel.store import Store
from purser.kernel.wire import KernelError, digest, format_time
from tests.test_decisions import decision, link, observation, observer, premise
from tests.test_work import C, OWNER, TIMES, TRACE, WIRE, WorkTests, role


def op(name, key, **fields):
    return {"op": name, "id": key, **fields}


class Trace(WorkTests):
    def __init__(self, path):
        super().__init__()
        self.store = Store(path)
        self.store.initialize()
        self.base = 0
        self.steps = []
        self.planner = role("planner")
        self.closer = role("closure")
        self.candidate = TRACE["subjects"]["O"]
        for index, proposal in enumerate(WIRE["proposals"]):
            self.record(proposal, OWNER, expect=("ok", "needs_principal", "ok")[index], at=TIMES[index])

    def record(self, proposal, binding, expect, at, label=None):
        def proof_value(value):
            if isinstance(value, bytes):
                if len(value) > 1024:
                    assert value == value[:1] * len(value)
                    return {"repeat": value[:1].decode("ascii"), "size": len(value)}
                return value.decode("utf-8")
            if isinstance(value, dict):
                return {k: proof_value(v) for k, v in value.items()}
            return value

        case = {
            "label": label or (proposal["ops"][0]["op"] + " " + str(proposal["ops"][0].get("id"))),
            "proposal": proposal, "binding": proof_value(binding), "at": format_time(at),
        }
        try:
            receipt = admit(self.store, binding, proposal, clock=lambda: at)
        except KernelError as exc:
            assert exc.code == expect, (case["label"], exc.code, expect)
            case["error"] = exc.code
            receipt = None
        else:
            assert receipt["code"] == expect, (case["label"], receipt, expect)
            case["receipt"] = receipt
        events = self.store.verified_changes_since(self.base)
        case["events"] = [{k: e[k] for k in ("type", "event_version", "data")} for e in events]
        self.base = self.store.snapshot()["revision"]
        self.steps.append(case)
        return receipt

    def send(self, operation, binding=None, base=None, *, expect="ok", label=None, scope=C):
        return self.record({
            "v": 1, "proposal_id": f"p-decision-{len(self.steps)}", "commitment": scope,
            "base_revision": self.base if base is None else base,
            "ops": operation if isinstance(operation, list) else [operation], "justification": [],
        }, binding or self.planner, expect, TIMES[2], label)

    def check(self, *why, answers=(), closed=()):
        view = self.view()
        snapshot = self.store.snapshot()
        self.steps[-1]["checkpoint"] = {
            "projection_checksum": digest("projection", snapshot["projection"]),
            "why": {key: view.reasons(key) for key in why},
            "answers": {key: view.answers()[key] for key in answers},
            "closed": {key: view.closed(key) for key in closed},
        }

    def observe_premise(self, key="Obs-change", assumption="A1", finding="contradicts", binding=None):
        self.send(observation(key, assumption, finding), binding or observer(assumption))
        event = next(e for e in self.steps[-1]["events"] if e["type"] == "PremiseObserved")
        proof = (binding or observer(assumption))["premise"]["artifact"]
        self.steps[-1]["artifact"] = {"digest": event["data"]["artifact_sha256"], "bytes": proof.decode()}

    def close(self, work):
        self.send(op("work.close", work), self.closer)

    def qualify(self, work):
        self.send(self.criterion(work, "O-" + work), OWNER)
        result = self.submit(work, work)
        self.run_verification("O-" + work, result, work)
        self.close(work)


def example(h):
    doc = (ROOT / "reference/python/docs/contracts/decisions-v1.md").read_text()
    examples = [json.loads(raw) for raw in re.findall(r"`(\{[^\n]*?\})`", doc) if raw.startswith('{"op":')]
    declaration, dependency, observed = examples
    h.child(dependency["id"])
    h.send(premise(observed["assumption"]))
    h.send([declaration, dependency])
    h.observe_premise(observed["id"], observed["assumption"], observed["finding"])
    h.check()


def invalidation(h):
    for work in ("W1", "W2", "W3"):
        h.child(work)
    h.send([premise("A1"), decision(), link("W2", "D-old"), link("W1", "W2")])
    h.qualify("W3")
    h.observe_premise()
    revision = h.base - 1
    assert {h.view().records[key]["changed"] for key in ("A1", "D-old", "W1", "W2")} == {revision}
    h.check("D-old", "W2", answers=("q03", "q04"), closed=("W3",))
    h.observe_premise("Obs-again")
    assert h.view().records["A1"]["changed"] == revision
    h.check("A1", "W2", answers=("q03", "q04"), closed=("W3",))


def supersession(h):
    for work in ("W1", "W2"):
        h.child(work)
    h.send([premise("A1"), decision(), link("W1", "D-old"), link("W2", "D-old")])
    h.send(op("work.assign", "AS-A", work="W2", executor="executor:test"))
    opinion = op("decision.opine", "Opinion", decision="D-old", opinion="Exponential may be better")
    h.send(opinion, role("executor", assignment="AS-A"))
    h.observe_premise()
    h.check("D-old", "Opinion")
    h.steps[-1]["history"] = True
    h.send(decision("D-new", (), (), "D-old"))
    h.check("D-old", "Opinion", "W2", answers=("q03", "q04"))
    h.send(link("W2", "D-old"), expect="invalid_transition")
    h.send(op("work.assign", "AS-B", work="W2", executor="executor:test"))
    h.check("W2")


def non_trigger(h):
    h.child("W2")
    h.send([premise("A1"), premise("A-other"), decision(support=("A1", "A-other")), link("W2", "D-old")])
    h.qualify("W2")
    unchanged = h.view().records["D-old"]
    h.observe_premise("Obs-confirm", finding="confirms")
    h.check("D-old", answers=("q03", "q04"), closed=("W2",))
    h.observe_premise("Obs-other", "A-other")
    assert h.view().records["D-old"] == unchanged
    h.check("D-old", answers=("q03", "q04"), closed=("W2",))


def cycle(h):
    h.child("Aggregate")
    h.child("Child", "Aggregate")
    h.coverage("Aggregate")
    h.send([premise("A1"), decision(), link("Child", "D-old"), link("Child", "Aggregate")])
    h.check("Child", "Aggregate", closed=("Aggregate",))
    h.send(op("work.close", "Aggregate"), h.closer, expect="closure_blocked")
    h.send(op("work.assign", "AS-cycle", work="Child", executor="executor:test"), expect="invalidated_support")
    h.observe_premise()
    h.check("Child", "Aggregate", answers=("q04",), closed=("Aggregate",))
    h.child("W1")
    h.child("W2")
    h.send([link("W1", "W2"), link("W2", "W1")])
    h.check("W1", "W2")


def collections(h):
    for work in ("W1", "W2", "W3"):
        h.child(work)
    h.send([premise("A1"), decision(), link("W1", "D-old")])
    removal = op("dependency.remove", "W1", support="D-old")
    base = h.base
    h.send([removal, link("W2", "D-old"), op("dependency.remove", "W2", support="D-old")])
    last_removal = h.base - 1
    # W1 is affected only at the base, and its own incoming collection changes.
    h.send(link("W1", "A1"))
    base_for_observation = h.base
    h.send([op("dependency.remove", "W1", support="A1"), link("W3", "W1"),
            op("dependency.remove", "W3", support="W1")])
    result = h.send(observation(), observer(), base_for_observation, expect="stale_base")
    assert any(row["key"] == "depends_on:incoming:W1" for row in result["details"]["conflicts"])
    h.observe_premise()
    replacement = decision("D-new", (), (), "D-old")
    result = h.send(replacement, base=base, expect="stale_base")
    assert {"key": "depends_on:incoming:D-old", "changed": last_removal} in result["details"]["conflicts"]
    base = h.base
    h.send([link("W2", "D-old"), op("dependency.remove", "W2", support="D-old")])
    last_removal = h.base - 1
    result = h.send(replacement, base=base, expect="stale_base")
    assert result["details"]["conflicts"] == [{"key": "depends_on:incoming:D-old", "changed": last_removal}]
    h.send(replacement)
    h.check()
    base = h.base
    h.send([premise("A-B"), decision("D-B", ("A1", "A-B"), ())], expect="invalidated_support")
    h.send([premise("A-B"), decision("D-B", ("A-B",), ())])
    revision = h.base - 1
    result = h.send(observation("Obs-B", "A-B"), observer("A-B"), base, expect="stale_base")
    assert {"key": "depends_on:incoming:A-B", "changed": revision} in result["details"]["conflicts"]


def closed_support(h):
    h.child("W2")
    h.child("W3")
    h.coverage(kind="any")
    h.qualify("W2")
    h.send(op("work.accept", "W-root", outcome=h.view().outcome("W-root")), OWNER)
    h.check(closed=("W2", "W-root"))
    h.send(link("W2", "W3"))
    assert [e["type"] for e in h.steps[-1]["events"]] == [
        "DependencyAdded", "WorkReopened", "CommitmentReopened", "ProposalReceipted",
    ]
    h.check("W2", "W-root", closed=("W2", "W-root"))
    h.child("W1")
    h.send(op("work.assign", "AS-unsubmitted", work="W1", executor="executor:test"))
    h.send(premise("A-held"))
    h.send(link("W1", "A-held"))
    h.send(op("result.submit", "Result-fenced", assignment="AS-unsubmitted", candidate=h.candidate),
           role("executor", assignment="AS-unsubmitted"), expect="invalidated_support")
    h.send(op("work.assign", "AS-recovered", work="W1", executor="executor:test"))
    assert h.view().fields("W1")["generation"] == 2
    h.check("W1")


def affected_executor(h):
    h.child("W2")
    h.send([premise("A1"), decision(), link("W2", "D-old")])
    actor = observer()["actor_id"]
    h.send(op("work.assign", "AS-A", work="W2", executor=actor))
    h.send(observation(), observer(), expect="forbidden")
    h.check("A1", "D-old", answers=("q03", "q04"))


def overlay(h):
    fixture = TRACE["continuity_overlay"]
    for key in fixture["unaffected_original_siblings"]:
        h.child(key)
        h.qualify(key)
    scope = fixture["other_commitment"]
    root = "W-doc-root"
    owner = dict(OWNER)
    h.send(op("commitment.create", scope, root=root, statement=fixture["purpose"]), owner, scope=scope)
    approval = h.send(op("commitment.request_acceptance", scope, expires_at=WIRE["proposals"][1]["ops"][0]["expires_at"]),
                      owner, scope=scope, expect="needs_principal")
    h.send(op("approval.answer", approval["details"]["approval_id"], request_digest=approval["digest"],
              decision="approve"), owner, scope=scope)
    planner = dict(h.planner, commitment=scope)
    submitted, stale = (row["work"] for row in fixture["independent_branches"])
    for key in (submitted, stale):
        h.send(op("work.create", key, parent=root, title=key), planner, scope=scope)
    aid, did = fixture["invalidated_assumption"], fixture["decision_under_reconsideration"]
    h.send([premise(aid), decision(did, (aid,), (aid,)), link(stale, did)], planner, scope=scope)
    for work in (submitted, stale):
        assignment = "AS-" + work
        h.send(op("work.assign", assignment, work=work, executor="executor:test"), planner, scope=scope)
        h.send(op("result.submit", "Result-" + work, assignment=assignment, candidate=h.candidate),
               dict(role("executor", assignment=assignment), commitment=scope), scope=scope)
    h.send(h.criterion(submitted, "O-" + submitted), owner, scope=scope)
    h.send(op("run.open", "V-doc", obligation="O-" + submitted, result="Result-" + submitted), planner, scope=scope)
    h.send(observation("Obs-doc", aid), dict(observer(aid), commitment=scope), scope=scope)
    view = h.view()
    for row in fixture["independent_branches"]:
        assert view.fields(row["work"])["state"] == row["state"]
    assert view.fields(aid)["state"] == "invalidated"
    assert view.fields(did)["state"] == "reconsidering"
    h.check(submitted, stale, answers=("q03", "q04", "q10"), closed=fixture["unaffected_original_siblings"])


def rejection_parity(h):
    h.child("W2")
    h.send(premise("A1"))
    current = decision()
    cases = [
        ("extra field", dict(current, extra=True), "invalid_op"),
        ("missing field", {k: v for k, v in current.items() if k != "rationale"}, "invalid_op"),
        ("invalid id", dict(current, id="bad id"), "invalid_op"),
        ("non-array alternatives", dict(current, alternatives="linear"), "invalid_op"),
        ("blank alternatives member", dict(current, alternatives=["linear", " "]), "invalid_op"),
        ("duplicate alternatives", dict(current, alternatives=["linear", "linear"]), "invalid_op"),
        ("blank choice", dict(current, choice=" "), "invalid_op"),
        ("choice outside alternatives", dict(current, choice="other"), "invalid_op"),
        ("blank rationale", dict(current, rationale=" "), "invalid_op"),
        ("invalid support id", dict(current, support=["bad id"]), "invalid_op"),
        ("duplicate supports", dict(current, support=["A1", "A1"]), "invalid_op"),
        ("trigger outside support", dict(current, support=[]), "invalid_op"),
        ("duplicate triggers", dict(current, triggers=["A1", "A1"]), "invalid_op"),
        ("invalid predecessor id", dict(current, supersedes=0), "invalid_op"),
        ("missing assumption", decision(support=("A-missing",), triggers=()), "not_found"),
        ("wrong support kind", decision(support=("W2",), triggers=()), "not_found"),
        ("blank statement", dict(premise("A-other"), statement=" "), "invalid_op"),
        ("blank observer", dict(premise("A-other"), observer=" "), "invalid_op"),
        ("self observer", premise("A-self", h.planner["actor_id"]), "forbidden"),
        ("existing assumption", premise("A1"), "id_exists"),
        ("missing opinion subject", op("decision.opine", "Opinion", decision="D-missing", opinion="Discuss"), "not_found"),
        ("blank opinion", op("decision.opine", "Opinion", decision="D-old", opinion=" "), "invalid_op"),
        ("invalid opinion subject", op("decision.opine", "Opinion", decision=1, opinion="Discuss"), "invalid_op"),
        ("invalid finding", observation(finding="unknown"), "invalid_op"),
        ("missing work", link("W-missing", "A1"), "not_found"),
        ("missing support", link("W2", "A-missing"), "not_found"),
        ("unsupported kind", link("W2", C), "not_found"),
        ("absent dependency", op("dependency.remove", "W2", support="A1"), "not_found"),
    ]
    for label, proposal, code in cases:
        h.send(proposal, observer() if proposal["op"] == "assumption.observe" else None, expect=code, label=label)
    h.send(premise("A-planner", "planner:second"))
    h.send(decision("D-owned", ("A-planner",), ()), role("planner", "planner:second"), expect="forbidden")
    h.send([current, link("W2", "D-old")])
    h.send(current, expect="id_exists")
    opinion = op("decision.opine", "Opinion", decision="D-old", opinion="Discuss")
    h.send(opinion, role("executor"), expect="forbidden")
    h.send(opinion, role("executor", assignment="AS-missing"), expect="forbidden")
    h.send(op("work.assign", "AS-A", work="W2", executor="executor:test"))
    h.send(opinion, role("executor", "executor:wrong", "AS-A"), expect="forbidden")
    h.send(opinion, role("executor", assignment="AS-A"))
    h.send(op("work.assign", "AS-B", work="W2", executor="executor:test"))
    h.send(dict(opinion, id="Opinion-after"), role("executor", assignment="AS-A"), expect="forbidden")
    h.send(decision("D-early", (), (), "D-old"), expect="invalid_transition")
    h.send(link("W2", "D-old"), expect="invalid_transition")
    h.send(premise("A-forbidden"), role("observer"), expect="forbidden")
    h.send(observation(), observer(actor="observer:other"), expect="forbidden")
    h.send(observation(), role("observer", assignment="A1"), expect="forbidden")
    h.send(observation(), observer("A-other"), expect="forbidden")
    h.send(observation(subject="A-missing"), observer("A-missing"), expect="not_found")
    h.send(observation(), dict(observer(), role="planner"), expect="unauthenticated")
    witness = {"candidate": h.candidate, "definition": b"definition",
               "environment": b"environment", "artifact": b"artifact"}
    h.send(observation(), dict(observer(), witness=witness), expect="unauthenticated")
    h.send(observation(), dict(observer(), premise={"artifact": b""}), expect="unauthenticated")
    h.send(observation(), dict(observer(), premise={"artifact": b"x" * (MAX_WITNESS_BYTES + 1)}),
           expect="unauthenticated")
    h.send(observation("Obs-limit", finding="confirms"),
           dict(observer(), premise={"artifact": b"x" * MAX_WITNESS_BYTES}))
    h.observe_premise()
    h.send(decision("D-invalid"), expect="invalidated_support")
    h.check("A1", "D-old")


SCENARIOS = (example, invalidation, supersession, non_trigger, cycle, collections,
             closed_support, affected_executor, overlay, rejection_parity)


def generate_traces():
    traces = {}
    with tempfile.TemporaryDirectory() as temp:
        for scenario in SCENARIOS:
            harness = Trace(Path(temp) / (scenario.__name__ + ".db"))
            scenario(harness)
            traces[scenario.__name__] = harness.steps
    return traces



def reducer_probes():
    names = {
        "test_decisions.test_mixed_graph_trigger_opinion_and_replacement_after_restart",
        "test_decisions.test_removed_and_transient_incoming_membership_stale_supersession",
    }
    mutations = {
        "AssumptionCreated": [("statement", " "), ("observer", " "), ("id", "W2")],
        "DecisionRecorded": [
            ("alternatives", ["linear", "linear"]), ("choice", "outside"), ("rationale", " "),
            ("support", ["bad id"]), ("support", ["W2"]), ("triggers", ["A-missing"]),
            ("supersedes", "D-missing"), ("commitment", "C-missing"),
        ],
        "DecisionOpinionRecorded": [("decision", "A1"), ("opinion", " "), ("author", " ")],
        "PremiseObserved": [
            ("assumption", "W2"), ("finding", "unknown"), ("observer", "observer:other"),
            ("artifact_sha256", "0" * 63), ("artifact_sha256", None),
        ],
        "DependencyAdded": [("id", "A1"), ("support", "C-notify"), ("support", "bad id")],
        "DependencyRemoved": [("support", "A1"), ("id", "A1")],
    }
    seen = set()
    probes = []
    for name in sorted(names):
        entries = ROOT / "testdata/vectors/golden" / name / "events.jsonl"
        projection = empty_projection()
        for event in map(json.loads, entries.read_text().splitlines()):
            kind, data, revision = (event[k] for k in ("type", "data", "revision"))
            end = event["batch_start"] + event["batch_size"] - 1
            cases = []
            if kind in mutations and kind not in seen:
                seen.add(kind)
                cases = [(field, {**data, field: value}) for field, value in mutations[kind]]
                cases += [("extra field", {**data, "extra": True}),
                          ("invalid commitment", {**data, "commitment": "bad id"})]
                cases += [("missing " + field, {k: v for k, v in data.items() if k != field})
                          for field in EVENTS[kind].split()]
            if kind == "DecisionRecorded" and data["supersedes"]:
                cases.append(("invalidated assumption", {**data, "support": ["A1"]}))
            cases = [(label, kind, change) for label, change in cases]
            if kind == "DecisionOpinionRecorded" and name.endswith("after_restart"):
                replacement = decision("D-too-early", (), (), data["decision"])
                del replacement["op"]
                cases.append(("non-reconsidering predecessor", "DecisionRecorded",
                              {**replacement, "commitment": data["commitment"]}))
            for label, kind_to_test, data_to_test in cases:
                try:
                    apply_event(projection, kind_to_test, data_to_test, revision, end)
                except KernelError as exc:
                    assert exc.code == "integrity_error", (kind_to_test, label, exc)
                    probes.append({"scenario": name, "label": label, "type": kind_to_test,
                                   "revision": revision, "data": data_to_test,
                                   "code": exc.code, "error_revision": exc.details["revision"]})
                else:
                    raise AssertionError((kind_to_test, label, data_to_test))
            projection = apply_event(projection, kind, data, revision, end, event_version=event["event_version"])
    assert seen == mutations.keys()
    return probes


def main():
    traces = generate_traces()
    traces["reducer_probes"] = reducer_probes()
    target = Path(__file__).with_name("traces.json")
    with target.open("w") as out:
        out.write('{"_comment":"Generated with python3.14 -I internal/kernel/ops/decision/testdata/generate.py using the pinned Python reference gate and vectors."')
        for scenario, cases in traces.items():
            out.write(f',\n"{scenario}":[\n')
            out.write(",\n".join(json.dumps(case, sort_keys=True) for case in cases))
            out.write("\n]")
        out.write("\n}\n")


if __name__ == "__main__":
    main()
