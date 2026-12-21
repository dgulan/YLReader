package api

import (
	"encoding/json"
	"testing"

	"yreader/backend/internal/service"
)

func TestWave07SearchWordCountResponse(t *testing.T) {
	wordCount := 125000
	group := searchGroup(service.GroupResult{Items: []service.BookItem{
		{Name: "With count", WordCount: &wordCount},
		{Name: "Missing count"},
	}})
	data, err := json.Marshal(group)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Items []struct {
			WordCount json.RawMessage `json:"word_count"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) != 2 || string(body.Items[0].WordCount) != "125000" || string(body.Items[1].WordCount) != "null" {
		t.Fatalf("response=%s", data)
	}
}
