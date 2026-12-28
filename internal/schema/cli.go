package schema

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/lookmanrays/purser/contracts/cli"
	"github.com/lookmanrays/purser/contracts/format"
	"github.com/lookmanrays/purser/contracts/records"
)

func init() {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	c.RegisterFormat(&jsonschema.Format{Name: "purser-time", Validate: validateTime})
	c.RegisterFormat(&jsonschema.Format{Name: "purser-branch", Validate: validateBranch})
	c.RegisterFormat(&jsonschema.Format{Name: "purser-git-path", Validate: validateGitPath})
	c.RegisterFormat(&jsonschema.Format{Name: "purser-rel-path", Validate: validateRelPath})
	c.RegisterFormat(&jsonschema.Format{Name: "purser-nonblank", Validate: validateNonblank})

	addSchemaDir(c, records.FS, "purser:///records/")
	cliNames := addSchemaDir(c, cli.FS, "purser:///cli/")
	addSchemaResource(c, "purser:///format/tool-contract-v1.schema.json", format.ToolSchema)

	for _, name := range cliNames {
		sch, err := c.Compile("purser:///cli/" + name + ".schema.json")
		if err != nil {
			panic(fmt.Errorf("compile cli.%s: %w", name, err))
		}
		schemas["cli."+name] = sch
	}
	sch, err := c.Compile("purser:///format/tool-contract-v1.schema.json")
	if err != nil {
		panic(fmt.Errorf("compile tool-contract: %w", err))
	}
	schemas["tool-contract"] = sch
}

func addSchemaDir(c *jsonschema.Compiler, fsys fs.FS, prefix string) []string {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		panic(err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".schema.json") {
			continue
		}
		raw, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			panic(err)
		}
		addSchemaResource(c, prefix+e.Name(), raw)
		names = append(names, strings.TrimSuffix(e.Name(), ".schema.json"))
	}
	return names
}

func addSchemaResource(c *jsonschema.Compiler, url string, raw []byte) {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		panic(fmt.Errorf("%s: %w", url, err))
	}
	if err := c.AddResource(url, doc); err != nil {
		panic(fmt.Errorf("%s: %w", url, err))
	}
}
