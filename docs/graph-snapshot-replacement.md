# Graph snapshot replacement

**Owner decision requested.** Approve a small graph-store follow-up for atomic
whole-snapshot replacement. Use it for P2-05's full index and as the fallback
when a partial index cannot establish the target graph. Keep full-index digest
equivalence for every successful update and the fivefold speed requirement
for the one-file body edit.

## Evidence

P2-01's `Replace` deletes file-owned nodes and their outgoing edges. Modules
and packages have an empty owner and are upserted. `DropDangling` removes
edges whose endpoints are missing. A package can therefore survive deletion
of its last file, even after there are zero dangling edges. Its surviving node
and the module's edge to it both contribute to the digest.

A standalone Go probe at `757d1ef94dd129cf2386d3a2df507410cb98170f` used a
module with two packages and one file per package. After deleting one file,
`Replace` and `DropDangling` removed the file and one edge. The obsolete
package remained. Replacing all known files with the complete target batch
on that same handle produced the same stale digest. Applying the identical
target nodes and edges to a fresh store yielded a different digest.

| Write path | Digest |
| --- | --- |
| Incremental or complete batch on the existing store | `e9a749157c8931bb5196c57d5cfd69f58c9d3367571aac119722bf0727ca3026` |
| Complete batch on a fresh store | `01f92480f6bab3b419fb51801c9c6560331061c027ced1fb2a80f3ff64e1589b` |

The SCIP contract also emits package nodes for external imports. A package
with no locally indexed file may still belong in the target graph. The
normalized index at the target commit determines which rows belong there.

## Proposed boundary

- The graph store owns publication. Add a whole-snapshot operation on the open
  store. Commit the target nodes, edges and metadata together in the existing
  SQLite transaction. Readers see a complete prior or target snapshot. A
  failed publication leaves the prior graph and metadata readable.
- The incremental indexer owns selection. Build a complete target snapshot
  before publishing it. Publish it for `Full` and report `mode=full` when
  `Update` cannot establish the same graph from partial input. In particular,
  deletion or a rename can remove a container or its final contributor.
  The P2-05 audit will use the settled SCIP and syntax contracts to specify
  when a partial update has enough evidence. A proven one-file body edit
  remains an incremental path.
- A targeted deletion operation would also require the caller to prove all
  remaining contributors to shared nodes and edges. Whole-snapshot replacement
  gives the full path a way to remove stale rows without maintaining a second
  inventory. It can cost a full scan on structural changes.

After approval, specify the store operation in its own package and make it a
P2-05 dependency. The store follow-up needs evidence for rollback and same-handle
replacement. P2-05 needs clean-index comparisons for deleting the last file,
renaming across packages and preserving a still-imported external package, plus
its existing one-file benchmark. The P2-05 audit remains after P2-02 and P2-03.

## Coverage and snapshot identity

The indexed snapshot contains all normalized index nodes and edges. Its
canonical digest includes every row in that snapshot. A coverage run is
optional and depends on test execution, so the store keeps its observation
rows separately, in the same database, keyed to the indexed commit and
indexed digest. P2-06 writes these rows through the scoped operation proposed
in #194. The existing P2-01 digest algorithm and legacy `Replace` keep their
behavior for callers that hand them graph rows.

The P2-05 file update and whole-snapshot write change the indexed graph and
its metadata. Both leave stored coverage observations intact. As the index
moves, observations from the old snapshot are historical. The graph CLI
queries coverage as current only for the exact indexed identity. An index run
without `--coverage` does not execute tests or give old observations a new
identity. The kernel's P2-08 `GraphSnapshot` records the full indexed digest.

For regression selection, P4-03a reads the candidate diff's exact base and
queries that base's coverage for the pre-change symbols, including deleted
and renamed symbols. It resolves selected tests on the candidate and runs
them there. Missing, partial or unmappable evidence expands selection to the
configured full regression suite. If that suite cannot run, the observer
reports inconclusive.

The owner can decide #193 and #194 together. Their implementation shares one
store contract amendment. Test the clean full and incremental digest on a
store with historical coverage and confirm that a change to an indexed row
still changes the digest. Verify the observer after an index-only update,
with both usable base coverage and missing coverage.
