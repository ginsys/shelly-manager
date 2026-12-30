package provider

import "testing"

func TestAddress(t *testing.T) {
	for _, c := range []struct {
		provider, dsn, want string
		ok                  bool
	}{
		{"postgresql", "postgres://made-up:MARKER@192.0.2.20:5433/shelly?sslmode=disable&application_name=MARKER", "host 192.0.2.20, port 5433, database shelly", true},
		{"postgres", "postgres://db.example.org/?password=MARKER", "host db.example.org, port 5432", true},
		{"mysql", "made-up:MARKER@tcp(192.0.2.21:3307)/shelly?charset=utf8mb4", "host 192.0.2.21, port 3307, database shelly", true},
		{"mysql", "made-up:MARKER@unix(/run/mysqld.sock)/shelly", "host /run/mysqld.sock, database shelly", true},
		{"sqlite", "data/shelly.db?_auth_pass=MARKER", "data/shelly.db", true},
		{"postgresql", "postgres://made-up:MARKER@192.0.2.20:port/shelly", "", false},
		{"mysql", "MARKER", "", false},
		{"other", "MARKER", "", false},
	} {
		got, ok := DatabaseConfig{Provider: c.provider, DSN: c.dsn}.Address()
		if got != c.want || ok != c.ok {
			t.Errorf("%s case %q: Address() = %q, %v", c.provider, c.want, got, ok)
		}
	}
}
