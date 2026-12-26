"""Generate admission parity with the Python gate and synthetic Git facts.

Run from the repository root with Python 3.11 or newer:
    python3 -IB internal/kernel/ops/effect/testdata/ops/generate.py
"""

import json
import sys
import tempfile
from contextlib import contextmanager
from datetime import datetime
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = next(parent for parent in HERE.parents if (parent / "go.mod").is_file())
sys.path.insert(0, str(ROOT / "reference/python"))

from purser.kernel import effectops
from purser.kernel.artifacts import Artifacts
from purser.kernel.gate import admit, authorize_attempt, redelivery
from purser.kernel.store import Store
from purser.kernel.wire import KernelError, format_time
from purser.kernel.workview import WorkView
from tests import test_decisions as decisions
from tests import test_effects as effects
from tests import test_work as work


INTENT, SLOT, GRANT = effects.INTENT, effects.SLOT, effects.GRANT
AT, EXPIRY = effects.AT, effects.EXPIRY
PLANNER = work.role("planner")
EXECUTOR = work.role("executor", GRANT["grantee"], INTENT["assignment"])
BROKER = effects.cutoff_role()
REVOKE = {"op": "grant.revoke", "id": GRANT["id"]}
REQUEST = {"op": "effect.request", "id": INTENT["effect"], "intent": INTENT}
PREPARED = dict(EXECUTOR, git_preparation=effects.prepare())
DISPATCH = {"op": "effect.authorize", "id": "T1", "effect": INTENT["effect"]}
STAGES = ("active", "declared", "assigned", "granted", "ready", "dispatching")


def observer(proof, **binding):
    return dict(work.role("observer", "observer:git", proof["attempt"]), git_observation=proof, **binding)


class Trace:
    def __init__(self, path):
        self.store = Store(path)
        self.store.initialize()
        self.head = 0
        self.serial = 0
        self.steps = []

    def step(self, name, op=None, binding=None, *, proposal=None, method="admit", base=None, at=AT, code="ok"):
        self.serial += 1
        if proposal is None:
            proposal = effects.frame(f"p-effect-{self.serial}", self.head if base is None else base, op,
                                     binding["commitment"] or work.C)
            if isinstance(op, list):
                proposal["ops"] = op
        wire_binding = binding
        if "premise" in binding:
            wire_binding = dict(binding, premise={"artifact_utf8": binding["premise"]["artifact"].decode()})
        item = {"name": name, "at": at, "binding": wire_binding, "proposal": proposal}
        clock = lambda: datetime.fromisoformat(at)
        receipt = None
        try:
            if method == "cutoff":
                receipt, release = authorize_attempt(self.store, binding, proposal, clock=clock)
                item["release"] = release
            elif method == "lookup":
                item["lookup"] = True
                receipt = redelivery(self.store, binding, proposal)
            else:
                receipt = admit(self.store, binding, proposal, clock=clock)
        except KernelError as error:
            assert error.code == code, (name, code, error)
            item["error"] = error.code
        else:
            assert (receipt["code"] if receipt else None) == code, (name, code, receipt)
            item["receipt"] = receipt

        events = self.store.verified_changes_since(self.head)
        if events:
            self.head = events[-1]["revision"]
            assert receipt is not None and receipt["revision"] == self.head
            assert events[-1]["type"] == "ProposalReceipted"
            assert events[-1]["data"] == {k: v for k, v in receipt.items() if k != "revision"}
            item["events"] = [{k: e[k] for k in ("type", "event_version", "data")} for e in events[:-1]]
        for event in events:
            if event["type"] == "GitEffectObserved":
                sha = event["data"]["artifact_sha256"]
                item["artifact"] = {"sha256": sha, "text": Artifacts(self.store.path).read(sha).decode()}
        self.steps.append(item)
        return item

    def approve(self, held, *, scope=work.C, at=AT):
        receipt = held["receipt"]
        answer = {"op": "approval.answer", "id": receipt["details"]["approval_id"],
                  "request_digest": receipt["digest"], "decision": "approve"}
        return self.step("answer grant", answer, dict(work.OWNER, commitment=scope), at=at)

    def synthesize_observation(self, name, proof, *, effect=INTENT["effect"], attempt=None, binding=None, at=AT,
                               code="ok", observation_id="Obs-Git"):
        op = {"op": "effect.reconcile", "id": observation_id, "effect": effect, "attempt": attempt or proof["attempt"]}
        return self.step(name, op, binding or observer(proof), at=at, code=code)

    def assign(self, binding=EXECUTOR, intent=INTENT, *, result="Result-B"):
        self.step("assign executor", {"op": "work.assign", "id": intent["assignment"], "work": intent["work"],
                                     "executor": binding["actor_id"]},
                  dict(PLANNER, commitment=binding["commitment"]))
        self.step("submit candidate", {"op": "result.submit", "id": result, "assignment": intent["assignment"],
                                       "candidate": intent["target"]}, binding)

    def view(self):
        return WorkView(self.store.snapshot()["projection"])


