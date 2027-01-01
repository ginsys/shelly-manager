package seal

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// A column is sealed by its serializer: "json" and "text" are registered here, and "rawtext" by
// package rawtext, each through Wrap. A package with such a tag imports the one that registers it.
func init() {
	schema.RegisterSerializer("json", Wrap(schema.JSONSerializer{}))
	schema.RegisterSerializer("text", Wrap(textSerializer{}))
}

type contextKey struct{}

// carried is what a statement of a database with a key gives the serializers and the clause builders.
type carried struct {
	key     *Key
	table   string          // the table the statement writes, which the rules go by
	reads   bool            // opens and encrypts nothing
	columns map[string]bool // the sealed columns, as "table.column"
}

// ValueError fails a write of a value that cannot be encrypted. It names the column and never the value.
type ValueError struct{ Column string }

func (e *ValueError) Error() string { return e.Column + ": a value of this kind cannot be encrypted" }

// wrapped is what Use leaves in a database: its key, and clause builders that are wrapped once.
type wrapped struct{ key *Key }

const pluginName = "shelly:seal"

func (*wrapped) Name() string { return pluginName }

// Initialize wraps the builders of the two clauses that hold the values of a map.
func (*wrapped) Initialize(db *gorm.DB) error {
	for _, name := range []string{"SET", "VALUES"} {
		db.ClauseBuilders[name] = sealRest(db.ClauseBuilders[name])
	}
	return nil
}

// KeyOf is the key Use gave db, nil for a database without one.
func KeyOf(db *gorm.DB) *Key {
	if db == nil {
		return nil
	}
	if w, ok := db.Plugins[pluginName].(*wrapped); ok {
		return w.key
	}
	return nil
}

// sealRest encrypts what is written to a sealed column and will not pass the sealing serializer: gorm
// builds the values of a map, and of a struct whose field has no serializer, without it.
func sealRest(next clause.ClauseBuilder) clause.ClauseBuilder {
	return func(c clause.Clause, builder clause.Builder) {
		if stmt, ok := builder.(*gorm.Statement); ok {
			if now, keyed := carriedBy(stmt.Context); keyed {
				switch e := c.Expression.(type) {
				case clause.Set:
					// A copy: a caller can give a SET of its own, and use that chain again.
					e = slices.Clone(e)
					for i := range e {
						e[i].Value = now.seal(stmt, e[i].Column.Name, e[i].Value)
					}
					c.Expression = e
				case clause.Values:
					// gorm builds these rows itself, anew for each create.
					for _, row := range e.Values {
						for i, column := range e.Columns {
							row[i] = now.seal(stmt, column.Name, row[i])
						}
					}
				}
			}
		}
		if next != nil {
			next(c, builder)
		} else {
			c.Build(builder)
		}
	}
}

// seal is the value to write to a column. A value for a sealed column that is no text and does not seal
// itself fails the statement, and is taken out of it: the error and the log must not show it.
func (now carried) seal(stmt *gorm.Statement, column string, value any) any {
	// MySQL also takes a column named with its table.
	column = strings.ToLower(bareName(column))
	if !now.columns[strings.ToLower(now.table)+"."+column] {
		return value
	}
	var text []byte
	asBytes := false // stays bytes: SQLite keeps a text and bytes apart
	switch v := value.(type) {
	case nil:
		return nil
	case *string:
		if v == nil {
			return nil
		}
		text = []byte(*v)
	case string:
		text = []byte(v)
	case []byte:
		text, asBytes = v, true
	case json.RawMessage:
		text, asBytes = v, true
	default:
		if sealsItself(value) {
			return value
		}
		_ = stmt.AddError(&ValueError{Column: now.table + "." + column})
		return nil
	}
	if len(text) == 0 {
		return value
	}
	sealed := now.key.SealText(text, RulesFor(now.table, column))
	// Only SQLite: in two of its modes pgx stores bytes in a text column as the hex of a bytea.
	if asBytes && stmt.Name() == "sqlite" {
		return sealed
	}
	return string(sealed)
}

// sealsItself reports whether value is gorm's wrapper of a value that the sealing serializer encrypts
// when the driver asks for it: one that was built with the key in its context. One built before the
// callbacks has none. gorm does not export the type: where a field of it is gone, the write fails.
func sealsItself(value any) bool {
	v := reflect.ValueOf(value)
	if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
		return false
	}
	valuer, builtWith := v.Elem().FieldByName("SerializeValuer"), v.Elem().FieldByName("Context")
	if !valuer.IsValid() || !builtWith.IsValid() {
		return false
	}
	if _, ok := valuer.Interface().(sealing); !ok {
		return false
	}
	ctx, ok := builtWith.Interface().(context.Context)
	if !ok {
		return false
	}
	now, keyed := carriedBy(ctx)
	return keyed && !now.reads
}

// writtenTable is the table a statement writes. gorm puts an alias in Statement.Table, and not the
// table of a quoted name: the expression it writes into the statement starts with the table.
func writtenTable(stmt *gorm.Statement) string {
	if stmt.TableExpr != nil {
		if words := strings.Fields(stmt.TableExpr.SQL); len(words) > 0 {
			return bareName(words[0])
		}
	}
	return stmt.Table
}

// bareName is a name without its quotes and without what stands before its last dot.
func bareName(name string) string {
	return strings.Trim(name[strings.LastIndex(name, ".")+1:], "`\"")
}

func carriedBy(ctx context.Context) (carried, bool) {
	c, _ := ctx.Value(contextKey{}).(carried)
	return c, c.key != nil
}

// Use gives db its key: from now on the models written through db are sealed and those read through it
// are opened. A database that Use was not called for stores and reads as it did without this package.
//
// A write of a single column, of a map or of another struct than the model is sealed too, into a sealed
// column of one of models, where the value is a text or bytes. Another value fails the write, also one
// that gorm built before the callbacks ran (as FirstOrCreate does from a struct given to Assign, on a
// row that is there).
//
// It does not reach raw SQL, the values an upsert names itself, a column read into a map or a single
// value, or the row a Delete returns (clause.Returning), which comes back as stored. A context taken
// from a row read of db (Scan, Rows) still opens, in whatever database it is given to, and one taken in
// a model's After hook still seals there too.
func Use(db *gorm.DB, key *Key, models ...any) error {
	if key == nil || key.aead == nil {
		return errors.New("no encryption key")
	}
	columns := map[string]bool{}
	for _, model := range models {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(model); err != nil {
			return err
		}
		for _, field := range stmt.Schema.Fields {
			if Sealed(field) {
				columns[strings.ToLower(stmt.Schema.Table+"."+field.DBName)] = true
			}
		}
	}
	if KeyOf(db) == nil {
		if err := db.Use(&wrapped{key: key}); err != nil {
			return err
		}
	} else {
		db.Plugins[pluginName].(*wrapped).key = key
	}
	carry := func(tx *gorm.DB, c carried) {
		tx.Statement.Context = context.WithValue(tx.Statement.Context, contextKey{}, c)
	}
	give := func(tx *gorm.DB) {
		carry(tx, carried{key: key, table: writtenTable(tx.Statement), columns: columns})
	}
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
