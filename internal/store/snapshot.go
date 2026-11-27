package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
)

// snapshot is the on-disk persistence format. It is an internal artifact;
// external clients always use versioned API payloads instead.
type snapshot struct {
	TakenAt        time.Time                       `json:"taken_at"`
	StorageVersion map[string]schema.Version       `json:"storage_version"`
	Records        []snapshotRecord                `json:"records"`
	Counts         map[string]snapshotCounters     `json:"counts"`
	VersionStates  map[string]snapshotVersionState `json:"version_states"`
	Failures       []Failure                       `json:"failures"`
}

type snapshotRecord struct {
	ID            string         `json:"id"`
	Type          string         `json:"type"`
	StoredVersion schema.Version `json:"stored_version"`
	Data          convert.Object `json:"data"`
	LastWriteVer  schema.Version `json:"last_write_ver"`
	LastWriteAt   time.Time      `json:"last_write_at"`
	FailCount     int            `json:"fail_count"`
	LastError     string         `json:"last_error"`
	LastFailedAt  time.Time      `json:"last_failed_at"`
}

type snapshotCounters struct {
	Reads  int64 `json:"reads"`
	Writes int64 `json:"writes"`
}

type snapshotVersionState struct {
	ReadOnly         bool      `json:"read_only"`
	Decommissioned   bool      `json:"decommissioned"`
	DecommissionAt   time.Time `json:"decommission_at"`
	DecommissionNote string    `json:"decommission_note"`
	LastClientUse    time.Time `json:"last_client_use"`
}

func tvString(typ string, v schema.Version) string { return typ + "|" + string(v) }

func (s *Store) saveSnapshot() error {
	s.mu.RLock()
	snap := snapshot{TakenAt: s.now(), StorageVersion: map[string]schema.Version{}}
	for k, v := range s.storageVersion {
		snap.StorageVersion[k] = v
	}
	// recover the type of each record from its key prefix
	keyType := map[string]string{}
	for k := range s.records {
		keyType[k] = typeOfKey(k)
	}
	for k, rec := range s.records {
		snap.Records = append(snap.Records, snapshotRecord{
			ID: rec.ID, Type: keyType[k], StoredVersion: rec.StoredVersion,
			Data: rec.Data, LastWriteVer: rec.LastWriteVer, LastWriteAt: rec.LastWriteAt,
			FailCount: rec.FailCount, LastError: rec.LastError, LastFailedAt: rec.LastFailedAt,
		})
	}
	snap.Counts = map[string]snapshotCounters{}
	for k, c := range s.counts {
		snap.Counts[tvString(k.typ, k.ver)] = snapshotCounters{Reads: c.Reads, Writes: c.Writes}
	}
	snap.VersionStates = map[string]snapshotVersionState{}
	for k, st := range s.versions {
		snap.VersionStates[tvString(k.typ, k.ver)] = snapshotVersionState{
			ReadOnly: st.ReadOnly, Decommissioned: st.Decommissioned,
			DecommissionAt: st.DecommissionAt, DecommissionNote: st.DecommissionNote,
			LastClientUse: st.LastClientUse,
		}
	}
	snap.Failures = append(snap.Failures, s.failures...)
	s.mu.RUnlock()

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.cfg.SnapshotPath)
	tmp, err := os.CreateTemp(dir, ".snap-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.cfg.SnapshotPath)
}

// normalizeLoadedData re-types every field of a loaded record according
// to its type/version schema. JSON unmarshalling turns all numbers into
// float64, which would otherwise corrupt integer fields and introduce a
// second rounding step on the next unit conversion.
func normalizeLoadedData(typ string, v schema.Version, data convert.Object) (convert.Object, error) {
	d, ok := schema.Type(typ)
	if !ok {
		return nil, ErrUnknownType
	}
	out := make(convert.Object, len(data))
	for _, f := range d.Fields[v] {
		raw, present := data[f.Name]
		if !present {
			continue
		}
		nv, err := normalizeValue(f, raw)
		if err != nil {
			return nil, err
		}
		out[f.Name] = nv
	}
	return out, nil
}

func (s *Store) loadSnapshot(path string) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for typ, v := range snap.StorageVersion {
		if _, ok := s.storageVersion[typ]; ok {
			s.storageVersion[typ] = v
		}
	}
	for _, sr := range snap.Records {
		typed, err := normalizeLoadedData(sr.Type, sr.StoredVersion, sr.Data)
		if err != nil {
			return err
		}
		rec := &Record{
			ID: sr.ID, StoredVersion: sr.StoredVersion, Data: typed,
			LastWriteVer: sr.LastWriteVer, LastWriteAt: sr.LastWriteAt,
			FailCount: sr.FailCount, LastError: sr.LastError, LastFailedAt: sr.LastFailedAt,
		}
		s.records[s.recKey(sr.Type, sr.ID)] = rec
	}
	for k, c := range snap.Counts {
		var typ string
		var ver schema.Version
		if parseTV(k, &typ, &ver) {
			s.counter(typ, ver).Reads = c.Reads
			s.counter(typ, ver).Writes = c.Writes
		}
	}
	for k, vst := range snap.VersionStates {
		var typ string
		var ver schema.Version
		if parseTV(k, &typ, &ver) {
			st := s.vstate(typ, ver)
			st.ReadOnly = vst.ReadOnly
			st.Decommissioned = vst.Decommissioned
			st.DecommissionAt = vst.DecommissionAt
			st.DecommissionNote = vst.DecommissionNote
			st.LastClientUse = vst.LastClientUse
		}
	}
	s.failures = append(s.failures, snap.Failures...)
	return nil
}

func parseTV(s string, typ *string, ver *schema.Version) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '|' {
			*typ = s[:i]
			*ver = schema.Version(s[i+1:])
			return true
		}
	}
	return false
}

// SaveSnapshot exposes an explicit snapshot write (used by tests and the
// API's graceful-shutdown hook).
func (s *Store) SaveSnapshot() error {
	if s.cfg.SnapshotPath == "" {
		return nil
	}
	return s.saveSnapshot()
}
