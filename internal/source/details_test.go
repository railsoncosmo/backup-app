package source

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseDetails(t *testing.T) {
	d, err := parseDetails([]byte(`[{"Id":"abc","Name":"/db","Image":"sha256:1","Path":"postgres","Args":["--password","segredo1"],
"Created":"2026-10-18T04:25:41.8Z","RestartCount":2,"State":{"Status":"running","Running":true,"StartedAt":"2026-12-21T20:57:13Z","FinishedAt":"0001-01-01T00:00:00Z","Health":{"Status":"healthy"}},
"Config":{"Image":"postgres:15","Env":["POSTGRES_USER=app","POSTGRES_PASSWORD=segredo2"],"Labels":{"com.docker.compose.project":"p","com.docker.compose.service":"banco"}},
"HostConfig":{"Memory":1024,"NanoCpus":1500000000,"RestartPolicy":{"Name":"always"}},
"Mounts":[{"Type":"volume","Name":"dados","Source":"/var/x","Destination":"/data","RW":true}],
"NetworkSettings":{"Ports":{"5432/tcp":[{"HostIp":"0.0.0.0","HostPort":"5435"},{"HostIp":"::","HostPort":"5435"}],"9/tcp":null},"Networks":{"rede":{"IPAddress":"172.18.0.2"}}}}]`))
	if err != nil {
		t.Fatal(err)
	}
	if s := fmt.Sprintf("%+v", *d); strings.Contains(s, "segredo") {
		t.Fatalf("senha vazou: %s", s)
	}
	got := fmt.Sprint(d.Project, d.Service, d.Health, d.CPULimit, d.Ports, d.Mounts, d.Networks[0].IP, d.EnvNames, d.FinishedAt.IsZero())
	want := "pbancohealthy1.5 [{5432/tcp 0.0.0.0:5435} {9/tcp }] [{volume dados /var/x /data true}] 172.18.0.2 [POSTGRES_PASSWORD POSTGRES_USER] true"
	if strings.ReplaceAll(got, " ", "") != strings.ReplaceAll(want, " ", "") {
		t.Fatalf("\n%s\n%s", got, want)
	}
}

func TestMaskSecrets(t *testing.T) {
	for _, args := range [][]string{
		{"redis-server", "--requirepass", "XX"}, {"app", "--password=XX"}, {"sh", "-c", "redis-server --requirepass XX --port 1"},
		{"app", "postgres://user:XX@host/db"}, {"sh", "-c", "API_TOKEN=XX run"}, {"app", `--secret-key="XX"`},
	} {
		if s := maskSecrets(args); strings.Contains(s, "XX") {
			t.Errorf("%v vazou: %s", args, s)
		}
	}
	if s := maskSecrets([]string{"postgres", "-c", "max_connections=200"}); s != "postgres -c max_connections=200" {
		t.Error(s)
	}
}

func TestInspectRejectsBadName(t *testing.T) {
	if _, err := (Docker{Bin: "/usr/bin/false"}).Inspect(t.Context(), "--help"); err == nil || !strings.Contains(err.Error(), "inválido") {
		t.Fatal(err)
	}
}
