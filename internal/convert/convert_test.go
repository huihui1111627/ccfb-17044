package convert_test

import (
	"math/rand"
	"testing"

	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
)

func TestAdjacentEdgesAreAllAdjacent(t *testing.T) {
	edges := convert.AdjacentEdges()
	if len(edges) == 0 {
		t.Fatal("no converters registered")
	}
	seen := map[string]bool{}
	for _, e := range edges {
		if got := absInt(schema.Ordinal(e.From) - schema.Ordinal(e.To)); got != 1 {
			t.Errorf("%s edge %s->%s is not adjacent", e.Type, e.From, e.To)
		}
		seen[e.Type+"|"+string(e.From)+"->"+string(e.To)] = true
	}
	// every adjacent step of every type has both directions registered
	for _, d := range schema.AllTypes() {
		for i := 0; i+1 < len(d.Versions); i++ {
			a, b := d.Versions[i], d.Versions[i+1]
			if !seen[d.Name+"|"+string(a)+"->"+string(b)] {
				t.Errorf("missing converter %s %s->%s", d.Name, a, b)
			}
			if !seen[d.Name+"|"+string(b)+"->"+string(a)] {
				t.Errorf("missing converter %s %s->%s", d.Name, b, a)
			}
		}
	}
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func TestPathIsBFSChain(t *testing.T) {
	cases := []struct {
		typ      string
		from, to schema.Version
		wantPath []schema.Version
	}{
		{"shield_machine", schema.V1, schema.V4, []schema.Version{schema.V1, schema.V2, schema.V3, schema.V4}},
		{"shield_machine", schema.V4, schema.V2, []schema.Version{schema.V4, schema.V3, schema.V2}},
		{"grout_pump", schema.V1, schema.V3, []schema.Version{schema.V1, schema.V2, schema.V3}},
		{"edge_sensor", schema.V3, schema.V4, []schema.Version{schema.V3, schema.V4}},
		{"muck_car", schema.V4, schema.V4, []schema.Version{schema.V4}},
	}
	for _, c := range cases {
		got, err := convert.Path(c.typ, c.from, c.to)
		if err != nil {
			t.Fatalf("Path(%s %s->%s): %v", c.typ, c.from, c.to, err)
		}
		if !equalVersions(got, c.wantPath) {
			t.Errorf("Path(%s %s->%s) = %v, want %v", c.typ, c.from, c.to, got, c.wantPath)
		}
	}

	// requirement 5: types introduced later are invisible as a target
	if _, err := convert.Path("edge_sensor", schema.V3, schema.V1); err == nil {
		t.Error("expected error converting edge_sensor to v1 (type did not exist)")
	}
	if _, err := convert.Path("unknown", schema.V1, schema.V2); err == nil {
		t.Error("expected error for unknown type")
	}
}

func equalVersions(a, b []schema.Version) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// randomObject fills every field of a type/version schema.
func randomObject(rng *rand.Rand, typ string, v schema.Version) convert.Object {
	d, _ := schema.Type(typ)
	o := convert.Object{}
	for _, f := range d.Fields[v] {
		switch f.Kind {
		case schema.KindString:
			o[f.Name] = "s" + string(rune('A'+rng.Intn(26))) + "-" + string(rune('0'+rng.Intn(9)))
		case schema.KindInt:
			o[f.Name] = int64(rng.Intn(5000) + 1)
		case schema.KindFloat:
			// keep magnitudes bounded and decimals limited so unit
			// conversions exercise the rounding rules
			o[f.Name] = float64(rng.Intn(50000)+10) + float64(rng.Intn(100))/10
		case schema.KindBool:
			o[f.Name] = rng.Intn(2) == 0
		}
	}
	return o
}

// TestChainEqualsStepwise: the automatic chain must produce exactly what
// applying each registered adjacent converter in order produces.
func TestChainEqualsStepwise(t *testing.T) {
	rng := rand.New(rand.NewSource(424242))
	for _, d := range schema.AllTypes() {
		for _, from := range d.Versions {
			for _, to := range d.Versions {
				path, err := convert.Path(d.Name, from, to)
				if err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 25; i++ {
					orig := randomObject(rng, d.Name, from)
					chained, _, err := convert.Convert(d.Name, from, to, orig)
					if err != nil {
						t.Fatalf("Convert %s %s->%s: %v", d.Name, from, to, err)
					}
					stepwise := orig
					for j := 0; j+1 < len(path); j++ {
						next, _, err := convert.Convert(d.Name, path[j], path[j+1], stepwise)
						if err != nil {
							t.Fatal(err)
						}
						stepwise = next
					}
					if !objectsEqual(chained, stepwise) {
						t.Errorf("%s %s->%s chain mismatch\nchain=%v\nsteps=%v",
							d.Name, from, to, chained, stepwise)
					}
				}
			}
		}
	}
}

// TestHundredRoundTrips: converting a->b->a repeated 100 times must
// converge to a fixed point (no drift). Fields that could not survive a
// downgrade by schema design (introduced later than the lowest version)
// are excluded; all other fields must come back unchanged.
func TestHundredRoundTrips(t *testing.T) {
	rng := rand.New(rand.NewSource(987654321))
	for _, d := range schema.AllTypes() {
		for _, a := range d.Versions {
			for _, b := range d.Versions {
				lowOrd := minInt(schema.Ordinal(a), schema.Ordinal(b))
				surviving := map[string]bool{}
				for _, f := range d.Fields[a] {
					if schema.Ordinal(f.Since) <= lowOrd {
						surviving[f.Name] = true
					}
				}
				orig := randomObject(rng, d.Name, a)
				cur := orig
				for i := 0; i < 100; i++ {
					next, _, err := convert.Convert(d.Name, a, b, cur)
					if err != nil {
						t.Fatal(err)
					}
					back, _, err := convert.Convert(d.Name, b, a, next)
					if err != nil {
						t.Fatal(err)
					}
					cur = back
				}
				afterOne := orig
				{
					mid, _, _ := convert.Convert(d.Name, a, b, afterOne)
					afterOne, _, _ = convert.Convert(d.Name, b, a, mid)
				}
				for k, want := range afterOne {
					if !surviving[k] {
						continue
					}
					if !scalarEqual(cur[k], want) {
						t.Errorf("%s %s<->%s field %s drifted after 100 round trips: once=%v hundred=%v",
							d.Name, a, b, k, want, cur[k])
					}
				}
			}
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// TestLosslessFieldsSurviveAnyRoundTrip: fields existing in both
// endpoints survive a single round trip exactly.
func TestLosslessFieldsSurviveAnyRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(13579))
	for _, d := range schema.AllTypes() {
		for _, a := range d.Versions {
			for _, b := range d.Versions {
				orig := randomObject(rng, d.Name, a)
				mid, _, err := convert.Convert(d.Name, a, b, orig)
				if err != nil {
					t.Fatal(err)
				}
				back, _, err := convert.Convert(d.Name, b, a, mid)
				if err != nil {
					t.Fatal(err)
				}
				for _, f := range d.Fields[a] {
					if schema.Ordinal(f.Since) > minInt(schema.Ordinal(a), schema.Ordinal(b)) {
						continue // lossy by design (newer-only field)
					}
					if !scalarEqual(back[f.Name], orig[f.Name]) {
						t.Errorf("%s %s->%s->%s field %s changed: %v -> %v",
							d.Name, a, b, a, f.Name, orig[f.Name], back[f.Name])
					}
				}
			}
		}
	}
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
