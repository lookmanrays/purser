The source files and manifests in `go` and `ts` come byte for byte from
`frozen/P2-02` at `bf349ec04083eba4a4ee090b9d887b831288a5a8`.
Each `scip-symbols.json` takes the IDs of all `kind: symbol` nodes in
that tag's corresponding graph golden. The recorded IDs let AC-5 compare
the two indexers using the same inputs without running SCIP in CI.

The syntax goldens record the declarations and imports visible in the
source files. Range checks use byte offsets in the original source.
For `pair`, the leading emoji makes a UTF-16 column differ from a byte
column. The TypeScript export flags describe the declarations under
their own names. Exporting `internal` as `alias` leaves `internal` itself
unexported. The Go supplement covers a nested package, a constant and a
variable.
