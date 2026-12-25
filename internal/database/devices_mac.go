package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/configuration"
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

// FirstDeviceByMAC reads into device the row that holds mac. A MAC address is stored in one form
// (configuration.StoredMAC), so that form finds it however mac is written. The text itself is looked
// up first, because a row can still hold a typed form: the upgrade leaves the second of two rows of
// one device as it is, and so does a server of an earlier step that stores one.
func FirstDeviceByMAC(db *gorm.DB, device *Device, mac string) error {
	err := db.Where("mac = ?", mac).First(device).Error
	if stored := configuration.StoredMAC(mac); errors.Is(err, gorm.ErrRecordNotFound) && stored != mac {
		err = db.Where("mac = ?", stored).First(device).Error
	}
	return err
}

// storeMACsInOneForm is step 6: every MAC address takes its stored form, whichever way it was typed
// (ginsys/shelly-manager#1025). Where another row holds that form already, the two rows are one
// device: both stay as they are, and the log names them.
func storeMACsInOneForm(db *gorm.DB, logger *logging.Logger) error {
	var rows []struct {
		ID  uint
		MAC string
	}
	if err := db.Model(&Device{}).Select("id, mac").Order("id").Scan(&rows).Error; err != nil {
		return fmt.Errorf("failed to read the MAC addresses of the devices: %w", err)
	}
	// A rewrite goes only over the text that was read, byte by byte: an older server may have saved
	// another one since, and MySQL's collation takes some other texts for the same. Both sides take one
	// character set there, because the column's need not be the connection's.
	unchanged := "id = ? AND mac = ?"
	if db.Name() == "mysql" {
		unchanged = "id = ? AND CAST(CONVERT(mac USING utf8mb4) AS BINARY) = CAST(CONVERT(? USING utf8mb4) AS BINARY)"
	}
	for _, row := range rows {
		stored := configuration.StoredMAC(row.MAC)
		if stored == row.MAC {
			continue
		}
		// Asked first, so the ordinary case needs no refused write. MySQL compares without regard to
		// case, so the row itself is left out.
		var other struct{ ID uint }
		find := func() error {
			return db.Model(&Device{}).Select("id").Where("mac = ? AND id <> ?", stored, row.ID).Take(&other).Error
		}
		err := find()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			written, refused := keepingTransaction(db, func() *gorm.DB {
				return db.Model(&Device{}).Where(unchanged, row.ID, row.MAC).UpdateColumn("mac", stored)
			})
			if refused == nil {
				if written == 0 {
					logger.WithFields(map[string]any{"device_id": row.ID, "component": "database"}).
						Warn("The MAC address of a device was not rewritten")
				}
				continue
			}
			// An older server may have added the device since the question (ginsys/shelly-manager#1027).
			// A refusal without such a row stays an error.
			if errors.Is(refused, gorm.ErrDuplicatedKey) {
				err = find()
			}
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("failed to rewrite the MAC address of device %d: %w", row.ID, refused)
			}
		}
		if err != nil {
			return fmt.Errorf("failed to look for another device with the MAC address of device %d: %w", row.ID, err)
		}
		logger.WithFields(map[string]any{
			"device_id": row.ID,
			"other_id":  other.ID,
			"component": "database",
		}).Warn("Two devices have one MAC address. Both are kept; delete one of them")
	}
	return nil
}

// keepingTransaction runs one write of step 6 and returns how many rows it wrote. PostgreSQL ends a
// transaction on a refused write, so inside one the write gets a savepoint there. The savepoint is
// released either way: a kept one holds a lock until the transaction ends.
func keepingTransaction(db *gorm.DB, write func() *gorm.DB) (int64, error) {
	_, inTransaction := db.Statement.ConnPool.(gorm.TxCommitter)
	if !inTransaction || db.Name() != "postgres" {
		result := write()
		return result.RowsAffected, result.Error
	}
	if err := db.Exec("SAVEPOINT stored_mac").Error; err != nil {
		return 0, err
	}
	result := write()
	if result.Error != nil {
		if err := db.Exec("ROLLBACK TO SAVEPOINT stored_mac").Error; err != nil {
			return 0, err
		}
	}
	if err := db.Exec("RELEASE SAVEPOINT stored_mac").Error; err != nil {
		return 0, err
	}
	return result.RowsAffected, result.Error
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
