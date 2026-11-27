package store

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
)

// StorageVersion returns the current storage version of a type.
func (s *Store) StorageVersion(typ string) (schema.Version, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.storageVersion[typ]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownType, typ)
	}
	return v, nil
}

// StorageVersionLocked returns the storage version; the caller must hold
// the store lock (used from inside MigrateOnceHook's callback to avoid
// re-locking the same RWMutex).
func (s *Store) StorageVersionLocked(typ string) schema.Version {
	return s.storageVersion[typ]
}

// SetStorageVersion switches the canonical storage version of a type.
// Existing records are not rewritten synchronously; the background
// rewriter converges them, and Pending reports how many remain.
func (s *Store) SetStorageVersion(typ string, v schema.Version) error {
	d, ok := schema.Type(typ)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownType, typ)
	}
	if !d.HasVersion(v) {
		return fmt.Errorf("%w: %s %s", ErrTypeNotInVersion, typ, v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vstate(typ, v).Decommissioned {
		return fmt.Errorf("%w: cannot use decommissioned version %s as storage version", ErrDecommissioned, v)
	}
	s.storageVersion[typ] = v
	return nil
}

// SetReadOnly flips the read-only flag of one (type, version).
func (s *Store) SetReadOnly(typ string, v schema.Version, ro bool) error {
	d, ok := schema.Type(typ)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownType, typ)
	}
	if !d.HasVersion(v) {
		return fmt.Errorf("%w: %s %s", ErrTypeNotInVersion, typ, v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vstate(typ, v).ReadOnly = ro
	return nil
}

// ActiveVersions reports the (type, version) pairs used by clients within
// the active window — used for decommission warnings and the web page.
func (s *Store) ActiveVersions() map[tvKey]time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cutoff := s.now().Add(-s.cfg.ActiveWindow)
	out := map[tvKey]time.Time{}
	for k, st := range s.versions {
		if !st.LastClientUse.IsZero() && st.LastClientUse.After(cutoff) {
			out[k] = st.LastClientUse
		}
	}
	return out
}

// Decommission marks an old version offline. It is only allowed when:
//   - the version is not the active storage version,
//   - no object is physically still stored in it,
//   - no client has used it within the active window (unless force).
//
// Even with force, the first two conditions stay enforced. force=true is
// an explicit operator override for the activity warning.
func (s *Store) Decommission(typ string, v schema.Version, force bool, note string) error {
	d, ok := schema.Type(typ)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownType, typ)
	}
	if !d.HasVersion(v) {
		return fmt.Errorf("%w: %s %s", ErrTypeNotInVersion, typ, v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.storageVersion[typ] == v {
		return fmt.Errorf("%w: %s is the storage version of %s", ErrStorageInUse, v, typ)
	}
	var left int
	prefix := typ + "/"
	for k, rec := range s.records {
		if strings.HasPrefix(k, prefix) && rec.StoredVersion == v {
			left++
		}
	}
	if left > 0 {
		return fmt.Errorf("%w: %d objects of %s are still stored as %s", ErrObjectsLeft, left, typ, v)
	}
	st := s.vstate(typ, v)
	cutoff := s.now().Add(-s.cfg.ActiveWindow)
	active := !st.LastClientUse.IsZero() && st.LastClientUse.After(cutoff)
	if active && !force {
		return fmt.Errorf("%w: %s %s had client traffic at %s (window %s); retry with force to override",
			ErrVersionActive, typ, v, st.LastClientUse.Format(time.RFC3339), s.cfg.ActiveWindow)
	}
	st.Decommissioned = true
	st.DecommissionAt = s.now()
	st.DecommissionNote = note
	return nil
}

// Reactivate brings a decommissioned version back online.
func (s *Store) Reactivate(typ string, v schema.Version) error {
	d, ok := schema.Type(typ)
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownType, typ)
	}
	if !d.HasVersion(v) {
		return fmt.Errorf("%w: %s %s", ErrTypeNotInVersion, typ, v)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.vstate(typ, v)
	if !st.Decommissioned {
		return fmt.Errorf("%w: %s %s", ErrNotDecommissioned, typ, v)
	}
	st.Decommissioned = false
	st.DecommissionAt = time.Time{}
	st.DecommissionNote = ""
	return nil
}

