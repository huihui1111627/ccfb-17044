// Package api wires the store to a REST handler.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
	"shieldstore/internal/store"
)

// Server bundles the store and HTTP routes.
type Server struct {
	Store *store.Store
	Mux   *http.ServeMux
}

// New builds the routed server.
func New(st *store.Store) *Server {
	s := &Server{Store: st, Mux: http.NewServeMux()}
	r := s.Mux

	r.HandleFunc("GET /api/overview", s.handleOverview)
	r.HandleFunc("GET /api/types", s.handleTypes)
	r.HandleFunc("GET /api/types/{type}/graph", s.handleGraph)
	r.HandleFunc("GET /api/types/{type}/path", s.handlePath)
	r.HandleFunc("GET /api/types/{type}/pending", s.handlePending)
	r.HandleFunc("GET /api/types/{type}/last-writers/{version}", s.handleLastWriters)
	r.HandleFunc("GET /api/failures", s.handleFailures)
	r.HandleFunc("DELETE /api/failures", s.handleClearFailures)

	r.HandleFunc("POST /api/types/{type}/storage-version", s.handleSetStorage)
	r.HandleFunc("POST /api/types/{type}/versions/{version}/readonly", s.handleSetReadOnly)
	r.HandleFunc("POST /api/types/{type}/versions/{version}/decommission", s.handleDecommission)
	r.HandleFunc("POST /api/types/{type}/versions/{version}/reactivate", s.handleReactivate)
	r.HandleFunc("POST /api/migrate", s.handleMigrate)

	r.HandleFunc("GET /api/types/{type}/versions/{version}/objects", s.handleList)
	r.HandleFunc("GET /api/types/{type}/versions/{version}/objects/{id}", s.handleGet)
	r.HandleFunc("PUT /api/types/{type}/versions/{version}/objects/{id}", s.handlePut)
	r.HandleFunc("PATCH /api/types/{type}/versions/{version}/objects/{id}", s.handlePatch)

	r.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "records": st.TotalRecords()})
	})
	return s
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(body)
}

func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrUnknownType), errors.Is(err, store.ErrUnknownVersion):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrTypeNotInVersion):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrReadOnly), errors.Is(err, store.ErrDecommissioned):
		status = http.StatusConflict
	case errors.Is(err, store.ErrStorageInUse), errors.Is(err, store.ErrObjectsLeft),
		errors.Is(err, store.ErrVersionActive), errors.Is(err, store.ErrNotDecommissioned):
		status = http.StatusConflict
	case errors.Is(err, store.ErrUnknownField), errors.Is(err, store.ErrBadFieldType),
		errors.Is(err, store.ErrMissingField), errors.Is(err, store.ErrBadID):
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func parseVersion(w http.ResponseWriter, raw string) (schema.Version, bool) {
	v := schema.Version(raw)
	if schema.Ordinal(v) == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": "unknown format version \"" + raw + "\"",
		})
		return "", false
	}
	return v, true
}

func decodeBody(w http.ResponseWriter, r *http.Request) (convert.Object, bool) {
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return nil, false
	}
	var obj convert.Object
	if err := json.Unmarshal(data, &obj); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON: " + err.Error()})
		return nil, false
	}
	if obj == nil {
		obj = convert.Object{}
	}
	return obj, true
}

// ---------- read endpoints ----------

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Store.Overview())
}

func (s *Server) handleTypes(w http.ResponseWriter, r *http.Request) {
	type vout struct {
		Name         string           `json:"name"`
		IntroducedIn schema.Version   `json:"introduced_in"`
		Versions     []schema.Version `json:"versions"`
	}
	out := []vout{}
	for _, d := range schema.AllTypes() {
		out = append(out, vout{Name: d.Name, IntroducedIn: d.IntroducedIn, Versions: d.Versions})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGraph(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	g, err := convert.GraphFor(typ)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) handlePath(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	from := schema.Version(r.URL.Query().Get("from"))
	to := schema.Version(r.URL.Query().Get("to"))
	path, err := convert.Path(typ, from, to)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"type": typ, "from": from, "to": to, "path": path, "hops": len(path) - 1,
	})
}