def active(trace):
    for proposal, receipt, at in zip(work.WIRE["proposals"], work.WIRE["expected"]["admission_replies"], work.TIMES,
                                     strict=True):
        trace.step(proposal["proposal_id"], proposal=proposal, at=format_time(at), binding=work.OWNER, code=receipt["stdout"]["receipt"]["code"])


def declared(trace):
    trace.step("create work", {"op": "work.create", "id": INTENT["work"], "parent": "W-root",
                               "title": "Implement W2"}, PLANNER)
    trace.step("assign first generation", {"op": "work.assign", "id": "AS-A", "work": INTENT["work"],
                                           "executor": "executor:alpha"}, PLANNER)
    trace.step("require effect", SLOT, PLANNER)


def assigned(trace):
    trace.assign()


def granted(trace):
    trace.approve(trace.step("hold grant", GRANT, EXECUTOR, code="needs_principal"))


def ready(trace):
    trace.step("bind immutable intent", REQUEST, PREPARED)


def dispatching(trace):
    trace.step("authorize first attempt", DISPATCH, BROKER, method="cutoff")


setups = {}
cases = {}


@contextmanager
def case(name, stage):
    with tempfile.TemporaryDirectory() as directory:
        trace = Trace(Path(directory) / "fixture.db")
        for setup in (active, declared, assigned, granted, ready, dispatching):
            trace.steps = []
            setup(trace)
            assert setups.setdefault(setup.__name__, trace.steps) == trace.steps
            if setup.__name__ == stage:
                break
        assert setup.__name__ == stage
        trace.steps = []
        yield trace
        cases[name] = {"stage": stage, "steps": trace.steps}


def cutoff_cases():
    with case("revoke_then_authorize", "ready") as trace:
        trace.step("revoke", REVOKE, work.OWNER)
        trace.step("cutoff", DISPATCH, BROKER, method="cutoff", code="grant_revoked")

    with case("authorize_then_revoke", "ready") as trace:
        trace.step("cutoff", DISPATCH, BROKER, method="cutoff")
        trace.step("revoke", REVOKE, work.OWNER)
        trace.synthesize_observation("settle after revocation and expiry",
                                     effects.report(branch_tip=work.TRACE["subjects"]["L"]["digest"]), at=EXPIRY)
        trace.step("deny second attempt", dict(DISPATCH, id="T2"), BROKER, method="cutoff", at=EXPIRY,
                   code="effect_unavailable")

    with case("expiry_then_authorize", "ready") as trace:
        trace.step("cutoff", DISPATCH, BROKER, method="cutoff", at=EXPIRY, code="grant_expired")


