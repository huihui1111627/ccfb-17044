package store

import (
	"sort"
	"strings"
	"time"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
)

// VersionInfo is the per-version row on the dashboard.
type VersionInfo struct {
	Version           schema.Version `json:"version"`
	Exists            bool           `json:"exists"`
	ReadOnly          bool           `json:"read_only"`
	Decommissioned    bool           `json:"decommissioned"`
	IsStorage         bool           `json:"is_storage"`
	Reads             int64          `json:"reads"`
	Writes            int64          `json:"writes"`
	LastClientUse     *time.Time     `json:"last_client_use,omitempty"`
	StoredObjectCount int            `json:"stored_object_count"` // objects physically in this version
	LastWriteCount    int            `json:"last_write_count"`    // objects last written by this client version
}

// TypeOverview is the full dashboard payload for one object type.
type TypeOverview struct {
	Type           string         `json:"type"`
	IntroducedIn   schema.Version `json:"introduced_in"`
	StorageVersion schema.Version `json:"storage_version"`
	Versions       []VersionInfo  `json:"versions"`
	Migration      Pending        `json:"migration"`
	ActiveWarnings []string       `json:"active_warnings"`
}

// Overview builds the dashboard payload.
func (s *Store) Overview() []TypeOverview {
	s.mu.RLock()
	defer s.mu.RUnlock()

	activeCutoff := s.now().Add(-s.cfg.ActiveWindow)
	out := make([]TypeOverview, 0)
	for _, d := range schema.AllTypes() {
		sv := s.storageVersion[d.Name]
		ov := TypeOverview{
			Type: d.Name, IntroducedIn: d.IntroducedIn, StorageVersion: sv,
			Versions: []VersionInfo{}, ActiveWarnings: []string{},
		}
		storedCount := map[schema.Version]int{}
		lastWriteCount := map[schema.Version]int{}
		total := 0
		upToDate := 0
		prefix := d.Name + "/"
		for k, rec := range s.records {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			total++
			storedCount[rec.StoredVersion]++
			lastWriteCount[rec.LastWriteVer]++
			if rec.StoredVersion == sv {
				upToDate++
			}
		}
		for _, v := range schema.AllVersions() {
			exists := d.HasVersion(v)
			if !exists {
				ov.Versions = append(ov.Versions, VersionInfo{Version: v, Exists: false})
				continue
			}
			c := s.counts[tvKey{d.Name, v}]
			st := s.versions[tvKey{d.Name, v}]
			info := VersionInfo{
				Version: v, Exists: true,
				ReadOnly: st.ReadOnly, Decommissioned: st.Decommissioned,
				IsStorage: v == sv,
				Reads:     c.Reads, Writes: c.Writes,
				StoredObjectCount: storedCount[v],
				LastWriteCount:    lastWriteCount[v],
			}
			if !st.LastClientUse.IsZero() {
				t := st.LastClientUse
				info.LastClientUse = &t
				if t.After(activeCutoff) && v != sv {
					ov.ActiveWarnings = append(ov.ActiveWarnings,
						"client traffic on "+string(v)+" within active window; last use "+t.Format(time.RFC3339))
				}
			}
			ov.Versions = append(ov.Versions, info)
		}
		ov.Migration = Pending{
			Type: d.Name, StorageVersion: sv, Total: total, UpToDate: upToDate,
			Pending: total - upToDate, ByStoredVersion: storedCount,
		}
		out = append(out, ov)
	}
	return out
}

// RecordsByLastWriter lists object IDs whose last write came from client
// version v — the "which objects has only the old client touched" view.
func (s *Store) RecordsByLastWriter(typ string, v schema.Version) ([]string, error) {
	if _, ok := schema.Type(typ); !ok {
		return nil, ErrUnknownType
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	prefix := typ + "/"
	ids := []string{}
	for k, rec := range s.records {
		if strings.HasPrefix(k, prefix) && rec.LastWriteVer == v {
			ids = append(ids, rec.ID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// Record returns a copy of the raw stored record (for diagnostics).
func (s *Store) Record(typ, id string) (*Record, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[s.recKey(typ, id)]
	if !ok {
		return nil, false
	}
	cp := *rec
	cp.Data = convert.Object{}
	for k, val := range rec.Data {
		cp.Data[k] = val
	}
	return &cp, true
}

// TotalRecords returns the number of stored objects.
func (s *Store) TotalRecords() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.records)
}
