package provider

// BuildDSN is buildDSN for the tests that load a configuration file: package config imports this one, so
// those tests are outside of it.
func (m *MySQLProvider) BuildDSN(dsn string, options map[string]string) (string, error) {
	return m.buildDSN(dsn, options)
}
