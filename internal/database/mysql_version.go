package database

import (
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"
)

// mysqlServerVersion is a variable so that a test can answer with the text of another server.
var mysqlServerVersion = func(db *gorm.DB) (version string, err error) {
	err = db.Raw("SELECT VERSION()").Scan(&version).Error
	return version, err
}

// requireSupportedMySQL refuses, in a managed deployment, a MySQL provider on a server that is not
// MySQL 8.0.17 or later. It only reads.
func requireSupportedMySQL(require bool, db *gorm.DB) error {
	if !require || db.Name() != "mysql" {
		return nil
	}
	version, err := mysqlServerVersion(db)
	if err != nil {
		return fmt.Errorf("security.managed_deployment: failed to read the MySQL server version: %w", err)
	}
	return checkMySQLVersion(require, version)
}

// checkMySQLVersion reads the text SELECT VERSION() answers. MariaDB names itself in it. A text that
// gives no version is refused too: the server's support cannot be told.
func checkMySQLVersion(require bool, version string) error {
	if !require || (!strings.Contains(strings.ToLower(version), "mariadb") && atLeast8017(version)) {
		return nil
	}
	return fmt.Errorf("security.managed_deployment needs MySQL 8.0.17 or later, and the server answers %q (MariaDB is not supported)", version)
}

func atLeast8017(version string) bool {
	number, _, _ := strings.Cut(version, "-")
	parts := strings.Split(number, ".")
	if len(parts) != 3 {
		return false
	}
	n := 0
	for _, part := range parts {
		v, err := strconv.Atoi(part)
		if err != nil || v < 0 || v > 999 {
			return false
		}
		n = n*1000 + v
	}
	return n >= 8_000_017
}
