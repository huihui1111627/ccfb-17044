package store

import "errors"

// Sentinel errors. API handlers map these to specific status codes and
// clear messages; callers can use errors.Is for exact classification.
var (
	ErrUnknownType       = errors.New("unknown object type")
	ErrUnknownVersion    = errors.New("unknown format version")
	ErrTypeNotInVersion  = errors.New("object type does not exist in the requested version")
	ErrNotFound          = errors.New("object not found")
	ErrReadOnly          = errors.New("version is read-only")
	ErrDecommissioned    = errors.New("version has been decommissioned")
	ErrUnknownField      = errors.New("unknown field for type/version")
	ErrBadFieldType      = errors.New("field value has wrong type")
	ErrMissingField      = errors.New("missing required field")
	ErrBadID             = errors.New("id must be a non-empty string")
	ErrStorageInUse      = errors.New("cannot decommission the active storage version")
	ErrObjectsLeft       = errors.New("objects are still stored in this version")
	ErrVersionActive     = errors.New("clients are still actively using this version")
	ErrNotDecommissioned = errors.New("version is not decommissioned")
)