def recovery_cases():
    with case("fenced_writer", "dispatching") as trace:
        trace.synthesize_observation("recover first attempt", effects.report(state="confirmed_absent"))
        trace.step("fresh second attempt", dict(DISPATCH, id="T2"), BROKER, method="cutoff")
        trace.synthesize_observation("settle second attempt", effects.report("T2"), observation_id="Obs-T2")

    with case("writer_may_apply", "dispatching") as trace:
        trace.synthesize_observation("recover first attempt", effects.report(state="pending"))
        trace.step("deny second attempt", dict(DISPATCH, id="T2"), BROKER, method="cutoff", code="effect_unavailable")

    with case("inconsistent_receipt", "dispatching") as trace:
        trace.synthesize_observation("recover first attempt", effects.report(
            state="pending", reason="receipt_history_inconsistent", branch_tip=INTENT["target"]["digest"],
            writer_quiescent=True, receipt_target=INTENT["target"]["digest"]))
        trace.step("deny second attempt", dict(DISPATCH, id="T2"), BROKER, method="cutoff", code="effect_unavailable")


def overlap_case():
    with case("cross_commitment_ref", "ready") as trace:
        scope, root, worker = "C-other", "W-other", "executor:elsewhere"
        owner = dict(work.OWNER, commitment=scope)
        intent = dict(INTENT, commitment=scope, work=root, generation=1, assignment="AS-other",
                      effect="F-other", grant="G-other")
        executor = dict(work.role("executor", worker, intent["assignment"]), commitment=scope)
        broker = dict(effects.cutoff_role(intent), commitment=scope)
        trace.step("create other commitment", {"op": "commitment.create", "id": scope, "root": root,
                                              "statement": "Independent commitment"}, owner)
        trace.approve(trace.step("hold other commitment",
                                 {"op": "commitment.request_acceptance", "id": scope, "expires_at": EXPIRY},
                                 owner, code="needs_principal"), scope=scope)
        trace.step("require effect in other commitment", dict(SLOT, id=intent["effect"], work=root), owner)
        trace.assign(executor, intent, result="Result-other")
        grant = dict(GRANT, id=intent["grant"], work=root, assignment=intent["assignment"], generation=1, grantee=worker)
        trace.approve(trace.step("hold other grant", grant, executor, code="needs_principal"), scope=scope)
        trace.step("bind other intent", dict(REQUEST, id=intent["effect"], intent=intent),
                   dict(executor, git_preparation=effects.prepare(intent)))
        before = trace.head
        trace.step("other cutoff", dict(DISPATCH, id="T-other-private", effect=intent["effect"]), broker, method="cutoff")
        trace.step("stale across commitments", DISPATCH, BROKER, base=before, method="cutoff", code="stale_base")
        trace.step("overlap from fresh base", DISPATCH, BROKER, method="cutoff", code="ref_unresolved")
        proof = effects.report("T-other-private", state="confirmed_absent", intent=intent)
        trace.synthesize_observation("settle other commitment", proof, effect=intent["effect"],
                                     binding=observer(proof, commitment=scope))
        trace.step("stale across completed attempt", DISPATCH, BROKER, base=before, method="cutoff", code="stale_base")
        trace.step("ref can be dispatched again", DISPATCH, BROKER, method="cutoff")


def retry_case():
    with case("logical_and_transport_retries", "granted") as trace:
        original = trace.step("original request", REQUEST, PREPARED)["proposal"]
        cutoff = trace.step("original cutoff", DISPATCH, BROKER, method="cutoff")["proposal"]
        no_proof = {key: value for key, value in BROKER.items() if key != "git_preparation"}
        trace.step("transport retry does not release", proposal=cutoff, binding=no_proof, method="cutoff")
        trace.synthesize_observation("settle", effects.report())
        trace.step("current logical receipt from old base", REQUEST, EXECUTOR, base=0, at=EXPIRY)
        trace.step("batched retry reads dependencies", [REQUEST, REQUEST], EXECUTOR, base=0, at=EXPIRY, code="stale_base")
        trace.step("unchanged transport receipt", proposal=original, binding=EXECUTOR, method="lookup")
        trace.step("historical assignment fails prior access", proposal=original, binding=dict(EXECUTOR, assignment="AS-A"),
                   method="lookup", code="unauthenticated")
        trace.step("different intent", dict(REQUEST, intent=dict(INTENT, purpose="Different purpose")), EXECUTOR,
                   code="intent_conflict")


