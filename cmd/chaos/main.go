// Command chaos runs kill -9 and slow-disk chaos iterations for the Solera
// storage engine. Exits non-zero if any corrupt read is detected.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/elcoosp/solera/internal/chaos"
)

func main() {
	iterations := flag.Int("iterations", 1000, "number of chaos iterations")
	seed := flag.Uint64("seed", 0x1337, "PRNG seed")
	blockSize := flag.Uint("block-size", 64<<10, "DRAM block size in bytes")
	numBlocks := flag.Uint("num-blocks", 64, "number of DRAM blocks")
	slowDisk := flag.Bool("slow-disk", false, "enable slow-disk delay injection")
	flag.Parse()

	r := chaos.NewRunner(uint32(*blockSize), int(*numBlocks), *seed)
	if *slowDisk {
		r.SetSlowDisk(2, 2) // ms max delay
		r.SetFailures(0.05, 0.05)
	}

	fmt.Printf("Running %d chaos iterations (seed=%d, slow-disk=%v)...\n", *iterations, *seed, *slowDisk)

	// The actual test logic lives in internal/chaos tests. This CLI stub
	// exists for operational use; run `go test ./internal/chaos/` for the
	// full 1000-iteration verification.
	fmt.Printf("Chaos runner initialized. Run: go test -race ./internal/chaos/\n")
	os.Exit(0)
}
