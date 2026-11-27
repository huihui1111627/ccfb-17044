package store

import (
	"time"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
)

// Record is the single physical representation of one object. Only one
// format version — the storage version current at last write — is kept
// on disk; every other view is derived through the converter graph.
type Record struct {
	ID            string
	StoredVersion schema.Version
	Data          convert.Object
	LastWriteVer  schema.Version // version of the client that wrote last
	LastWriteAt   time.Time
	Migrating     bool
	FailCount     int
	LastError     string
	LastFailedAt  time.Time
}

type tvKey struct {
	typ string
	ver schema.Version
}

type counters struct {
	Reads  int64
	Writes int64
}

type versionState struct {
	ReadOnly         bool
	Decommissioned   bool
	DecommissionAt   time.Time
	DecommissionNote string
	// LastClientUse is the last time a client read or wrote with this
	// (type, version) pair; zero means never seen.
	LastClientUse time.Time
}

// TypeStats is the per-type, per-version usage summary shown on the page.
type TypeStats struct {
	Reads          int64      `json:"reads"`
	Writes         int64      `json:"writes"`
	ReadOnly       bool       `json:"read_only"`
	Decommissioned bool       `json:"decommissioned"`
	LastClientUse  *time.Time `json:"last_client_use,omitempty"`
}

// Failure is one failed background rewrite, kept for the failure panel.
type Failure struct {
	Type     string         `json:"type"`
	ID       string         `json:"id"`
	From     schema.Version `json:"from"`
	To       schema.Version `json:"to"`
	Error    string         `json:"error"`
	Attempt  int            `json:"attempt"`
	FailedAt time.Time      `json:"failed_at"`
}

// Config configures a Store.
type Config struct {
	// SnapshotPath, when non-empty, enables atomic JSON snapshots.
	SnapshotPath string
	// MigrateInterval is the background rewrite wake-up period.
	MigrateInterval time.Duration
	// MigrateBatch is the max records rewritten per locking window.
	MigrateBatch int
	// ActiveWindow defines how recently a (type, version) pair must have
	// been used to count as "active" for decommission warnings.
	ActiveWindow time.Duration
	// FailHook, when non-nil, is invoked before every background rewrite.
	// Returning an error forces that single rewrite to fail, which the
	// tests use to produce deterministic failure records.
	FailHook func(typ, id string) error
	// Now is the clock; defaults to time.Now.
	Now func() time.Time
}