def approval_cases():
    with case("approved_future_grant", "declared") as trace:
        held = trace.step("future assignment grant", GRANT, PLANNER, code="needs_principal")
        trace.approve(held)
        trace.step("finalized origin", proposal=held["proposal"], binding=PLANNER, method="lookup")
        trace.assign()
        trace.step("use grant after assignment", REQUEST, PREPARED)

    with case("approval_stale_expired_and_denied", "declared") as trace:
        held = trace.step("future assignment grant", GRANT, PLANNER, code="needs_principal")
        trace.assign()
        trace.approve(held)
        trace.step("finalized stale origin", proposal=held["proposal"], binding=PLANNER, method="lookup", code="stale_base")
        trace.step("hold at expiry", GRANT, EXECUTOR, at=EXPIRY, code="approval_expired")
        held = trace.step("current assignment grant", GRANT, EXECUTOR, code="needs_principal")
        trace.approve(held, at=EXPIRY)
        trace.step("finalized expired origin", proposal=held["proposal"], binding=EXECUTOR, method="lookup",
                   code="approval_expired")
        held = trace.step("hold for denial", GRANT, EXECUTOR, code="needs_principal")
        receipt = held["receipt"]
        trace.step("deny grant", {"op": "approval.answer", "id": receipt["details"]["approval_id"],
                                  "request_digest": receipt["digest"], "decision": "deny"}, work.OWNER)
        trace.step("finalized denied origin", proposal=held["proposal"], binding=EXECUTOR, method="lookup",
                   code="approval_denied")


def artifacts_case():
    with case("canonical_observations", "dispatching") as trace:
        trace.synthesize_observation("pending report has null fields", effects.report(state="pending"))
        trace.synthesize_observation("terminal report has integer count and full ids", effects.report(),
                                     observation_id="Obs-terminal")


def malformed_cases():
    with case("operator_validation", "assigned") as trace:
        for index, op in enumerate((SLOT, GRANT, REVOKE, REQUEST, DISPATCH, {
                "op": "effect.reconcile", "id": "Obs-Git", "effect": INTENT["effect"], "attempt": "T1"})):
            trace.step(f"extra field on {op['op']}", dict(op, extra=index), work.OWNER, code="invalid_op")
        for field in ("id", "work", "slot", "repository"):
            trace.step(f"bad {field} id", dict(SLOT, **{field: "bad id"}), PLANNER, code="invalid_op")
        for field, value in (("paths", []), ("paths", ["z", "a"]), ("paths", ["a", "a"]), ("paths", ["../a"]),
                             ("resource", "refs/tags/demo"), ("repository_instance", "A"*64)):
            trace.step(f"bad slot {field} {value}", dict(SLOT, **{field: value}), PLANNER, code="invalid_op")
        for field, value in (("expires_at", "tomorrow"), ("generation", True), ("generation", 0), ("grantee", 3),
                             ("grantee", " "), ("grantee", "broker:git"), ("grantee", "observer:git"),
                             ("grantee", work.OWNER["actor_id"]), ("id", GRANT["assignment"])):
            trace.step(f"bad grant {field} {value}", dict(GRANT, **{field: value}), PLANNER, code="invalid_op")
        trace.step("request intent must be closed", dict(REQUEST, intent=dict(INTENT, extra=True)), EXECUTOR, code="invalid_op")
        trace.step("request id must match intent", dict(REQUEST, id="F-other"), EXECUTOR, code="invalid_op")
        for op in (GRANT, DISPATCH):
            trace.step(f"{op['op']} must be sole before binding checks", [op, REVOKE], work.OWNER, code="invalid_op")

        trace.step("executor cannot declare slot", SLOT, EXECUTOR, code="forbidden")
        trace.step("planner cannot revoke", REVOKE, PLANNER, code="forbidden")
        trace.step("grant executor must be grantee", GRANT, dict(EXECUTOR, actor_id="executor:other"), code="forbidden")
        trace.step("request wrong assignment", REQUEST, dict(PREPARED, assignment="AS-A"), code="forbidden")
        trace.step("request wrong actor", REQUEST, dict(PREPARED, actor_id="executor:other"), code="forbidden")
        trace.step("broker proof required", DISPATCH,
                   {key: value for key, value in BROKER.items() if key != "git_preparation"}, code="forbidden")
        trace.step("broker must own effect", DISPATCH, dict(BROKER, assignment="F-other"), code="forbidden")
        trace.step("non-broker actor refused", DISPATCH, dict(BROKER, actor_id="broker:other"), code="forbidden")
        trace.step("revoke absent grant", REVOKE, work.OWNER, code="not_found")


