// Package stresstest contains the end-to-end correctness campaign:
// tens of thousands of objects, mixed-version clients, storage-version
// switches, concurrent background rewrites and an independent reference
// implementation.
//
// The reference deliberately mirrors the service's physical model: it
// keeps exactly ONE representation per object (data in some storage
// version), applies every write through the same adjacent-converter
// graph the service uses, and recomputes every read on demand. Keeping
// per-version views "immortal" would be cheating — it would hide the
// information loss that is inherent when an old storage version cannot
// hold a newer version's fields.
package stresstest

import (
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"sync"
	"testing"
	"time"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
	"shieldstore/internal/store"
)

// refRecord is the reference implementation's per-object physical state.
type refRecord struct {
	storedVer    schema.Version
	data         convert.Object // canonical bytes of the stored version
	lastWriteVer schema.Version
}

// Reference is the shadow store.
type Reference struct {
	mu      sync.Mutex
	records map[string]map[string]*refRecord // type -> id -> rec
	storage map[string]schema.Version
}

func NewReference() *Reference {
	r := &Reference{
		records: map[string]map[string]*refRecord{},
		storage: map[string]schema.Version{},
	}
	for _, d := range schema.AllTypes() {
		r.records[d.Name] = map[string]*refRecord{}
		r.storage[d.Name] = d.Versions[0]
	}
	return r
}

// put mirrors store.Put exactly: project existing stored data into the
// write version (for patches), apply fields, convert the merged view to
// the current storage version and keep only that representation.
func (r *Reference) put(typ string, v schema.Version, id string, in convert.Object, patch bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	sv := r.storage[typ]
	rec := r.records[typ][id]

	var viewV convert.Object
	if rec != nil {
		proj, _, err := convert.Convert(typ, rec.storedVer, v, rec.data)
		if err != nil {
			return err
		}
		viewV = proj
		if patch {
			for k, val := range in {
				if k == "id" {
					continue
				}
				viewV[k] = val
			}
		} else {
			viewV = clone(in)
		}
	} else {
		if patch {
			return store.ErrNotFound
		}
		viewV = clone(in)
	}
	stored, _, err := convert.Convert(typ, v, sv, viewV)
	if err != nil {
		return err
	}
	if rec == nil {
		rec = &refRecord{}
		r.records[typ][id] = rec
	}
	rec.data = stored
	rec.storedVer = sv
	rec.lastWriteVer = v
	return nil
}

func (r *Reference) get(typ string, v schema.Version, id string) (convert.Object, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.records[typ][id]
	if rec == nil {
		return nil, store.ErrNotFound
	}
	out, _, err := convert.Convert(typ, rec.storedVer, v, rec.data)
	return out, err
}

func (r *Reference) list(typ string, v schema.Version) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.records[typ]))
	for id := range r.records[typ] {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (r *Reference) setStorage(typ string, v schema.Version) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.storage[typ] = v
}

// rewrite mirrors one successful physical background rewrite.
func (r *Reference) rewrite(typ, id string, target schema.Version) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.records[typ][id]
	if rec == nil {
		return fmt.Errorf("reference missing %s/%s", typ, id)
	}
	out, _, err := convert.Convert(typ, rec.storedVer, target, rec.data)
	if err != nil {
		return err
	}
	rec.data = out
	rec.storedVer = target
	return nil
}

// drain mirrors a full MigrateOnce-to-convergence cycle and returns how
// many records were rewritten.
func (r *Reference) drainToCurrent() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	done := 0
	for typ, recs := range r.records {
		target := r.storage[typ]
		for _, rec := range recs {
			if rec.storedVer == target {
				continue
			}
			out, _, err := convert.Convert(typ, rec.storedVer, target, rec.data)
			if err != nil {
				continue
			}
			rec.data = out
			rec.storedVer = target
			done++
		}
	}
	return done
}

func (r *Reference) pending(typ string) (total, pending int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.records[typ] {
		total++
		if rec.storedVer != r.storage[typ] {
			pending++
		}
	}
	return
}

func clone(o convert.Object) convert.Object {
	c := make(convert.Object, len(o))
	for k, v := range o {
		c[k] = v
	}
	return c
}

func objectsEqual(a, b convert.Object) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !scalarEqual(v, b[k]) {
			return false
		}
	}
	return true
}

