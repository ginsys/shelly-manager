package sync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/ginsys/shelly-manager/internal/configuration"
	"github.com/ginsys/shelly-manager/internal/database"
	"github.com/ginsys/shelly-manager/internal/database/provider"
	"github.com/ginsys/shelly-manager/internal/database/restore"
	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// ErrSavedUnreadable refuses a backup without passwords over a database that cannot be read: going on
// would lose the passwords in it without a word. Its reason names no path.
var ErrSavedUnreadable error = &restore.CheckError{Reason: "The present database cannot be read, so its passwords " +
	"cannot be kept. To restore without them, stop the server, move the database file away and run " +
	"shelly-manager restore with this backup."}

// merged are the columns that merge into the configuration of a device: a password in one of them
// goes to the server that any of them names.
var merged = map[string][]string{
	"config_templates": {"config", "variables"},
	"devices":          {"overrides", "desired_config"},
	"device_configs":   {"config"},
}

// keptTables are the saved tables that a password is read from.
var keptTables = []string{"devices", "device_configs", "config_templates", "notification_channels"}

// row is one row as the database holds it: no hook and no serializer is between.
type row = map[string]any

// cell is the text of a column, "" where it holds none.
func cell(r row, column string) string {
	switch v := r[column].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	}
	return ""
}

// rowsOf reads a table, which a database of an older version may not have.
func rowsOf(db *gorm.DB, table string) ([]row, error) {
	if db == nil {
		return nil, nil
	}
	// The list of tables, because it says when the database cannot be read: HasTable answers "no" then.
	tables, err := db.Migrator().GetTables()
	if err != nil {
		return nil, fmt.Errorf("read the tables: %w", err)
	}
	if !slices.Contains(tables, table) {
		return nil, nil
	}
	var rows []row
	if err := db.Table(table).Order("id").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read %s: %w", table, err)
	}
	return rows, nil
}

