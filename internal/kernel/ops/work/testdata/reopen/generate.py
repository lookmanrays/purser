"""Generate proposal traces using the Python reference from the repository root."""
import json
from pathlib import Path
import sys

sys.path.insert(0, str(Path("reference/python").resolve()))

from purser.kernel.gate import Admission, admit
from purser.kernel.workops import WorkAdmission
from purser.kernel.projector import apply_event
from purser.kernel.wire import KernelError
from tests.test_work import C, OWNER, TIMES, WorkTests, role

ROOT = "W-root"


def operation(name, identity, **fields):
    return {"op": name, "id": identity, **fields}


class Trace(WorkTests):
    def __init__(self):
        super().__init__()
        self.setUp()
        self.steps = []

    def step(self, label, action, run):
        previous = self.store.snapshot()
        before = previous["revision"]
        result = run(previous)
        after = self.store.snapshot()
        events = self.store.verified_changes_since(before)
        self.base = after["revision"]
        self.steps.append({
            "label": label,
            **action,
            **({"receipt": result} if result is not None else {}),
            "events": [{k: e[k] for k in ("type", "event_version", "data")} for e in events],
            "records": [row for row in after["projection"]["records"] if row["changed"] > before],
            "edges": [edge for edge in after["projection"]["edges"] if edge["changed"] > before],
        })
        return result

    def send(self, op, binding=None, base=None, allow=False, *, expect="ok", label=None):
        binding = binding or self.planner
        proposal = {
            "v": 1, "proposal_id": f"p-reopen-{len(self.steps) + 1}", "commitment": C,
            "base_revision": self.base if base is None else base, "ops": op if isinstance(op, list) else [op],
            "justification": [],
        }
        recorded_binding = dict(binding)
        if "witness" in recorded_binding:
            recorded_binding["witness"] = {
                k: v.decode("utf-8") if isinstance(v, bytes) else v for k, v in binding["witness"].items()
            }
        receipt = self.step(label or f'{proposal["ops"][0]["op"]} {proposal["ops"][0]["id"]}',
                            {"proposal": proposal, "binding": recorded_binding},
                            lambda _: admit(self.store, binding, proposal, clock=lambda: TIMES[2]))
        assert receipt["code"] == expect, (label, op, receipt)
        return receipt

    def raw_dependency(self, work, support, *, settle=False):
        data = {"id": work, "commitment": C, "support": support}
        inputs = [{"type": "DependencyAdded", "event_version": 1, "data": data}]
        proposal_id = f"p-reopen-{len(self.steps) + 1}"

        def run(_):
            def decide(snapshot, at):
                admission = Admission(snapshot, at, OWNER, {"commitment": C}, None, None)
                admission.emit(inputs[0]["type"], data)
                if settle:
                    WorkAdmission(admission).reopen_changed()
                return admission.events, None

            self.store.transact(OWNER["actor_id"], proposal_id, lambda: TIMES[2], decide)

        self.step(f"dependency {work} on {support}",
                  {"input_events": inputs, "settle": settle, "proposal_id": proposal_id}, run)

    def enroll(self, work, version=1):
        self.send(self.criterion(work, "O-" + work, version), OWNER)

    def bind(self, work, assignment):
        return self.send(operation("work.assign", assignment, work=work, executor="executor:test"))

    def result(self, work, assignment):
        self.send(operation("result.submit", "R-" + work, assignment=assignment, candidate=self.candidate),
                  role("executor", assignment=assignment))

    def waiver(self, work, version=1):
        return operation("obligation.waive", f"Waive-{work}-{version}", obligation="O-" + work,
                         version=version, result="R-" + work, reason="Reviewed the result")

    def qualify(self, work):
        self.enroll(work)
        assignment = "AS-" + work
        self.bind(work, assignment)
        self.result(work, assignment)
        self.send(self.waiver(work), OWNER)
        self.close(work)

    def accept(self):
        self.send(operation("work.accept", ROOT, outcome=self.view().outcome(ROOT)), OWNER)


def reopen_ancestors(h):
    h.child("Parent")
    h.child("Leaf", "Parent")
    h.coverage("Parent")
    h.enroll("Leaf")
    result = h.submit("Leaf", "leaf")
    run, observation, _ = h.run_verification("O-Leaf", result, "leaf")
    h.close("Leaf")
    h.close("Parent")
    h.evidence(run, observation, "E-conflicting", "fail")
    last = h.steps[-1]
    assert [e["data"]["id"] for e in last["events"] if e["type"] == "WorkReopened"] == ["Leaf", "Parent"]


