package main

import (
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func rollupStore(t *testing.T) (*Store, int64, func(target, probe, ts int64)) {
	t.Helper()
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().Unix()
	now -= mod(now, 86400) - 43200
	return store, now, func(target, probe, ts int64) {
		t.Helper()
		if err := store.RecordBatch([]queuedMeasure{{m: Measurement{TargetID: target, ProbeID: probe,
			TS: ts, Sent: 3, IP: "192.0.2.1", RTTus: []float64{1000, 1100, 1250.5}}}}); err != nil {
			t.Fatal(err)
		}
	}
}

func rowsWritten(t *testing.T, s *Store, fn func()) int64 {
	t.Helper()
	count := func() (n int64) {
		if err := s.mxw.QueryRow(`SELECT total_changes()`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	fn()
	return count() - before
}

// The cascade rebuilds hours of buckets every 30 seconds. Rewriting the ones
// that did not change cost an instance of 39 targets 25 GB of disk writes a day.
func TestRollupWritesOnlyWhatChanged(t *testing.T) {
	store, now, record := rollupStore(t)
	for ts := now - 5400; ts < now; ts += 60 {
		record(1, 1, ts)
		record(2, 1, ts)
	}
	tick := func() {
		if err := store.RollupTick(now); err != nil {
			t.Fatal(err)
		}
	}
	if n := rowsWritten(t, store, tick); n == 0 {
		t.Fatal("the first tick must fill the tiers")
	}
	if n := rowsWritten(t, store, tick); n != 0 {
		t.Errorf("a tick with nothing new wrote %d rows", n)
	}
	// A late pass changes one bucket in each of the four tiers. SQLite counts
	// a replaced row once.
	record(2, 1, now-3590)
	if n := rowsWritten(t, store, tick); n != 4 {
		t.Errorf("a late pass wrote %d rows, want 4", n)
	}
	var passes int64
	if err := store.mx.QueryRow(`SELECT SUM(passes) FROM roll_1d WHERE target_id=2`).Scan(&passes); err != nil {
		t.Fatal(err)
	}
	if passes != 91 {
		t.Errorf("the day holds %d passes, want 91", passes)
	}
	// A bucket whose source is gone goes with it.
	if _, err := store.mxw.Exec(`DELETE FROM samples WHERE target_id=1`); err != nil {
		t.Fatal(err)
	}
	tick()
	var left int64
	if err := store.mx.QueryRow(`SELECT COUNT(*) FROM roll_1m WHERE target_id=1`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Errorf("%d buckets outlived their source", left)
	}
}

func TestSeriesInFindsEveryPair(t *testing.T) {
	store, now, record := rollupStore(t)
	if got, err := store.seriesIn("samples"); err != nil || len(got) != 0 {
		t.Fatalf("an empty table holds %v, %v", got, err)
	}
	want := []pairKey{{1, 1}, {1, 4}, {3, 2}, {7, 1}, {7, 2}, {7, 9}}
	for _, k := range want {
		for i := int64(0); i < 5; i++ {
			record(k.target, k.probe, now-i*60)
		}
	}
	got, err := store.seriesIn("samples")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// A visitor must never wait for the overview to be computed: the background
// loop has one ready.
func TestPagesUseTheOverviewAlreadyBuilt(t *testing.T) {
	store, _, _ := rollupStore(t)
	a := &API{store: store, probeID: 1}
	oldStore, oldOv := ovCache.store, ovCache.ov.Load()
	t.Cleanup(func() { ovCache.store = oldStore; ovCache.ov.Store(oldOv) })
	built := &Overview{Categories: []*OverviewCategory{{MenuEN: "Built in the background"}}}
	ovCache.store = store
	ovCache.ov.Store(built)
	if a.publicOverview() != built {
		t.Error("the page computed an overview of its own")
	}
	if body := a.homeBody(httptest.NewRequest("GET", "/", nil)); body == "" {
		t.Error("the home page lost its summary")
	}
}
