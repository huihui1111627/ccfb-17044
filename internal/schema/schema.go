// Package schema defines the device object types, the ordered format
// versions and the field layout of every type/version pair.
package schema

// Version is a format version identifier such as "v1".
type Version string

const (
	V1 Version = "v1"
	V2 Version = "v2"
	V3 Version = "v3"
	V4 Version = "v4"
)

// AllVersions is the global ordered list of format versions.
func AllVersions() []Version {
	return []Version{V1, V2, V3, V4}
}

// Ordinal returns the 1-based ordinal of a version, 0 for unknown versions.
func Ordinal(v Version) int {
	for i, x := range AllVersions() {
		if x == v {
			return i + 1
		}
	}
	return 0
}

// Kind is the scalar kind of a field.
type Kind int

const (
	KindString Kind = iota + 1
	KindInt
	KindFloat
	KindBool
)

// FieldSpec describes one field in a type/version schema.
type FieldSpec struct {
	Name string
	Kind Kind
	// Since is the version in which the field first appeared.
	Since Version
}

// TypeDef describes one device object type.
type TypeDef struct {
	// Name is the object type identifier, e.g. "shield_machine".
	Name string
	// IntroducedIn is the first version that knows this type. Older
	// clients never see objects of this type.
	IntroducedIn Version
	// Versions is the ordered list of versions in which the type exists.
	Versions []Version
	// Fields maps version -> ordered field specs.
	Fields map[Version][]FieldSpec
}

func shieldMachine() *TypeDef {
	t := &TypeDef{
		Name:         "shield_machine",
		IntroducedIn: V1,
		Versions:     []Version{V1, V2, V3, V4},
		Fields:       map[Version][]FieldSpec{},
	}
	t.Fields[V1] = []FieldSpec{
		{"id", KindString, V1},
		{"name", KindString, V1},
		{"thrust_force_kN", KindInt, V1},
		{"pressure_bar", KindFloat, V1},
		{"status", KindString, V1},
	}
	t.Fields[V2] = []FieldSpec{
		{"id", KindString, V1},
		{"name", KindString, V1},
		{"total_thrust_kN", KindInt, V2}, // renamed from thrust_force_kN
		{"pressure_bar", KindFloat, V1},
		{"cutterhead_rpm", KindFloat, V2},
		{"status", KindString, V1},
	}
	t.Fields[V3] = []FieldSpec{
		{"id", KindString, V1},
		{"name", KindString, V1},
		{"front_thrust_kN", KindInt, V3}, // total thrust split
		{"rear_thrust_kN", KindInt, V3},
		{"pressure_bar", KindFloat, V1},
		{"cutterhead_rpm", KindFloat, V2},
		{"advance_rate_mm_min", KindFloat, V3},
		{"status", KindString, V1},
	}
	t.Fields[V4] = []FieldSpec{
		{"id", KindString, V1},
		{"name", KindString, V1},
		{"front_thrust_kN", KindInt, V3},
		{"rear_thrust_kN", KindInt, V3},
		{"earth_pressure_kPa", KindFloat, V4}, // unit conversion from bar
		{"cutterhead_rpm", KindFloat, V2},
		{"cutter_power_kw", KindFloat, V4}, // derived from cutterhead_rpm
		{"advance_rate_mm_min", KindFloat, V3},
		{"status", KindString, V1},
	}
	return t
}

func groutPump() *TypeDef {
	t := &TypeDef{
		Name:         "grout_pump",
		IntroducedIn: V1,
		Versions:     []Version{V1, V2, V3},
		Fields:       map[Version][]FieldSpec{},
	}
	t.Fields[V1] = []FieldSpec{
		{"id", KindString, V1},
		{"flow_l_min", KindInt, V1},
		{"pressure_bar", KindFloat, V1},
		{"running", KindBool, V1},
	}
	t.Fields[V2] = []FieldSpec{
		{"id", KindString, V1},
		{"flow_m3_h", KindFloat, V2}, // unit conversion from l/min
		{"pressure_bar", KindFloat, V1},
		{"stroke_count", KindInt, V2},
		{"running", KindBool, V1},
	}
	t.Fields[V3] = []FieldSpec{
		{"id", KindString, V1},
		{"flow_m3_h", KindFloat, V2},
		{"pressure_mpa", KindFloat, V3}, // unit conversion from bar
		{"stroke_count", KindInt, V2},
		{"material", KindString, V3},
		{"running", KindBool, V1},
	}
	return t
}

