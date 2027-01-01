//go:build !sealtests

package configuration

import (
	"testing"

	"gorm.io/gorm"
)

func useTestKey(testing.TB, *gorm.DB) {}
