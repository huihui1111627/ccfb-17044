package stresstest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"shieldstore/internal/api"
	"shieldstore/internal/schema"
	"shieldstore/internal/store"
)

// TestConcurrentTraffic hammers one store from many mixed-version
// goroutines while a separate background rewriter and storage switches
// run. An online shadow reference receives every write, read and
// rewrite in the same per-object order (each object key has its own
// mutex; different objects stay concurrent), so it always reflects the
// exact physical layout — including which version-specific fields a
// downgrade had to drop and when.
func TestConcurrentTraffic(t *testing.T) {
	const seed int64 = 777001
	st, err := store.New(store.Config{
		// no autonomous loop: a test-owned worker drives rewrites so the
		// shadow can mirror each one deterministically
		MigrateInterval: time.Hour,
		MigrateBatch:    250,
		ActiveWindow:    365 * 24 * time.Hour,
		Now:             time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Stop()
	ref := NewReference()

	// one mutex per object key serializes operations on one object while
	// different objects proceed fully in parallel
	var (
		lockMu sync.Mutex
		locks  = map[string]*sync.Mutex{}
	)
	lockFor := func(key string) *sync.Mutex {
		lockMu.Lock()
		defer lockMu.Unlock()
		m, ok := locks[key]
		if !ok {
			m = &sync.Mutex{}
			locks[key] = m
		}
		return m
	}
	var created sync.Map // key typ/id -> struct{}{}

	// background rewriter: rewrite whatever is behind the storage version
	// and mirror every successful rewrite into the shadow reference
	stopMig := make(chan struct{})
	var migWG sync.WaitGroup
	migWG.Add(1)
	go func() {
		defer migWG.Done()
		ticker := time.NewTicker(15 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopMig:
				return
			case <-ticker.C:
				var moved []string
				st.MigrateOnceHook(250, func(typ, id string) {
					moved = append(moved, typ+"/"+id)
				})
				for _, key := range moved {
					typ, id := splitKey(key)
					d, _ := schema.Type(typ)
					lockFor(key).Lock()
					_ = ref.rewrite(typ, id, st.StorageVersionLocked(typ))
					_ = d
					lockFor(key).Unlock()
				}
			}
		}
	}()

	const workers, rounds = 8, 400
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			wrng := rand.New(rand.NewSource(seed + int64(w)*991))
			for r := 0; r < rounds; r++ {
				d := schema.AllTypes()[wrng.Intn(len(schema.AllTypes()))]
				v := d.Versions[wrng.Intn(len(d.Versions))]
				id := fmt.Sprintf("%s-c%04d", d.Name, wrng.Intn(300))
				key := d.Name + "/" + id
				objLock := lockFor(key)
				objLock.Lock()
				if wrng.Intn(2) == 0 { // full write
					obj := randomFullObject(wrng, d.Name, v, id)
					if _, err := st.Put(d.Name, v, obj, false); err != nil {
						objLock.Unlock()
						t.Errorf("put: %v", err)
						return
					}
					if err := ref.put(d.Name, v, id, obj, false); err != nil {
						objLock.Unlock()
						t.Errorf("ref put: %v", err)
						return
					}
					created.Store(key, struct{}{})
				} else { // partial write
					fields := randomPatch(wrng, d.Name, v)
					_, errS := st.PutPatch(d.Name, v, id, fields)
					errR := ref.put(d.Name, v, id, mergeID(id, fields), true)
					if (errS == nil) != (errR == nil) {
						objLock.Unlock()
						t.Errorf("patch error mismatch: store=%v ref=%v", errS, errR)
						return
					}
					if errS == nil {
						created.Store(key, struct{}{})
					} else if !errors.Is(errS, store.ErrNotFound) {
						objLock.Unlock()
						t.Errorf("patch: %v", errS)
						return
					}
				}
				// reads through arbitrary client versions must match
				if _, ok := created.Load(key); ok {
					got, _, errS := st.Get(d.Name, v, id)
					want, errR := ref.get(d.Name, v, id)
					if errS != nil || errR != nil {
						objLock.Unlock()
						t.Errorf("get errors: store=%v ref=%v", errS, errR)
						return
					}
					if !objectsEqual(got, want) {
						objLock.Unlock()
						t.Errorf("live read mismatch %s %s:\nstore=%v\nref  =%v", key, v, got, want)
						return
					}
				}
				objLock.Unlock()
				// one storage-version switch mid-campaign per worker 0
				if r == rounds/2 && w == 0 {
					newSV := d.Versions[len(d.Versions)-1]
					if err := st.SetStorageVersion(d.Name, newSV); err == nil {
						ref.setStorage(d.Name, newSV)
					}
				}
			}
		}(w)
	}
	wg.Wait()
	close(stopMig)
	migWG.Wait()

	// final deterministic drain on both sides
	for {
		var moved []string
		done, _ := st.MigrateOnceHook(5000, func(typ, id string) {
			moved = append(moved, typ+"/"+id)
		})
		for _, key := range moved {
			typ, id := splitKey(key)
			if err := ref.rewrite(typ, id, st.StorageVersionLocked(typ)); err != nil {
				t.Fatal(err)
			}
		}
		if done == 0 {
			break
		}
	}

	// reconcile every object through every version, plus physical bytes
	ref.mu.Lock()
	defer ref.mu.Unlock()
	for typ, recs := range ref.records {
		d, _ := schema.Type(typ)
		for id, rec := range recs {
			raw, ok := st.Record(typ, id)
			if !ok {
				t.Fatalf("reconcile: store missing %s/%s", typ, id)
			}
			if raw.StoredVersion != rec.storedVer || !objectsEqual(raw.Data, rec.data) {
				t.Fatalf("physical state mismatch %s/%s: store=(%s %v) ref=(%s %v)",
					typ, id, raw.StoredVersion, raw.Data, rec.storedVer, rec.data)
			}
			for _, v := range d.Versions {
				got, _, err := st.Get(typ, v, id)
				if err != nil {
					t.Fatalf("reconcile get %s/%s %s: %v", typ, id, v, err)
				}
				want, err := ref.getLocked(typ, v, id)
				if err != nil {
					t.Fatal(err)
				}
				if !objectsEqual(got, want) {
					t.Fatalf("reconcile mismatch %s/%s %s:\nstore=%v\nref  =%v",
						typ, id, v, got, want)
				}
			}
		}
	}
}