func (s *Server) handlePending(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Store.PendingStats(r.PathValue("type")))
}

func (s *Server) handleLastWriters(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	v, ok := parseVersion(w, r.PathValue("version"))
	if !ok {
		return
	}
	ids, err := s.Store.RecordsByLastWriter(typ, v)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": typ, "last_write_version": v, "ids": ids, "count": len(ids)})
}

func (s *Server) handleFailures(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Store.Failures(0))
}

func (s *Server) handleClearFailures(w http.ResponseWriter, r *http.Request) {
	s.Store.ClearFailures()
	writeJSON(w, http.StatusOK, map[string]string{"status": "cleared"})
}

// ---------- admin endpoints ----------

func (s *Server) handleSetStorage(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	body, ok := decodeBody(w, r)
	if !ok {
		return
	}
	v, ok := parseVersion(w, asString(body["version"]))
	if !ok {
		return
	}
	if err := s.Store.SetStorageVersion(typ, v); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": typ, "storage_version": v})
}

func (s *Server) handleSetReadOnly(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	v, ok := parseVersion(w, r.PathValue("version"))
	if !ok {
		return
	}
	body, ok := decodeBody(w, r)
	if !ok {
		return
	}
	ro, _ := body["read_only"].(bool)
	if err := s.Store.SetReadOnly(typ, v, ro); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": typ, "version": v, "read_only": ro})
}

func (s *Server) handleDecommission(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	v, ok := parseVersion(w, r.PathValue("version"))
	if !ok {
		return
	}
	body, ok := decodeBody(w, r)
	if !ok {
		return
	}
	force, _ := body["force"].(bool)
	note, _ := body["note"].(string)
	if err := s.Store.Decommission(typ, v, force, note); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": typ, "version": v, "decommissioned": true})
}

func (s *Server) handleReactivate(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	v, ok := parseVersion(w, r.PathValue("version"))
	if !ok {
		return
	}
	if err := s.Store.Reactivate(typ, v); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"type": typ, "version": v, "decommissioned": false})
}

func (s *Server) handleMigrate(w http.ResponseWriter, r *http.Request) {
	body, _ := decodeBody(w, r)
	batch := 0
	if n, ok := body["batch"].(float64); ok {
		batch = int(n)
	}
	done, failed := s.Store.MigrateOnce(batch)
	writeJSON(w, http.StatusOK, map[string]any{"rewritten": done, "failed": failed})
}

// ---------- object endpoints ----------

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	v, ok := parseVersion(w, r.PathValue("version"))
	if !ok {
		return
	}
	objs, err := s.Store.List(typ, v)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, objs)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	v, ok := parseVersion(w, r.PathValue("version"))
	if !ok {
		return
	}
	obj, rec, err := s.Store.Get(typ, v, r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": obj,
		"meta": map[string]any{
			"id": rec.ID, "stored_version": rec.StoredVersion,
			"last_write_version": rec.LastWriteVer, "last_write_at": rec.LastWriteAt,
			"fail_count": rec.FailCount, "last_error": rec.LastError,
		},
	})
}

func (s *Server) handlePut(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	v, ok := parseVersion(w, r.PathValue("version"))
	if !ok {
		return
	}
	body, ok := decodeBody(w, r)
	if !ok {
		return
	}
	body["id"] = r.PathValue("id")
	rec, err := s.Store.Put(typ, v, body, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": rec.ID, "stored_version": rec.StoredVersion})
}

func (s *Server) handlePatch(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("type")
	v, ok := parseVersion(w, r.PathValue("version"))
	if !ok {
		return
	}
	body, ok := decodeBody(w, r)
	if !ok {
		return
	}
	delete(body, "id")
	rec, err := s.Store.PutPatch(typ, v, r.PathValue("id"), body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": rec.ID, "stored_version": rec.StoredVersion})
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
