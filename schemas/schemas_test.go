package schemas

import (
	"strings"
	"testing"
)

func TestSchemasCompile(t *testing.T) {
	for _, n := range All {
		if err := Validate(n, []byte(`{}`)); err != nil && strings.Contains(err.Error(), "compil") {
			t.Fatalf("%s: %v", n, err)
		}
	}
}

func TestRecordSchema(t *testing.T) {
	ok := `{"id":"acme/linear","source":{"repo":"https://github.com/acme/linear"},"build":{"kind":"script"},
		"versions":[{"version":"1.0.0","commit":"0123456789abcdef0123456789abcdef01234567"}]}`
	if err := Validate(Record, []byte(ok)); err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string]string{
		"flat id":         strings.Replace(ok, `"acme/linear"`, `"linear"`, 1),
		"double hyphen":   strings.Replace(ok, `"acme/linear"`, `"acme/lin--ear"`, 1),
		"uppercase":       strings.Replace(ok, `"acme/linear"`, `"Acme/linear"`, 1),
		"unknown field":   strings.Replace(ok, `"build"`, `"sha":"x","build"`, 1),
		"short commit":    strings.Replace(ok, `0123456789abcdef0123456789abcdef01234567`, `0123456`, 1),
		"branch as ref":   strings.Replace(ok, `"0123456789abcdef0123456789abcdef01234567"`, `"main"`, 1),
		"http source":     strings.Replace(ok, `https://github.com`, `http://github.com`, 1),
		"build metadata":  strings.Replace(ok, `"1.0.0"`, `"1.0.0+abc"`, 1),
		"no versions":     strings.Replace(ok, `[{"version":"1.0.0","commit":"0123456789abcdef0123456789abcdef01234567"}]`, `[]`, 1),
		"go without main": strings.Replace(ok, `{"kind":"script"}`, `{"kind":"go","go":"1.27.4","output":"bin/x"}`, 1),
		"dotdot path":     strings.Replace(ok, `"repo":"https://github.com/acme/linear"`, `"repo":"https://github.com/acme/linear","path":"a/../b"`, 1),
		"empty review":    strings.Replace(ok, `01234567"}]`, `01234567","review":{"by":[],"commit":"0123456789abcdef0123456789abcdef01234567","date":"2026-12-08"}}]`, 1),
	} {
		if err := Validate(Record, []byte(doc)); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
}

func TestRevokedSchema(t *testing.T) {
	ok := `{"format":"hive-extensions/revoked/v1","serial":3,"generated":"2026-12-08T12:00:00Z","expires":"2026-12-15T12:00:00Z",
		"revocations":[{"id":"hive/hello","versions":["*"],"severity":"malicious","action":"disable","reason":"x","revoked":"2026-12-08"}]}`
	if err := Validate(Revoked, []byte(ok)); err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string]string{
		"bad severity": strings.Replace(ok, `"malicious"`, `"meh"`, 1),
		"no expires":   strings.Replace(ok, `"expires":"2026-12-15T12:00:00Z",`, ``, 1),
		"bad format":   strings.Replace(ok, `revoked/v1`, `revoked/v2`, 1),
		"empty reason": strings.Replace(ok, `"reason":"x"`, `"reason":" "`, 1),
	} {
		if err := Validate(Revoked, []byte(doc)); err == nil {
			t.Errorf("%s: passed", name)
		}
	}
}