func scalarEqual(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case int64:
		switch y := b.(type) {
		case int64:
			return x == y
		case float64:
			return float64(x) == y
		}
		return false
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	}
	return a == b
}

// ---- deterministic data generation ----

func randomFullObject(rng *rand.Rand, typ string, v schema.Version, id string) convert.Object {
	d, _ := schema.Type(typ)
	o := convert.Object{}
	for _, f := range d.Fields[v] {
		switch f.Name {
		case "id":
			o[f.Name] = id
		case "name":
			o[f.Name] = fmt.Sprintf("%s-%04d", typ, rng.Intn(9999))
		case "status", "motor_status":
			o[f.Name] = []string{"running", "idle", "fault"}[rng.Intn(3)]
		case "material":
			o[f.Name] = []string{"mortar", "bentonite", "cement"}[rng.Intn(3)]
		case "firmware", "fw_version":
			o[f.Name] = fmt.Sprintf("fw-%d.%d.%d", rng.Intn(6), rng.Intn(9), rng.Intn(9))
		case "last_seen":
			o[f.Name] = time.Date(2026, 11, 28, rng.Intn(24), rng.Intn(60), rng.Intn(60), 0, time.UTC).Format(time.RFC3339)
		default:
			o[f.Name] = randomScalar(rng, f.Kind)
		}
	}
	return o
}

func randomScalar(rng *rand.Rand, k schema.Kind) any {
	switch k {
	case schema.KindInt:
		return int64(rng.Intn(20000) + 1)
	case schema.KindFloat:
		// bounded decimals so unit-conversion rounding stays deterministic
		return float64(rng.Intn(100000)+10) + float64(rng.Intn(10))/10
	case schema.KindBool:
		return rng.Intn(2) == 0
	default:
		return fmt.Sprintf("str-%d", rng.Intn(1000))
	}
}

func randomPatch(rng *rand.Rand, typ string, v schema.Version) convert.Object {
	d, _ := schema.Type(typ)
	var mutable []schema.FieldSpec
	for _, f := range d.Fields[v] {
		if f.Name != "id" {
			mutable = append(mutable, f)
		}
	}
	out := convert.Object{}
	n := 1 + rng.Intn(2)
	for i := 0; i < n; i++ {
		f := mutable[rng.Intn(len(mutable))]
		if f.Name == "id" || f.Name == "name" {
			out[f.Name] = fmt.Sprintf("%s-p", typ)
			continue
		}
		out[f.Name] = randomScalar(rng, f.Kind)
	}
	return out
}

