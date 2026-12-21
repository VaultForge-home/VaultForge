package files

import "testing"

func TestParseSummary(t *testing.T) {
	out := []byte(`{"message_type":"status","percent_done":0.5}
{"message_type":"summary","files_new":3,"files_changed":1,"data_added":2048,"total_bytes_processed":9000,"total_duration":1.5,"snapshot_id":"abc123"}
`)
	r, err := parseSummary(out)
	if err != nil {
		t.Fatal(err)
	}
	if r.SnapshotID != "abc123" || r.FilesNew != 3 || r.DataAdded != 2048 {
		t.Fatalf("unexpected result %+v", r)
	}
}

func TestParseSummaryMissing(t *testing.T) {
	if _, err := parseSummary([]byte(`{"message_type":"status"}`)); err == nil {
		t.Fatal("expected error")
	}
}
