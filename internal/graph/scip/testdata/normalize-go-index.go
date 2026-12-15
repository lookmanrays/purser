// normalize-go-index makes the Go SCIP fixture reproducible across indexer runs.
package main

import (
	"cmp"
	"log"
	"os"
	"slices"

	"github.com/scip-code/scip/bindings/go/scip"
	"google.golang.org/protobuf/proto"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: normalize-go-index INPUT.scip OUTPUT.scip")
	}
	data, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	var index scip.Index
	if err := proto.Unmarshal(data, &index); err != nil {
		log.Fatal(err)
	}
	tool := index.GetMetadata().GetToolInfo()
	if tool.GetName() != "scip-go" || tool.GetVersion() != "0.2.9" {
		log.Fatalf("expected scip-go 0.2.9, got %q %q", tool.GetName(), tool.GetVersion())
	}
	index.Metadata.ProjectRoot = "file:///purser-fixtures/go"

	// Drop the generated test harness in the Go build cache.
	index.Documents = slices.DeleteFunc(index.Documents, func(doc *scip.Document) bool {
		path := doc.GetRelativePath()
		return path != "counter.go" && path != "counter_test.go"
	})
	slices.SortFunc(index.Documents, func(a, b *scip.Document) int {
		return cmp.Compare(a.GetRelativePath(), b.GetRelativePath())
	})
	if len(index.Documents) != 2 || index.Documents[0].GetRelativePath() != "counter.go" ||
		index.Documents[1].GetRelativePath() != "counter_test.go" {
		log.Fatal("expected one document each for counter.go and counter_test.go")
	}
	for _, doc := range index.Documents {
		slices.SortFunc(doc.Symbols, func(a, b *scip.SymbolInformation) int {
			return cmp.Compare(a.GetSymbol(), b.GetSymbol())
		})
	}

	data, err = (proto.MarshalOptions{Deterministic: true}).Marshal(&index)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(os.Args[2], data, 0o600); err != nil {
		log.Fatal(err)
	}
}
