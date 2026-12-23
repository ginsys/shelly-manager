package sync

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// An import that cannot ask for the configuration table fails: read as "no table", a forced import
// would commit and leave the table's row behind.
func TestImportFailsWhenTheTableListCannotBeRead(t *testing.T) {
	f := newAddressFixture(t)
	require.NoError(t, f.db.GetDB().Callback().Row().Before("gorm:row").Register("test:refuse_table_list", func(d *gorm.DB) {
		if strings.Contains(d.Statement.SQL.String(), "sqlite_master") {
			d.Statement.SQL.Reset()
			d.Statement.SQL.WriteString("SELECT name FROM no_such_table")
			d.Statement.Vars = nil
		}
	}))

	_, err := f.engine.ApplyImport(context.Background(), &ExportData{Devices: []DeviceData{
		archived("aabbccdd0001", "192.0.2.21"),
	}}, ImportOptions{ForceOverwrite: true})

	assert.ErrorContains(t, err, "list the tables") // the provider keeps the database's own text out
	assert.Empty(t, f.addresses(t), "the import wrote")
}
