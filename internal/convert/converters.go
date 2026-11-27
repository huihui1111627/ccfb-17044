package convert

import (
	"math"

	"shieldstore/internal/schema"
)

// All converters in this file are strictly adjacent version pairs.
// Arbitrary-version conversion is produced by chaining these in Convert.

func init() {
	registerShieldMachine()
	registerGroutPump()
	registerMuckCar()
	registerEdgeSensor()
}

// ---------- shield_machine ----------

func registerShieldMachine() {
	const typ = "shield_machine"

	Register(typ, schema.V1, schema.V2, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		out["name"] = getString(o, "name")
		if v, ok := getInt(o, "thrust_force_kN"); ok {
			out["total_thrust_kN"] = v
		}
		if v, ok := getFloat(o, "pressure_bar"); ok {
			out["pressure_bar"] = v
		}
		out["cutterhead_rpm"] = float64(0) // new in v2, no v1 source
		out["status"] = getString(o, "status")
		return out, nil
	})
	Register(typ, schema.V2, schema.V1, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		out["name"] = getString(o, "name")
		if v, ok := getInt(o, "total_thrust_kN"); ok {
			out["thrust_force_kN"] = v
		}
		if v, ok := getFloat(o, "pressure_bar"); ok {
			out["pressure_bar"] = v
		}
		out["status"] = getString(o, "status")
		return out, nil
	})

	Register(typ, schema.V2, schema.V3, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		out["name"] = getString(o, "name")
		// total thrust becomes the front thrust; rear split unknown
		if v, ok := getInt(o, "total_thrust_kN"); ok {
			out["front_thrust_kN"] = v
		}
		out["rear_thrust_kN"] = int64(0)
		if v, ok := getFloat(o, "pressure_bar"); ok {
			out["pressure_bar"] = v
		}
		if v, ok := getFloat(o, "cutterhead_rpm"); ok {
			out["cutterhead_rpm"] = v
		}
		out["advance_rate_mm_min"] = float64(0) // new in v3
		out["status"] = getString(o, "status")
		return out, nil
	})
	Register(typ, schema.V3, schema.V2, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		out["name"] = getString(o, "name")
		front, _ := getInt(o, "front_thrust_kN")
		rear, _ := getInt(o, "rear_thrust_kN")
		out["total_thrust_kN"] = front + rear
		if v, ok := getFloat(o, "pressure_bar"); ok {
			out["pressure_bar"] = v
		}
		if v, ok := getFloat(o, "cutterhead_rpm"); ok {
			out["cutterhead_rpm"] = v
		}
		out["status"] = getString(o, "status")
		return out, nil
	})

	Register(typ, schema.V3, schema.V4, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		out["name"] = getString(o, "name")
		if v, ok := getInt(o, "front_thrust_kN"); ok {
			out["front_thrust_kN"] = v
		}
		if v, ok := getInt(o, "rear_thrust_kN"); ok {
			out["rear_thrust_kN"] = v
		}
		if v, ok := getFloat(o, "pressure_bar"); ok {
			out["earth_pressure_kPa"] = roundTo(v*100, 4) // bar -> kPa
		}
		rpm, _ := getFloat(o, "cutterhead_rpm")
		out["cutterhead_rpm"] = rpm
		out["cutter_power_kw"] = roundTo(rpm*55, 4) // derived field
		if v, ok := getFloat(o, "advance_rate_mm_min"); ok {
			out["advance_rate_mm_min"] = v
		}
		out["status"] = getString(o, "status")
		return out, nil
	})
	Register(typ, schema.V4, schema.V3, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		out["name"] = getString(o, "name")
		if v, ok := getInt(o, "front_thrust_kN"); ok {
			out["front_thrust_kN"] = v
		}
		if v, ok := getInt(o, "rear_thrust_kN"); ok {
			out["rear_thrust_kN"] = v
		}
		if v, ok := getFloat(o, "earth_pressure_kPa"); ok {
			out["pressure_bar"] = roundTo(v/100, 4) // kPa -> bar
		}
		if v, ok := getFloat(o, "cutterhead_rpm"); ok {
			out["cutterhead_rpm"] = v
		}
		if v, ok := getFloat(o, "advance_rate_mm_min"); ok {
			out["advance_rate_mm_min"] = v
		}
		out["status"] = getString(o, "status")
		return out, nil
	})
}

// ---------- grout_pump ----------