// savedRows reads what is saved here, at one moment: what is compared and what is filled in belong
// together. Encrypted values are opened, because they are matched with, and written into, a file that
// holds none. A value that the key does not open is lost.
func savedRows(live *gorm.DB, key *seal.Key) (map[string][]row, error) {
	var options []*sql.TxOptions
	if live.Name() != "sqlite" {
		options = append(options, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	saved := map[string][]row{}
	err := provider.RepeatTransaction(live, func(tx *gorm.DB) error {
		opens, err := database.SavedKey(tx.Statement.Context, tx, key)
		if err != nil {
			return err
		}
		sealed, err := database.SealedColumns(tx)
		if err != nil {
			return err
		}
		for _, table := range keptTables {
			rows, err := rowsOf(tx, table)
			if err != nil {
				return err
			}
			if opens != nil {
				openRows(opens, table, sealed[table], rows)
			}
			saved[table] = rows
		}
		return nil
	}, options...)
	return saved, err
}

// openRows opens the sealed columns. Any other one, such as a name, is read as it is.
func openRows(opens *seal.Key, table string, sealed []string, rows []row) {
	for _, r := range rows {
		for _, column := range sealed {
			if text := cell(r, column); text != "" {
				read := opens.LoseText(opens.OpenText([]byte(text)), seal.RulesFor(table, column))
				if opened := string(read); opened != text {
					r[column] = opened
				}
			}
		}
	}
}

// keeper fills the rows of one unpacked file from what is saved here.
type keeper struct {
	file  *gorm.DB
	saved map[string][]row
	need  []string
	// moved: something that decides a server of the layered configuration is not as saved.
	moved bool
}

// KeepPasswords gives a backup without passwords, unpacked in file, the passwords saved in live, and
// names what stays without one. A password comes back to the device with the same MAC address, without
// one with the same address, and to the template or channel of the same name, and only where what says
// where it is sent reads as saved. live is nil where nothing is saved here, and key is the key of this
// server, nil where none is set. The file gets the passwords readable. A file with passwords is left as
// it is.
func KeepPasswords(ctx context.Context, live, file *gorm.DB, key *seal.Key) ([]string, error) {
	file = file.WithContext(ctx)
	var mark int64
	if err := file.Raw("PRAGMA application_id").Scan(&mark).Error; err != nil {
		return nil, fmt.Errorf("read the mark of the backup: %w", err)
	}
	if mark != restore.NoPasswordsMark {
		return nil, nil
	}
	// A trigger of the file would see each password that is written into it.
	if err := database.RefuseForeignObjects(file); errors.Is(err, database.ErrForeignObject) {
		return nil, &restore.CheckError{Reason: "The file holds something a backup never holds."}
	} else if err != nil {
		return nil, err
	}
	k := &keeper{}
	if live != nil {
		saved, err := savedRows(live.WithContext(ctx), key)
		if err != nil {
			return nil, ErrSavedUnreadable
		}
		k.saved = saved
	}
	err := file.Transaction(func(tx *gorm.DB) (err error) {
		k.file = tx
		if k.moved, err = k.elsewhere(); err != nil {
			return err
		}
		if err := k.devices(); err != nil {
			return err
		}
		if err := k.named("Template", "config_templates", "config", "variables"); err != nil {
			return err
		}
		if err := k.named("Channel", "notification_channels", "config"); err != nil {
			return err
		}
		// The file now is what a restore takes.
		return tx.Exec("PRAGMA application_id = 0").Error
	})
	if err != nil {
		return nil, fmt.Errorf("keep the saved passwords: %w", err)
	}
	return k.need, nil
}

// KeepPasswordsFromFile is KeepPasswords for a backup that a restore has unpacked, with what the SQLite
// file at live holds. Where that file is not there, nothing is saved.
func KeepPasswordsFromFile(ctx context.Context, live, unpacked string, key *seal.Key) ([]string, error) {
	if without, err := restore.FileHoldsNoPasswords(unpacked); err != nil || !without {
		return nil, err
	}
	open := func(path string) (*gorm.DB, func(), error) {
		db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)"), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			return nil, nil, fmt.Errorf("open %s: %w", path, err)
		}
		pool, err := db.DB()
		if err != nil {
			return nil, nil, fmt.Errorf("open %s: %w", path, err)
		}
		return db, func() { _ = pool.Close() }, nil
	}
	var saved *gorm.DB
	if _, found := os.Stat(live); found == nil {
		db, done, err := open(live)
		if err != nil {
			return nil, ErrSavedUnreadable
		}
		defer done()
		saved = db
	} else if !errors.Is(found, fs.ErrNotExist) {
		return nil, fmt.Errorf("read the saved passwords: %w", found)
	}
	file, done, err := open(unpacked)
	if err != nil {
		return nil, err
	}
	defer done()
	return KeepPasswords(ctx, saved, file, key)
}

// elsewhere reports whether anything that decides where a password is sent differs from what is saved,
// in a template or in a device of the file. A device that is only saved here does not count.
func (k *keeper) elsewhere() (bool, error) {
	var saved, held [3][]row
	for n, table := range []string{"config_templates", "devices", "device_configs"} {
		var err error
		saved[n] = k.saved[table]
		if held[n], err = rowsOf(k.file, table); err != nil {
			return false, err
		}
	}
	here, there := map[string]string{}, map[string]string{}
	for _, r := range saved[0] {
		template(here, r, true)
	}
	for _, r := range held[0] {
		template(there, r, false)
	}
	for _, device := range held[1] {
		key := fmt.Sprint("device ", device["id"])
		if match := sameDevice(saved[1], device); match != nil {
			destinations(here, key, "devices", match, true)
			destinations(here, key, "device_configs", byDevice(saved[2], match["id"]), true)
		}
		destinations(there, key, "devices", device, false)
		destinations(there, key, "device_configs", byDevice(held[2], device["id"]), false)
	}
	return !maps.Equal(here, there), nil
}

// template adds one template: its number and name, what says which devices take it, and what
// destinations reads of it.
func template(into map[string]string, r row, saved bool) {
	key := fmt.Sprint("template ", r["id"], " ", cell(r, "name"))
	// SQLite and MySQL hold a boolean as a number.
	isDefault := slices.Contains([]string{"1", "true"}, fmt.Sprint(r["is_default"]))
	into[key] = fmt.Sprintf("%q %q %v %t", cell(r, "scope"), cell(r, "device_type"), r["generation"], isDefault)
	destinations(into, key, "config_templates", r, saved)
}

