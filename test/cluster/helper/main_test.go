package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestListed(t *testing.T) {
	assert.True(t, listed([]byte(`{"success":true,"data":{"devices":[{"name":"other"},{"name":"written"}]}}`), "written"))
	for name, answer := range map[string]string{
		"the name in another field": `{"success":true,"data":{"devices":[{"name":"other","note":"written"}]}}`,
		"the name outside the list": `{"success":true,"data":{"devices":[]},"request_id":"written"}`,
		"cut off":                   `{"success":true,"data":{"devices":[{"name":"written"}`,
	} {
		assert.False(t, listed([]byte(answer), "written"), name)
	}
}
