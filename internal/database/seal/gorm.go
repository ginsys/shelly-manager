package seal

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"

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

// carried is what a statement of a database with a key gives the serializers.
type carried struct {
	key   *Key
	table string // the table the statement writes, which the rules go by
	reads bool   // opens and encrypts nothing
}

// writtenTable is the table a statement writes. gorm puts an alias in Statement.Table, and not the
// table of a quoted name: the expression it writes into the statement starts with the table.
func writtenTable(stmt *gorm.Statement) string {
	if stmt.TableExpr != nil {
		if words := strings.Fields(stmt.TableExpr.SQL); len(words) > 0 {
			return strings.Trim(words[0][strings.LastIndex(words[0], ".")+1:], "`\"")
		}
	}
	return stmt.Table
}

func carriedBy(ctx context.Context) (carried, bool) {
	c, _ := ctx.Value(contextKey{}).(carried)
	return c, c.key != nil
}

// Use gives db its key: from now on the models written through db are sealed and those read through it
// are opened. A database that Use was not called for stores and reads as it did without this package.
//
// It does not reach a write of a single column or of a map, a value gorm builds before the create
// callbacks run (as FirstOrCreate does from Assign), a column read into a map or a single value, or the
// row a Delete returns (clause.Returning), which comes back as stored. A context taken from a row read
// of db (Scan, Rows) still opens, in whatever database it is given to, and one taken in a model's After
// hook still seals there too.
func Use(db *gorm.DB, key *Key) error {
	if key == nil || key.aead == nil {
		return errors.New("no encryption key")
	}
	carry := func(tx *gorm.DB, c carried) {
		tx.Statement.Context = context.WithValue(tx.Statement.Context, contextKey{}, c)
	}
	give := func(tx *gorm.DB) { carry(tx, carried{key: key, table: writtenTable(tx.Statement)}) }
	// Taken back, so that a context taken from the statement later gives no other database the key.
	take := func(tx *gorm.DB) { carry(tx, carried{}) }
	// The caller of a row read scans after the callbacks, so its statement keeps the key, to open only.
	read := func(tx *gorm.DB) { carry(tx, carried{key: key, reads: true}) }
	const giving, taking = "seal:key", "seal:done"
	calls := db.Callback()
	return errors.Join(
		calls.Create().Before("gorm:create").Replace(giving, give),
		calls.Create().After("gorm:create").Replace(taking, take),
		calls.Update().Before("gorm:update").Replace(giving, give),
		calls.Update().After("gorm:update").Replace(taking, take),
		calls.Query().Before("gorm:query").Replace(giving, give),
		calls.Query().After("gorm:query").Replace(taking, take),
		calls.Row().Before("gorm:row").Replace(giving, read),
	)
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
	now, keyed := carriedBy(ctx)
	if !keyed || now.reads {
		return value, err
	}
	if err != nil {
		return nil, failed(field, "written")
	}
	rules := RulesFor(cmp.Or(now.table, field.Schema.Table), field.DBName)
	switch v := value.(type) {
	case string:
		return string(now.key.SealText([]byte(v), rules)), nil
	case []byte:
		return now.key.SealText(v, rules), nil
	}
	return value, nil
}

func (s sealing) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	now, keyed := carriedBy(ctx)
	if !keyed {
		return s.inner.Scan(ctx, field, dst, dbValue)
	}
	switch v := dbValue.(type) {
	case string:
		dbValue = string(now.key.OpenText([]byte(v)))
	case []byte:
		dbValue = now.key.OpenText(v)
	}
	if s.inner.Scan(ctx, field, dst, dbValue) != nil {
		return failed(field, "read")
	}
	return nil
}

// failed stands for the error of the inner serializer, which can quote the value it was given.
func failed(field *schema.Field, what string) error {
	return fmt.Errorf("the sealed column %s.%s cannot be %s", field.Schema.Table, field.DBName, what)
}

// textSerializer stores and reads a string or *string field as gorm does with no serializer. A nil
// pointer is NULL.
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
	var s sql.NullString // the conversion of database/sql
	if err := s.Scan(dbValue); err != nil {
		return err
	}
	value := field.ReflectValueOf(ctx, dst)
	if value.Kind() == reflect.Pointer {
		if !s.Valid {
			value.SetZero()
			return nil
		}
		value.Set(reflect.New(field.FieldType.Elem()))
		value = value.Elem()
	}
	// A NULL leaves a string field as it is.
	if s.Valid {
		value.SetString(s.String)
	}
	return nil
}
