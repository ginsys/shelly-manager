package database

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

// A sealed column is opened by the serializer of the struct field that reads it. This test reads the
// source for what goes around that. It reads syntax only, so it sees:
//
//   - a struct field of a text type, named as a sealed column, without a sealing serializer tag;
//   - a Pluck of a sealed column, by any spelling written out, which scans with no serializer;
//   - a FirstOrCreate or FirstOrInit, which builds what Assign gives before the key is there: a write of
//     it from a struct, on a row that is there, fails;
//   - a clause.Insert or clause.Update that names a table, which can write a sealed column unsealed.
//
// It does not see raw SQL, a Scan into a map or a single value, Rows, a write of a single column or of a
// map, or a column name that is not written out in the call.

// readingAround are the places the test finds that are right as they are, each with why. One entry
// covers one place: a second such call in the same function is found again.
var readingAround = map[string]string{
	"internal/api/bulk_apply.go: bulkApplyRequestBody.Config":                  requestBody,
	"internal/api/handlers_config_templates.go: readTemplateBody.Config":       requestBody,
	"internal/api/bulk_download.go: bulkDownloadEntry.Config":                  answerBody,
	"internal/api/handlers_config_rollback.go: DesiredHistoryEntry.NewDesired": answerBody,
	"internal/api/reading_changes.go: readFound.Settings":                      answerBody,
	"internal/api/reading_changes.go: readingChanges.Settings":                 answerBody,
	"internal/configuration/config_service.go: DesiredRead.Overrides":          fromView,
	"internal/configuration/config_service.go: ServiceConfigTemplate.Config":   fromView,
	"internal/configuration/config_service.go: ServiceDevice.DesiredConfig":    fromView,
	"internal/configuration/config_service.go: ServiceDevice.Overrides":        fromView,
	"internal/configuration/rollback.go: DesiredWrite.Overrides":               fromView,
	"internal/configuration/models.go: BulkConfigOperation.Config":             "no table holds it",
	"internal/configuration/models.go: BulkConfigOperation.Results":            "no table holds it",
	"internal/configuration/repository.go: AddDeviceTag calls FirstOrCreate":   "device_tags has no sealed column",
	"internal/sync/lost_places.go: lostRow.Config":                             marksOnly,
	"internal/sync/lost_places.go: lostRow.Overrides":                          marksOnly,
	"internal/sync/lost_places.go: lostRow.Settings":                           marksOnly,
}

const (
	marksOnly   = "only the marks of lost values are read, and those are stored readable"
	requestBody = "the body of a request"
	answerBody  = "the body of an answer, filled from a model"
	fromView    = "filled from a struct that has the serializer, not by gorm"
)

// readsAround names the places in file, whose path is name, that go around the serializer of a column.
func readsAround(name string, file *ast.File, columns map[string]string) []string {
	var found []string
	naming := schema.NamingStrategy{}
	add := func(owner, what string) { found = append(found, name+": "+owner+what) }
	for _, decl := range file.Decls {
		owner := ""
		switch d := decl.(type) {
		case *ast.FuncDecl:
			owner = d.Name.Name
		case *ast.GenDecl:
			if spec, ok := d.Specs[0].(*ast.TypeSpec); ok {
				owner = spec.Name.Name
			}
		}
		ast.Inspect(decl, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.TypeSpec:
				owner = n.Name.Name
			case *ast.StructType:
				for _, field := range n.Fields.List {
					switch types.ExprString(field.Type) {
					case "string", "*string", "[]byte", "[]uint8", "json.RawMessage", "sql.RawBytes", "sql.NullString", "*sql.NullString":
					default:
						continue
					}
					tag := ""
					if field.Tag != nil {
						unquoted, _ := strconv.Unquote(field.Tag.Value)
						tag = reflect.StructTag(unquoted).Get("gorm")
					}
					settings := schema.ParseTagSetting(tag, ";")
					if tag == "-" || slices.Contains([]string{"text", "json", "rawtext"}, settings["SERIALIZER"]) {
						continue
					}
					for _, ident := range field.Names {
						column := settings["COLUMN"]
						if column == "" {
							column = naming.ColumnName("", ident.Name)
						}
						if ident.IsExported() && columns[column] != "" {
							add(owner, "."+ident.Name)
						}
					}
				}
			case *ast.CompositeLit:
				if n.Type == nil {
					break
				}
				// The sealing wrapper looks at the table of the statement, not at one a clause names.
				if clause := types.ExprString(n.Type); (clause == "clause.Insert" || clause == "clause.Update") &&
					slices.ContainsFunc(n.Elts, namesTable) {
					add(owner, " names a table in "+clause)
				}
			case *ast.CallExpr:
				called, ok := n.Fun.(*ast.SelectorExpr)
				if !ok {
					break
				}
				switch called.Sel.Name {
				case "FirstOrCreate", "FirstOrInit":
					add(owner, " calls "+called.Sel.Name)
				case "Pluck":
					if literal, ok := n.Args[0].(*ast.BasicLit); ok {
						// gorm takes the name of the field and "devices.desired_config" too.
						written, _ := strconv.Unquote(literal.Value)
						if column := columns[strings.Trim(written[strings.LastIndex(written, ".")+1:], "`\"")]; column != "" {
							add(owner, " plucks "+column)
						}
					}
				}
			}
			return true
		})
	}
	return found
}

