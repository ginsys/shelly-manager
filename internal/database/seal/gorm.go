package seal

import (
	"context"
	"fmt"
	"reflect"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// A column is sealed by its serializer: "json" and "text" are registered here, and "rawtext" by
// package rawtext, each through Wrap. A package with such a tag imports the one that registers it.
func init() {
	schema.RegisterSerializer("json", Wrap(schema.JSONSerializer{}))
	schema.RegisterSerializer("text", Wrap(textSerializer{}))
}

type contextKey struct{}

// Use gives db its key: from now on the models written through db are sealed and those read through it
// are opened. A database that Use was not called for stores and reads as it did without this package.
//
// It does not reach a write of a single column or of a map, a value gorm builds before the create
// callbacks run (as FirstOrCreate does from Assign), or a column read into a map or a single value.
func Use(db *gorm.DB, key *Key) error {
	give := func(tx *gorm.DB) { tx.Statement.Context = context.WithValue(tx.Statement.Context, contextKey{}, key) }
	const name = "seal:key"
	calls := db.Callback()
	if err := calls.Create().Before("gorm:create").Replace(name, give); err != nil {
		return err
	}
	if err := calls.Update().Before("gorm:update").Replace(name, give); err != nil {
		return err
	}
	if err := calls.Query().Before("gorm:query").Replace(name, give); err != nil {
		return err
	}
	return calls.Row().Before("gorm:row").Replace(name, give)
}

// Wrap makes a serializer whose column is sealed. Without a key it is inner alone.
func Wrap(inner schema.SerializerInterface) schema.SerializerInterface { return sealing{inner} }

type sealing struct{ inner schema.SerializerInterface }

// Sealed reports whether the column of a parsed field is sealed.
func Sealed(field *schema.Field) bool {
	_, ok := field.Serializer.(sealing)
	return ok
}

// Value seals what inner would store, and keeps its Go type: a driver stores a string and bytes apart.
func (s sealing) Value(ctx context.Context, field *schema.Field, dst reflect.Value, fieldValue any) (any, error) {
	value, err := s.inner.Value(ctx, field, dst, fieldValue)
	key, ok := ctx.Value(contextKey{}).(*Key)
	if err != nil || !ok {
		return value, err
	}
	rules := RulesFor(field.Schema.Table, field.DBName)
	switch v := value.(type) {
	case string:
		return string(key.SealText([]byte(v), rules)), nil
	case []byte:
		return key.SealText(v, rules), nil
	}
	return value, nil
}

func (s sealing) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	if key, ok := ctx.Value(contextKey{}).(*Key); ok {
		switch v := dbValue.(type) {
		case string:
			dbValue = string(key.OpenText([]byte(v)))
		case []byte:
			dbValue = key.OpenText(v)
		}
	}
	return s.inner.Scan(ctx, field, dst, dbValue)
}

// textSerializer stores a string or *string field as it is. A nil pointer is NULL, and NULL reads as
// the zero value.
type textSerializer struct{}

func (textSerializer) Value(_ context.Context, field *schema.Field, _ reflect.Value, fieldValue any) (any, error) {
	v := reflect.Indirect(reflect.ValueOf(fieldValue))
	switch {
	case !v.IsValid():
		return nil, nil
	case v.Kind() != reflect.String:
		return nil, fmt.Errorf("store %T in the text column %s", fieldValue, field.DBName)
	}
	return v.String(), nil
}

func (textSerializer) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	value := reflect.New(field.FieldType).Elem()
	if dbValue != nil {
		var s string
		switch v := dbValue.(type) {
		case string:
			s = v
		case []byte:
			s = string(v)
		default:
			return fmt.Errorf("scan %T into the text column %s", dbValue, field.DBName)
		}
		target := value
		if value.Kind() == reflect.Pointer {
			value.Set(reflect.New(field.FieldType.Elem()))
			target = value.Elem()
		}
		target.SetString(s)
	}
	field.ReflectValueOf(ctx, dst).Set(value)
	return nil
}