def scoped_cases():
    with case("operator_scope", "assigned") as trace:
        trace.step("require duplicate id", SLOT, PLANNER, code="id_exists")
        trace.step("require occupied slot", dict(SLOT, id="F-new"), PLANNER, code="slot_occupied")
        trace.step("require absent work", dict(SLOT, id="F-new", work="W-absent"), PLANNER, code="not_found")
        for field, value in (("slot", "unused"), ("repository", "R-other"), ("resource", "refs/heads/other"),
                             ("paths", ["forbidden.py"]), ("grantee", "executor:other"), ("generation", 1),
                             ("assignment", "AS-A")):
            trace.step(f"grant must match {field}", dict(GRANT, **{field: value}), PLANNER, code="scope_mismatch")
        trace.step("future generation must match", dict(GRANT, assignment="AS-next"), PLANNER, code="scope_mismatch")
        trace.step("grant missing work", dict(GRANT, work="W-absent"), PLANNER, code="not_found")
        trace.step("grant duplicate id", dict(GRANT, id=SLOT["id"]), PLANNER, code="id_exists")
        trace.step("missing preparation", REQUEST, EXECUTOR, code="witness_mismatch")
        trace.step("mismatched digest", REQUEST, dict(EXECUTOR, git_preparation=effects.prepare(dict(INTENT, purpose="Different purpose"))),
                   code="witness_mismatch")
        trace.step("request id of another kind", dict(REQUEST, id=INTENT["work"], intent=dict(INTENT, effect=INTENT["work"])),
                   PREPARED, code="id_exists")
        trace.step("missing grant", REQUEST, PREPARED, code="scope_mismatch")
        trace.step("authorize required effect", DISPATCH, BROKER, method="cutoff", code="effect_unavailable")
        trace.step("competing commitment starts proposed",
                   {"op": "commitment.create", "id": "C-other", "root": "W-other", "statement": "Independent commitment"},
                   dict(work.OWNER, commitment="C-other"))
        trace.step("foreign effect id is masked", dict(SLOT, work="W-other"), dict(work.OWNER, commitment="C-other"),
                   code="not_found")
        trace.step("intent commitment foreign", dict(REQUEST, intent=dict(INTENT, commitment="C-other")), PREPARED,
                   code="not_found")

    with case("immutable_subject", "granted") as trace:
        for field, value, code in (
            ("resource", "refs/heads/other", "scope_mismatch"), ("repository", "R-other", "scope_mismatch"),
            ("generation", 1, "scope_mismatch"), ("grant", "G-unknown", "scope_mismatch"),
            ("target", work.TRACE["subjects"]["L"], "inactive_assignment"),
        ):
            intent = dict(INTENT, **{field: value})
            trace.step(f"request live authority validates {field}", dict(REQUEST, intent=intent),
                       dict(EXECUTOR, git_preparation=effects.prepare(intent)), code=code)
        for proof in (effects.prepare(paths=["forbidden.py"]), effects.prepare(instance="6"*64)):
            trace.step("request measured paths and instance must match", REQUEST,
                       dict(EXECUTOR, git_preparation=proof), code="scope_mismatch")
        trace.step("cannot replace unbound slot reservation", dict(REQUEST, id="F-other", intent=dict(INTENT, effect="F-other")),
                   dict(EXECUTOR, git_preparation=effects.prepare(dict(INTENT, effect="F-other"))), code="slot_occupied")
        trace.step("expired grant cannot bind", REQUEST, PREPARED, at=EXPIRY, code="grant_expired")


