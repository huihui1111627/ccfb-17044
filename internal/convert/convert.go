// Package convert holds the format converters. Only adjacent version
// converters are registered; conversions between arbitrary versions are
// assembled automatically by walking the version graph.
package convert

import (
	"fmt"
	"math"
	"sort"

	"shieldstore/internal/schema"
)

// Object is one device object expressed in some format version.
type Object map[string]any

// Converter rewrites an object from one format version into the next.
type Converter func(Object) (Object, error)

type edgeKey struct {
	typ  string
	from schema.Version
	to   schema.Version
}

var (
	registry = map[edgeKey]Converter{}
	// registeredAdj keeps the set of (type, from, to) pairs that were
	// explicitly registered, used to draw the converter graph.
	registeredAdj []edgeKey
)

// Register registers a converter for one adjacent version pair of a type.
// Non-adjacent registration is rejected so callers cannot bypass the
// chaining rule.
func Register(typ string, from, to schema.Version, c Converter) {
	if abs(ord(from)-ord(to)) != 1 {
		panic(fmt.Sprintf("convert: only adjacent converters allowed, got %s->%s", from, to))
	}
	k := edgeKey{typ, from, to}
	if _, dup := registry[k]; dup {
		panic(fmt.Sprintf("convert: duplicate converter %s %s->%s", typ, from, to))
	}
	registry[k] = c
	registeredAdj = append(registeredAdj, k)
}

func ord(v schema.Version) int { return schema.Ordinal(v) }

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// AdjacentEdges returns all explicitly registered converters in
// registration order.
func AdjacentEdges() []Edge {
	out := make([]Edge, 0, len(registeredAdj))
	for _, k := range registeredAdj {
		out = append(out, Edge{Type: k.typ, From: k.from, To: k.to})
	}
	return out
}

// Edge is one registered adjacent converter.
type Edge struct {
	Type string         `json:"type"`
	From schema.Version `json:"from"`
	To   schema.Version `json:"to"`
}

// Graph is the converter graph of one object type: nodes are the
// versions the type exists in, edges are adjacent converters.
type Graph struct {
	Type  string           `json:"type"`
	Nodes []schema.Version `json:"nodes"`
	Edges []Edge           `json:"edges"`
}

// GraphFor returns the converter graph of a type.
func GraphFor(typ string) (*Graph, error) {
	d, ok := schema.Type(typ)
	if !ok {
		return nil, fmt.Errorf("unknown object type %q", typ)
	}
	g := &Graph{Type: typ, Nodes: append([]schema.Version(nil), d.Versions...)}
	for _, k := range registeredAdj {
		if k.typ == typ {
			g.Edges = append(g.Edges, Edge{Type: typ, From: k.from, To: k.to})
		}
	}
	return g, nil
}

// neighbors builds the undirected adjacency map of a type from the
// registered directed converters (each registration implies one hop in
// both directions, because every converter has an inverse registration).
func neighbors(typ string) map[schema.Version][]schema.Version {
	adj := map[schema.Version][]schema.Version{}
	for _, k := range registeredAdj {
		if k.typ != typ {
			continue
		}
		adj[k.from] = append(adj[k.from], k.to)
		adj[k.to] = append(adj[k.to], k.from)
	}
	for v := range adj {
		sort.Slice(adj[v], func(i, j int) bool { return ord(adj[v][i]) < ord(adj[v][j]) })
	}
	return adj
}

// Path returns the converter path between two versions of a type using
// BFS, so for adjacent versions the result is the direct converter and
// for other pairs the shortest chain over adjacent converters.
func Path(typ string, from, to schema.Version) ([]schema.Version, error) {
	d, ok := schema.Type(typ)
	if !ok {
		return nil, fmt.Errorf("unknown object type %q", typ)
	}
	if !d.HasVersion(from) {
		return nil, fmt.Errorf("type %q does not exist in version %s", typ, from)
	}
	if !d.HasVersion(to) {
		return nil, fmt.Errorf("type %q does not exist in version %s", typ, to)
	}
	if from == to {
		return []schema.Version{from}, nil
	}
	adj := neighbors(typ)
	prev := map[schema.Version]schema.Version{from: ""}
	queue := []schema.Version{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, nb := range adj[cur] {
			if _, seen := prev[nb]; seen {
				continue
			}
			prev[nb] = cur
			if nb == to {
				queue = nil
				break
			}
			queue = append(queue, nb)
		}
	}
	if _, reachable := prev[to]; !reachable {
		return nil, fmt.Errorf("no converter path from %s to %s for type %q", from, to, typ)
	}
	path := []schema.Version{to}
	for p := prev[to]; p != ""; p = prev[p] {
		path = append(path, p)
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	return path, nil
}

// Convert rewrites obj from version from to version to by chaining the
// registered adjacent converters along the BFS path.
func Convert(typ string, from, to schema.Version, obj Object) (Object, []schema.Version, error) {
	path, err := Path(typ, from, to)
	if err != nil {
		return nil, nil, err
	}
	cur := clone(obj)
	for i := 0; i+1 < len(path); i++ {
		c, ok := registry[edgeKey{typ, path[i], path[i+1]}]
		if !ok {
			return nil, nil, fmt.Errorf("missing converter %s %s->%s", typ, path[i], path[i+1])
		}
		next, err := c(cur)
		if err != nil {
			return nil, nil, fmt.Errorf("conversion %s %s->%s failed: %w", typ, path[i], path[i+1], err)
		}
		cur = next
	}
	return cur, path, nil
}

func clone(o Object) Object {
	out := make(Object, len(o))
	for k, v := range o {
		out[k] = v
	}
	return out
}

// ---- small value helpers shared by converters ----

func getString(o Object, k string) string {
	if v, ok := o[k]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func getInt(o Object, k string) (int64, bool) {
	switch v := o[k].(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	}
	return 0, false
}

func getFloat(o Object, k string) (float64, bool) {
	switch v := o[k].(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	}
	return 0, false
}

func getBool(o Object, k string) (bool, bool) {
	v, ok := o[k].(bool)
	return v, ok
}

// roundTo rounds to n decimal places and is applied on every unit
// conversion so that repeated conversions converge to a fixed value
// instead of accumulating float noise.
func roundTo(x float64, n int) float64 {
	p := math.Pow(10, float64(n))
	return math.Round(x*p) / p
}
