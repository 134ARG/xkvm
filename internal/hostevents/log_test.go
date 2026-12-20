package hostevents

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readPage(t *testing.T, l *Log, q Query) Page {
	t.Helper()
	p, err := l.Page(q)
	if err != nil || p.StorageError {
		t.Fatalf("read history: %v, failed=%t", err, p.StorageError)
	}
	return p
}

func TestHistoryCursorsRecoveryAndDisabling(t *testing.T) {
	dir := t.TempDir()
	cfg := Defaults()
	l := Open(dir, cfg)
	for i := 0; i < 75; i++ {
		l.Record(Event{Kind: "usb.connected"})
	}
	first := readPage(t, l, Query{})
	if first.Count != 75 || len(first.Events) != pageSize || !first.More {
		t.Fatal("wrong first page")
	}
	newest := first.Events[0].ID
	before := first.Events[len(first.Events)-1].ID
	l.Record(Event{Kind: "power.on"})
	older := readPage(t, l, Query{Before: before})
	if len(older.Events) != 25 || older.More || older.Events[0].ID >= before || older.Events[24].ID != first.Oldest {
		t.Fatal("pagination shifted on insert")
	}
	delta := readPage(t, l, Query{After: newest})
	if len(delta.Events) != 1 || delta.Events[0].Kind != "power.on" {
		t.Fatalf("bad delta: %+v", delta)
	}
	cfg.Enabled = false
	if _, err := l.Configure(cfg); err != nil {
		t.Fatal(err)
	}
	l.Record(Event{Kind: "usb.suspended"})
	l.Close()
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	f, err := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(`{"id":123`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	l = Open(dir, Defaults())
	defer l.Close()
	l.Record(Event{Kind: "xkvm.started"})
	recovered := readPage(t, l, Query{})
	if recovered.Count != 77 || recovered.Events[0].ID <= delta.Events[0].ID || recovered.Bytes <= delta.Bytes {
		t.Fatalf("recovery failed: %+v", recovered)
	}
	if p := readPage(t, l, Query{StatusOnly: true}); len(p.Events) != 0 || p.Count != 77 {
		t.Fatal("settings query leaked events")
	}
}

func TestRetentionBothLimitsAndClockCorrection(t *testing.T) {
	now := time.Now()
	s := store{dir: t.TempDir(), cfg: Defaults()}
	// A time correction can put expired entries in the middle of a segment.
	for i, d := range []int{0, 4, 1, 6} {
		if err := s.append(Event{At: now.AddDate(0, 0, -d).UnixMilli(), Kind: "test", Value: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	s.cfg.MaxDays = 2
	s.maintain(now)
	p := s.page(Query{})
	if p.Count != 2 || p.Events[0].Value != "2" || p.Events[1].Value != "0" {
		t.Fatalf("wrong time retention: %+v", p)
	}
	s.maintain(now.Add(72 * time.Hour))
	if p = s.page(Query{}); p.Count != 0 || p.Bytes != 0 {
		t.Fatal("idle log not pruned")
	}
	// Seed multiple valid segments without fsync per test record.
	for i := 1; i <= 10; i++ {
		var b strings.Builder
		for j := 0; j < 90; j++ {
			data, _ := json.Marshal(Event{ID: int64(i*100 + j), At: now.UnixMilli(), Kind: "test", Value: strings.Repeat("a", 1250)})
			b.Write(data)
			b.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(s.dir, filename(int64(i*100))), []byte(b.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}
	l := Open(s.dir, Defaults())
	defer l.Close()
	cfg := Defaults()
	cfg.MaxMiB = 1
	status, err := l.Configure(cfg)
	if err != nil || status.Bytes > 1<<20 || status.Count == 0 || status.Count == 900 {
		t.Fatalf("size retention: %+v %v", status, err)
	}
	p = readPage(t, l, Query{})
	wire, _ := json.Marshal(p)
	if !p.More || p.Events[0].ID != 1089 || len(wire) > 16<<10 {
		t.Fatal("wrong page newest/order or too large")
	}
}

func TestUnavailableStorageAndBoundedQueue(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(dir, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	l := Open(dir, Defaults())
	defer l.Close()
	l.Record(Event{Kind: "test"})
	p, err := l.Page(Query{})
	if err != nil || !p.StorageError || p.Dropped != 1 {
		t.Fatalf("expected a visible write failure: %+v %v", p, err)
	}
	block := make(chan struct{})
	l.jobs <- func(*store) { <-block }
	for i := 0; i < 300; i++ {
		l.Record(Event{Kind: "test"})
	}
	close(block)
	if l.dropped.Load() < 45 {
		t.Fatal("queue should drop rather than block hardware callbacks")
	}
	for _, cfg := range []Config{{MaxDays: 0, MaxMiB: 1}, {MaxDays: 3651, MaxMiB: 1}, {MaxDays: 1, MaxMiB: 0}, {MaxDays: 1, MaxMiB: 257}} {
		if _, err = l.Configure(cfg); err == nil {
			t.Fatalf("accepted %+v", cfg)
		}
	}
}
