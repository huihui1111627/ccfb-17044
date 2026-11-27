// Command shieldstore runs the multi-version device object storage
// service and its dashboard.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"shieldstore/internal/api"
	"shieldstore/internal/convert"
	"shieldstore/internal/schema"
	"shieldstore/internal/store"
	"shieldstore/internal/web"
)

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	snapshot := flag.String("snapshot", "data/snapshot.json", "snapshot file path (empty disables persistence)")
	demo := flag.Bool("demo", false, "seed fixed data and continuously generate cross-version traffic")
	seed := flag.Int64("seed", 20241128, "fixed RNG seed for demo mode")
	objectsPerType := flag.Int("demo-objects", 1200, "objects seeded per type in demo mode")
	flag.Parse()

	st, err := store.New(store.Config{
		SnapshotPath:    *snapshot,
		MigrateInterval: 300 * time.Millisecond,
		ActiveWindow:    5 * time.Minute,
	})
	if err != nil {
		log.Fatalf("store init: %v", err)
	}
	st.StartBackground()

	if *demo {
		if err := runDemo(st, *seed, *objectsPerType); err != nil {
			log.Fatalf("demo setup: %v", err)
		}
		go demoTraffic(st, *seed)
	}

	srv := &http.Server{
		Addr:              *addr,
		ReadHeaderTimeout: 10 * time.Second,
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", api.New(st).Mux)
	mux.Handle("/", web.Handler())
	srv.Handler = mux

	go func() {
		log.Printf("shieldstore listening on %s (dashboard: http://localhost%s/)", *addr, *addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	log.Println("shutting down ...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	st.Stop()
	if err := st.SaveSnapshot(); err != nil {
		log.Printf("snapshot: %v", err)
	}
}

// runDemo seeds a fixed dataset spanning every type/version and flips
// one storage version so the migration panel has work to show.
func runDemo(st *store.Store, seed int64, perType int) error {
	rng := rand.New(rand.NewSource(seed))
	for _, d := range schema.AllTypes() {
		for i := 0; i < perType; i++ {
			v := d.Versions[rng.Intn(len(d.Versions))]
			obj := randomObject(rng, d.Name, v, fmt.Sprintf("%s-%05d", d.Name, i))
			if _, err := st.Put(d.Name, v, obj, false); err != nil {
				return err
			}
		}
	}
	// switch two types to a newer storage version to show live migration
	if err := st.SetStorageVersion("shield_machine", schema.V3); err != nil {
		return err
	}
	if err := st.SetStorageVersion("muck_car", schema.V4); err != nil {
		return err
	}
	// mark one old version read-only to demonstrate the guard
	if err := st.SetReadOnly("grout_pump", schema.V1, true); err != nil {
		return err
	}
	return nil
}

// demoTraffic keeps a mixed fleet of v1..v4 clients reading and writing.
func demoTraffic(st *store.Store, seed int64) {
	rng := rand.New(rand.NewSource(seed + 1))
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		d := schema.AllTypes()[rng.Intn(len(schema.AllTypes()))]
		v := d.Versions[rng.Intn(len(d.Versions))]
		id := fmt.Sprintf("%s-%05d", d.Name, rng.Intn(1200))
		if rng.Intn(3) == 0 {
			// partial write with one or two fields
			fields := randomPatch(rng, d.Name, v)
			_, _ = st.PutPatch(d.Name, v, id, fields)
		} else if rng.Intn(2) == 0 {
			_, _, _ = st.Get(d.Name, v, id)
		} else {
			_, _ = st.List(d.Name, v)
		}
	}
}

func randomObject(rng *rand.Rand, typ string, v schema.Version, id string) convert.Object {
	o := convert.Object{}
	d, _ := schema.Type(typ)
	for _, f := range d.Fields[v] {
		switch f.Name {
		case "id":
			o[f.Name] = id
		case "name":
			o[f.Name] = fmt.Sprintf("%s-%d", typ, rng.Intn(999))
		case "status", "motor_status":
			o[f.Name] = []string{"running", "idle", "fault"}[rng.Intn(3)]
		case "material":
			o[f.Name] = []string{"mortar", "bentonite", "cement"}[rng.Intn(3)]
		case "firmware", "fw_version":
			o[f.Name] = fmt.Sprintf("fw-%d.%d", rng.Intn(5), rng.Intn(9))
		case "last_seen":
			o[f.Name] = time.Now().Add(-time.Duration(rng.Intn(3600)) * time.Second).Format(time.RFC3339)
		default:
			o[f.Name] = randomScalar(rng, f.Kind)
		}
	}
	return o
}

func randomPatch(rng *rand.Rand, typ string, v schema.Version) convert.Object {
	d, _ := schema.Type(typ)
	var mutable []schema.FieldSpec
	for _, f := range d.Fields[v] {
		if f.Name != "id" && f.Name != "name" {
			mutable = append(mutable, f)
		}
	}
	out := convert.Object{}
	n := 1 + rng.Intn(2)
	for i := 0; i < n && len(mutable) > 0; i++ {
		f := mutable[rng.Intn(len(mutable))]
		out[f.Name] = randomScalar(rng, f.Kind)
	}
	return out
}

func randomScalar(rng *rand.Rand, k schema.Kind) any {
	switch k {
	case schema.KindInt:
		return int64(rng.Intn(10000))
	case schema.KindFloat:
		return float64(rng.Intn(100000)) / 10
	case schema.KindBool:
		return rng.Intn(2) == 0
	default:
		return "x"
	}
}
