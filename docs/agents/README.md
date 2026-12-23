# Running agents on Purser

Every task is one package and one role. The agent sets up its own branch and worktree, does the work, opens a pull request and stops. The playbooks hold the full instructions, so a launch prompt is one line:

| Role | Playbook | Launch prompt |
| --- | --- | --- |
| Test author | [test-author.md](test-author.md) | `You are the test author for Purser package <ID>. Follow docs/agents/test-author.md exactly.` |
| Builder | [builder.md](builder.md) | `You are the builder for Purser package <ID>. Follow docs/agents/builder.md exactly.` |
| Reviewer | [reviewer.md](reviewer.md) | `You are the reviewer of pull request #<N> for Purser package <ID>. Follow docs/agents/reviewer.md exactly.` |
| Orchestrator | [orchestrator.md](orchestrator.md) | `You are the orchestrator of Purser's build. Follow docs/agents/orchestrator.md exactly.` |
| Lead | [lead.md](lead.md) | `You are the Lead of Purser's build. Follow docs/agents/lead.md exactly.` |
| Manager | [manager.md](manager.md) | Claude, in its own chat with the owner. |

The orchestrator, a long-lived Codex thread, starts the other agents and keeps the Notion queue. The Lead, a second long-lived Codex chat, owns the contracts, briefs, test reviews, kernel parity reviews and escalations. Claude manages both for the owner. `python3 -I tools/ready.py` prints every package's next step and owner.

CI: a pull request that changes only Markdown or `docs/` runs the fast `Docs` workflow (briefs, contracts, brief index) instead of the Go and vector checks.

Experiment: a Codex builder may delegate bounded tasks to Antigravity's headless CLI when its launch prompt allows it; see [delegation.md](delegation.md).

Start every agent in the main checkout (the repository root). It creates its worktree under `.worktrees/`, which Git and the Go tools ignore.

## Chats

- A new chat for every package and role. Fresh context drifts less.
- The same chat only to fix CI failures or review comments on its own pull request, or to resume after a contradiction is resolved.
- A builder never reviews, and a reviewer never edits code.

## Models

| Tool | Model and effort |
| --- | --- |
| Codex | GPT-6.2 Sol at High: kernel builds, the kernel tests and build reviews as `codex-2` in separate threads, plus the tests and reviews of every package Antigravity or Claude Code builds. Fix CI or review comments in the same chat; use Extra High only in a new chat when a frozen test resists. Never Astra, Max or Ultra. |
| Antigravity | Gemini 4 Neon at High (`gemini-4-neon-high` in the CLI; `agy models` lists the ids) for full-role workers, since 2026-12-15. Delegated sub-tasks stay on Gemini 4 Hydrogen at High. |
| Claude Code | The `claude` CLI with `--model opus --effort high`: builds only, as `claude-code` (since 2026-12-09). |
| Codex (Lead) | GPT-6.2 Sol at Extra High, in one long-lived chat of its own (since 2026-12-15). |
| Claude (Manager) | Owns the product: controls and corrects the Lead and the executors every two hours, and writes nothing (since 2026-12-15). |

Codex writes the tests for, and reviews, the packages Antigravity builds, as the role table in `docs/plan.md` says. `antigravity-2` (a second Antigravity agent in its own chat, which never sees the builder's chat or branch) is still a valid brief value, but no open brief uses it: its test reviews kept finding tests that a correct implementation could not pass.

`claude-code` is the Claude Code CLI as a builder. On 2026-12-09 it took over the ready packages assigned to Antigravity (P0-05, P1-09, P1-10 and P2-02 through P2-08), because Antigravity ran poorly beside the orchestrator. The package briefs carry the current assignments. Claude Code never writes tests or reviews, so a Claude Code build keeps Codex as its test author and reviewer, and `tools/check_briefs.py` enforces that. A builder may still delegate bounded tasks to Antigravity, as `delegation.md` says. From 2026-12-15 Antigravity takes a limited share of full roles again, on Gemini 4 Neon. See Capacity.

`codex-2` is the same idea with Codex: a separate Codex thread that writes the tests for, and reviews, a package Codex builds. From P1-05 on (2026-12-06), it writes the kernel tests that Antigravity wrote before, so Antigravity's quota no longer gates the kernel path. The Lead reviews every test suite against the contract and the reference, and every kernel build for parity. Until 2026-12-15 Claude did, as a second model family. The Lead is Codex too, so on all-Codex packages independence now comes from separate threads, Antigravity's share of tests and reviews, and the manager's spot checks.

## Capacity

The plans differ in size, so roles follow capacity (owner, 2026-12-15). Codex runs on the largest plan and takes most of the work. Antigravity has one shared Gemini quota on Google AI Pro. Claude Code runs on Claude Pro, the same quota as Claude's own reviews. Both stay in use within those limits, so each model family keeps checking the others.

- At most one Antigravity worker and one Claude Code worker run at a time, inside the orchestrator's limit of four.
- From P3 on, each brief names its roles, and the Lead sets them when it writes the contract. Codex builds the hard core, as before. A few Codex builds where a second model family adds the most get Antigravity as test author and reviewer; P3-01, the model gateway core, is the first. Every other Codex build gets `codex-2`.
- Antigravity also builds some well-specified plumbing, and Claude Code builds small (size S) plumbing. Codex writes the tests for, and reviews, both.
- When a limited tool runs out of quota during a step, the step waits. The orchestrator notes it in the queue for the Lead, and the Lead may move that role to Codex in a brief PR. The orchestrator never reassigns a role itself.

What the P1-01 bake-off showed: Flash follows the process well, keeps scope and reaches high coverage, but can miss reference behaviour that the tests do not encode. Its builds therefore always get a reference-parity review, and the strict kernel packages stay with Codex.

The agent needs network access for `git push` and `gh`. If its sandbox blocks the network, approve those commands when it asks.

## Who freezes, merges and decides

- The orchestrator freezes tests after the Lead's `APPROVE (lead)`, and merges a build when `tools/ready.py` lists it as `merge`: the brief's reviewer approved the head commit (and the Lead did too, for every kernel build), and CI is green.
- A brief's `merge: human` predates the orchestrator. It means a build needs its reviews before merging, not that the human merges by hand. `reviewer: you` means the Lead reviews.
- The Lead writes process, brief and contract PRs; Claude, as manager, merges them. A change that adds design, rather than restoring reference behaviour or narrowing scope, goes to the human first, and Claude merges it after approval.
- Claude, the manager, can stop any tests or build PR with a comment starting `HOLD (manager)`. Nothing freezes, merges or resumes on it until `RELEASE (manager)`. It controls the Lead's drift ([manager.md](manager.md)).
- The human approves designs and makes the decisions only a human can make. The orchestrator lists them in the queue as rows owned by `you`.
- Removing finished worktrees: `git worktree remove .worktrees/<name>`.
