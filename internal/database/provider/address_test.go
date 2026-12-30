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
		{"mysql", "made-up:MARKER@unix(/home/MARKER/mysqld.sock)/shelly", "local socket, database shelly", true},
		{"postgresql", "postgres:///shelly?host=/home/MARKER/run", "local socket, port 5432, database shelly", true},
		// With a list of hosts the text does not say which one answers, and a mistyped password can stand in it.
		{"postgresql", "postgresql://app@192.0.2.30/shelly?host=/MARKER-missing,192.0.2.30", "", false},
		{"sqlite", "data/shelly.db?_auth_pass=MARKER", "data/shelly.db", true},
		// The text of another database, left without its provider, is a file name to SQLite.
		{"sqlite", "postgres://made-up:MARKER@192.0.2.20/shelly", "", false},
		{"sqlite", "postgres://made-up:MARKER?MARKER@192.0.2.20/shelly", "", false},
		{"sqlite", "host=192.0.2.20 password=MARKER", "", false},
		// The same with its "@host" missing: only the colon tells it from a file name.
		{"sqlite", "postgres://made-up:MARKER", "", false},
		{"sqlite", "made-up:MARKER", "", false},
		{"sqlite", "file:/data/shelly.db", "file:/data/shelly.db", true},
		{"sqlite", "data/shelly.db", "data/shelly.db", true},
		{"mysql", "made-up:MARKER@unix(run/MARKER.sock)/shelly", "local socket, database shelly", true},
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
