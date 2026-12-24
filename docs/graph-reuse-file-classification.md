# Classifying files for reuse search

**Owner decision requested.** Approve storing file classification in the graph
and restricting P2-07 result candidates to symbols owned by positively
classified production files. Indexing supplies the classification at the
target revision. Unclassified files stay out of reuse results until they are
classified.

## Evidence

P2-07 requires test and generated files to stay out of its results.
`Finder` receives a graph store and the query. File nodes expose a path,
content digest and indexer source, while symbol nodes identify their owning
file. Neither the P2-01 store nor the SCIP and syntax contracts preserve
whether an owner file is generated, a test or production code.

The SCIP Go rule for test declarations is insufficient for file exclusion.
A helper declared in a Go test file can still be a symbol. The TypeScript
SCIP contract emits no test nodes. A path can also stay the same when a
generated marker is added, outside the declaration text stored in the graph.
The digest changes, but the stored fields give the finder no file role.

## Proposed boundary

- Index ingestion classifies the owning file from evidence at the indexed
  revision. Set explicit precedence when more than one role applies. Establish
  the evidence used for recognized Go and TypeScript tests, generated output
  and production sources in the indexing contracts. A file whose classification
  cannot be established is unknown.
- The graph store persists the file classification alongside the indexed
  file. Older indexes read as unknown until reindexed. The reuse finder
  resolves each symbol's existing owner and applies the filter before scoring
  or applying the limit. It gives the same results for the same store and
  query.
- A filter based only on paths could cover conventional names, but it misses
  generated source at normal paths and test files identified by repository
  configuration. Keeping unknown files out limits reuse coverage for
  repositories whose classification evidence is incomplete.

After approval, specify the field and compatibility in the store contract,
the classification rules in the ingestion contracts, and the filter in
P2-07. Check the original at a normal source path still ranks in the top three,
a Go test helper and a TypeScript test are excluded, and generated and unknown
files at normal source paths are excluded. P2-07's formal audit still follows
P2-02 and P2-03. Its outcome gates the P3-02 context pack.
