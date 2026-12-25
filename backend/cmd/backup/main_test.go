package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestBackupCLIRouting(t *testing.T) {
	for _, verb := range []string{"v2-id", "v2-create", "v2-inspect", "v2-restore", "v2-library-seal", "v2-library-check"} {
		t.Run(verb, func(t *testing.T) {
			var out, errs bytes.Buffer
			// Parse-time refusal proves actual dispatch to the V2 parser without IO or environment secrets.
			code := run(t.Context(), []string{verb, "--invalid-option", "SYNTHETIC_NEVER_ECHO"}, &out, &errs)
			if code != 2 || out.Len() != 0 || errs.String() != "invalid v2 backup arguments\n" {
				t.Fatalf("v2 verb %s did not reach parser, exit=%d", verb, code)
			}
		})
	}
}

func TestBackupCLIRejectsLegacyAndUnknown(t *testing.T) {
	for _, verb := range []string{"", "status", "behavior-status", "inspect", "plan", "restore", "SYNTHETIC_NEVER_ECHO"} {
		t.Run(verb, func(t *testing.T) {
			var out, errs bytes.Buffer
			var args []string
			if verb != "" {
				args = []string{verb, "SYNTHETIC_NEVER_ECHO"}
			}
			if code := run(t.Context(), args, &out, &errs); code != 2 || out.Len() != 0 || !strings.HasPrefix(errs.String(), "usage: backup v2-id|") || strings.Contains(errs.String(), "SYNTHETIC_NEVER_ECHO") {
				t.Fatalf("legacy/unknown verb not safely refused, exit=%d", code)
			}
		})
	}
}
