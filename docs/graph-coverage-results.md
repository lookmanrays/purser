# Coverage cache validity and publication

**Owner decision requested.** Approve caching coverage only against complete
test inputs and replacing each test's prior coverage atomically when a new
result is available. Keep live per-test runs for cases whose inputs cannot be
established, and keep the unchanged-fixture cache-hit requirement.

## Evidence

The draft P2-06 key hashes the test file and the tested package's source.
An isolated Go module reproduced a stale hit on main at
`757d1ef94dd129cf2386d3a2df507410cb98170f`. It ran the same test with
`-coverpkg=./...` before and after changing one imported package. SHA-256
of both unchanged files in the test's own package matched across runs.
The imported package's `First` went from 100% coverage to 0%, and
`Second` went from 0% to 100%. The existing key would return the first profile
on the second run.

For a new result, append-only writes also retain obsolete `covered_by` edges
when both the test and symbol still exist. The P2-01 store's `DropDangling`
only removes edges with missing endpoints. Replacing a file through
`Replace` operates on every owned node and its outgoing edges. Coverage's
authority is narrower. The regression observer uses these edges to pick tests.

P2-02's SCIP contract already identifies a Go test as
`test:<repository-relative path>:<function name>`, including at the head of
#163. This PR aligns the draft P2-06 contract and brief with that ID. Vitest
still identifies a run by its test file.

## Proposed boundary

- P2-06 owns cache eligibility. Bind cached profiles to the test identity,
  tool and coverage options, and a reproducible inventory of inputs that can
  change the run. For Go it includes the transitive build inputs, including
  imported packages. Include runner configuration and declared runtime inputs
  where applicable. Run the test fresh when the input inventory is incomplete.
  Map a reused profile against the current indexed symbols before publishing.
- The graph store owns publication. Give coverage a write scoped to its
  `covered_by` edges for the test IDs being refreshed or removed. Replace the
  old coverage edges and write coverage-owned test records in the same
  observation transaction. Reject a write against a superseded index. A
  partial profile from a failed test can replace the prior result and
  retains its failed status.
- A repository-wide cache key would also invalidate unrelated tests. A
  per-test input inventory preserves reuse where inputs can be established.
  File-level store replacement would give coverage responsibility for
  republishing unrelated graph rows.

After approval, specify the cache inputs, retirement and edge publication in
the relevant contracts. Verify an unchanged cache hit, the imported-package
change, a refreshed result that clears a still-valid old edge, and rollback
on a rejected write. Complete the P2-06 audit after P2-02 and P2-03 settle.

## Index and observer boundary

Coverage observations are separate from indexed graph rows in the same
store. The coverage runner publishes a result against the exact commit and indexed
digest used to resolve the symbols. Replace coverage for the affected test
IDs atomically within that identity. Reject a write when the index advanced
or when the identity does not match. A failed run's partial observations
belong to that identity and carry their failure status.

The file-level Vitest identity `test:ts:<repo-relative file>` is a
coverage-owned test record. Store it with the coverage observations under
the same indexed commit and digest. The observation view resolves Vitest
coverage edges against those records. Go edges refer to existing indexed
SCIP test IDs. A Vitest run therefore adds its test record and edges to the
coverage view without adding indexed rows.

P2-05's per-file and whole-snapshot index writes leave those observations
intact, including when coverage is disabled. Once the index moves, the old
observations are historical. A current coverage query takes the exact
indexed identity. P2-08 records the complete indexed graph digest from #193.
The digest includes all indexed rows. Test execution does not alter it.

P4-03a queries the exact diff base for coverage of pre-change symbols,
including deleted or renamed symbols, then runs selected tests on the
candidate. Missing, partial or unmappable evidence calls for the full
configured regression suite. If that suite cannot run, the verdict is
inconclusive. A historical observation is evidence for selecting a test
only. The result of running that test on the candidate supplies its verdict.

The owner can decide #193 and #194 together. Specify both in one graph-store
contract amendment. In the same regression, exercise index-only updates,
historical observation lookup, stale publication rejection and the observer
fallback when the base has no usable coverage. Publish Vitest coverage for a
file the indexer emitted without a test node. Its test record and edge must
be readable in the coverage view and the indexed digest must stay byte-identical.