// namesTable says whether an element of a clause.Insert or clause.Update is, or can be, its table.
func namesTable(element ast.Expr) bool {
	keyed, ok := element.(*ast.KeyValueExpr)
	return !ok || types.ExprString(keyed.Key) == "Table"
}

// sealedColumnNames are the names gorm takes for a sealed column, the column's and its field's, each
// with the column.
func sealedColumnNames(t *testing.T) map[string]string {
	t.Helper()
	names := map[string]string{}
	for _, model := range baseModels() {
		parsed, err := schema.Parse(model, &sync.Map{}, schema.NamingStrategy{})
		require.NoError(t, err)
		for _, field := range parsed.Fields {
			if field.DBName != "" && seal.Sealed(field) {
				names[field.DBName], names[field.Name] = field.DBName, field.DBName
			}
		}
	}
	return names
}

func TestSeal_NothingReadsAroundTheFields(t *testing.T) {
	columns := sealedColumnNames(t)
	var found []string
	files := 0
	for _, root := range []string{"../../internal", "../../cmd"} {
		require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			files++
			found = append(found, readsAround(strings.TrimPrefix(filepath.ToSlash(path), "../../"), file, columns)...)
			return nil
		}))
	}
	require.Greater(t, files, 200, "the walk found too few files to mean anything")
	assert.Empty(t, wrongReads(found, readingAround))
}

// wrongReads says what is wrong with the places found and the list of those that are right.
func wrongReads(found []string, listed map[string]string) []string {
	times := map[string]int{}
	for _, place := range found {
		times[place]++
	}
	var wrong []string
	for place, count := range times {
		switch {
		case listed[place] == "":
			wrong = append(wrong, place+": give the field a serializer, or list it in readingAround with why")
		case count > 1:
			wrong = append(wrong, fmt.Sprintf("%s: %d times, and readingAround covers one", place, count))
		}
	}
	for place := range listed {
		if times[place] == 0 {
			wrong = append(wrong, place+": is in readingAround and is not found")
		}
	}
	sort.Strings(wrong)
	return wrong
}

func TestSeal_AReadAroundAFieldFails(t *testing.T) {
	const source = `package made
type view struct {
	ID            uint
	DesiredConfig string
	Held          []byte ` + "`gorm:\"column:settings\"`" + `
	Settings      string ` + "`gorm:\"serializer:text\"`" + `
	Overrides     string ` + "`gorm:\"-\"`" + `
	Name          string
	Config        string ` + "`gorm:\"serializer:emptyasnull\"`" + `
	Choice        sql.NullString
	Changes       []uint8
}
func read(db DB) {
	var stored []string
	db.Model(&view{}).Pluck("overrides", &stored)
	db.Model(&view{}).Pluck("DesiredConfig", &stored)
	db.Model(&view{}).Pluck("devices.settings", &stored)
	db.Model(&view{}).Pluck("devices.\"new_desired\"", &stored)
	db.Model(&view{}).Pluck("name", &stored)
	db.Model(&view{}).Pluck("Chosen", &stored)
	db.Assign(view{}).FirstOrCreate(&view{})
	var row struct{ NewDesired *string }
	db.Scan(&row)
	db.Clauses(clause.Insert{Table: clause.Table{Name: "devices"}}, clause.Insert{Modifier: "IGNORE"})
	db.Clauses(clause.Update{Table: clause.Table{Name: "devices"}}, clause.Update{})
}`
	file, err := parser.ParseFile(token.NewFileSet(), "made.go", source, parser.SkipObjectResolution)
	require.NoError(t, err)
	found := readsAround("made.go", file, sealedColumnNames(t))
	assert.ElementsMatch(t, []string{
		"made.go: view.DesiredConfig", "made.go: view.Held", "made.go: view.Config", "made.go: read plucks overrides",
		"made.go: read plucks desired_config", "made.go: read plucks settings", "made.go: read plucks choice",
		"made.go: read plucks new_desired",
		"made.go: view.Choice", "made.go: view.Changes",
		"made.go: read calls FirstOrCreate", "made.go: read.NewDesired",
		"made.go: read names a table in clause.Insert", "made.go: read names a table in clause.Update",
	}, found)

	// One entry of the list covers one call.
	const call = "made.go: read calls FirstOrCreate"
	listed := map[string]string{call: "made up", "made.go: gone": "made up"}
	assert.Equal(t, []string{
		"made.go: gone: is in readingAround and is not found", call + ": 2 times, and readingAround covers one",
	}, wrongReads([]string{call, call}, listed))
}
