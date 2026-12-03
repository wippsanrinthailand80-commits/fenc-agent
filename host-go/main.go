// host-go — FenC host CLI / LLM gateway (Phase 4 wires ReAct + streaming LLM).
//
// Phase 0 stub: proves the monorepo builds and that cgo links libsandbox +
// libcode_engine through the FenC-generated C11 header.
package main

import (
	"fmt"

	"fencagent/host-go/bridge"
)

func main() {
	fmt.Println(bridge.Hello())
}