// TestReferenceEquivalence is the main campaign: 32k objects, 60k mixed
// cross-version operations, storage-version switches mid-run, a live
// background rewriter, and reconciliation of every object through every
// version against the independent reference after each stage.
func TestReferenceEquivalence(t *testing.T) {
	const (
		seed       int64 = 20261128
		perType          = 8000 // 4 types -> 32k objects
		operations       = 60000
		auditEvery       = 5000
	)
	rng := rand.New(rand.NewSource(seed))
	now := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	st, err := store.New(store.Config{
		// test-owned rewriter below; the autonomous loop is kept disabled so
		// the shadow reference can mirror every physical rewrite exactly
		MigrateInterval: time.Hour,
		MigrateBatch:    300,
		ActiveWindow:    365 * 24 * time.Hour,
		Now:             func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Stop()
	ref := NewReference()

	// one lock orders each logical op against both stores
	var opMu sync.Mutex

	// background rewriter mirrored 1:1 into the reference
	stopMig := make(chan struct{})
	var migWG sync.WaitGroup
	migWG.Add(1)
	go func() {
		defer migWG.Done()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopMig:
				return
			case <-ticker.C:
				opMu.Lock()
				st.MigrateOnceHook(300, func(typ, id string) {
					_ = ref.rewrite(typ, id, st.StorageVersionLocked(typ))
				})
				opMu.Unlock()
			}
		}
	}()
	defer func() { close(stopMig); migWG.Wait() }()

	// ---- phase 1: fixed-seed bulk seed across every type/version ----
	totalSeeded := 0
	for _, d := range schema.AllTypes() {
		for i := 0; i < perType; i++ {
			v := d.Versions[rng.Intn(len(d.Versions))]
			id := fmt.Sprintf("%s-%05d", d.Name, i)
			obj := randomFullObject(rng, d.Name, v, id)
			if _, err := st.Put(d.Name, v, obj, false); err != nil {
				t.Fatalf("seed put %s/%s: %v", d.Name, id, err)
			}
			if err := ref.put(d.Name, v, id, obj, false); err != nil {
				t.Fatalf("seed ref: %v", err)
			}
			totalSeeded++
		}
	}
	if st.TotalRecords() != totalSeeded {
		t.Fatalf("seed count: store=%d ref=%d", st.TotalRecords(), totalSeeded)
	}
	t.Logf("seeded %d objects across %d types", totalSeeded, len(schema.AllTypes()))

	// ---- phase 2: storage-version switches scheduled mid-run ----
	switches := []struct {
		typ string
		v   schema.Version
		at  int
	}{
		{"shield_machine", schema.V4, 4000},
		{"grout_pump", schema.V3, 9000},
		{"muck_car", schema.V3, 2000},
		{"edge_sensor", schema.V4, 12000},
		{"muck_car", schema.V2, 22000}, // downgrade target as well
		{"shield_machine", schema.V2, 30000},
	}
	swIdx := 0

	audit := func(stage string) {
		t.Helper()
		opMu.Lock()
		defer opMu.Unlock()
		// deterministic drain of both sides through the rewrite hook
		for {
			done, _ := st.MigrateOnceHook(2000, func(typ, id string) {
				_ = ref.rewrite(typ, id, st.StorageVersionLocked(typ))
			})
			if done == 0 {
				break
			}
		}
		auditAll(t, st, ref, stage)
	}

	// ---- phase 3: mixed-version random traffic ----
	for op := 0; op < operations; op++ {
		for swIdx < len(switches) && switches[swIdx].at == op {
			sw := switches[swIdx]
			opMu.Lock()
			if err := st.SetStorageVersion(sw.typ, sw.v); err != nil {
				t.Fatalf("switch %s->%s: %v", sw.typ, sw.v, err)
			}
			ref.setStorage(sw.typ, sw.v)
			opMu.Unlock()
			t.Logf("op %d: storage switch %s -> %s", op, sw.typ, sw.v)
			swIdx++
		}
		if op%auditEvery == 0 && op > 0 {
			audit(fmt.Sprintf("op-%d", op))
		}

		d := schema.AllTypes()[rng.Intn(len(schema.AllTypes()))]
		v := d.Versions[rng.Intn(len(d.Versions))]
		id := fmt.Sprintf("%s-%05d", d.Name, rng.Intn(perType))
		kind := rng.Intn(10)

		opMu.Lock()
		switch {
		case kind < 3: // full write
			obj := randomFullObject(rng, d.Name, v, id)
			if _, err := st.Put(d.Name, v, obj, false); err != nil {
				t.Fatalf("op %d put: %v", op, err)
			}
			if err := ref.put(d.Name, v, id, obj, false); err != nil {
				t.Fatalf("op %d ref put: %v", op, err)
			}
		case kind < 6: // partial write
			fields := randomPatch(rng, d.Name, v)
			_, errS := st.PutPatch(d.Name, v, id, fields)
			errR := ref.put(d.Name, v, id, mergeID(id, fields), true)
			if (errS == nil) != (errR == nil) {
				t.Fatalf("op %d patch error mismatch: store=%v ref=%v", op, errS, errR)
			}
			if errS != nil && !errors.Is(errS, store.ErrNotFound) {
				t.Fatalf("op %d unexpected patch error: %v", op, errS)
			}
		case kind < 9: // point read through an arbitrary client version
			got, _, errS := st.Get(d.Name, v, id)
			want, errR := ref.get(d.Name, v, id)
			if (errS == nil) != (errR == nil) {
				t.Fatalf("op %d get error mismatch: store=%v ref=%v", op, errS, errR)
			}
			if errS == nil && !objectsEqual(got, want) {
				t.Fatalf("op %d read mismatch %s/%s via %s:\nstore=%v\nref  =%v",
					op, d.Name, id, v, got, want)
			}
		default: // listing: row set and each row's projection
			rows, errS := st.List(d.Name, v)
			wantIDs := ref.list(d.Name, v)
			if errS != nil {
				t.Fatalf("op %d list: %v", op, errS)
			}
			if len(rows) != len(wantIDs) {
				t.Fatalf("op %d list %s/%s size: store=%d ref=%d",
					op, d.Name, v, len(rows), len(wantIDs))
			}
			for i, row := range rows {
				if row.ID != wantIDs[i] {
					t.Fatalf("op %d list order/ids differ at %d: %s vs %s", op, i, row.ID, wantIDs[i])
				}
				want, _ := ref.get(d.Name, v, row.ID)
				if !objectsEqual(row.Object, want) {
					t.Fatalf("op %d list row mismatch %s/%s: %v vs %v", op, d.Name, row.ID, row.Object, want)
				}
			}
		}
		opMu.Unlock()
	}

	audit("final-before-drain")
	// deterministic final convergence: mirror every remaining rewrite
	for {
		done, _ := st.MigrateOnceHook(10000, func(typ, id string) {
			_ = ref.rewrite(typ, id, st.StorageVersionLocked(typ))
		})
		if done == 0 {
			break
		}
	}
	audit("final-converged")

	for _, d := range schema.AllTypes() {
		total, pending := ref.pending(d.Name)
		ps := st.PendingStats(d.Name)[0]
		if ps.Pending != pending || ps.Total != total {
			t.Errorf("%s pending store=%+v ref total=%d pending=%d", d.Name, ps, total, pending)
		}
	}
	t.Logf("campaign complete: %d seeded objects, %d mixed operations", totalSeeded, operations)
}

