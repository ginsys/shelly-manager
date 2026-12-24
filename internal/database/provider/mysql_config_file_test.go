package provider_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/config"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// The configuration loader lowercases the keys of database.options, so these tests load a file: a map that
// a test writes by hand keeps the capitals and hides what the server gets.
func mysqlFromFile(t *testing.T, options string) provider.DatabaseConfig {
	t.Helper()
	file := filepath.Join(t.TempDir(), "shelly-manager.yaml")
	content := "database:\n  provider: mysql\n  dsn: \"user:pw@tcp(127.0.0.1:1)/db\"\n  options:\n" + options
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
	loaded, err := config.Load(file)
	require.NoError(t, err)
	return loaded.GetDatabaseConfig()
}

func TestMySQLOptionsFromConfigurationFile(t *testing.T) {
	loaded := mysqlFromFile(t, `    readTimeout: "7s"
    writeTimeout: "8s"
    maxAllowedPacket: "1048576"
    parseTime: "false"
`)
	built, err := provider.NewMySQLProvider(logging.GetDefault()).BuildDSN(loaded.DSN, loaded.Options)
	require.NoError(t, err)
	got, err := mysqldriver.ParseDSN(built)
	require.NoError(t, err)

	assert.Equal(t, 7*time.Second, got.ReadTimeout)
	assert.Equal(t, 8*time.Second, got.WriteTimeout)
	assert.Equal(t, 1048576, got.MaxAllowedPacket)
	assert.False(t, got.ParseTime)
}

func TestMySQLOptionsFromConfigurationFileRefused(t *testing.T) {
	for name, tc := range map[string]struct{ options, refusal string }{
		"a read timeout that is no duration":  {"    readTimeout: \"soon\"\n", "invalid readTimeout option"},
		"a write timeout that is no duration": {"    writeTimeout: \"soon\"\n", "invalid writeTimeout option"},
		"a TLS server name":                   {"    serverName: \"db\"\n", "custom TLS files are not supported"},
	} {
		t.Run(name, func(t *testing.T) {
			err := provider.NewMySQLProvider(logging.GetDefault()).Connect(mysqlFromFile(t, tc.options))
			assert.ErrorContains(t, err, tc.refusal)
		})
	}
}