def reopen_commitment(h):
    h.child("Leaf")
    h.coverage()
    h.qualify("Leaf")
    h.accept()
    h.send([
        operation("work.assign", "AS-rework", work="Leaf", executor="executor:next"),
        operation("work.coverage", ROOT, kind="all", k=None),
    ])
    assert [e["type"] for e in h.steps[-1]["events"]] == [
        "WorkAssigned", "WorkReopened", "CommitmentReopened", "CoverageSet", "ProposalReceipted",
    ]


def support_transitions(h):
    for work in ("Support", "Aggregate", "Fenced-A", "Fenced-B"):
        h.child(work)
    h.child("Child", "Aggregate")
    h.coverage("Aggregate")
    h.raw_dependency("Aggregate", "Support")
    h.raw_dependency("Fenced-A", "Support")
    h.raw_dependency("Fenced-B", "Support")
    h.qualify("Support")
    h.bind("Fenced-A", "AS-fenced-a")
    h.bind("Fenced-B", "AS-fenced-b")
    h.enroll("Support", 2)
    h.send(h.waiver("Support", 2), OWNER)
    before = h.store.snapshot()
    h.close("Support")
    closing = h.steps[-1]
    events = closing["events"]
    work_closed, transition = events[:2]
    revision = before["revision"] + 1
    tentative = apply_event(before["projection"], work_closed["type"], work_closed["data"],
                            revision, h.base)
    invalid = []
    for changes in ({"generation": True}, {"causes": ["Support"]}, {"supports": {}}):
        data = {**transition["data"], **changes}
        try:
            apply_event(tentative, transition["type"], data, revision + 1, h.base)
        except KernelError as exc:
            assert exc.code == "integrity_error"
            invalid.append({"data": data, "code": exc.code})
        else:
            raise AssertionError(f"reference accepted corrupt support transition {data}")
    closing["invalid_transitions"] = invalid
    assert [e["data"]["id"] for e in events if e["type"] == "WorkSupportUpdated"] == [
        "Aggregate", "Fenced-A", "Fenced-B",
    ]
    assert all(h.view().graph.transition(key) is None for key in ("Aggregate", "Fenced-A", "Fenced-B"))
    h.bind("Fenced-A", "AS-recovered")
    assert h.view().fields("Fenced-A")["state"] == "assigned"


def refusal_setup(h):
    for work in ("Support", "Waiting", "Executor", "Submitted"):
        h.child(work)
    h.raw_dependency("Executor", "Support")
    h.raw_dependency("Submitted", "Support")
    h.qualify("Support")
    h.bind("Executor", "AS-executor")
    h.enroll("Submitted")
    h.bind("Submitted", "AS-submitted")
    h.result("Submitted", "AS-submitted")
    h.raw_dependency("Support", "Waiting")


def support_refusals(h):
    refusal_setup(h)
    signed = role("executor", assignment="AS-executor")
    h.send(operation("work.create", "New-child", parent="Executor", title="Blocked child"),
           signed, expect="forbidden")
    h.send(operation("work.assign", "AS-retry", work="Executor", executor="executor:test"),
           expect="invalidated_support")
    h.send(operation("result.submit", "R-executor", assignment="AS-executor", candidate=h.candidate),
           signed, expect="invalidated_support")
    h.send(operation("run.open", "V-blocked", obligation="O-Submitted", result="R-Submitted"),
           expect="invalidated_support")
    h.send(h.waiver("Submitted"), OWNER, expect="invalidated_support")


