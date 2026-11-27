// Package store is the single-version physical store for device objects.
// Objects are physically kept in one storage version per type; reads and
// writes may arrive in any still-supported format version and are
// translated through the adjacent-converter graph on the way in and out.
package store

import (
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
)

// Store is safe for concurrent use. A single RWMutex serializes writes
// (including background rewrites); reads hold the read lock.
type Store struct {
	mu sync.RWMutex

	recKey         func(typ, id string) string
	records        map[string]*Record // key = typ + "/" + id
	storageVersion map[string]schema.Version
	counts         map[tvKey]*counters
	versions       map[tvKey]*versionState
	failures       []Failure
	now            func() time.Time
	cfg            Config

	stopCh  chan struct{}
	doneCh  chan struct{}
	started atomic.Bool
}

// New constructs a Store. Each type starts with its oldest version as
// storage version. If SnapshotPath points at an existing snapshot it is
// loaded, otherwise the store starts empty.
func New(cfg Config) (*Store, error) {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.MigrateInterval == 0 {
		cfg.MigrateInterval = 200 * time.Millisecond
	}
	if cfg.MigrateBatch == 0 {
		cfg.MigrateBatch = 200
	}
	if cfg.ActiveWindow == 0 {
		cfg.ActiveWindow = 24 * time.Hour
	}
	s := &Store{
		recKey:         func(typ, id string) string { return typ + "/" + id },
		records:        map[string]*Record{},
		storageVersion: map[string]schema.Version{},
		counts:         map[tvKey]*counters{},
		versions:       map[tvKey]*versionState{},
		cfg:            cfg,
		now:            cfg.Now,
		stopCh:         make(chan struct{}),
		doneCh:         make(chan struct{}),
	}
	for _, d := range schema.AllTypes() {
		s.storageVersion[d.Name] = d.Versions[0]
		for _, v := range d.Versions {
			s.versions[tvKey{d.Name, v}] = &versionState{}
			s.counts[tvKey{d.Name, v}] = &counters{}
		}
	}
	if cfg.SnapshotPath != "" {
		if err := s.loadSnapshot(cfg.SnapshotPath); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// StartBackground launches the continuous background rewriter and stops
// when Stop is called.
func (s *Store) StartBackground() {
	if s.started.Swap(true) {
		return
	}
	go s.backgroundLoop()
}

// Stop halts the background loop (if running) and writes a final snapshot.
func (s *Store) Stop() {
	if s.started.Load() {
		close(s.stopCh)
		<-s.doneCh
	}
	if s.cfg.SnapshotPath != "" {
		_ = s.saveSnapshot()
	}
}

func (s *Store) counter(typ string, v schema.Version) *counters {
	c := s.counts[tvKey{typ, v}]
	if c == nil {
		c = &counters{}
		s.counts[tvKey{typ, v}] = c
	}
	return c
}

func (s *Store) vstate(typ string, v schema.Version) *versionState {
	st := s.versions[tvKey{typ, v}]
	if st == nil {
		st = &versionState{}
		s.versions[tvKey{typ, v}] = st
	}
	return st
}

// normalizeValue coerces decoded JSON numbers to the store's canonical
// in-memory types (int64 / float64 / string / bool) and validates them
// against the field spec.
func normalizeValue(f schema.FieldSpec, raw any) (any, error) {
	switch f.Kind {
	case schema.KindString:
		v, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%w: field %q expects string", ErrBadFieldType, f.Name)
		}
		return v, nil
	case schema.KindBool:
		v, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: field %q expects bool", ErrBadFieldType, f.Name)
		}
		return v, nil
	case schema.KindInt:
		switch v := raw.(type) {
		case int64:
			return v, nil
		case int:
			return int64(v), nil
		case float64:
			if v != float64(int64(v)) {
				return nil, fmt.Errorf("%w: field %q expects integer", ErrBadFieldType, f.Name)
			}
			return int64(v), nil
		default:
			return nil, fmt.Errorf("%w: field %q expects integer", ErrBadFieldType, f.Name)
		}
	case schema.KindFloat:
		switch v := raw.(type) {
		case float64:
			return v, nil
		case int64:
			return float64(v), nil
		case int:
			return float64(v), nil
		default:
			return nil, fmt.Errorf("%w: field %q expects number", ErrBadFieldType, f.Name)
		}
	}
	return nil, fmt.Errorf("%w: field %q", ErrBadFieldType, f.Name)
}

