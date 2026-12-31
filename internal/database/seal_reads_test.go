package database

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"
)

// A sealed column is opened by the serializer of the struct field that reads it. This test reads the
// source for what goes around that. It reads syntax only, so it sees:
//
//   - a struct field of a text type, named as a sealed column, without a serializer tag;
//   - a Pluck of a sealed column, which scans with no serializer;
//   - a FirstOrCreate or FirstOrInit, which builds what Assign gives before the key is there.
//
// It does not see raw SQL, a Scan into a map or a single value, Rows, a write of a single column or of a
// map, or a column name that is not written out in the call.

// readingAround are the places the test finds that are right as they are, each with why.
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
}

const (
	requestBody = "the body of a request"
	answerBody  = "the body of an answer, filled from a model"
	fromView    = "filled from a struct that has the serializer, not by gorm"
)

// readsAround names the places in file, whose path is name, that go around the serializer of a column.
func readsAround(name string, file *ast.File, columns map[string]bool) []string {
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
					case "string", "*string", "[]byte", "json.RawMessage":
					default:
						continue
					}
					tag := ""
					if field.Tag != nil {
						unquoted, _ := strconv.Unquote(field.Tag.Value)
						tag = reflect.StructTag(unquoted).Get("gorm")
					}
					settings := schema.ParseTagSetting(tag, ";")
					if tag == "-" || settings["SERIALIZER"] != "" {
						continue
					}
					for _, ident := range field.Names {
						column := settings["COLUMN"]
						if column == "" {
							column = naming.ColumnName("", ident.Name)
						}
						if ident.IsExported() && columns[column] {
							add(owner, "."+ident.Name)
						}
					}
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
						if column, _ := strconv.Unquote(literal.Value); columns[column] {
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

func sealedColumnNames(t *testing.T) map[string]bool {
	t.Helper()
	sealed, _ := columnsOf(t, baseModels())
	names := map[string]bool{}
	for name := range sealed {
		_, column, _ := strings.Cut(name, ".")
		names[column] = true
	}
	return names
}

func TestSeal_NothingReadsAroundTheFields(t *testing.T) {
	columns := sealedColumnNames(t)
	found := map[string]bool{}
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
			for _, place := range readsAround(strings.TrimPrefix(filepath.ToSlash(path), "../../"), file, columns) {
				found[place] = true
			}
			return nil
		}))
	}
	require.Greater(t, files, 200, "the walk found too few files to mean anything")

	var wrong []string
	for place := range found {
		if readingAround[place] == "" {
			wrong = append(wrong, place+": give the field a serializer, or list it in readingAround with why")
		}
	}
	for place := range readingAround {
		if !found[place] {
			wrong = append(wrong, place+": is in readingAround and is not found")
		}
	}
	sort.Strings(wrong)
	assert.Empty(t, wrong)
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
}
func read(db DB) {
	var stored []string
	db.Model(&view{}).Pluck("overrides", &stored)
	db.Model(&view{}).Pluck("name", &stored)
	db.Assign(view{}).FirstOrCreate(&view{})
	var row struct{ NewDesired *string }
	db.Scan(&row)
}`
	file, err := parser.ParseFile(token.NewFileSet(), "made.go", source, parser.SkipObjectResolution)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{
		"made.go: view.DesiredConfig", "made.go: view.Held", "made.go: read plucks overrides",
		"made.go: read calls FirstOrCreate", "made.go: read.NewDesired",
	}, readsAround("made.go", file, sealedColumnNames(t)))
}