// oneText is the one text of a column that holds JSON, and any other as it is.
func oneText(text []byte) string {
	if value, ok := redact.DecodeJSON(text); ok {
		one, _ := canonicalJSON(value)
		return one
	}
	return string(text)
}

// destinations adds what of a row says where a password is sent: the server, user and network fields
// by key, column and place, all variables, and a device's templates. A saved row is read as a file
// without passwords holds it.
func destinations(into map[string]string, key, table string, r row, saved bool) {
	var add func(at string, value any)
	add = func(at string, value any) {
		switch v := value.(type) {
		case map[string]any:
			for name, child := range v {
				place := join(at, strings.ToLower(name))
				if !slices.ContainsFunc(boundFields, func(f string) bool { return strings.EqualFold(f, name) }) {
					add(place, child)
				} else if text, ok := canonicalJSON(child); ok && child != nil && child != "" {
					into[place] = text
				}
			}
		case []any:
			for n, child := range v {
				add(fmt.Sprintf("%s[%d]", at, n), child)
			}
		}
	}
	for _, column := range merged[table] {
		text := []byte(cell(r, column))
		if saved {
			text = seal.Remove(text, seal.RulesFor(table, column))
		}
		if value, ok := redact.DecodeJSON(text); ok {
			add(key+" "+column, value)
		}
		// A variable can stand for a server, under any name.
		if column == "variables" {
			into[key+" variables"] = oneText(text)
		}
	}
	// No list, null and an empty one are the same: no entry.
	if list := oneText([]byte(cell(r, "template_ids"))); list != "" && list != "null" && list != "[]" {
		into[key+" templates"] = list
	}
}

// byDevice is the first row of rows that belongs to the device of that number, which is the one the
// server reads.
func byDevice(rows []row, id any) row {
	at := slices.IndexFunc(rows, func(r row) bool { return fmt.Sprint(r["device_id"]) == fmt.Sprint(id) })
	if at < 0 {
		return nil
	}
	return rows[at]
}

// devices fills the passwords of each device and of its stored configuration.
func (k *keeper) devices() error {
	saved, stored := k.saved["devices"], k.saved["device_configs"]
	devices, err := rowsOf(k.file, "devices")
	if err != nil {
		return err
	}
	configs, err := rowsOf(k.file, "device_configs")
	if err != nil {
		return err
	}
	for _, device := range devices {
		match := sameDevice(saved, device)
		var matched row
		if match != nil {
			matched = byDevice(stored, match["id"])
		}
		places := map[string]bool{}
		for _, column := range []string{"settings", "overrides", "desired_config"} {
			if err := k.column("devices", column, device, match, places); err != nil {
				return err
			}
		}
		if typed := byDevice(configs, device["id"]); typed != nil {
			if err := k.column("device_configs", "config", typed, matched, places); err != nil {
				return err
			}
		}
		mac, address := cell(device, "mac"), cell(device, "ip")
		if mac == "" {
			mac = address
		}
		k.name("Device "+knownAs(cell(device, "name"), mac), places)
	}
	return nil
}

// sameDevice is the saved row of the device of a file, or nil.
func sameDevice(saved []row, device row) row {
	column, want := "mac", cell(device, "mac")
	if want == "" {
		column, want = "ip", cell(device, "ip")
	}
	if want == "" {
		return nil
	}
	// The text itself first: two rows can still hold two spellings of one MAC address.
	for _, same := range []func(string) bool{
		func(have string) bool { return have == want },
		func(have string) bool {
			return column == "mac" && configuration.StoredMAC(have) == configuration.StoredMAC(want)
		},
	} {
		if at := slices.IndexFunc(saved, func(r row) bool { return same(cell(r, column)) }); at >= 0 {
			return saved[at]
		}
	}
	return nil
}

// named fills the rows of a table that are known by their name.
func (k *keeper) named(kind, table string, columns ...string) error {
	saved := k.saved[table]
	rows, err := rowsOf(k.file, table)
	if err != nil {
		return err
	}
	for _, r := range rows {
		// A name stands once in a table: its index is unique.
		var match row
		if at := slices.IndexFunc(saved, func(other row) bool { return cell(other, "name") == cell(r, "name") }); at >= 0 {
			match = saved[at]
		}
		places := map[string]bool{}
		for _, column := range columns {
			if err := k.column(table, column, r, match, places); err != nil {
				return err
			}
		}
		k.name(kind+" "+cell(r, "name"), places)
	}
	return nil
}