// validate normalizes a whole object against the type/version schema.
// requireAll is used on full creates; patches validate only supplied keys.
func validate(d *schema.TypeDef, v schema.Version, in convert.Object, requireAll bool) (convert.Object, error) {
	out := convert.Object{}
	for _, f := range d.Fields[v] {
		raw, present := in[f.Name]
		if !present {
			if requireAll {
				return nil, fmt.Errorf("%w: %s", ErrMissingField, f.Name)
			}
			continue
		}
		nv, err := normalizeValue(f, raw)
		if err != nil {
			return nil, err
		}
		out[f.Name] = nv
	}
	// Reject unknown keys so a typo cannot silently vanish.
	known := map[string]bool{}
	for _, f := range d.Fields[v] {
		known[f.Name] = true
	}
	for k := range in {
		if !known[k] {
			return nil, fmt.Errorf("%w: %q is not a field of %s in %s", ErrUnknownField, k, d.Name, v)
		}
	}
	return out, nil
}

// checkWritable enforces decommission and read-only rules for writes.
func (s *Store) checkWritable(typ string, v schema.Version) error {
	st := s.vstate(typ, v)
	if st.Decommissioned {
		return fmt.Errorf("%w: %s %s is offline", ErrDecommissioned, typ, v)
	}
	if st.ReadOnly {
		return fmt.Errorf("%w: writes with %s %s are rejected", ErrReadOnly, typ, v)
	}
	return nil
}

// checkReadable enforces decommission rules for reads.
func (s *Store) checkReadable(typ string, v schema.Version) error {
	st := s.vstate(typ, v)
	if st.Decommissioned {
		return fmt.Errorf("%w: %s %s is offline", ErrDecommissioned, typ, v)
	}
	return nil
}

// Put writes obj expressed by a client of version v.
// If patch is true, obj only carries changed fields (a partial write):
// the current stored object is projected into v, the fields are applied
// there, and the merged view is converted back to the storage version.
func (s *Store) Put(typ string, v schema.Version, obj convert.Object, patch bool) (*Record, error) {
	d, ok := schema.Type(typ)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownType, typ)
	}
	if !d.HasVersion(v) {
		return nil, fmt.Errorf("%w: %s %s", ErrTypeNotInVersion, typ, v)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Permission state is checked before field validation so a client
	// always sees the decommission/read-only reason for a rejected write.
	if err := s.checkWritable(typ, v); err != nil {
		return nil, err
	}

	normalized, err := validate(d, v, obj, !patch)
	if err != nil {
		return nil, err
	}
	if _, hasID := normalized["id"]; !hasID && !patch {
		return nil, ErrBadID
	}

	sv := s.storageVersion[typ]
	now := s.now()
	s.counter(typ, v).Writes++
	s.vstate(typ, v).LastClientUse = now

	key := s.recKey(typ, objID(normalized))
	rec, exists := s.records[key]

	var viewV convert.Object // the complete object as seen in version v
	if exists {
		viewV, _, err = convert.Convert(typ, rec.StoredVersion, v, rec.Data)
		if err != nil {
			return nil, err
		}
		if patch {
			for k, val := range normalized {
				if k == "id" {
					continue
				}
				viewV[k] = val
			}
			if _, hasID := viewV["id"]; !hasID {
				return nil, ErrBadID
			}
		} else {
			viewV = normalized
		}
	} else {
		if patch {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, key)
		}
		viewV = normalized
	}

	stored, _, err := convert.Convert(typ, v, sv, viewV)
	if err != nil {
		return nil, err
	}
	if !exists {
		rec = &Record{ID: storedID(stored, viewV)}
		s.records[s.recKey(typ, rec.ID)] = rec
	}
	rec.Data = stored
	rec.StoredVersion = sv
	rec.LastWriteVer = v
	rec.LastWriteAt = now
	rec.Migrating = false
	rec.LastError = ""
	return rec, nil
}

