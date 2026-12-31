package seal

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type secretRow struct {
	ID      uint              `gorm:"primaryKey"`
	Text    string            `gorm:"type:text;serializer:text"`
	Maybe   *string           `gorm:"type:text;serializer:text"`
	Members map[string]string `gorm:"type:text;serializer:json"`
}

const word = "made-up-word"

func openRows(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "s.db")+"?_pragma=busy_timeout(5000)"),
		&gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&secretRow{}))
	return db
}

func secretOf(id uint) secretRow {
	maybe := `{"pass":"` + word + `"}`
	return secretRow{ID: id, Text: `{"pass":"` + word + `","n":1}`, Maybe: &maybe, Members: map[string]string{"token": word}}
}

type rawRow struct{ Text, Maybe, Members, Kinds string }

func raw(t *testing.T, db *gorm.DB, id uint) rawRow {
	t.Helper()
	var r rawRow
	require.NoError(t, db.Raw("SELECT text, maybe, members, typeof(text)||' '||typeof(maybe)||' '||typeof(members) AS kinds "+
		"FROM secret_rows WHERE id = ?", id).Scan(&r).Error)
	return r
}

// Without a key the columns hold what they held, as the same SQLite type.
func TestSerializers_WithoutAKey(t *testing.T) {
	db := openRows(t)
	row := secretOf(1)
	require.NoError(t, db.Create(&row).Error)
	stored := raw(t, db, 1)
	assert.Equal(t, rawRow{row.Text, *row.Maybe, `{"token":"` + word + `"}`, "text text text"}, stored)

	var read secretRow
	require.NoError(t, db.First(&read, 1).Error)
	assert.Equal(t, row, read)

	require.NoError(t, db.Create(&secretRow{ID: 2}).Error)
	assert.Equal(t, rawRow{"", "", "", "text null null"}, raw(t, db, 2))
	read = secretRow{}
	require.NoError(t, db.First(&read, 2).Error)
	assert.Equal(t, secretRow{ID: 2}, read)
	require.NoError(t, db.Exec("UPDATE secret_rows SET text = NULL WHERE id = 2").Error)
	read = secretRow{}
	require.NoError(t, db.First(&read, 2).Error)
	assert.Empty(t, read.Text)
}

// With a key every way of writing a model seals, and every way of reading one opens.
func TestSerializers_WithAKey(t *testing.T) {
	db := openRows(t)
	require.NoError(t, Use(db, testKey(t, 1)))
	sealedRow := func(id uint, how string) {
		t.Helper()
		stored := raw(t, db, id)
		for _, column := range []string{stored.Text, stored.Maybe, stored.Members} {
			assert.NotContains(t, column, word, how)
			assert.Contains(t, column, "enc:v1:", how)
		}
		assert.Equal(t, "text text text", stored.Kinds, how)
	}

	row := secretOf(1)
	require.NoError(t, db.Create(&row).Error)
	sealedRow(1, "create")
	assert.Equal(t, secretOf(1), row, "the caller's model stays as it was")

	require.NoError(t, db.Save(&row).Error)
	sealedRow(1, "save")
	require.NoError(t, db.Model(&secretRow{ID: 1}).Updates(secretOf(1)).Error)
	sealedRow(1, "updates")
	require.NoError(t, db.Create(&[]secretRow{secretOf(2), secretOf(3)}).Error)
	sealedRow(3, "create of a list")
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		row := secretOf(4)
		return tx.Create(&row).Error
	}))
	sealedRow(4, "in a transaction")

	reads := map[string]func(*secretRow) error{
		"first":     func(r *secretRow) error { return db.First(r, 1).Error },
		"find":      func(r *secretRow) error { return db.Where("id = ?", 1).Find(r).Error },
		"model row": func(r *secretRow) error { return db.Model(&secretRow{}).Where("id = ?", 1).Scan(r).Error },
		"raw scan":  func(r *secretRow) error { return db.Raw("SELECT * FROM secret_rows WHERE id = 1").Scan(r).Error },
		"with a context": func(r *secretRow) error {
			return db.WithContext(context.Background()).First(r, 1).Error
		},
		"in a transaction": func(r *secretRow) error {
			return db.Transaction(func(tx *gorm.DB) error { return tx.First(r, 1).Error })
		},
	}
	for name, read := range reads {
		var got secretRow
		require.NoError(t, read(&got), name)
		assert.Equal(t, secretOf(1), got, name)
	}

	require.NoError(t, db.Create(&secretRow{ID: 9}).Error)
	assert.Equal(t, rawRow{"", "", "", "text null null"}, raw(t, db, 9), "nothing to seal")
}

// The key belongs to one open database: two of them never mix, in a transaction or at once.
func TestUse_TwoDatabases(t *testing.T) {
	one, two, plain := openRows(t), openRows(t), openRows(t)
	keys := map[*gorm.DB]*Key{one: testKey(t, 1), two: testKey(t, 2)}
	for db, key := range keys {
		require.NoError(t, Use(db, key))
	}
	require.NoError(t, Use(one, keys[one]), "a second Use of the same key is harmless")

	var wait sync.WaitGroup
	for i := 1; i <= 8; i++ {
		wait.Add(1)
		go func(id uint) {
			defer wait.Done()
			for _, db := range []*gorm.DB{one, two, plain} {
				err := db.Transaction(func(tx *gorm.DB) error {
					row := secretOf(id)
					if err := tx.Create(&row).Error; err != nil {
						return err
					}
					var read secretRow
					if err := tx.First(&read, id).Error; err != nil {
						return err
					}
					if read.Text != row.Text {
						return fmt.Errorf("read %q", read.Text)
					}
					return nil
				})
				assert.NoError(t, err)
			}
		}(uint(i))
	}
	wait.Wait()

	for db, key := range keys {
		var stored string
		require.NoError(t, db.Raw("SELECT members FROM secret_rows WHERE id = 1").Scan(&stored).Error)
		var members map[string]string
		require.NoError(t, json.Unmarshal([]byte(stored), &members))
		opened, err := key.Open(members["token"])
		require.NoError(t, err, "each database holds its own key's text")
		assert.Equal(t, `"`+word+`"`, string(opened))
	}
	assert.Contains(t, raw(t, plain, 1).Text, word)
}
