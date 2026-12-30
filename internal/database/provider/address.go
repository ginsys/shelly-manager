package provider

import (
	"fmt"
	"net"
	"regexp"
	"strings"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
)

// plainPath is a file name without any sign a connection text needs for a login, a password or a parameter.
var plainPath = regexp.MustCompile(`^[\p{L}\p{N}/._ -]*$`)

// Address is the host, port and database name the connection text names, or the file of a SQLite database, for
// a page that must show no login and no parameter. The path of a local socket is not given. The driver's own
// parser reads the text. It is false where the text cannot be read or names several hosts; the parser's error
// is dropped, because it quotes the text.
func (c DatabaseConfig) Address() (string, bool) {
	switch strings.ToLower(strings.TrimSpace(c.Provider)) {
	case "sqlite", "sqlite3":
		// The text of another database, left without its provider, opens here as a file name, login and all.
		if c.DSN != ":memory:" && !plainPath.MatchString(c.DSN) {
			return "", false
		}
		return c.DSN, true
	case "postgresql", "postgres":
		parsed, err := pgx.ParseConfig(c.DSN)
		if err != nil {
			return "", false
		}
		// With a list of hosts the text does not say which one answers, and a mistyped password can stand in it.
		for _, other := range parsed.Fallbacks {
			if other.Host != parsed.Host || other.Port != parsed.Port {
				return "", false
			}
		}
		return address(parsed.Host, fmt.Sprint(parsed.Port), parsed.Database), true
	case "mysql":
		parsed, err := mysqldriver.ParseDSN(c.DSN)
		if err != nil {
			return "", false
		}
		if parsed.Net == "unix" {
			parsed.Addr = "/" // whatever the socket's path, address names none
		}
		if host, port, err := net.SplitHostPort(parsed.Addr); err == nil {
			return address(host, port, parsed.DBName), true
		}
		return address(parsed.Addr, "", parsed.DBName), true
	}
	return "", false
}

func address(host, port, database string) string {
	text := "host " + host
	if strings.HasPrefix(host, "/") {
		text = "local socket"
	}
	if port != "" {
		text += ", port " + port
	}
	if database != "" {
		text += ", database " + database
	}
	return text
}
