package main

// The two command catalogs are embedded as gzip copies (FILEDO-1643) and unpacked on the first use:
// an ordinary call needs neither. packaging/build-command-artifacts.ps1 writes each copy beside its
// plain JSON source, and TestEmbeddedCatalogsMatchTheirSources holds the two equal.

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"sync"
)

//go:embed command-help.json.gz
var commandHelpCatalogGz []byte

//go:embed cli-commands.json.gz
var appCmdManifestGz []byte

var (
	commandHelpCatalogBytes = sync.OnceValue(func() []byte { return gunzipEmbedded(commandHelpCatalogGz) })
	appCmdManifestBytes     = sync.OnceValue(func() []byte { return gunzipEmbedded(appCmdManifestGz) })
)

// gunzipEmbedded unpacks a catalog built into this file. A failure means the build is broken.
func gunzipEmbedded(packed []byte) []byte {
	r, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		panic("embedded catalog: " + err.Error())
	}
	plain, err := io.ReadAll(r)
	if err != nil {
		panic("embedded catalog: " + err.Error())
	}
	return plain
}
