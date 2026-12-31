// Package rawtext registers the gorm serializer "rawtext", which every json.RawMessage field stored
// in a text column carries. A package with such a field imports it for that registration.
package rawtext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// unreadable is what a stored value that is not valid JSON reads as. It encodes, so one corrupt row
// does not break a whole answer. It parses as no object and no list, so a device filter that is
// parsed strictly still fails. It holds nothing of the stored text, which may hold a secret.
const unreadable = `"unreadable stored value"`

// IsUnreadable reports whether raw stands for a stored value that could not be read, so that a
// copy of it into another record can be left out.
func IsUnreadable(raw []byte) bool { return string(raw) == unreadable }

// rawTextSerializer reads a raw JSON text column from the string or the bytes a driver returns.
// Without it PostgreSQL's string for a text column cannot be scanned into a json.RawMessage.
type rawTextSerializer struct{}

func init() { schema.RegisterSerializer("rawtext", seal.Wrap(rawTextSerializer{})) }

// Scan reads NULL and an empty value as nil.
func (rawTextSerializer) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	var stored []byte
	switch v := dbValue.(type) {
	case nil:
	case []byte:
		stored = v
	case string:
		stored = []byte(v)
	default:
		return fmt.Errorf("scan %T into a raw JSON text column", dbValue)
	}
	var raw json.RawMessage
	switch {
	case len(stored) == 0:
	case !json.Valid(stored):
		raw = json.RawMessage(unreadable)
	default:
		raw = bytes.Clone(stored)
	}
	return field.Set(ctx, dst, raw)
}

type stringKey struct{}

// SendStrings makes the creates and updates of db hand the driver a string. PostgreSQL needs it: in its
// exec and simple_protocol modes pgx takes the type from the Go value, so bytes would be stored as the
// hex of a bytea. It does not reach the values gorm builds before those callbacks run, as
// FirstOrCreate does from Assign.
func SendStrings(db *gorm.DB) error {
	mark := func(tx *gorm.DB) { tx.Statement.Context = context.WithValue(tx.Statement.Context, stringKey{}, true) }
	if err := db.Callback().Create().Before("gorm:create").Register("rawtext:strings", mark); err != nil {
		return err
	}
	return db.Callback().Update().Before("gorm:update").Register("rawtext:strings", mark)
}

// Value stores nil and empty as NULL. It refuses a value that is not valid JSON, and the one an
// unreadable value reads as, so that saving a row again never replaces the stored text unnoticed.
//
// The driver gets bytes unless SendStrings was called for it: SQLite keeps the type it is given, and a
// release without this serializer cannot read a text value from it.
func (rawTextSerializer) Value(ctx context.Context, _ *schema.Field, _ reflect.Value, fieldValue any) (any, error) {
	var raw []byte
	switch v := fieldValue.(type) {
	case json.RawMessage:
		raw = v
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	case nil:
	default:
		return nil, fmt.Errorf("store %T in a raw JSON text column", fieldValue)
	}
	switch {
	case len(raw) == 0:
		return nil, nil
	case !json.Valid(raw):
		return nil, errors.New("the value is not valid JSON")
	case string(raw) == unreadable:
		return nil, errors.New("the stored value could not be read; give the field a new value")
	}
	if asString, _ := ctx.Value(stringKey{}).(bool); asString {
		return string(raw), nil
	}
	return raw, nil
}