// column fills one column of a row of the file from the saved row, which can be nil, and adds the
// places that stay without to places.
func (k *keeper) column(table, column string, r, saved row, places map[string]bool) error {
	text := cell(r, column)
	if !strings.Contains(text, seal.Lost) {
		return nil
	}
	if have := cell(saved, column); have != "" {
		res := &resolver{marker: seal.Lost, keep: true, moved: k.moved && slices.Contains(merged[table], column),
			template: table == "config_templates"}
		if table == "notification_channels" {
			// The address of a channel is where its other secrets go.
			res.also = []string{"url", "webhook_url"}
		}
		filled, err := fill(res, column, text, have, seal.RulesFor(table, column))
		if err != nil {
			return fmt.Errorf("%s.%s: %w", table, column, err)
		}
		if filled != text {
			if err := k.file.Table(table).Where("id = ?", r["id"]).UpdateColumn(column, filled).Error; err != nil {
				return fmt.Errorf("write %s.%s: %w", table, column, err)
			}
			text = filled
		}
	}
	if value, ok := redact.DecodeJSON([]byte(text)); ok {
		markedPlaces("", column, value, places, false)
	} else if strings.Contains(text, seal.Lost) {
		places[column] = true
	}
	return nil
}

// fill is text, which leaves passwords out, with those that r takes from saved.
func fill(r *resolver, column, text, saved string, rules seal.Rules) (string, error) {
	masked := seal.Remove([]byte(saved), rules)
	// A column that did not change comes back byte for byte.
	if !r.moved && text == string(masked) {
		return saved, nil
	}
	in, inOK := redact.DecodeJSON([]byte(text))
	stored, storedOK := redact.DecodeJSON([]byte(saved))
	hidden, hiddenOK := redact.DecodeJSON(masked)
	if !inOK || !storedOK || !hiddenOK {
		return text, nil
	}
	why := ""
	if r.moved {
		why = movedWhy
	}
	value, _ := r.value(column, in, stored, hidden, true, why)
	filled, err := json.Marshal(value)
	return string(filled), err
}

// markedPlaces adds the places of value that hold the mark. A place inside the column is named by its
// path, and the column itself by its name. numbered adds to the path of a list of settings the number of
// the entry (entryNumbers): "actions.0.secret_urls".
func markedPlaces(at, column string, value any, places map[string]bool, numbered bool) {
	here := func() {
		switch {
		case at == "":
			places[column] = true
		case column == "settings" && at == "auth_pass":
			places["login password"] = true
		default:
			places[at] = true
		}
	}
	switch v := value.(type) {
	case string:
		if strings.Contains(v, seal.Lost) {
			here()
		}
	case map[string]any:
		if mark, ok := v[seal.Lost]; ok && len(v) == 1 && mark == seal.Lost {
			here()
			return
		}
		for name, child := range v {
			markedPlaces(join(at, name), column, child, places, numbered)
		}
	case []any:
		numbers := entryNumbers(v)
		for i, child := range v {
			place := at
			if _, ok := child.(map[string]any); ok && numbered {
				place = join(at, strconv.Itoa(numbers[i]))
			}
			markedPlaces(place, column, child, places, numbered)
		}
	}
}

// entryNumbers is what the settings table calls each entry of a list: its id, as the server merges lists
// of channels (channelIDs in internal/configuration), and its position where the ids, 0 for none, do not
// tell the entries apart. An action has no id.
func entryNumbers(list []any) []int {
	ids, positions := make([]int, len(list)), make([]int, len(list))
	seen, usable := map[int64]bool{}, true
	for i, entry := range list {
		object, _ := entry.(map[string]any)
		number, _ := object["id"].(json.Number)
		id, _ := number.Int64() // no id reads as 0
		ids[i], positions[i] = int(id), i
		usable = usable && id >= 0 && !seen[id]
		seen[id] = true
	}
	if usable {
		return ids
	}
	return positions
}

// name adds the line of one row, where a place of it stays without.
func (k *keeper) name(who string, places map[string]bool) {
	if len(places) > 0 {
		k.need = append(k.need, who+": "+strings.Join(slices.Sorted(maps.Keys(places)), ", "))
	}
}