// Pending counts records of a type not yet physically in its storage
// version — i.e. the remaining migration work.
type Pending struct {
	Type            string                 `json:"type"`
	StorageVersion  schema.Version         `json:"storage_version"`
	Total           int                    `json:"total"`
	UpToDate        int                    `json:"up_to_date"`
	Pending         int                    `json:"pending"`
	ByStoredVersion map[schema.Version]int `json:"by_stored_version"`
}

// PendingStats returns migration progress for one type or every type
// when typ is empty.
func (s *Store) PendingStats(typ string) []Pending {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []Pending{}
	for _, d := range schema.AllTypes() {
		if typ != "" && d.Name != typ {
			continue
		}
		p := Pending{
			Type: d.Name, StorageVersion: s.storageVersion[d.Name],
			ByStoredVersion: map[schema.Version]int{},
		}
		prefix := d.Name + "/"
		for k, rec := range s.records {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			p.Total++
			p.ByStoredVersion[rec.StoredVersion]++
			if rec.StoredVersion == p.StorageVersion {
				p.UpToDate++
			}
		}
		p.Pending = p.Total - p.UpToDate
		out = append(out, p)
	}
	return out
}

// MigrateOnce rewrites up to batch records that are behind the storage
// version. It returns how many were rewritten and how many failed.
func (s *Store) MigrateOnce(batch int) (done int, failed int) {
	return s.MigrateOnceHook(batch, nil)
}

// MigrateOnceHook is MigrateOnce with an optional callback fired for
// every record successfully rewritten (tests mirror these rewrites into
// an independent reference store).
func (s *Store) MigrateOnceHook(batch int, onRewrite func(typ, id string)) (done int, failed int) {
	if batch <= 0 {
		batch = s.cfg.MigrateBatch
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	type cand struct{ typ, id string }
	cands := make([]cand, 0, batch)
	// deterministic iteration order for reproducible failures
	keys := make([]string, 0, len(s.records))
	for k := range s.records {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rec := s.records[k]
		sv := s.storageVersion[typeOfKey(k)]
		if rec.StoredVersion != sv && !rec.Migrating {
			cands = append(cands, cand{typeOfKey(k), rec.ID})
			if len(cands) >= batch {
				break
			}
		}
	}
	for _, c := range cands {
		rec := s.records[s.recKey(c.typ, c.id)]
		target := s.storageVersion[c.typ]
		rec.Migrating = true
		if s.cfg.FailHook != nil {
			if err := s.cfg.FailHook(c.typ, c.id); err != nil {
				rec.Migrating = false
				rec.FailCount++
				rec.LastError = err.Error()
				rec.LastFailedAt = s.now()
				s.failures = append(s.failures, Failure{
					Type: c.typ, ID: c.id, From: rec.StoredVersion, To: target,
					Error: err.Error(), Attempt: rec.FailCount, FailedAt: rec.LastFailedAt,
				})
				if len(s.failures) > 500 {
					s.failures = s.failures[len(s.failures)-500:]
				}
				failed++
				continue
			}
		}
		out, _, err := convert.Convert(c.typ, rec.StoredVersion, target, rec.Data)
		if err != nil {
			rec.Migrating = false
			rec.FailCount++
			rec.LastError = err.Error()
			rec.LastFailedAt = s.now()
			s.failures = append(s.failures, Failure{
				Type: c.typ, ID: c.id, From: rec.StoredVersion, To: target,
				Error: err.Error(), Attempt: rec.FailCount, FailedAt: rec.LastFailedAt,
			})
			failed++
			continue
		}
		rec.Data = out
		rec.StoredVersion = target
		rec.Migrating = false
		rec.LastError = ""
		done++
		if onRewrite != nil {
			onRewrite(c.typ, c.id)
		}
	}
	return done, failed
}

func (s *Store) backgroundLoop() {
	defer close(s.doneCh)
	t := time.NewTicker(s.cfg.MigrateInterval)
	defer t.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-t.C:
			s.MigrateOnce(0)
		}
	}
}

// Failures returns the recorded migration failures, newest last.
func (s *Store) Failures(limit int) []Failure {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if limit <= 0 || limit > len(s.failures) {
		limit = len(s.failures)
	}
	out := make([]Failure, limit)
	copy(out, s.failures[len(s.failures)-limit:])
	return out
}

// ClearFailures drops the failure log.
func (s *Store) ClearFailures() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failures = nil
	for _, rec := range s.records {
		if rec.FailCount > 0 && rec.LastError == "" {
			rec.FailCount = 0
		}
	}
}
