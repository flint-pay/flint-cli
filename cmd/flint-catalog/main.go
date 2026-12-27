// flint-catalog packs the reviewed OpenAPI snapshot and derived CLI metadata.
package main

import (
	"log"
	"os"

	"github.com/flint-pay/flint-cli/internal/cli"
)

func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: flint-catalog SOURCE.json OUTPUT.bin")
	}
	if err := cli.GenerateCatalog(os.Args[1], os.Args[2]); err != nil {
		log.Fatal(err)
	}
}