def observation_rejections():
    with case("observation_validates_exact_attempt_and_evidence", "dispatching") as trace:
        normal = effects.report()
        for binding in (EXECUTOR, work.role("observer", "observer:git", "T1"),
                        observer(normal, actor_id="broker:git"), observer(normal, assignment="T2")):
            trace.synthesize_observation("observer independence and proof required", normal, binding=binding, code="forbidden")
        trace.synthesize_observation("existing id cannot be observation", normal, observation_id="T1", code="id_exists")
        trace.synthesize_observation("unknown attempt", effects.report("T-unknown"), code="not_found")
        trace.synthesize_observation("unknown effect", normal, effect="F-unknown", code="not_found")

        absent = effects.report(state="confirmed_absent")
        new_oid = INTENT["target"]["digest"]
        variants = [
            (absent, {"reason": "writer_active"}),
            (absent, {"matching_transitions": 1}),
            (absent, {"receipt_target": new_oid}),
            (absent, {"branch_tip": new_oid}),
            (normal, {"reason": "writer_active"}),
            (normal, {"matching_transitions": 0}),
            (normal, {"receipt_target": INTENT["expected_old"]["digest"]}),
            (normal, {"branch_tip": None}),
            (normal, {"writer_quiescent": False}),
            (normal, {"history_intact": False}),
            (normal, {"receipt_ref": "refs/purser/receipts/" + "4"*64}),
            (normal, {"repository_instance": "6"*64}),
            (normal, {"intent_digest": "4"*64}),
            (normal, {"attempt": "T2"}),
            (normal, {"repository": "R-other"}),
            (normal, {"resource": "refs/heads/other"}),
            (normal, {"expected_old": new_oid}),
            (normal, {"target": INTENT["expected_old"]["digest"]}),
        ]
        for proof, change in variants:
            trace.synthesize_observation(f"{proof['state']} rejects {next(iter(change))}", dict(proof, **change),
                                         attempt="T1", binding=dict(observer(normal), git_observation=dict(proof, **change)),
                                         code="witness_mismatch")
        trace.synthesize_observation("valid absence", absent)
        trace.step("cutoff id cannot be reused", DISPATCH, BROKER, method="cutoff", code="id_exists")
        for field, value in (("changed_paths", ["notify/delivery.py"]), ("repository_instance", "6"*64),
                             ("intent_digest", "4"*64)):
            trace.step(f"cutoff rechecks {field}", dict(DISPATCH, id="T2"), effects.cutoff_role(**{field: value}),
                       method="cutoff", code="witness_mismatch")
        trace.step("next cutoff", dict(DISPATCH, id="T2"), BROKER, method="cutoff")
        trace.synthesize_observation("old attempt cannot reconcile", normal, observation_id="Obs-late", code="invalid_transition")


