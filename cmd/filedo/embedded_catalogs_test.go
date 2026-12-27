package main

import (
	"bytes"
	"os"
	"testing"
)

func TestEmbeddedCatalogsMatchTheirSources(t *testing.T) {
	norm := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }
	for name, unpacked := range map[string][]byte{
		"command-help.json": commandHelpCatalogBytes(),
		"cli-commands.json": appCmdManifestBytes(),
	} {
		plain, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(norm(plain), norm(unpacked)) {
			t.Errorf("%s.gz differs from %s: run packaging/build-command-artifacts.ps1", name, name)
		}
	}
}
