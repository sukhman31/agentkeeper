package main

import (
	"log"
	"os"
)

func main() {
	log.SetOutput(os.Stderr)
	log.SetFlags(log.Ltime | log.Lshortfile)

	// Phase 2: storage interface + gRPC server scaffold
	// Phase 3: Event Bus
	// Phase 4: Agent Registry
	// Phase 5: Lease Manager
	// Phase 6: Leader Election
	// Phase 7: Capability Index
	// Phase 8: Entitlements

	log.Fatal("daemon not yet implemented — complete Phase 2 first")
}
