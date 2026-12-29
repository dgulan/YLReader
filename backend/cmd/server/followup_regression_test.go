package main

import (
	"encoding/json"
	"io"
	"os"
	"testing"
)

func TestFollowupMissingV2HTTPSConfigLogsBeforeDatabase(t *testing.T) {
	t.Setenv("ENVIRONMENT", "production")
	t.Setenv("YLREADER_V2_ORIGIN", "")
	t.Setenv("YLREADER_V2_TLS_CERT", "")
	t.Setenv("YLREADER_V2_TLS_KEY", "")
	t.Setenv("YLREADER_V2_READY_CA", "")
	t.Setenv("LOCAL_IMPORT_TIMEOUT", "")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prior := os.Stdout
	os.Stdout = writer
	defer func() { os.Stdout = prior; reader.Close(); writer.Close() }()
	err = run()
	writer.Close()
	data, readErr := io.ReadAll(reader)
	if err == nil || readErr != nil {
		t.Fatal("missing failure or read error", err, readErr)
	}
	var entry map[string]any
	if json.Unmarshal(data, &entry) != nil || entry["msg"] != "invalid v2 HTTPS configuration" || entry["level"] != "ERROR" {
		t.Fatal("missing structured diagnostic", string(data))
	}
}
