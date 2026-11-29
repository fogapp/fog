// Command catalogseed trims a catalog seed to what a release embeds: each
// listing's logo and lead screenshot (catalog.TrimSeed). scripts/catalog-seed.sh
// runs it on every catalog it seeds:
//
//	go run ./internal/tools/catalogseed internal/catalog/seed/fog-catalog fog-catalog
package main

import (
	"fmt"
	"os"

	"gitea.lan/matthew/fog/internal/catalog"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: catalogseed <seed dir> <catalog name>")
		os.Exit(2)
	}
	if err := catalog.TrimSeed(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "catalogseed:", err)
		os.Exit(1)
	}
}
