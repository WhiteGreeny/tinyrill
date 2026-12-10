package management

import (
	"os"
	"strings"
	"testing"

	"github.com/mythologyli/zju-connect/configs"
)

func TestJournalRotatesBoundsHistoryAndRedactsSecrets(t *testing.T) {
	dir := t.TempDir()
	settings := configs.LogRetention{MaxSizeMB: 1, Files: 2, KeepDays: 7}
	j, err := openJournal(dir, settings)
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	for i := 0; i < 450; i++ {
		j.add(LogRecord{Connection: "a", Group: "default", Message: strings.Repeat("x", 8000) + " token=private-value"})
	}
	for _, suffix := range []string{"", ".1", ".2"} {
		data, err := os.ReadFile(j.path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) > 1<<20 || strings.Contains(string(data), "private-value") {
			t.Fatalf("unbounded or unredacted log %s", suffix)
		}
	}
	if _, err := os.Stat(j.path + ".3"); !os.IsNotExist(err) {
		t.Fatal("too many log archives")
	}
	for i := 0; i < 600; i++ {
		j.add(LogRecord{Connection: "b", Message: "new event"})
	}
	if records := j.list(0, "b", ""); len(records) != 500 {
		t.Fatalf("history length: %d", len(records))
	}
	if records := j.list(0, "a", "default"); len(records) == 0 || records[0].Connection != "a" {
		t.Fatal("filtered history lost")
	}
	j.close()
	reopened, err := openJournal(dir, settings)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.close()
	if records := reopened.list(0, "b", ""); len(records) != 500 {
		t.Fatalf("persisted history: %d", len(records))
	}
	reopened.add(LogRecord{Connection: "b", Message: "after restart"})
	if records := reopened.list(1050, "b", ""); len(records) != 1 || records[0].Message != "after restart" {
		t.Fatalf("resume sequence: %#v", records)
	}
}
