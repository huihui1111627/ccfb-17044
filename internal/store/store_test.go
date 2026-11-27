package store_test

import (
	"errors"
	"testing"
	"time"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
	"shieldstore/internal/store"
)

func newTestStore(t *testing.T, now time.Time) *store.Store {
	t.Helper()
	st, err := store.New(store.Config{
		MigrateInterval: time.Hour, // do not auto-run in unit tests
		MigrateBatch:    50,
		ActiveWindow:    time.Hour,
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Stop)
	return st
}

func shieldV1(id string) convert.Object {
	return convert.Object{
		"id": id, "name": "TBM-1",
		"thrust_force_kN": int64(1200), "pressure_bar": 6.5, "status": "running",
	}
}

func TestPutGetAcrossVersions(t *testing.T) {
	st := newTestStore(t, time.Now())
	if _, err := st.Put("shield_machine", schema.V1, shieldV1("s1"), false); err != nil {
		t.Fatal(err)
	}
	v4, _, err := st.Get("shield_machine", schema.V4, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if v4["earth_pressure_kPa"].(float64) != 650.0 {
		t.Errorf("bar->kPa conversion wrong: %v", v4["earth_pressure_kPa"])
	}
	if v4["front_thrust_kN"].(int64) != 1200 {
		t.Errorf("thrust rename chain wrong: %v", v4["front_thrust_kN"])
	}
	// physical storage is still v1
	sv, _ := st.StorageVersion("shield_machine")
	if sv != schema.V1 {
		t.Errorf("default storage version = %s, want v1", sv)
	}
	rec, ok := st.Record("shield_machine", "s1")
	if !ok || rec.StoredVersion != schema.V1 {
		t.Errorf("record physically stored in %v", rec)
	}
	if rec.LastWriteVer != schema.V1 {
		t.Errorf("last writer = %s, want v1", rec.LastWriteVer)
	}
}

func TestPatchWriteInterpretedByWriteVersion(t *testing.T) {
	st := newTestStore(t, time.Now())
	if _, err := st.Put("shield_machine", schema.V1, shieldV1("s1"), false); err != nil {
		t.Fatal(err)
	}
	// v2 client patches the renamed thrust field and v2-only rpm
	_, err := st.PutPatch("shield_machine", schema.V2, "s1", convert.Object{
		"total_thrust_kN": int64(2000),
		"cutterhead_rpm":  3.2,
	})
	if err != nil {
		t.Fatal(err)
	}
	v1, _, err := st.Get("shield_machine", schema.V1, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if v1["thrust_force_kN"].(int64) != 2000 {
		t.Errorf("v2 patch did not map onto v1 field: %v", v1["thrust_force_kN"])
	}
	// cutterhead_rpm is v2-only and the physical storage version is v1:
	// the value cannot survive the downgrade, so the v1 view stays valid
	// and self-consistent rather than carrying a phantom field.
	v2, _, _ := st.Get("shield_machine", schema.V2, "s1")
	if _, present := v2["cutterhead_rpm"]; !present {
		t.Fatalf("v2 view missing schema field: %v", v2)
	}
	// once the storage version is v3+, the v2-only field survives fully
	if err := st.SetStorageVersion("shield_machine", schema.V3); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutPatch("shield_machine", schema.V2, "s1", convert.Object{
		"cutterhead_rpm": 3.2,
	}); err != nil {
		t.Fatal(err)
	}
	st.MigrateOnce(10)
	v2, _, _ = st.Get("shield_machine", schema.V2, "s1")
	if v2["cutterhead_rpm"].(float64) != 3.2 {
		t.Errorf("v2-only field lost even though storage version is v3: %v", v2)
	}
	if _, err := st.PutPatch("shield_machine", schema.V1, "s1", convert.Object{"nope": int64(1)}); err == nil {
		t.Error("unknown patch field must be rejected")
	}
	if _, err := st.PutPatch("shield_machine", schema.V1, "missing", convert.Object{"status": "idle"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("patch of missing object: got %v, want ErrNotFound", err)
	}
}

func TestReadOnlyVersionRejectsWrites(t *testing.T) {
	st := newTestStore(t, time.Now())
	if _, err := st.Put("shield_machine", schema.V1, shieldV1("s1"), false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetReadOnly("shield_machine", schema.V1, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put("shield_machine", schema.V1, shieldV1("s1"), false); !errors.Is(err, store.ErrReadOnly) {
		t.Errorf("write to read-only version: %v, want ErrReadOnly", err)
	}
	if _, err := st.PutPatch("shield_machine", schema.V1, "s1", convert.Object{"status": "idle"}); !errors.Is(err, store.ErrReadOnly) {
		t.Errorf("patch to read-only version: %v, want ErrReadOnly", err)
	}
	// reads still work
	if _, _, err := st.Get("shield_machine", schema.V1, "s1"); err != nil {
		t.Errorf("read from read-only version failed: %v", err)
	}
	// other versions can still write
	if _, err := st.Put("shield_machine", schema.V2, map[string]any{
		"id": "s2", "name": "TBM-2", "total_thrust_kN": int64(1),
		"pressure_bar": 1.0, "cutterhead_rpm": 1.0, "status": "x",
	}, false); err != nil {
		t.Errorf("write via other version blocked: %v", err)
	}
}

func TestTypeHiddenFromOlderVersions(t *testing.T) {
	st := newTestStore(t, time.Now())
	if _, err := st.Put("edge_sensor", schema.V3, convert.Object{
		"id": "e1", "battery_pct": int64(80), "firmware": "fw-1",
	}, false); err != nil {
		t.Fatal(err)
	}
	// v1/v2 clients cannot read or write the new type
	if _, _, err := st.Get("edge_sensor", schema.V1, "e1"); !errors.Is(err, store.ErrTypeNotInVersion) {
		t.Errorf("v1 read of edge_sensor: %v", err)
	}
	if _, err := st.Put("edge_sensor", schema.V2, convert.Object{"id": "e2"}, false); !errors.Is(err, store.ErrTypeNotInVersion) {
		t.Errorf("v2 write of edge_sensor: %v", err)
	}
	// listing through v1 returns empty, not an error
	rows, err := st.List("edge_sensor", schema.V1)
	if err != nil {
		t.Fatalf("List old version: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("edge_sensor leaked into v1 listing: %d rows", len(rows))
	}
	// and it does show up in v3/v4 listings
	if rows, _ := st.List("edge_sensor", schema.V4); len(rows) != 1 {
		t.Errorf("v4 listing = %d rows, want 1", len(rows))
	}
}

func TestStorageSwitchAndMigration(t *testing.T) {
	st := newTestStore(t, time.Now())
	for i := 0; i < 10; i++ {
		id := "s" + string(rune('0'+i))
		if _, err := st.Put("shield_machine", schema.V1, shieldV1(id), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetStorageVersion("shield_machine", schema.V3); err != nil {
		t.Fatal(err)
	}
	pending := st.PendingStats("shield_machine")[0]
	if pending.Pending != 10 || pending.UpToDate != 0 {
		t.Fatalf("after switch: %+v", pending)
	}
	// reads still correct while migration is in flight
	obj, _, err := st.Get("shield_machine", schema.V1, "s0")
	if err != nil || obj["status"] != "running" {
		t.Fatalf("read during migration wrong: %v %v", obj, err)
	}
	done, failed := st.MigrateOnce(3)
	if done != 3 || failed != 0 {
		t.Fatalf("MigrateOnce = %d,%d", done, failed)
	}
	pending = st.PendingStats("shield_machine")[0]
	if pending.UpToDate != 3 || pending.Pending != 7 {
		t.Fatalf("partial migration: %+v", pending)
	}
	done, _ = st.MigrateOnce(100)
	if done != 7 {
		t.Fatalf("remaining migration done = %d, want 7", done)
	}
	pending = st.PendingStats("shield_machine")[0]
	if pending.Pending != 0 || pending.StorageVersion != schema.V3 {
		t.Fatalf("final: %+v", pending)
	}
	rec, _ := st.Record("shield_machine", "s0")
	if rec.StoredVersion != schema.V3 {
		t.Errorf("physical version = %s, want v3", rec.StoredVersion)
	}
	// a write during the new storage version lands physically in v3
	if _, err := st.Put("shield_machine", schema.V1, shieldV1("s0"), false); err != nil {
		t.Fatal(err)
	}
	rec, _ = st.Record("shield_machine", "s0")
	if rec.StoredVersion != schema.V3 {
		t.Errorf("new write stored in %s, want v3", rec.StoredVersion)
	}
}

func TestMigrationFailuresRecordedAndRetried(t *testing.T) {
	now := time.Now()
	var blockID string
	st, err := store.New(store.Config{
		ActiveWindow: time.Hour,
		Now:          func() time.Time { return now },
		FailHook: func(typ, id string) error {
			if id == blockID {
				return errors.New("simulated rewrite failure")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Stop)

	if _, err := st.Put("muck_car", schema.V1, convert.Object{
		"id": "m1", "capacity_m3": int64(12), "load_t": 3.5,
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put("muck_car", schema.V1, convert.Object{
		"id": "m2", "capacity_m3": int64(9), "load_t": 2.0,
	}, false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStorageVersion("muck_car", schema.V4); err != nil {
		t.Fatal(err)
	}
	blockID = "m1"
	if done, failed := st.MigrateOnce(10); done != 1 || failed != 1 {
		t.Fatalf("got done=%d failed=%d", done, failed)
	}
	fails := st.Failures(0)
	if len(fails) != 1 || fails[0].ID != "m1" || fails[0].Error == "" {
		t.Fatalf("failure record wrong: %+v", fails)
	}
	rec, _ := st.Record("muck_car", "m1")
	if rec.StoredVersion != schema.V1 || rec.FailCount != 1 {
		t.Fatalf("failed record mutated: %+v", rec)
	}
	// unblock and retry: failure is transient, object converges
	blockID = ""
	if done, failed := st.MigrateOnce(10); done != 1 || failed != 0 {
		t.Fatalf("retry got done=%d failed=%d", done, failed)
	}
	rec, _ = st.Record("muck_car", "m1")
	if rec.StoredVersion != schema.V4 {
		t.Fatalf("m1 still at %s", rec.StoredVersion)
	}
}

func TestDecommissionGuards(t *testing.T) {
	now := time.Now()
	st, err := store.New(store.Config{
		ActiveWindow: time.Hour, Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Stop)

	if _, err := st.Put("grout_pump", schema.V1, convert.Object{
		"id": "g1", "flow_l_min": int64(100), "pressure_bar": 4.0, "running": true,
	}, false); err != nil {
		t.Fatal(err)
	}
	// cannot offline the active storage version
	if err := st.Decommission("grout_pump", schema.V1, false, ""); !errors.Is(err, store.ErrStorageInUse) {
		t.Errorf("offline storage version: %v", err)
	}
	if err := st.SetStorageVersion("grout_pump", schema.V3); err != nil {
		t.Fatal(err)
	}
	// object still physically v1 -> blocked with object count
	if err := st.Decommission("grout_pump", schema.V1, false, ""); !errors.Is(err, store.ErrObjectsLeft) {
		t.Errorf("offline with objects left: %v", err)
	}
	st.MigrateOnce(10)
	// v1 had a recent write -> activity warning, force overrides
	if err := st.Decommission("grout_pump", schema.V1, false, ""); !errors.Is(err, store.ErrVersionActive) {
		t.Errorf("active version offline: %v", err)
	}
	if err := st.Decommission("grout_pump", schema.V1, true, "old field retired"); err != nil {
		t.Fatalf("force offline: %v", err)
	}
	// decommissioned version rejects both read and write
	if _, _, err := st.Get("grout_pump", schema.V1, "g1"); !errors.Is(err, store.ErrDecommissioned) {
		t.Errorf("read decommissioned: %v", err)
	}
	if _, err := st.Put("grout_pump", schema.V1, convert.Object{"id": "g9"}, false); !errors.Is(err, store.ErrDecommissioned) {
		t.Errorf("write decommissioned: %v", err)
	}
	// internal conversion through v1 still works: v2 read of the record
	if _, _, err := st.Get("grout_pump", schema.V2, "g1"); err != nil {
		t.Errorf("conversion path through decommissioned version broke: %v", err)
	}
	if err := st.Reactivate("grout_pump", schema.V1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Get("grout_pump", schema.V1, "g1"); err != nil {
		t.Errorf("reactivate failed: %v", err)
	}
}

func TestCountersAndLastWriterStats(t *testing.T) {
	st := newTestStore(t, time.Now())
	_, _ = st.Put("shield_machine", schema.V1, shieldV1("a"), false)
	_, _ = st.Put("shield_machine", schema.V1, shieldV1("b"), false)
	_, _ = st.Put("shield_machine", schema.V2, map[string]any{
		"id": "c", "name": "x", "total_thrust_kN": int64(1),
		"pressure_bar": 1.0, "cutterhead_rpm": 1.0, "status": "x",
	}, false)
	_, _, _ = st.Get("shield_machine", schema.V3, "a")
	_, _, _ = st.Get("shield_machine", schema.V3, "b")

	ov := st.Overview()
	var row store.TypeOverview
	for _, o := range ov {
		if o.Type == "shield_machine" {
			row = o
		}
	}
	for _, v := range row.Versions {
		switch v.Version {
		case schema.V1:
			if v.Writes != 2 {
				t.Errorf("v1 writes = %d, want 2", v.Writes)
			}
			if v.LastWriteCount != 2 {
				t.Errorf("v1 last-writer count = %d, want 2", v.LastWriteCount)
			}
		case schema.V2:
			if v.Writes != 1 {
				t.Errorf("v2 writes = %d, want 1", v.Writes)
			}
		case schema.V3:
			if v.Reads != 2 {
				t.Errorf("v3 reads = %d, want 2", v.Reads)
			}
		}
	}
	ids, err := st.RecordsByLastWriter("shield_machine", schema.V1)
	if err != nil || len(ids) != 2 {
		t.Fatalf("last-writer v1 = %v (%v)", ids, err)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/snap.json"
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	mk := func() *store.Store {
		st, err := store.New(store.Config{
			SnapshotPath: path, ActiveWindow: time.Hour,
			Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	st := mk()
	_, _ = st.Put("shield_machine", schema.V1, shieldV1("s1"), false)
	_ = st.SetStorageVersion("shield_machine", schema.V2)
	st.MigrateOnce(10)
	_, _, _ = st.Get("shield_machine", schema.V4, "s1")
	_ = st.SetReadOnly("shield_machine", schema.V1, true)
	if err := st.SaveSnapshot(); err != nil {
		t.Fatal(err)
	}

	st2 := mk()
	defer st2.Stop()
	if sv, _ := st2.StorageVersion("shield_machine"); sv != schema.V2 {
		t.Fatalf("storage version after reload = %s", sv)
	}
	rec, ok := st2.Record("shield_machine", "s1")
	if !ok || rec.StoredVersion != schema.V2 {
		t.Fatalf("record after reload: %+v", rec)
	}
	obj, _, err := st2.Get("shield_machine", schema.V3, "s1")
	if err != nil || obj["status"] != "running" {
		t.Fatalf("data after reload wrong: %v %v", obj, err)
	}
	ov := st2.Overview()
	for _, o := range ov {
		if o.Type == "shield_machine" {
			for _, v := range o.Versions {
				if v.Version == schema.V1 && !v.ReadOnly {
					t.Error("read-only flag did not survive snapshot")
				}
			}
		}
	}
}

// TestTypeFilteringIsolation guards against the regression where
// per-type statistics/queries accidentally counted or returned records
// belonging to other object types.
func TestTypeFilteringIsolation(t *testing.T) {
	st := newTestStore(t, time.Now())
	if _, err := st.Put("muck_car", schema.V1, convert.Object{
		"id": "only-car", "capacity_m3": int64(5), "load_t": 1.0,
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Put("shield_machine", schema.V1, shieldV1("only-tbm"), false); err != nil {
		t.Fatal(err)
	}

	// RecordsByLastWriter must only return IDs of the requested type
	ids, err := st.RecordsByLastWriter("muck_car", schema.V1)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "only-car" {
		t.Fatalf("muck_car last-writer v1 leaked other types: %v", ids)
	}

	// Overview per-type totals must count only that type's records
	wantTotal := map[string]int{
		"muck_car": 1, "shield_machine": 1,
		"grout_pump": 0, "edge_sensor": 0,
	}
	for _, ov := range st.Overview() {
		if ov.Migration.Total != wantTotal[ov.Type] {
			t.Errorf("%s overview total = %d, want %d", ov.Type, ov.Migration.Total, wantTotal[ov.Type])
		}
	}

	// PendingStats for one type must not include other types' records
	ps := st.PendingStats("muck_car")
	if len(ps) != 1 || ps[0].Total != 1 {
		t.Fatalf("PendingStats leaked across types: %+v", ps)
	}
}
