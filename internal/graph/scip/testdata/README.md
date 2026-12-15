# SCIP fixtures

Generate the two indexes in temporary copies of the fixture repositories outside the Purser checkout. This keeps Purser Git metadata out of the SCIP symbols.

```sh
# In the Go fixture repository
go install github.com/scip-code/scip-go/cmd/scip-go@v0.2.9
scip-go index --module-path example.com/counter --module-version v1.0.0 \
  --go-version go1.26.0 --repository-remote example.com/counter

# In the TypeScript fixture repository, with Node.js 22.13 or later
npx --yes --package=@sourcegraph/scip-typescript@0.5.2 scip-typescript index
```

For the Go result, run `normalize-go-index.go` from a temporary module using the pinned bindings. Set `fixture_data` to the absolute path of this `testdata` directory and `raw_index` to the absolute path of the newly generated Go index. Run these commands from a fresh temporary directory.

```sh
cp "$fixture_data/normalize-go-index.go" .
go mod init example.com/scipfixture
go get github.com/scip-code/scip/bindings/go/scip@v0.10.0 google.golang.org/protobuf@v1.36.12
go run . "$raw_index" normalized.scip
```

The normalizer sets `metadata.project_root` to `file:///purser-fixtures/go`, retains `counter.go` and `counter_test.go`, sorts documents by relative path, and sorts each document's symbol records by SCIP identifier. Protobuf deterministic marshaling preserves repeated-field order, so the sort must happen before marshaling. Occurrences, documentation, and their order are preserved. Copy `normalized.scip` to `go/index.scip` when regenerating the fixture.

For TypeScript, decode as `scip.Index` using the same binding, keep both documents, set `metadata.project_root` to `file:///purser-fixtures/ts`, and serialize with `proto.MarshalOptions{Deterministic: true}`.

The graph goldens transcribe symbol IDs, documentation, and ranges from the decoded messages and apply the graph contract to their definitions and references. File hashes are SHA-256 over the committed source bytes. The TypeScript `pair` occurrence begins at UTF-16 column 25 and byte column 27. The references to `internal` in the export clause and in the re-export leave its declaration unexported. The Go documents exercise the interface and method relationships, a test node, a standard library import, and two references to `Pair` from one file.

The `parity` index is the deterministic protobuf encoding of `precedence.textproto` using the same binding and `prototext.Unmarshal`. The deliberately different legacy range and fenced signature exercise typed-range and structured-signature precedence. The explicit UTF-32 column 24 must resolve to byte column 27. Two ordinary documentation entries must survive with a blank line between them. The invalid-index tests truncate the protobuf payload or shorten the source so its definition range falls outside the file.
