//go:build sealtests

// This file is for the tests alone: with the build tag sealtests every database that a manager opens
// has a fixed key, so that the existing tests run through the encryption. `make test-sealed` names the
// tag, and nothing else does.

package database

import (
	"bytes"
	"errors"
	"testing"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/seal"
)

func init() { afterOpen = useFixedKey }

func useFixedKey(db *gorm.DB) error {
	if !testing.Testing() {
		return errors.New("a program built with the tag sealtests holds a fixed key and does not run")
	}
	if seal.KeyOf(db) != nil {
		return nil
	}
	key, err := seal.NewKey(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		return err
	}
	return seal.Use(db, key, baseModels()...)
}
