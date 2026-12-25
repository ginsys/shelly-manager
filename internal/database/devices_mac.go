package database

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/logging"
)

// A device added by hand may have no MAC address (ginsys/shelly-manager#1023). The column holds NULL
// then, so that the unique index lets several such devices be stored, and Device.MAC reads it as "".
// An older server stores "" for a device that it adds without a MAC, or saves with an empty one, so a
// lookup takes NULL and "" as the same.
const deviceWithoutMAC = "(mac IS NULL OR mac = '')"

func init() { schema.RegisterSerializer("emptyasnull", emptyAsNull{}) }

// emptyAsNull stores an empty text as NULL and reads NULL as an empty text.
type emptyAsNull struct{}

// Scan implements schema.SerializerInterface.
func (emptyAsNull) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	var text sql.NullString
	if err := text.Scan(dbValue); err != nil {
		return err
	}
	field.ReflectValueOf(ctx, dst).SetString(text.String)
	return nil
}

// Value implements schema.SerializerInterface.
func (emptyAsNull) Value(_ context.Context, _ *schema.Field, _ reflect.Value, fieldValue any) (any, error) {
	if fieldValue == "" {
		return nil, nil
	}
	return fieldValue, nil
}

// allowDevicesWithoutMAC lets devices.mac be NULL and turns an empty MAC into NULL. It is step 5.
// Step 1 runs it first on a database that has the table already: AutoMigrate would otherwise change
// the column in its own way, which on SQLite replaces the table.
func allowDevicesWithoutMAC(db *gorm.DB, _ *logging.Logger) error {
	types, err := db.Migrator().ColumnTypes(&Device{})
	if err != nil {
		return fmt.Errorf("failed to inspect the devices columns: %w", provider.SealOperationError(err))
	}
	for _, columnType := range types {
		if !strings.EqualFold(columnType.Name(), "mac") {
			continue
		}
		nullable, ok := columnType.Nullable()
		if !ok {
			return fmt.Errorf("cannot determine whether devices.mac is nullable; refusing to upgrade")
		}
		if !nullable {
			if err := dropDeviceMACNotNull(db); err != nil {
				return fmt.Errorf("failed to let devices.mac be NULL: %w", err)
			}
		}
		return db.Exec("UPDATE devices SET mac = NULL WHERE mac = ''").Error
	}
	return nil // a table without the column gets it from AutoMigrate, nullable
}

// dropDeviceMACNotNull changes nothing but the nullability of devices.mac.
func dropDeviceMACNotNull(db *gorm.DB) error {
	var statements []string
	switch db.Name() {
	case "sqlite":
		// SQLite cannot alter a column, so a new one takes its place. The table stays, with its
		// rows and its other indexes. The new column has the type a new database gives it.
		parsed := &gorm.Statement{DB: db}
		if err := parsed.Parse(&Device{}); err != nil {
			return err
		}
		statements = []string{
			"DROP INDEX IF EXISTS idx_devices_mac",
			"ALTER TABLE devices ADD COLUMN mac_new " + db.DataTypeOf(parsed.Schema.LookUpField("MAC")),
			"UPDATE devices SET mac_new = NULLIF(mac, '')",
			"ALTER TABLE devices DROP COLUMN mac",
			"ALTER TABLE devices RENAME COLUMN mac_new TO mac",
			"CREATE UNIQUE INDEX idx_devices_mac ON devices(mac)",
		}
	case "mysql":
		// MODIFY without a collation takes the table's default, so the column's own is named.
		var column struct{ ColumnType, CharacterSetName, CollationName string }
		if err := db.Raw("SELECT column_type AS column_type, character_set_name AS character_set_name, " +
			"collation_name AS collation_name FROM information_schema.columns " +
			"WHERE table_schema = DATABASE() AND table_name = 'devices' AND column_name = 'mac'").Scan(&column).Error; err != nil {
			return err
		}
		statements = []string{fmt.Sprintf("ALTER TABLE devices MODIFY mac %s CHARACTER SET %s COLLATE %s NULL",
			column.ColumnType, column.CharacterSetName, column.CollationName)}
	default:
		statements = []string{"ALTER TABLE devices ALTER COLUMN mac DROP NOT NULL"}
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}
