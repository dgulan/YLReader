// Command backup provides authenticated YLReader V2 backup and library checks.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, out, errs io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "v2-id", "v2-create", "v2-inspect", "v2-restore", "v2-library-seal", "v2-library-check":
			return runV2(ctx, args, out, errs)
		}
	}
	fmt.Fprintln(errs, "usage: backup v2-id|v2-create|v2-inspect|v2-restore|v2-library-seal|v2-library-check [options]")
	return 2
}
