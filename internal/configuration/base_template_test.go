package configuration

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The mark goes by the template as it is stored when the mark is written, not by an earlier read of
// it: another server can have saved it since.
func TestBaseTemplate_GoesByTheStoredTemplate(t *testing.T) {
	repo := newMockRepository()
	s := NewConfigurationService(repo, nil, nil)
	stored := &ServiceConfigTemplate{Name: "made-up", Scope: ScopeGlobal, Config: json.RawMessage(`{"cloud":{"enable":true}}`)}
	require.NoError(t, repo.CreateTemplate(stored))
	read := *stored
	repo.templates[stored.ID] = &ServiceConfigTemplate{
		ID: stored.ID, Name: "made-up", Scope: ScopeGlobal, Config: json.RawMessage(`{}`),
	}

	_, err := s.MarkBaseTemplate(&read)

	var refused *NotBaseError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, []string{"It holds no setting."}, refused.Reasons)
	assert.JSONEq(t, `{}`, string(read.Config), "the answer is read from what was judged")
}

// ginsys/shelly-manager#1120: the later pieces of device setup ask one function for the base
// template and why it does not qualify.
func TestBaseTemplate_WhatDeviceSetupAsks(t *testing.T) {
	repo := newMockRepository()
	s := NewConfigurationService(repo, nil, nil)

	marked, reasons, err := s.BaseTemplate()
	require.NoError(t, err)
	assert.Nil(t, marked, "nothing is marked")
	assert.Empty(t, reasons)

	stored := &ServiceConfigTemplate{Name: "made-up", Scope: ScopeGlobal, Config: json.RawMessage(`{"cloud":{"enable":true}}`)}
	require.NoError(t, repo.CreateTemplate(stored))
	_, err = s.MarkBaseTemplate(stored)
	require.NoError(t, err)

	marked, reasons, err = s.BaseTemplate()
	require.NoError(t, err)
	require.NotNil(t, marked)
	assert.Equal(t, "made-up", marked.Name)
	assert.Empty(t, reasons)

	// A later change leaves the mark, and the reason comes with the template.
	repo.templates[stored.ID].Config = json.RawMessage(`{}`)
	marked, reasons, err = s.BaseTemplate()
	require.NoError(t, err)
	require.NotNil(t, marked)
	assert.Equal(t, []string{"It holds no setting."}, reasons)

	// A row that names no template, as a server from before the mark leaves it.
	delete(repo.templates, stored.ID)
	marked, _, err = s.BaseTemplate()
	require.NoError(t, err)
	assert.Nil(t, marked)
}