func mergeID(id string, fields convert.Object) convert.Object {
	out := convert.Object{"id": id}
	for k, v := range fields {
		out[k] = v
	}
	return out
}

// auditAll compares every object through every version against the
// reference, plus physical storage metadata and migration accounting.
func auditAll(t *testing.T, st *store.Store, ref *Reference, stage string) {
	t.Helper()
	ref.mu.Lock()
	defer ref.mu.Unlock()
	checked := 0
	for _, d := range schema.AllTypes() {
		for id, rec := range ref.records[d.Name] {
			raw, ok := st.Record(d.Name, id)
			if !ok {
				t.Fatalf("[%s] store missing %s/%s", stage, d.Name, id)
			}
			if raw.StoredVersion != rec.storedVer {
				t.Fatalf("[%s] physical version %s/%s: store=%s ref=%s",
					stage, d.Name, id, raw.StoredVersion, rec.storedVer)
			}
			if raw.LastWriteVer != rec.lastWriteVer {
				t.Fatalf("[%s] last writer %s/%s: store=%s ref=%s",
					stage, d.Name, id, raw.LastWriteVer, rec.lastWriteVer)
			}
			if !objectsEqual(raw.Data, rec.data) {
				t.Fatalf("[%s] stored bytes differ %s/%s:\nstore=%v\nref  =%v",
					stage, d.Name, id, raw.Data, rec.data)
			}
			for _, v := range d.Versions {
				got, _, err := st.Get(d.Name, v, id)
				if err != nil {
					t.Fatalf("[%s] audit get %s/%s %s: %v", stage, d.Name, id, v, err)
				}
				want, err := ref.getLocked(d.Name, v, id)
				if err != nil {
					t.Fatal(err)
				}
				if !objectsEqual(got, want) {
					t.Fatalf("[%s] audit mismatch %s/%s via %s:\nstore=%v\nref  =%v",
						stage, d.Name, id, v, got, want)
				}
				checked++
			}
		}
		ps := st.PendingStats(d.Name)[0]
		var total, pending int
		for _, rec := range ref.records[d.Name] {
			total++
			if rec.storedVer != ref.storage[d.Name] {
				pending++
			}
		}
		if ps.Total != total || ps.Pending != pending {
			t.Fatalf("[%s] migration accounting %s: store=%+v ref total=%d pending=%d",
				stage, d.Name, ps, total, pending)
		}
	}
	t.Logf("[%s] audit OK: %d versioned object views verified", stage, checked)
}

// getLocked converts without taking the lock (the caller holds it).
func (r *Reference) getLocked(typ string, v schema.Version, id string) (convert.Object, error) {
	rec := r.records[typ][id]
	if rec == nil {
		return nil, store.ErrNotFound
	}
	out, _, err := convert.Convert(typ, rec.storedVer, v, rec.data)
	return out, err
}