func registerGroutPump() {
	const typ = "grout_pump"

	Register(typ, schema.V1, schema.V2, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "flow_l_min"); ok {
			out["flow_m3_h"] = roundTo(float64(v)*0.06, 4) // l/min -> m3/h
		}
		if v, ok := getFloat(o, "pressure_bar"); ok {
			out["pressure_bar"] = v
		}
		out["stroke_count"] = int64(0) // new in v2
		if v, ok := getBool(o, "running"); ok {
			out["running"] = v
		}
		return out, nil
	})
	Register(typ, schema.V2, schema.V1, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getFloat(o, "flow_m3_h"); ok {
			out["flow_l_min"] = int64(math.Round(v / 0.06)) // m3/h -> l/min
		}
		if v, ok := getFloat(o, "pressure_bar"); ok {
			out["pressure_bar"] = v
		}
		if v, ok := getBool(o, "running"); ok {
			out["running"] = v
		}
		return out, nil
	})

	Register(typ, schema.V2, schema.V3, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getFloat(o, "flow_m3_h"); ok {
			out["flow_m3_h"] = v
		}
		if v, ok := getFloat(o, "pressure_bar"); ok {
			out["pressure_mpa"] = roundTo(v/10, 4) // bar -> MPa
		}
		if v, ok := getInt(o, "stroke_count"); ok {
			out["stroke_count"] = v
		}
		out["material"] = "" // new in v3
		if v, ok := getBool(o, "running"); ok {
			out["running"] = v
		}
		return out, nil
	})
	Register(typ, schema.V3, schema.V2, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getFloat(o, "flow_m3_h"); ok {
			out["flow_m3_h"] = v
		}
		if v, ok := getFloat(o, "pressure_mpa"); ok {
			out["pressure_bar"] = roundTo(v*10, 4) // MPa -> bar
		}
		if v, ok := getInt(o, "stroke_count"); ok {
			out["stroke_count"] = v
		}
		if v, ok := getBool(o, "running"); ok {
			out["running"] = v
		}
		return out, nil
	})
}

// ---------- muck_car ----------

func registerMuckCar() {
	const typ = "muck_car"

	Register(typ, schema.V1, schema.V2, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "capacity_m3"); ok {
			out["capacity_m3"] = v
		}
		if v, ok := getFloat(o, "load_t"); ok {
			out["load_kg"] = int64(math.Round(v * 1000)) // t -> kg
		}
		out["trips"] = int64(0) // new in v2
		return out, nil
	})
	Register(typ, schema.V2, schema.V1, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "capacity_m3"); ok {
			out["capacity_m3"] = v
		}
		if v, ok := getInt(o, "load_kg"); ok {
			out["load_t"] = roundTo(float64(v)/1000, 3) // kg -> t
		}
		return out, nil
	})

	Register(typ, schema.V2, schema.V3, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "capacity_m3"); ok {
			out["capacity_l"] = v * 1000 // m3 -> L, exact for integers
		}
		if v, ok := getInt(o, "load_kg"); ok {
			out["load_kg"] = v
		}
		if v, ok := getInt(o, "trips"); ok {
			out["trips"] = v
		}
		out["motor_status"] = "" // new in v3
		return out, nil
	})
	Register(typ, schema.V3, schema.V2, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "capacity_l"); ok {
			out["capacity_m3"] = v / 1000 // L -> m3
		}
		if v, ok := getInt(o, "load_kg"); ok {
			out["load_kg"] = v
		}
		if v, ok := getInt(o, "trips"); ok {
			out["trips"] = v
		}
		return out, nil
	})

	Register(typ, schema.V3, schema.V4, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "capacity_l"); ok {
			out["capacity_l"] = v
		}
		load, _ := getInt(o, "load_kg")
		out["load_kg"] = load
		trips, _ := getInt(o, "trips")
		out["trips"] = trips
		out["motor_status"] = getString(o, "motor_status")
		out["gps_lat"] = float64(0) // new in v4
		out["gps_lon"] = float64(0)
		// derived field: average payload so far
		denom := trips
		if denom < 1 {
			denom = 1
		}
		out["avg_payload_kg"] = load / denom
		return out, nil
	})
	Register(typ, schema.V4, schema.V3, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "capacity_l"); ok {
			out["capacity_l"] = v
		}
		if v, ok := getInt(o, "load_kg"); ok {
			out["load_kg"] = v
		}
		if v, ok := getInt(o, "trips"); ok {
			out["trips"] = v
		}
		out["motor_status"] = getString(o, "motor_status")
		return out, nil
	})
}

// ---------- edge_sensor (only exists from v3) ----------

func registerEdgeSensor() {
	const typ = "edge_sensor"

	Register(typ, schema.V3, schema.V4, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "battery_pct"); ok {
			out["battery_pct"] = v
		}
		out["fw_version"] = getString(o, "firmware") // renamed
		out["last_seen"] = ""                        // new in v4
		return out, nil
	})
	Register(typ, schema.V4, schema.V3, func(o Object) (Object, error) {
		out := Object{}
		out["id"] = getString(o, "id")
		if v, ok := getInt(o, "battery_pct"); ok {
			out["battery_pct"] = v
		}
		out["firmware"] = getString(o, "fw_version") // rename back
		return out, nil
	})
}