func muckCar() *TypeDef {
	t := &TypeDef{
		Name:         "muck_car",
		IntroducedIn: V1,
		Versions:     []Version{V1, V2, V3, V4},
		Fields:       map[Version][]FieldSpec{},
	}
	t.Fields[V1] = []FieldSpec{
		{"id", KindString, V1},
		{"capacity_m3", KindInt, V1},
		{"load_t", KindFloat, V1},
	}
	t.Fields[V2] = []FieldSpec{
		{"id", KindString, V1},
		{"capacity_m3", KindInt, V1},
		{"load_kg", KindInt, V2}, // unit conversion from tonnes
		{"trips", KindInt, V2},
	}
	t.Fields[V3] = []FieldSpec{
		{"id", KindString, V1},
		{"capacity_l", KindInt, V3}, // unit conversion from m3
		{"load_kg", KindInt, V2},
		{"trips", KindInt, V2},
		{"motor_status", KindString, V3},
	}
	t.Fields[V4] = []FieldSpec{
		{"id", KindString, V1},
		{"capacity_l", KindInt, V3},
		{"load_kg", KindInt, V2},
		{"trips", KindInt, V2},
		{"motor_status", KindString, V3},
		{"gps_lat", KindFloat, V4},
		{"gps_lon", KindFloat, V4},
		{"avg_payload_kg", KindInt, V4}, // derived from load_kg / trips
	}
	return t
}

func edgeSensor() *TypeDef {
	t := &TypeDef{
		Name:         "edge_sensor",
		IntroducedIn: V3, // brand-new type: invisible to v1/v2 clients
		Versions:     []Version{V3, V4},
		Fields:       map[Version][]FieldSpec{},
	}
	t.Fields[V3] = []FieldSpec{
		{"id", KindString, V3},
		{"battery_pct", KindInt, V3},
		{"firmware", KindString, V3},
	}
	t.Fields[V4] = []FieldSpec{
		{"id", KindString, V3},
		{"battery_pct", KindInt, V3},
		{"fw_version", KindString, V4}, // renamed from firmware
		{"last_seen", KindString, V4},
	}
	return t
}

var types = func() map[string]*TypeDef {
	defs := []*TypeDef{shieldMachine(), groutPump(), muckCar(), edgeSensor()}
	m := make(map[string]*TypeDef, len(defs))
	for _, d := range defs {
		m[d.Name] = d
	}
	return m
}()

// AllTypes returns the registered object type definitions in stable order.
func AllTypes() []*TypeDef {
	names := []string{"shield_machine", "grout_pump", "muck_car", "edge_sensor"}
	out := make([]*TypeDef, 0, len(names))
	for _, n := range names {
		out = append(out, types[n])
	}
	return out
}

// Type returns the definition of an object type.
func Type(name string) (*TypeDef, bool) {
	d, ok := types[name]
	return d, ok
}

// TypeMust returns the definition of an object type or panics.
func TypeMust(name string) *TypeDef {
	d, ok := types[name]
	if !ok {
		panic("unknown object type " + name)
	}
	return d
}

// HasVersion reports whether the type exists in the given version.
func (d *TypeDef) HasVersion(v Version) bool {
	for _, x := range d.Versions {
		if x == v {
			return true
		}
	}
	return false
}

// Field looks up a field spec in a type/version schema.
func (d *TypeDef) Field(v Version, name string) (FieldSpec, bool) {
	for _, f := range d.Fields[v] {
		if f.Name == name {
			return f, true
		}
	}
	return FieldSpec{}, false
}