def support_reads(h):
    for work in ("Support", "Executor", "Submitted"):
        h.child(work)
    h.child("Support-child", "Support")
    h.coverage("Support")
    h.qualify("Support-child")
    h.close("Support")
    h.raw_dependency("Executor", "Support")
    h.raw_dependency("Submitted", "Support")
    h.bind("Executor", "AS-executor")
    h.enroll("Submitted")
    h.bind("Submitted", "AS-submitted")
    h.result("Submitted", "AS-submitted")
    base = h.base
    h.coverage("Support")  # Versions only the support record. Its qualifying outcome stays the same.
    signed = role("executor", assignment="AS-executor")
    for binding, op in (
        (signed, operation("work.create", "New-child", parent="Executor", title="Stale read")),
        (h.planner, operation("work.assign", "AS-retry", work="Executor", executor="executor:test")),
        (signed, operation("result.submit", "R-executor", assignment="AS-executor", candidate=h.candidate)),
        (h.planner, operation("run.open", "V-stale", obligation="O-Submitted", result="R-Submitted")),
        (OWNER, h.waiver("Submitted")),
        (signed, operation("assignment.dispatch", "AS-executor")),
    ):
        receipt = h.send(op, binding, base, expect="stale_base")
        assert [row["key"] for row in receipt["details"]["conflicts"]] == ["Support"], receipt

    # Dispatch also reads the work's criteria, beyond Graph.Supports.
    base = h.base
    h.enroll("Executor")
    receipt = h.send(operation("assignment.dispatch", "AS-executor"), signed, base, expect="stale_base",
                     label="dispatch after a new criterion")
    assert [row["key"] for row in receipt["details"]["conflicts"]] == ["O-Executor"], receipt


def dispatch(h):
    h.child("Accepted")
    h.child("Released")
    h.coverage(kind="any")
    h.qualify("Accepted")
    h.bind("Released", "AS-previous")
    prior = role("executor", assignment="AS-previous")
    previous = operation("assignment.dispatch", "AS-previous")
    for _ in range(2):
        h.send(previous, prior)
        assert [e["type"] for e in h.steps[-1]["events"]] == ["ProposalReceipted"]

    h.send(previous, h.planner, expect="forbidden", label="dispatch by planner")
    h.send(previous, role("executor", "executor:wrong", "AS-previous"), expect="forbidden",
           label="dispatch by other executor")
    h.send(previous, role("executor", assignment="AS-other"), expect="forbidden",
           label="dispatch with a different binding assignment")
    h.send(operation("assignment.dispatch", "AS-missing"), role("executor", assignment="AS-missing"),
           expect="forbidden")
    h.send(operation("assignment.dispatch", "invalid id"), prior, expect="invalid_op")
    h.send(operation("assignment.dispatch", "AS-previous", extra=True), prior, expect="invalid_op")
    h.bind("Released", "AS-released")
    h.send(previous, prior, expect="forbidden", label="dispatch superseded assignment")
    h.result("Released", "AS-released")
    h.send(operation("assignment.dispatch", "AS-released"), role("executor", assignment="AS-released"),
           expect="invalid_transition", label="dispatch after result submission")
    h.bind("Released", "AS-waiting")
    h.accept()
    h.send(operation("assignment.dispatch", "AS-waiting"), role("executor", assignment="AS-waiting"),
           expect="invalid_transition", label="dispatch after commitment satisfaction")


def dispatch_support(h):
    refusal_setup(h)
    h.send(operation("assignment.dispatch", "AS-executor"), role("executor", assignment="AS-executor"),
           expect="invalidated_support")


def settle_nonwork(h):
    h.child("Leaf")
    h.child("Waiting")
    h.coverage(kind="any")
    h.qualify("Leaf")
    h.accept()
    h.raw_dependency("Leaf", "Waiting", settle=True)
    assert [e["type"] for e in h.steps[-1]["events"]] == [
        "DependencyAdded", "WorkReopened", "CommitmentReopened",
    ]


def main():
    scenarios = (reopen_ancestors, reopen_commitment, support_transitions, support_refusals,
                 support_reads, dispatch, dispatch_support, settle_nonwork)
    comment = ("Generated with python3 -I -B internal/kernel/ops/work/testdata/reopen/generate.py "
               "from the repository root. Runs reference work proposals on fresh SQLite stores and "
               "feeds DependencyAdded directly to the reference projector. Each step records the exact "
               "receipt, durable batch and domain rows changed at that step.")
    output = ['{', '  "_comment": ' + json.dumps(comment) + ',']
    for i, scenario in enumerate(scenarios):
        trace = Trace()
        try:
            scenario(trace)
            output.append(f'  "{scenario.__name__}": [')
            output.append(",\n".join("    " + json.dumps(step, sort_keys=True) for step in trace.steps))
            output.append("  ]" + ("," if i + 1 < len(scenarios) else ""))
        finally:
            trace.doCleanups()
    output.append("}")
    Path(__file__).with_name("traces.json").write_text("\n".join(output) + "\n", encoding="utf-8")


if __name__ == "__main__":
    main()
