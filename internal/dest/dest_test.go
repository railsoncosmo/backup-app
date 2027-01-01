package dest

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/secret"
	"github.com/railsoncosmo/hub-backup/internal/store"
)

func TestTarget(t *testing.T) {
	sec := Secrets{AccessKeyID: "AK", SecretAccessKey: "SK"}
	tg, err := Target(store.DestS3, Settings{Bucket: "meu-bucket", Region: "sa-east-1", Path: "backups"}, sec)
	if err != nil || tg.Root != "backup:meu-bucket/" || tg.Path != "backups" || tg.Env["RCLONE_CONFIG_BACKUP_REGION"] != "sa-east-1" {
		t.Errorf("S3: %+v %v", tg, err)
	}
	tg, err = Target(store.DestR2, Settings{Bucket: "meu-bucket", AccountID: strings.Repeat("a", 32), Path: "b"}, sec)
	if err != nil || tg.Env["RCLONE_CONFIG_BACKUP_ENDPOINT"] != "https://"+strings.Repeat("a", 32)+".r2.cloudflarestorage.com" || tg.Env["RCLONE_CONFIG_BACKUP_REGION"] != "auto" {
		t.Errorf("R2: %+v %v", tg, err)
	}
	if _, err := Target(store.DestGDrive, Settings{Path: "b"}, Secrets{}); err == nil || !strings.Contains(err.Error(), "Conectar com Google") {
		t.Errorf("Drive sem token deveria pedir conexão, veio %v", err)
	}
	tg, err = Target(store.DestGDrive, Settings{Path: "b"}, Secrets{ClientID: "id", ClientSecret: "s", Token: `{"refresh_token":"r"}`})
	if err != nil || tg.Root != "gdrive:" || tg.Env["RCLONE_CONFIG_GDRIVE_SCOPE"] != "drive.file" {
		t.Errorf("Drive: %+v %v", tg, err)
	}
}

func TestValidate(t *testing.T) {
	ok := Secrets{AccessKeyID: "a", SecretAccessKey: "b", ResticPassword: "123456789012"}
	if e := Validate(store.DestS3, Settings{Bucket: "meu-bucket", Region: "sa-east-1", Path: "vps-01"}, ok, true); len(e) != 0 {
		t.Errorf("S3 válido deu erros: %v", e)
	}
	e := Validate(store.DestS3, Settings{Bucket: "Meu_Bucket", Region: "brasil", Path: "../x"}, Secrets{}, true)
	for _, k := range []string{"bucket", "region", "path", "keys"} {
		if e[k] == "" {
			t.Errorf("esperava erro em %q: %v", k, e)
		}
	}
	// editar sem reenviar segredos é permitido
	if e := Validate(store.DestR2, Settings{Bucket: "b-1", AccountID: strings.Repeat("f", 32), Path: "p"}, Secrets{}, false); len(e) != 0 {
		t.Errorf("edição sem segredos deu erros: %v", e)
	}
}

func TestServiceCriptografaSegredos(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	box, _ := secret.New(strings.Repeat("ab", 32))
	sv := &Service{Store: st, Box: box}
	ctx := context.Background()

	d := Decoded{Destination: store.Destination{Name: "S3 principal", Kind: store.DestS3},
		Settings: Settings{Bucket: "meu-bucket", Region: "sa-east-1", Path: "vps-01"},
		Secrets:  Secrets{AccessKeyID: "AKIAXYZ", SecretAccessKey: "super-segredo", ResticPassword: "senha-do-repo-123"}}
	if err := sv.Save(ctx, &d); err != nil {
		t.Fatal(err)
	}
	raw, _ := st.GetDestination(ctx, d.ID)
	if strings.Contains(string(raw.Secrets), "super-segredo") || strings.Contains(raw.Settings, "AKIA") {
		t.Fatal("segredo gravado em texto puro")
	}
	if !raw.IsDefault {
		t.Error("o primeiro destino deveria virar o padrão")
	}
	tg, name, err := sv.TargetFor(ctx, d.ID)
	if err != nil || name != "S3 principal" || tg.Env["RCLONE_CONFIG_BACKUP_SECRET_ACCESS_KEY"] != "super-segredo" {
		t.Fatalf("TargetFor = %+v %q %v", tg, name, err)
	}
	if _, _, err := sv.TargetFor(ctx, 0); err == nil {
		t.Error("job sem destino deveria dar erro")
	}
}

func TestDeleteMovesJobs(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	var ids [2]int64
	for i, n := range []string{"a", "b"} {
		d := store.Destination{Name: n, Kind: store.DestS3, Settings: "{}"}
		if err := st.SaveDestination(ctx, &d); err != nil {
			t.Fatal(err)
		}
		ids[i] = d.ID
	}
	j := store.Job{Name: "j", Type: store.TypePostgres, CronExpr: "0 2 * * *", KeepDays: 7, DestinationID: ids[0]}
	if err := st.SaveJob(ctx, &j); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDestination(ctx, ids[0], ids[0]); err == nil {
		t.Error("não pode passar os jobs para a própria conexão excluída")
	}
	if err := st.DeleteDestination(ctx, ids[0], ids[1]); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetJob(ctx, j.ID)
	left, _ := st.GetDestination(ctx, ids[1])
	if got.DestinationID != ids[1] || !left.IsDefault {
		t.Errorf("job em %d, padrão %v", got.DestinationID, left.IsDefault)
	}
	if err := st.DeleteDestination(ctx, ids[1], 0); err != nil {
		t.Fatal(err)
	}
	if got, err = st.GetJob(ctx, j.ID); err != nil || got.DestinationID != 0 {
		t.Errorf("job deveria ficar sem conexão: %d %v", got.DestinationID, err)
	}
}
