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

func TestParseLs(t *testing.T) {
	out := []byte(`{"time":"2026-12-21T20:08:18Z","struct_type":"snapshot"}
{"name":"etc","type":"dir","path":"/etc","struct_type":"node"}
{"name":"hostname","type":"file","path":"/etc/hostname","size":12,"struct_type":"node"}
{"name":"ssh","type":"dir","path":"/etc/ssh","struct_type":"node"}
{"name":"sshd_config","type":"file","path":"/etc/ssh/sshd_config","struct_type":"node"}
`)
	n := parseLs(out, "/etc")
	if len(n) != 2 || n[0].Name != "hostname" || n[1].Type != "dir" {
		t.Fatalf("children of /etc: %+v", n)
	}
	if root := parseLs(out, "/"); len(root) != 1 || root[0].Name != "etc" {
		t.Fatalf("children of /: %+v", root)
	}
}
