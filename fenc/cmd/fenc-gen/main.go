// fenc-gen — FenC v0.1 compiler/codegen.
//
// Usage:
//
//	fenc-gen --input fenc/spec/agent.fenc --out generated
//
// Generates:
//
//	generated/fenc_agent.h       (canonical C11 ABI header)
//	generated/code_engine_ffi.rs (Rust repr(C) + extern "C" glue)
//	generated/sandbox_ffi.zig    (Zig extern struct + export fn glue)
package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	input := flag.String("input", "", "path to .fenc IDL file (required)")
	out := flag.String("out", "generated", "output directory for generated glue")
	flag.Parse()

	if *input == "" {
		fmt.Fprintln(os.Stderr, "fenc-gen: --input is required")
		flag.Usage()
		os.Exit(2)
	}

	src, err := os.ReadFile(*input)
	if err != nil {
		fmt.Fprintf(os.Stderr, "fenc-gen: read %s: %v\n", *input, err)
		os.Exit(1)
	}

	mod, err := parse(string(src))
	if err != nil {
		fmt.Fprintf(os.Stderr, "fenc-gen: parse %s: %v\n", *input, err)
		os.Exit(1)
	}

	if err := generate(mod, *out); err != nil {
		fmt.Fprintf(os.Stderr, "fenc-gen: emit: %v\n", err)
		os.Exit(1)
	}
}