func objID(o convert.Object) string {
	if v, ok := o["id"].(string); ok {
		return v
	}
	return ""
}

func storedID(stored, view convert.Object) string {
	if v, ok := stored["id"].(string); ok && v != "" {
		return v
	}
	return objID(view)
}

// PutPatch is a convenience wrapper for partial writes. id is taken from
// the path parameter so the body may omit it.
func (s *Store) PutPatch(typ string, v schema.Version, id string, fields convert.Object) (*Record, error) {
	body := convert.Object{"id": id}
	for k, val := range fields {
		if k == "id" {
			continue
		}
		body[k] = val
	}
	return s.Put(typ, v, body, true)
}

// Get reads one object and projects it into version v.
func (s *Store) Get(typ string, v schema.Version, id string) (convert.Object, *Record, error) {
	d, ok := schema.Type(typ)
	if !ok {
		return nil, nil, fmt.Errorf("%w: %q", ErrUnknownType, typ)
	}
	if !d.HasVersion(v) {
		return nil, nil, fmt.Errorf("%w: %s %s", ErrTypeNotInVersion, typ, v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReadable(typ, v); err != nil {
		return nil, nil, err
	}
	rec, ok := s.records[s.recKey(typ, id)]
	if !ok {
		return nil, nil, fmt.Errorf("%w: %s/%s", ErrNotFound, typ, id)
	}
	out, _, err := convert.Convert(typ, rec.StoredVersion, v, rec.Data)
	if err != nil {
		return nil, nil, err
	}
	s.counter(typ, v).Reads++
	s.vstate(typ, v).LastClientUse = s.now()
	return out, rec, nil
}

// ListedObject is one row of a List response.
type ListedObject struct {
	ID            string         `json:"id"`
	StoredVersion schema.Version `json:"stored_version"`
	LastWriteVer  schema.Version `json:"last_write_version"`
	Object        convert.Object `json:"object"`
}

// List returns objects of a type as seen through version v. Object types
// introduced after v never appear in the result (the version gate at the
// type definition level enforces this).
func (s *Store) List(typ string, v schema.Version) ([]ListedObject, error) {
	d, ok := schema.Type(typ)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownType, typ)
	}
	if !d.HasVersion(v) {
		// Requirement 5: types the listing version does not know simply
		// produce an empty result rather than an error page.
		return []ListedObject{}, nil
	}
	// Lock (not RLock): listing also updates read counters and last-use
	// timestamps, which are mutations shared across concurrent readers.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkReadable(typ, v); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(s.records))
	for k, rec := range s.records {
		if rec != nil && rec.StoredVersion != "" && typeOfKey(k) == typ {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]ListedObject, 0, len(keys))
	for _, k := range keys {
		rec := s.records[k]
		obj, _, err := convert.Convert(typ, rec.StoredVersion, v, rec.Data)
		if err != nil {
			return nil, err
		}
		out = append(out, ListedObject{
			ID: rec.ID, StoredVersion: rec.StoredVersion,
			LastWriteVer: rec.LastWriteVer, Object: obj,
		})
	}
	s.counter(typ, v).Reads++
	s.vstate(typ, v).LastClientUse = s.now()
	return out, nil
}

func typeOfKey(k string) string {
	for i := 0; i < len(k); i++ {
		if k[i] == '/' {
			return k[:i]
		}
	}
	return k
}