def changed_authority_cases():
    with case("replacement_reads_earlier_grant", "ready") as trace:
        replacement = dict(INTENT, effect="F-new", grant="G-new")
        op = dict(REQUEST, id=replacement["effect"], intent=replacement)
        executor = dict(EXECUTOR, git_preparation=effects.prepare(replacement))
        trace.approve(trace.step("hold replacement grant", dict(GRANT, id="G-new"), EXECUTOR, code="needs_principal"))
        trace.step("eligible prior effect holds slot", op, executor, code="slot_occupied")
        before = trace.head
        trace.step("revoke prior grant", REVOKE, work.OWNER)
        trace.step("reject repeated revocation", REVOKE, work.OWNER, code="already_decided")
        trace.step("stale replacement reads original grant", op, executor, base=before, code="stale_base")
        trace.step("replacement after revocation", op, executor)
        trace.step("superseded effect can report current disposition", REQUEST, EXECUTOR, base=before)

    with case("invalidation_before_cutoff", "ready") as trace:
        trace.step("attach support", [decisions.premise("A1"), decisions.decision(), decisions.link("W2", "D-old")], PLANNER)
        before = trace.head
        trace.step("invalidate support", decisions.observation(), decisions.observer())
        trace.step("stale cutoff reads support", DISPATCH, BROKER, base=before, method="cutoff", code="stale_base")
        trace.step("cutoff with invalid current support", DISPATCH, BROKER, method="cutoff", code="invalidated_support")

    with case("reconcile_retired_assignment", "dispatching") as trace:
        trace.step("replace assignment", {"op": "work.assign", "id": "AS-C", "work": INTENT["work"],
                                           "executor": "executor:gamma"}, PLANNER)
        trace.step("revoke while dispatching", REVOKE, work.OWNER)
        trace.synthesize_observation("reconcile after all authority ends", effects.report(), at=EXPIRY)
        trace.step("retry by original assignment after reassignment", REQUEST, EXECUTOR, at=EXPIRY)

    with case("same_tree_no_changed_paths", "granted") as trace:
        trace.step("bind with empty measured paths", REQUEST, dict(EXECUTOR, git_preparation=effects.prepare(paths=[])))
        trace.step("authorize with empty measured paths", DISPATCH, effects.cutoff_role(changed_paths=[]), method="cutoff")


def helper_probes():
    with tempfile.TemporaryDirectory() as directory:
        trace = Trace(Path(directory) / "fixture.db")
        for setup in (active, declared, assigned):
            setup(trace)
        state = trace.view()
        report = effects.report()
        reconcile = {"op": "effect.reconcile", "id": "Obs-Git", "effect": INTENT["effect"], "attempt": "T1"}
        variants = (
            (reconcile, observer(report)), (reconcile, observer(report, assignment="T2")),
            (reconcile, work.role("observer", "observer:git", "T1")),
            (DISPATCH, BROKER), (DISPATCH, dict(BROKER, assignment="F-other")),
            (DISPATCH, {key: value for key, value in BROKER.items() if key != "git_preparation"}),
            (REQUEST, PREPARED), (REQUEST, dict(PREPARED, assignment="AS-A")), (REQUEST, dict(PREPARED, actor_id="executor:other")),
            (REQUEST, dict(PREPARED, commitment="C-other")), (GRANT, EXECUTOR),
            (GRANT, dict(EXECUTOR, actor_id="executor:other")), (GRANT, PLANNER),
            (SLOT, PLANNER), (SLOT, dict(PLANNER, assignment="W2")), (REVOKE, PLANNER), (REVOKE, work.OWNER),
        )
        return [
            {"op": op, "binding": binding, "bound": effectops.bound(op, binding),
             "executor_access": effectops.executor_access(state, binding)}
            for op, binding in variants
        ]


def dump():
    def compact(value):
        return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":"))

    def rows(items):
        return "[\n      " + ",\n      ".join(map(compact, items)) + "\n    ]"

    lines = ["{", '  "_comment": "Run python3 -IB internal/kernel/ops/effect/testdata/ops/generate.py from the repo root. Uses the reference Python gate and synthetic Git facts.",',
             f'  "stages": {compact(STAGES)},', '  "setups": {']
    lines.append(",\n".join(f'    {compact(name)}: {rows(steps)}' for name, steps in setups.items()))
    lines.extend(["  },", '  "cases": {'])
    lines.append(",\n".join(f'    {compact(name)}: {{"stage": {compact(value["stage"])}, '
                            f'"steps": {rows(value["steps"])}}}' for name, value in cases.items()))
    lines.extend(["  },", f'  "helper_probes": {rows(helper_probes())}', "}"])
    (HERE / "traces.json").write_text("\n".join(lines) + "\n", encoding="utf-8")


if __name__ == "__main__":
    assert set(STAGES) == {setup.__name__ for setup in (active, declared, assigned, granted, ready, dispatching)}
    cutoff_cases()
    recovery_cases()
    overlap_case()
    retry_case()
    approval_cases()
    artifacts_case()
    malformed_cases()
    scoped_cases()
    observation_rejections()
    changed_authority_cases()
    dump()
