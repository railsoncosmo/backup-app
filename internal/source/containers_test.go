package source

import (
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/store"
)

func TestDetectKind(t *testing.T) {
	cases := map[string]string{
		"postgres:17":                   store.TypePostgres,
		"postgis/postgis:16-3.4":        store.TypePostgres,
		"timescale/timescaledb:latest":  store.TypePostgres,
		"mysql:8":                       store.TypeMySQL,
		"bitnami/mariadb":               store.TypeMySQL,
		"mongo:7@sha256:abc":            store.TypeMongo,
		"wordpress:6":                   store.TypeVolume,
		"registry.local:5000/app/api:1": store.TypeVolume, // a porta do registry não é a tag
	}
	for img, want := range cases {
		if got := DetectKind(img); got != want {
			t.Errorf("DetectKind(%q) = %q, quero %q", img, got, want)
		}
	}
}

func TestParseInspect(t *testing.T) {
	data := []byte(`[
	 {"Name":"/wordpress","State":{"Status":"exited","Running":false},
	  "Config":{"Image":"wordpress:6","Env":["WORDPRESS_DB_PASSWORD=segredo"]},
	  "Mounts":[{"Type":"volume","Name":"wp_data"},{"Type":"bind","Source":"/srv/uploads"}]},
	 {"Name":"/db","State":{"Status":"running","Running":true},
	  "Config":{"Image":"postgres:17","Env":["POSTGRES_PASSWORD=segredo","POSTGRES_USER=app"]},
	  "Mounts":[{"Type":"volume","Name":"db_data"}]}
	]`)
	cs, err := parseInspect(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].Name != "db" {
		t.Fatalf("esperava o container ligado primeiro, veio %+v", cs)
	}
	db, wp := cs[0], cs[1]
	if db.Kind != store.TypePostgres || db.DBUser != "app" || !db.Running {
		t.Errorf("db = %+v", db)
	}
	if wp.Kind != store.TypeVolume || len(wp.Volumes) != 1 || wp.Volumes[0] != "wp_data" || len(wp.Binds) != 1 {
		t.Errorf("wordpress = %+v", wp)
	}
}

func TestShortImage(t *testing.T) {
	cases := map[string]string{
		"kindest/node:v1.37.0@sha256:a1ed56cf": "kindest/node:v1.37.0",
		"quay.io/coreos/etcd:v3.5.17":          "coreos/etcd:v3.5.17",
		"ghcr.io/project-osrm/osrm-backend":    "project-osrm/osrm-backend",
		"localhost/app:dev":                    "app:dev",
		"registry.local:5000/api:1":            "api:1",
		"postgres:17-alpine":                   "postgres:17-alpine",
	}
	for in, want := range cases {
		if got := ShortImage(in); got != want {
			t.Errorf("ShortImage(%q) = %q, quero %q", in, got, want)
		}
	}
}
