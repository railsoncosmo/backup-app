package store

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

var reNotSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug: "Dump São João" → "dump-sao-joao".
func Slug(s string) string {
	plain := strings.NewReplacer("á", "a", "à", "a", "ã", "a", "â", "a", "é", "e", "ê", "e", "í", "i",
		"ó", "o", "õ", "o", "ô", "o", "ú", "u", "ü", "u", "ç", "c").Replace(strings.ToLower(s))
	return strings.Trim(reNotSlug.ReplaceAllString(plain, "-"), "-")
}

// freeFolder escolhe a pasta de um job novo. Não reaproveita a de um job excluído: a
// limpeza do novo apagaria os backups que ele deixou.
func (s *Store) freeFolder(ctx context.Context, name, server string) (string, error) {
	base := Slug(name)
	if base == "" {
		base = "backup"
	}
	for i := 1; ; i++ {
		f := base
		if i > 1 {
			f = fmt.Sprintf("%s-%d", base, i)
		}
		var n int
		err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM jobs WHERE server = ?1 AND folder = ?2) +
			(SELECT COUNT(*) FROM runs WHERE server = ?1 AND snapshot_id LIKE '%/' || ?2 || '/%')`, server, f).Scan(&n)
		if err != nil || n == 0 {
			return f, err
		}
	}
}
