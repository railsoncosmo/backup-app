// Package vaulttest simula, para os testes, o docker com o rclone, o tar e os dumps.
// A conta é uma pasta: os endereços "conta:" e "backup:BUCKET/" apontam para $CONTA.
package vaulttest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/railsoncosmo/hub-backup/internal/vault"
)

const docker = `#!/bin/sh
echo "$*" >> "$CALLS"
case "$1" in
  ps) echo abc; exit ;;
  events) exec sleep 60 ;;
  inspect)
    case "$*" in *Running*) echo "${RUNNING:-true}" ;;
    *) echo '[{"Name":"/banco","State":{"Status":"running","Running":true},"Config":{"Image":"postgres:17"}}]' ;; esac; exit ;;
  exec)
    printf 'CREATE TABLE parcial (id int);\n'
    if [ -n "$ESPERA" ]; then while [ ! -e "$ESPERA" ]; do sleep 0.05; done; fi
    if [ "$DUMP_FAIL" = 1 ]; then echo "pg_dump: conexão perdida" >&2; exit 1; fi
    printf 'FIM;\n'; exit ;;
  run) ;;
  *) exit ;;
esac
cmd=; a=; b=
for x in "$@"; do
  case "$x" in
    rcat|moveto|lsjson|deletefile|cat) cmd=$x ;;
    tar) cmd=tar ;;
    conta:*|backup:*) if [ -z "$a" ]; then a="$CONTA/${x#*:}"; else b="$CONTA/${x#*:}"; fi ;;
  esac
done
if [ -n "$FALHA" ] && [ "$cmd" = "$FALHA" ]; then echo "AccessDenied: recusado" >&2; exit 1; fi
case "$cmd" in
  tar)
    echo conteudo
    case "$TAR" in
      parcial) echo "tar: x: Permission denied" >&2; echo "tar: error exit delayed from previous errors" >&2; exit 1 ;;
      encolheu) echo "tar: short read" >&2; exit 1 ;;
    esac ;;
  rcat)
    mkdir -p "$(dirname "$a")"
    exec 3<&0 # em segundo plano, o sh do Linux troca a entrada por /dev/null
    cat <&3 > "$a.part" & p=$!
    trap 'kill $p; rm -f "$a.part"; exit 130' INT TERM
    wait $p
    mv "$a.part" "$a" ;;
  moveto) mv "$a" "$b" ;;
  deletefile) [ -e "$a" ] || exit 4; rm "$a" ;;
  cat) [ -z "$LENTO" ] || sleep "$LENTO"; cat "$a"; [ "$CORTA" != 1 ] || exit 1 ;;
  lsjson)
    [ -d "$a" ] || exit 3
    [ -z "$LENTO" ] || sleep "$LENTO"
    printf '['; sep=
    for f in "$a"/*; do
      [ -f "$f" ] || continue
      printf '%s{"Name":"%s","Size":%d}' "$sep" "$(basename "$f")" "$(wc -c < "$f")"; sep=,
    done
    printf ']' ;;
esac
`

type Account struct {
	Bin   string // o docker de mentira
	Dir   string // os arquivos "na conta"
	calls string
	Vault *vault.Vault
}

func New(t *testing.T) *Account {
	t.Helper()
	dir := t.TempDir()
	a := &Account{Bin: filepath.Join(dir, "docker"), Dir: filepath.Join(dir, "conta"), calls: filepath.Join(dir, "calls.log")}
	if err := os.WriteFile(a.Bin, []byte(docker), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CALLS", a.calls)
	t.Setenv("CONTA", a.Dir)
	a.Vault = &vault.Vault{Docker: a.Bin, Image: "rclone", TmpDir: filepath.Join(dir, "tmp"), Owner: "teste"}
	return a
}

func (a *Account) Calls() string {
	b, _ := os.ReadFile(a.calls)
	return string(b)
}

// Put cria um arquivo na conta.
func (a *Account) Put(t *testing.T, file, content string) {
	t.Helper()
	p := filepath.Join(a.Dir, file)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Files lista os arquivos de uma pasta da conta.
func (a *Account) Files(dir string) []string {
	var out []string
	list, _ := os.ReadDir(filepath.Join(a.Dir, dir))
	for _, e := range list {
		out = append(out, e.Name())
	}
	return out
}

func Target() vault.Target {
	return vault.Target{Root: "conta:", Path: "backups", Env: map[string]string{"SENHA": "senha-que-nao-pode-vazar"}}
}
