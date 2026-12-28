"""Regenerate reference-parity.json from the repository root with Python 3.11+."""

import json
import subprocess
import sys
from pathlib import Path
from tempfile import TemporaryDirectory

REFERENCE = Path(__file__).resolve().parents[4] / "reference/python"
sys.path.insert(0, str(REFERENCE))

from purser.cli import ERROR_EXITS
from purser.kernel.store import Store
from tests.test_effects import AT, EffectAuthority
from tests.test_store import WIRE, append_batch, replace_log, reseal


def command(db, *args, stdin=None):
    run_cli = (
        "import sys; sys.path.insert(0, sys.argv.pop(1)); "
        "from purser.cli import main; raise SystemExit(main())"
    )
    result = subprocess.run(
        [sys.executable, "-IB", "-c", run_cli, str(REFERENCE), "--db", str(db), *args],
        input=stdin, capture_output=True, timeout=15,
    )
    assert not result.stderr and result.stdout.count(b"\n") == 1, result
    return {"exit": result.returncode, "stdout": json.loads(result.stdout)}


class LifecycleReplies(EffectAuthority):
    def authorize(self, *args, **kwargs):
        result = super().authorize(*args, **kwargs)
        db = self.store.path
        self.frontier = command(db, "frontier", "--as-of", AT)
        self.context = command(db, "context", "AS-B", "--as-of", AT)
        self.status = command(db, "status", "--as-of", AT)
        self.inactive = command(db, "context", "AS-A", "--as-of", AT)
        self.missing = command(db, "context", "missing", "--as-of", AT)
        self.bad_revision = command(db, "status", "--revision", str(self.h.base + 1), "--as-of", AT)
        self.malformed = {
            name: command(db, "propose", "-", stdin=raw)
            for name, raw in {
                "duplicate_key": b'{"v":1,"v":1}',
                "stray_character": b'!{"v":1}',
                "trailing_data": b'{"v":1}{}',
                "overflow": b'{"v":9007199254740992}',
                "noninteger": b'{"v":1.0}',
                "nonfinite": b'{"v":NaN}',
                "invalid_utf8": b'{"v":"\xff"}',
                "lone_surrogate": br'{"v":"\ud800"}',
            }.items()
        }
        return result


def history_errors(directory):
    db = directory / "history.db"
    store = Store(db)
    store.initialize()
    append_batch(store, 0, 2)
    events = [dict(event) for event in WIRE["events"][:2]]
    rows = reseal(events)
    replace_log(db, rows[:1])
    integrity = command(db, "replay", "--as-of", AT)
    events[0]["event_version"] = 99
    replace_log(db, reseal(events))
    unsupported = command(db, "replay", "--as-of", AT)
    return {"integrity_error": integrity, "unsupported_version": unsupported}


def main():
    lifecycle = LifecycleReplies("test_exact_m0_intent_and_all_five_outcomes_through_cold_cli")
    lifecycle.debug()
    assert all(reply["exit"] == 0 for reply in (lifecycle.frontier, lifecycle.context, lifecycle.status))
    assert lifecycle.frontier["stdout"]["actions"] == lifecycle.status["stdout"]["answers"]["q10"]
    with TemporaryDirectory() as directory:
        directory = Path(directory)
        errors = history_errors(directory)
        errors["unavailable"] = command(directory / "missing.db", "status", "--as-of", AT)
    fixture = {
        "_comment": (
            "From the repository root run python3.11 -IB internal/schema/testdata/cli/generate.py. "
            "The reference EffectAuthority lifecycle trace drives the store to dispatch. "
            "The isolated reference CLI captures stdout and process exits from that revision, "
            "malformed proposals and separate disposable history probes."
        ),
        "replies": {"frontier": lifecycle.frontier["stdout"], "context": lifecycle.context["stdout"]},
        "error_exits": ERROR_EXITS,
        "domain_exits": {"success": 0, "pending": 3, "rejected": 4},
        "reference_errors": {
            **errors,
            "inactive_assignment": lifecycle.inactive,
            "not_found": lifecycle.missing,
            "bad_revision": lifecycle.bad_revision,
        },
        "malformed_proposals": lifecycle.malformed,
    }
    print(json.dumps(fixture, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