func splitKey(k string) (string, string) {
	for i := 0; i < len(k); i++ {
		if k[i] == '/' {
			return k[:i], k[i+1:]
		}
	}
	return k, ""
}

// TestSnapshotRestartEquivalence persists mid-campaign state, rebuilds
// the store from the snapshot and verifies every versioned read still
// matches the reference.
func TestSnapshotRestartEquivalence(t *testing.T) {
	const seed int64 = 555777
	dir := t.TempDir()
	path := dir + "/snap.json"
	now := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	rng := rand.New(rand.NewSource(seed))

	mkStore := func() *store.Store {
		st, err := store.New(store.Config{
			SnapshotPath: path, MigrateInterval: 30 * time.Millisecond,
			MigrateBatch: 200, ActiveWindow: 365 * 24 * time.Hour,
			Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	st := mkStore()
	st.StartBackground()
	ref := NewReference()
	for _, d := range schema.AllTypes() {
		for i := 0; i < 300; i++ {
			v := d.Versions[rng.Intn(len(d.Versions))]
			id := fmt.Sprintf("%s-%04d", d.Name, i)
			obj := randomFullObject(rng, d.Name, v, id)
			if _, err := st.Put(d.Name, v, obj, false); err != nil {
				t.Fatal(err)
			}
			if err := ref.put(d.Name, v, id, obj, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = st.SetStorageVersion("shield_machine", schema.V4)
	ref.setStorage("shield_machine", schema.V4)
	_ = st.SetStorageVersion("muck_car", schema.V2)
	ref.setStorage("muck_car", schema.V2)
	// some more patch traffic while partially migrated
	for i := 0; i < 2000; i++ {
		d := schema.AllTypes()[rng.Intn(len(schema.AllTypes()))]
		v := d.Versions[rng.Intn(len(d.Versions))]
		id := fmt.Sprintf("%s-%04d", d.Name, rng.Intn(300))
		if rng.Intn(2) == 0 {
			obj := randomFullObject(rng, d.Name, v, id)
			_, _ = st.Put(d.Name, v, obj, false)
			_ = ref.put(d.Name, v, id, obj, false)
		} else {
			fields := randomPatch(rng, d.Name, v)
			_, errS := st.PutPatch(d.Name, v, id, fields)
			errR := ref.put(d.Name, v, id, mergeID(id, fields), true)
			if (errS == nil) != (errR == nil) {
				t.Fatalf("patch error mismatch: %v vs %v", errS, errR)
			}
		}
	}
	// converge both sides before persisting, so reference physical state
	// matches what the snapshot will contain
	for {
		doneS, _ := st.MigrateOnce(2000)
		doneR := ref.drainToCurrent()
		if doneS == 0 && doneR == 0 {
			break
		}
	}
	if err := st.SaveSnapshot(); err != nil {
		t.Fatal(err)
	}
	st.Stop()

	st2 := mkStore()
	st2.StartBackground()
	defer st2.Stop()
	ref.mu.Lock()
	defer ref.mu.Unlock()
	for typ, recs := range ref.records {
		d, _ := schema.Type(typ)
		for id, rec := range recs {
			raw, ok := st2.Record(typ, id)
			if !ok {
				t.Fatalf("after restart missing %s/%s", typ, id)
			}
			if raw.LastWriteVer != rec.lastWriteVer {
				t.Fatalf("after restart last writer %s/%s: %s vs %s",
					typ, id, raw.LastWriteVer, rec.lastWriteVer)
			}
			if raw.StoredVersion != rec.storedVer || !objectsEqual(raw.Data, rec.data) {
				t.Fatalf("after restart physical state %s/%s: store=(%s %v) ref=(%s %v)",
					typ, id, raw.StoredVersion, raw.Data, rec.storedVer, rec.data)
			}
			for _, v := range d.Versions {
				got, _, err := st2.Get(typ, v, id)
				if err != nil {
					t.Fatalf("after restart get: %v", err)
				}
				want, err := ref.getLocked(typ, v, id)
				if err != nil {
					t.Fatal(err)
				}
				if !objectsEqual(got, want) {
					t.Fatalf("after restart mismatch %s/%s %s:\n%v\nvs\n%v",
						typ, id, v, got, want)
				}
			}
		}
	}
}

// TestHTTPAPI exercises the full REST surface including the explicit
// read-only and decommission error contracts.
func TestHTTPAPI(t *testing.T) {
	now := time.Now()
	st, err := store.New(store.Config{
		MigrateInterval: time.Hour, ActiveWindow: time.Hour,
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Stop()
	srv := httptest.NewServer(api.New(st).Mux)
	defer srv.Close()

	do := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		hasBody := body != nil
		if hasBody {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, srv.URL+path, &buf)
		if hasBody {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		return res.StatusCode, out
	}
	doList := func(path string) (int, []map[string]any) {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out []map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return res.StatusCode, out
	}

	// create via v1
	if code, body := do(http.MethodPut,
		"/api/types/shield_machine/versions/v1/objects/s1",
		map[string]any{"name": "TBM", "thrust_force_kN": 1000, "pressure_bar": 5.5, "status": "running"}); code != http.StatusOK {
		t.Fatalf("put status %d: %v", code, body)
	}
	// read via v4: conversions applied on the way out
	code, body := do(http.MethodGet, "/api/types/shield_machine/versions/v4/objects/s1", nil)
	if code != http.StatusOK {
		t.Fatalf("get v4: %d %v", code, body)
	}
	obj := body["object"].(map[string]any)
	if obj["earth_pressure_kPa"].(float64) != 550 {
		t.Errorf("v4 projection wrong: %v", obj)
	}
	// patch via v2 field names
	if code, body := do(http.MethodPatch,
		"/api/types/shield_machine/versions/v2/objects/s1",
		map[string]any{"total_thrust_kN": 2200}); code != http.StatusOK {
		t.Fatalf("patch: %d %v", code, body)
	}
	code, body = do(http.MethodGet, "/api/types/shield_machine/versions/v1/objects/s1", nil)
	if body["object"].(map[string]any)["thrust_force_kN"].(float64) != 2200 {
		t.Errorf("v2 patch not reflected in v1 view: %v", body)
	}

	// read-only contract over HTTP
	if code, _ := do(http.MethodPost,
		"/api/types/shield_machine/versions/v1/readonly",
		map[string]any{"read_only": true}); code != http.StatusOK {
		t.Fatal("set readonly failed")
	}
	if code, body := do(http.MethodPut,
		"/api/types/shield_machine/versions/v1/objects/s1",
		map[string]any{"name": "x", "thrust_force_kN": 1, "pressure_bar": 1.0, "status": "x"}); code != http.StatusConflict {
		t.Errorf("read-only write status = %d body=%v, want 409", code, body)
	}

	// unknown field rejected
	if code, _ := do(http.MethodPatch,
		"/api/types/shield_machine/versions/v2/objects/s1",
		map[string]any{"bogus": 1}); code != http.StatusBadRequest {
		t.Errorf("unknown field status = %d, want 400", code)
	}

	// type gate: edge_sensor invisible to v1
	if code, _ := do(http.MethodPut,
		"/api/types/edge_sensor/versions/v1/objects/e1",
		map[string]any{"id": "e1"}); code != http.StatusNotFound {
		t.Errorf("new type via old version status = %d, want 404", code)
	}
	if code, rows := doList("/api/types/edge_sensor/versions/v1/objects"); code != http.StatusOK || len(rows) != 0 {
		t.Errorf("new type listed in old version: %d %d", code, len(rows))
	}

	// graph + path endpoints
	code, body = do(http.MethodGet,
		"/api/types/shield_machine/path?from=v1&to=v4", nil)
	pathAny := body["path"].([]any)
	if len(pathAny) != 4 {
		t.Errorf("path v1->v4 = %v", body["path"])
	}
	if code, gbody := do(http.MethodGet, "/api/types/shield_machine/graph", nil); code != http.StatusOK {
		t.Errorf("graph status: %d %v", code, gbody)
	} else if len(gbody["edges"].([]any)) != 6 {
		t.Errorf("graph payload wrong: %v", gbody)
	}

	// storage switch + migration + overview accounting
	if code, _ := do(http.MethodPost,
		"/api/types/shield_machine/storage-version",
		map[string]any{"version": "v3"}); code != http.StatusOK {
		t.Fatal("storage switch failed")
	}
	if code, body := do(http.MethodPost, "/api/migrate", map[string]any{"batch": 100}); code != http.StatusOK {
		t.Fatalf("migrate: %d %v", code, body)
	}
	code, overview := doList("/api/overview")
	if code != http.StatusOK {
		t.Fatal("overview failed")
	}
	found := false
	for _, row := range overview {
		if row["type"] == "shield_machine" {
			found = true
			mig := row["migration"].(map[string]any)
			if mig["pending"].(float64) != 0 {
				t.Errorf("pending after migration: %v", mig)
			}
		}
	}
	if !found {
		t.Error("overview missing shield_machine")
	}

	// decommission guard: v3 is storage version -> 409
	if code, body := do(http.MethodPost,
		"/api/types/shield_machine/versions/v3/decommission",
		map[string]any{}); code != http.StatusConflict {
		t.Errorf("decommission storage version: %d %v", code, body)
	}
}
