package configuration

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockRepository is a test double for ConfigRepository
type mockRepository struct {
	templates      map[uint]*ServiceConfigTemplate
	devices        map[uint]*ServiceDevice
	deviceTags     map[uint][]string
	tagDevices     map[string][]uint
	nextTemplateID uint
	baseTemplateID uint
	createErr      error
	getErr         error
	updateErr      error
	deleteErr      error

	pendingRebootErr error // fails SetDevicePendingReboot
	setAppliedErr    error // fails SetDeviceConfigApplied only
	sentAtErr        error // fails SetDeviceSettingsSentAt
	getDeviceCalls   int
	afterGetDevice   func(call int) // runs after each GetDevice, to simulate a concurrent edit
}

func newMockRepository() *mockRepository {
	return &mockRepository{
		templates:      make(map[uint]*ServiceConfigTemplate),
		devices:        make(map[uint]*ServiceDevice),
		deviceTags:     make(map[uint][]string),
		tagDevices:     make(map[string][]uint),
		nextTemplateID: 1,
	}
}

func (m *mockRepository) CreateTemplate(template *ServiceConfigTemplate) error {
	if m.createErr != nil {
		return m.createErr
	}
	template.ID = m.nextTemplateID
	m.nextTemplateID++
	template.CreatedAt = time.Now()
	template.UpdatedAt = time.Now()
	m.templates[template.ID] = template
	return nil
}

func (m *mockRepository) GetTemplate(id uint) (*ServiceConfigTemplate, error) {
	if m.getErr != nil {
		return nil, m.getErr
	}
	if t, ok := m.templates[id]; ok {
		return t, nil
	}
	return nil, ErrTemplateNotFound
}

func (m *mockRepository) UpdateTemplate(template *ServiceConfigTemplate) error {
	if m.updateErr != nil {
		return m.updateErr
	}
	stored, ok := m.templates[template.ID]
	if !ok {
		return ErrTemplateNotFound
	}
	template.Revision = stored.Revision + 1
	template.UpdatedAt = time.Now()
	m.templates[template.ID] = template
	return nil
}

func (m *mockRepository) ModifyTemplate(
	id uint,
	expectedRevision *int,
	apply func(stored *ServiceConfigTemplate) error,
) (*ServiceConfigTemplate, error) {
	if m.updateErr != nil {
		return nil, m.updateErr
	}
	stored, ok := m.templates[id]
	if !ok {
		return nil, ErrTemplateNotFound
	}
	if expectedRevision != nil && stored.Revision != *expectedRevision {
		return nil, ErrTemplateChanged
	}
	copyTmpl := *stored
	if err := apply(&copyTmpl); err != nil {
		return nil, err
	}
	copyTmpl.Revision = stored.Revision + 1
	copyTmpl.UpdatedAt = time.Now()
	m.templates[id] = &copyTmpl
	return &copyTmpl, nil
}

func (m *mockRepository) DeleteTemplate(id uint) error {
	if m.deleteErr != nil {
		return m.deleteErr
	}
	if _, ok := m.templates[id]; !ok {
		return ErrTemplateNotFound
	}
	delete(m.templates, id)
	return m.ClearBaseTemplate(id)
}

func (m *mockRepository) BaseTemplateID() (uint, error) { return m.baseTemplateID, nil }

func (m *mockRepository) SetBaseTemplate(id uint,
	judge func(*ServiceConfigTemplate, uint) error) (uint, error) {
	stored, err := m.GetTemplate(id)
	if err != nil {
		return 0, err
	}
	previous := m.baseTemplateID
	if err := judge(stored, previous); err != nil {
		return 0, err
	}
	m.baseTemplateID = id
	return previous, nil
}

func (m *mockRepository) ClearBaseTemplate(id uint) error {
	if m.baseTemplateID == id {
		m.baseTemplateID = 0
	}
	return nil
}

func (m *mockRepository) ListTemplates() ([]ServiceConfigTemplate, error) {
	result := make([]ServiceConfigTemplate, 0, len(m.templates))
	for _, t := range m.templates {
		result = append(result, *t)
	}
	return result, nil
}

func (m *mockRepository) GetTemplatesByScope(scope string) ([]ServiceConfigTemplate, error) {
	result := []ServiceConfigTemplate{}
	for _, t := range m.templates {
		if t.Scope == scope {
			result = append(result, *t)
		}
	}
	return result, nil
}

func (m *mockRepository) GetTemplatesByDeviceType(deviceType string) ([]ServiceConfigTemplate, error) {
	result := []ServiceConfigTemplate{}
	for _, t := range m.templates {
		if t.DeviceType == deviceType {
			result = append(result, *t)
		}
	}
	return result, nil
}

func (m *mockRepository) GetDevice(id uint) (*ServiceDevice, error) {
	if m.getErr != nil {
		return nil, m.getErr
	}
	d, ok := m.devices[id]
	if !ok {
		return nil, ErrDeviceNotFound
	}
	// Return a copy, like a database read: a later edit must not change what the caller holds.
	read := *d
	m.getDeviceCalls++
	if m.afterGetDevice != nil {
		m.afterGetDevice(m.getDeviceCalls)
	}
	return &read, nil
}

func (m *mockRepository) GetDevices() ([]ServiceDevice, error) {
	result := make([]ServiceDevice, 0, len(m.devices))
	for _, d := range m.devices {
		result = append(result, *d)
	}
	return result, nil
}

func (m *mockRepository) UpdateDeviceTemplates(deviceID uint, templateIDs []uint) error {
	if m.updateErr != nil {
		return m.updateErr
	}
	if _, ok := m.devices[deviceID]; !ok {
		return ErrDeviceNotFound
	}
	idsJSON, _ := json.Marshal(templateIDs)
	m.devices[deviceID].TemplateIDs = string(idsJSON)
	m.devices[deviceID].UpdatedAt = time.Now()
	return nil
}

func (m *mockRepository) UpdateDeviceOverrides(deviceID uint, overrides json.RawMessage) error {
	_, _, err := m.ModifyDeviceOverrides(deviceID, nil, func(string) (json.RawMessage, error) {
		return overrides, nil
	})
	return err
}

func (m *mockRepository) ModifyDeviceOverrides(
	deviceID uint,
	expectedRevision *int,
	apply func(stored string) (json.RawMessage, error),
) (json.RawMessage, int, error) {
	if m.updateErr != nil {
		return nil, 0, m.updateErr
	}
	d, ok := m.devices[deviceID]
	if !ok {
		return nil, 0, ErrDeviceNotFound
	}
	if expectedRevision != nil && d.OverridesRevision != *expectedRevision {
		return nil, 0, ErrOverridesChanged
	}
	next, err := apply(d.Overrides)
	if err != nil {
		return nil, 0, err
	}
	d.Overrides = string(next)
	d.OverridesRevision++
	d.UpdatedAt = time.Now()
	return next, d.OverridesRevision, nil
}

func (m *mockRepository) GetDesiredHistory(uint, uint) (*DesiredConfigHistory, error) {
	return nil, ErrHistoryNotFound
}

func (m *mockRepository) ListDesiredHistory(uint) ([]DesiredConfigHistory, error) {
	return nil, nil
}

func (m *mockRepository) RollbackDeviceDesired(uint, DesiredRead, DesiredWrite, uint) error {
	return errors.New("the mock repository keeps no history")
}

func (m *mockRepository) SetDeviceDesiredConfigPending(deviceID uint, read DesiredRead, config json.RawMessage) error {
	if m.updateErr != nil {
		return m.updateErr
	}
	if _, ok := m.devices[deviceID]; !ok {
		return ErrDeviceNotFound
	}
	m.devices[deviceID].DesiredConfig = string(config)
	if string(config) != read.Desired {
		m.devices[deviceID].ConfigApplied = false
	}
	m.devices[deviceID].UpdatedAt = time.Now()
	return nil
}

func (m *mockRepository) SetDeviceConfigApplied(deviceID uint, applied bool) error {
	if m.updateErr != nil {
		return m.updateErr
	}
	if m.setAppliedErr != nil {
		return m.setAppliedErr
	}
	if _, ok := m.devices[deviceID]; !ok {
		return ErrDeviceNotFound
	}
	m.devices[deviceID].ConfigApplied = applied
	return nil
}

func (m *mockRepository) SetDeviceSettingsSentAt(deviceID uint, at time.Time) error {
	if _, ok := m.devices[deviceID]; !ok {
		return ErrDeviceNotFound
	}
	if m.sentAtErr != nil {
		return m.sentAtErr
	}
	m.devices[deviceID].SettingsSentAt = &at
	return nil
}

func (m *mockRepository) SetDevicePendingReboot(deviceID uint, pending bool) error {
	if m.pendingRebootErr != nil {
		return m.pendingRebootErr
	}
	if _, ok := m.devices[deviceID]; !ok {
		return ErrDeviceNotFound
	}
	m.devices[deviceID].PendingReboot = pending
	return nil
}

func (m *mockRepository) SetDeviceConfigAppliedIfDesired(deviceID uint, desiredConfig string) (bool, error) {
	if m.updateErr != nil {
		return false, m.updateErr
	}
	d, ok := m.devices[deviceID]
	if !ok {
		return false, ErrDeviceNotFound
	}
	if d.DesiredConfig != desiredConfig {
		return false, nil
	}
	d.ConfigApplied = true
	return true, nil
}

func (m *mockRepository) AddDeviceTag(deviceID uint, tag string) error {
	if _, ok := m.devices[deviceID]; !ok {
		return ErrDeviceNotFound
	}
	if m.deviceTags[deviceID] == nil {
		m.deviceTags[deviceID] = []string{}
	}
	m.deviceTags[deviceID] = append(m.deviceTags[deviceID], tag)
	if m.tagDevices[tag] == nil {
		m.tagDevices[tag] = []uint{}
	}
	m.tagDevices[tag] = append(m.tagDevices[tag], deviceID)
	return nil
}

func (m *mockRepository) RemoveDeviceTag(deviceID uint, tag string) error {
	if _, ok := m.devices[deviceID]; !ok {
		return ErrDeviceNotFound
	}
	newTags := []string{}
	for _, t := range m.deviceTags[deviceID] {
		if t != tag {
			newTags = append(newTags, t)
		}
	}
	m.deviceTags[deviceID] = newTags
	return nil
}

func (m *mockRepository) GetDeviceTags(deviceID uint) ([]string, error) {
	if _, ok := m.devices[deviceID]; !ok {
		return nil, ErrDeviceNotFound
	}
	return m.deviceTags[deviceID], nil
}

func (m *mockRepository) GetDevicesByTag(tag string) ([]ServiceDevice, error) {
	result := []ServiceDevice{}
	for _, id := range m.tagDevices[tag] {
		if d, ok := m.devices[id]; ok {
			result = append(result, *d)
		}
	}
	return result, nil
}

func (m *mockRepository) ListAllTags() ([]string, error) {
	tags := []string{}
	for tag := range m.tagDevices {
		tags = append(tags, tag)
	}
	return tags, nil
}

func (m *mockRepository) addDevice(id uint) {
	m.devices[id] = &ServiceDevice{
		ID:            id,
		MAC:           testDeviceMAC,
		TemplateIDs:   "[]",
		Overrides:     "{}",
		DesiredConfig: "{}",
		ConfigApplied: true,
		UpdatedAt:     time.Now(),
	}
}

// --- Tests ---

// The drift page recognises this exact text in the 404 body (NO_DESIRED_CONFIG_MESSAGE in
// ui/src/api/deviceConfig.ts). If the text changes, change it there too.
func TestErrNoDesiredConfig_TextMatchesWhatTheDriftPageRecognises(t *testing.T) {
	assert.Equal(t,
		"no desired configuration is set for this device, so there is nothing to compare it with",
		ErrNoDesiredConfig.Error())
}

func TestNewConfigurationService(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, nil, nil)
	require.NotNil(t, svc)
	assert.NotNil(t, svc.repo)
	assert.NotNil(t, svc.merger)
	assert.NotNil(t, svc.logger)
}

func TestConfigurationService_CreateTemplate_Valid(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, Engine{}, nil)

	config := &DeviceConfiguration{
		MQTT: &MQTTConfiguration{
			Server: StringPtr("broker.local"),
		},
	}
	configJSON, _ := json.Marshal(config)

	template := &ServiceConfigTemplate{
		Name:   "Test Template",
		Scope:  "global",
		Config: configJSON,
	}

	err := svc.CreateTemplate(template)
	require.NoError(t, err)
	assert.Equal(t, uint(1), template.ID)
	assert.NotZero(t, template.CreatedAt)
}

func TestConfigurationService_CreateTemplate_InvalidScope(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, Engine{}, nil)

	template := &ServiceConfigTemplate{
		Name:  "Test Template",
		Scope: "invalid_scope",
	}

	err := svc.CreateTemplate(template)
	assert.ErrorIs(t, err, ErrInvalidScope)
}

func TestConfigurationService_CreateTemplate_DeviceTypeScopeRequiresType(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, Engine{}, nil)

	template := &ServiceConfigTemplate{
		Name:  "Test Template",
		Scope: "device_type",
	}

	err := svc.CreateTemplate(template)
	assert.ErrorIs(t, err, ErrDeviceTypeRequired)

	template.DeviceType = "SHPLG-S"
	err = svc.CreateTemplate(template)
	require.NoError(t, err)
}

func TestConfigurationService_GetTemplate(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, Engine{}, nil)

	original := &ServiceConfigTemplate{
		Name:  "Test",
		Scope: "global",
	}
	_ = svc.CreateTemplate(original)

	retrieved, err := svc.GetTemplate(original.ID)
	require.NoError(t, err)
	assert.Equal(t, "Test", retrieved.Name)
}

func TestConfigurationService_UpdateTemplate(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, Engine{}, nil)

	template := &ServiceConfigTemplate{
		Name:  "Original",
		Scope: "global",
	}
	_ = svc.CreateTemplate(template)

	template.Name = "Updated"
	err := svc.UpdateTemplate(template)
	require.NoError(t, err)

	retrieved, _ := svc.GetTemplate(template.ID)
	assert.Equal(t, "Updated", retrieved.Name)
}

func TestConfigurationService_DeleteTemplate_NotAssigned(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, Engine{}, nil)

	template := &ServiceConfigTemplate{
		Name:  "Test",
		Scope: "global",
	}
	_ = svc.CreateTemplate(template)

	err := svc.DeleteTemplate(template.ID)
	require.NoError(t, err)

	_, err = svc.GetTemplate(template.ID)
	assert.ErrorIs(t, err, ErrTemplateNotFound)
}

func TestConfigurationService_DeleteTemplate_AssignedFails(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	template := &ServiceConfigTemplate{
		Name:  "Test",
		Scope: "global",
	}
	_ = svc.CreateTemplate(template)

	// Assign template to device
	err := svc.SetDeviceTemplates(1, []uint{template.ID})
	require.NoError(t, err)

	// Try to delete - should fail
	err = svc.DeleteTemplate(template.ID)
	assert.ErrorIs(t, err, ErrTemplateAssigned)
}

func TestConfigurationService_ListTemplates(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, Engine{}, nil)

	_ = svc.CreateTemplate(&ServiceConfigTemplate{Name: "Global1", Scope: "global"})
	_ = svc.CreateTemplate(&ServiceConfigTemplate{Name: "Global2", Scope: "global"})
	_ = svc.CreateTemplate(&ServiceConfigTemplate{Name: "Group1", Scope: "group"})

	all, err := svc.ListTemplates("")
	require.NoError(t, err)
	assert.Len(t, all, 3)

	globalOnly, err := svc.ListTemplates("global")
	require.NoError(t, err)
	assert.Len(t, globalOnly, 2)
}

func TestConfigurationService_SetDeviceTemplates(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	// Create templates
	t1 := &ServiceConfigTemplate{Name: "T1", Scope: "global"}
	t2 := &ServiceConfigTemplate{Name: "T2", Scope: "global"}
	_ = svc.CreateTemplate(t1)
	_ = svc.CreateTemplate(t2)

	// Assign to device
	err := svc.SetDeviceTemplates(1, []uint{t1.ID, t2.ID})
	require.NoError(t, err)

	// Verify assignment
	templates, err := svc.GetDeviceTemplates(1)
	require.NoError(t, err)
	assert.Len(t, templates, 2)
}

func TestConfigurationService_SetDeviceTemplates_InvalidTemplate(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	err := svc.SetDeviceTemplates(1, []uint{999})
	assert.ErrorIs(t, err, ErrTemplateIDsNotFound)
}

func TestConfigurationService_AddRemoveTemplateFromDevice(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	t1 := &ServiceConfigTemplate{Name: "T1", Scope: "global"}
	t2 := &ServiceConfigTemplate{Name: "T2", Scope: "global"}
	_ = svc.CreateTemplate(t1)
	_ = svc.CreateTemplate(t2)

	// Add template
	err := svc.AddTemplateToDevice(1, t1.ID, -1)
	require.NoError(t, err)

	templates, _ := svc.GetDeviceTemplates(1)
	assert.Len(t, templates, 1)

	// Add another at position 0
	err = svc.AddTemplateToDevice(1, t2.ID, 0)
	require.NoError(t, err)

	templates, _ = svc.GetDeviceTemplates(1)
	assert.Len(t, templates, 2)
	assert.Equal(t, "T2", templates[0].Name)

	// Remove template
	err = svc.RemoveTemplateFromDevice(1, t2.ID)
	require.NoError(t, err)

	templates, _ = svc.GetDeviceTemplates(1)
	assert.Len(t, templates, 1)
	assert.Equal(t, "T1", templates[0].Name)
}

func TestConfigurationService_DeviceTags(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	repo.addDevice(2)
	svc := NewConfigurationService(repo, Engine{}, nil)

	// Add tags
	err := svc.AddDeviceTag(1, "kitchen")
	require.NoError(t, err)
	err = svc.AddDeviceTag(1, "lights")
	require.NoError(t, err)
	err = svc.AddDeviceTag(2, "kitchen")
	require.NoError(t, err)

	// Get device tags
	tags, err := svc.GetDeviceTags(1)
	require.NoError(t, err)
	assert.Contains(t, tags, "kitchen")
	assert.Contains(t, tags, "lights")

	// Get devices by tag
	devices, err := svc.GetDevicesByTag("kitchen")
	require.NoError(t, err)
	assert.Len(t, devices, 2)

	// List all tags
	allTags, err := svc.ListAllTags()
	require.NoError(t, err)
	assert.Contains(t, allTags, "kitchen")
	assert.Contains(t, allTags, "lights")

	// Remove tag
	err = svc.RemoveDeviceTag(1, "kitchen")
	require.NoError(t, err)

	tags, _ = svc.GetDeviceTags(1)
	assert.NotContains(t, tags, "kitchen")
}

func TestConfigurationService_DeviceOverrides(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	// Set overrides
	overrides := &DeviceConfiguration{
		MQTT: &MQTTConfiguration{
			Server: StringPtr("device.broker"),
		},
	}

	err := svc.SetDeviceOverrides(1, overrides)
	require.NoError(t, err)

	// Get overrides
	retrieved, err := svc.GetDeviceOverrides(1)
	require.NoError(t, err)
	assert.NotNil(t, retrieved.MQTT)
	assert.Equal(t, "device.broker", *retrieved.MQTT.Server)

	// Patch overrides
	patch := &DeviceConfiguration{
		MQTT: &MQTTConfiguration{
			Port: IntPtr(8883),
		},
	}

	err = svc.PatchDeviceOverrides(1, patch, nil)
	require.NoError(t, err)

	retrieved, _ = svc.GetDeviceOverrides(1)
	assert.Equal(t, "device.broker", *retrieved.MQTT.Server)
	assert.Equal(t, 8883, *retrieved.MQTT.Port)

	// Clear overrides
	err = svc.ClearDeviceOverrides(1)
	require.NoError(t, err)

	retrieved, _ = svc.GetDeviceOverrides(1)
	assert.Nil(t, retrieved.MQTT)
}

func TestConfigurationService_RecomputeDesiredConfig(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	// Create a template with config
	globalConfig := &DeviceConfiguration{
		MQTT: &MQTTConfiguration{
			Server: StringPtr("global.broker"),
			Port:   IntPtr(1883),
		},
	}
	configJSON, _ := json.Marshal(globalConfig)

	template := &ServiceConfigTemplate{
		Name:   "Global MQTT",
		Scope:  "global",
		Config: configJSON,
	}
	_ = svc.CreateTemplate(template)

	// Assign template to device
	err := svc.SetDeviceTemplates(1, []uint{template.ID})
	require.NoError(t, err)

	// Check that desired config was computed
	device, _ := repo.GetDevice(1)
	assert.NotEqual(t, "{}", device.DesiredConfig)
	assert.False(t, device.ConfigApplied)

	var desired DeviceConfiguration
	_ = json.Unmarshal([]byte(device.DesiredConfig), &desired)
	assert.Equal(t, "global.broker", *desired.MQTT.Server)
}

// A plain scalar a template or an override sets reaches the desired configuration, a PATCH with an
// empty value does not clear it, and a PATCH with null removes it from the override
// (ginsys/shelly-manager#839).
func TestConfigurationService_RecomputeDesiredConfig_PlainScalar(t *testing.T) {
	desiredServer := func(t *testing.T, repo *mockRepository) string {
		t.Helper()
		device, err := repo.GetDevice(1)
		require.NoError(t, err)
		var desired DeviceConfiguration
		require.NoError(t, json.Unmarshal([]byte(device.DesiredConfig), &desired))
		if desired.System == nil || desired.System.SNTP == nil {
			return ""
		}
		return desired.System.SNTP.Server
	}

	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	configJSON, err := json.Marshal(&DeviceConfiguration{
		System: &SystemConfiguration{SNTP: &SNTPConfig{Server: "time.example.org"}},
	})
	require.NoError(t, err)
	template := &ServiceConfigTemplate{Name: "Time", Scope: "global", Config: configJSON}
	require.NoError(t, svc.CreateTemplate(template))
	require.NoError(t, svc.SetDeviceTemplates(1, []uint{template.ID}))
	assert.Equal(t, "time.example.org", desiredServer(t, repo))

	override := &DeviceConfiguration{System: &SystemConfiguration{SNTP: &SNTPConfig{Server: "ntp.example.net"}}}
	require.NoError(t, svc.PatchDeviceOverrides(1, override, nil))
	assert.Equal(t, "ntp.example.net", desiredServer(t, repo))

	empty := &DeviceConfiguration{System: &SystemConfiguration{SNTP: &SNTPConfig{}}}
	require.NoError(t, svc.PatchDeviceOverrides(1, empty, nil))
	assert.Equal(t, "ntp.example.net", desiredServer(t, repo), "an empty value must not clear the override's own value")

	require.NoError(t, svc.PatchDeviceOverrides(1, &DeviceConfiguration{}, [][]string{{"system", "sntp", "server"}}))
	assert.Equal(t, "time.example.org", desiredServer(t, repo), "null removes the override and the template's value returns")
}

// A device row that already holds the empty section is refused by apply until a recompute rewrites it,
// and an override of only an empty value stores and produces no section (ginsys/shelly-manager#843).
func TestConfigurationService_RecomputeDesiredConfig_EmptySectionStoredBeforeIsRewritten(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	repo.devices[1].Overrides = `{"system":{"sntp":{}}}`
	repo.devices[1].DesiredConfig = `{"system":{"sntp":{}}}`
	svc := NewConfigurationService(repo, Engine{}, nil)

	before, err := parseDesiredConfig(repo.devices[1].DesiredConfig)
	require.NoError(t, err)
	gen1, gen2 := plainScalarRefusals(t, before)
	require.NotEmpty(t, gen1, "the stored row must be refused before the recompute, or this proves nothing")
	require.NotEmpty(t, gen2)

	require.NoError(t, svc.RecomputeDesiredConfig(1))

	after, err := parseDesiredConfig(repo.devices[1].DesiredConfig)
	require.NoError(t, err)
	assert.Nil(t, after.System)
	gen1, gen2 = plainScalarRefusals(t, after)
	assert.Empty(t, gen1)
	assert.Empty(t, gen2)
}

// The stored overrides keep what the body sent, as a PUT does; only the desired configuration has no section.
func TestConfigurationService_PatchDeviceOverrides_AnEmptyValueAloneLeavesNoDesiredSection(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	empty := &DeviceConfiguration{System: &SystemConfiguration{SNTP: &SNTPConfig{}}}
	require.NoError(t, svc.PatchDeviceOverrides(1, empty, nil))

	desired, err := parseDesiredConfig(repo.devices[1].DesiredConfig)
	require.NoError(t, err)
	assert.Nil(t, desired.System)
}

// A PATCH rewrites the stored overrides, so it keeps a section of them that holds nothing set
// (ginsys/shelly-manager#462 pinned this for a null; the desired configuration drops such a section).
func TestConfigurationService_PatchDeviceOverrides_KeepsAStoredSectionHoldingNothingSet(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	repo.devices[1].Overrides = `{"system":{"sleep_mode":{"enable":false}},"mqtt":{}}`
	svc := NewConfigurationService(repo, Engine{}, nil)

	patch := &DeviceConfiguration{System: &SystemConfiguration{SNTP: &SNTPConfig{Server: "time.example.org"}}}
	require.NoError(t, svc.PatchDeviceOverrides(1, patch, nil))

	overrides, err := svc.GetDeviceOverrides(1)
	require.NoError(t, err)
	require.NotNil(t, overrides.System)
	require.NotNil(t, overrides.System.Sleep, "the stored sleep_mode section was dropped by an unrelated PATCH")
	assert.False(t, overrides.System.Sleep.Enable)
	assert.NotNil(t, overrides.MQTT, "the stored empty mqtt section was dropped by an unrelated PATCH")
	assert.Equal(t, "time.example.org", overrides.System.SNTP.Server)
}

// A recompute that changes the desired configuration must never leave an applied device reading
// applied against it, whichever of its writes fails (ginsys/shelly-manager#716).
func TestConfigurationService_RecomputeDesiredConfig_FailedFlagWriteLeavesNoAppliedDevice(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	template := &ServiceConfigTemplate{
		Name:   "Global MQTT",
		Scope:  "global",
		Config: json.RawMessage(`{"mqtt":{"server":"first.broker"}}`),
	}
	require.NoError(t, svc.CreateTemplate(template))
	require.NoError(t, svc.SetDeviceTemplates(1, []uint{template.ID}))
	before := repo.devices[1].DesiredConfig

	// The device was applied against that configuration, then the template changes, and the write
	// that clears the flag fails.
	repo.devices[1].ConfigApplied = true
	repo.templates[template.ID].Config = json.RawMessage(`{"mqtt":{"server":"second.broker"}}`)
	repo.setAppliedErr = errors.New("flag write failed")

	_ = svc.RecomputeDesiredConfig(1)

	device := repo.devices[1]
	require.NotEqual(t, before, device.DesiredConfig, "the desired configuration changed, or this proves nothing")
	assert.False(t, device.ConfigApplied, "an applied device must not read applied against a changed desired configuration")
}

func TestConfigurationService_GetDesiredConfig(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	// Create template
	globalConfig := &DeviceConfiguration{
		MQTT: &MQTTConfiguration{
			Server: StringPtr("global.broker"),
		},
	}
	configJSON, _ := json.Marshal(globalConfig)

	template := &ServiceConfigTemplate{
		Name:   "Global",
		Scope:  "global",
		Config: configJSON,
	}
	_ = svc.CreateTemplate(template)
	_ = svc.SetDeviceTemplates(1, []uint{template.ID})

	// Add override
	overrides := &DeviceConfiguration{
		MQTT: &MQTTConfiguration{
			Port: IntPtr(8883),
		},
	}
	_ = svc.SetDeviceOverrides(1, overrides)

	// Get desired config with sources
	config, sources, err := svc.GetDesiredConfig(1)
	require.NoError(t, err)
	assert.NotNil(t, config.MQTT)
	assert.Equal(t, "Global", sources["mqtt.server"])
	assert.Equal(t, "device-override", sources["mqtt.port"])
}

// A field that a template and the device override both set takes its desired value from the
// override, and its source says so. The inherited configuration is what the device falls back to
// when that override is removed, so it keeps the template's value and the template's source.
func TestConfigurationService_GetInheritedConfig_KeepsTemplateValueUnderOverride(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	templateConfig, _ := json.Marshal(&DeviceConfiguration{
		MQTT: &MQTTConfiguration{Server: StringPtr("global.broker"), Port: IntPtr(1883)},
	})
	template := &ServiceConfigTemplate{Name: "Global", Scope: "global", Config: templateConfig}
	_ = svc.CreateTemplate(template)
	_ = svc.SetDeviceTemplates(1, []uint{template.ID})
	_ = svc.SetDeviceOverrides(1, &DeviceConfiguration{
		MQTT: &MQTTConfiguration{Port: IntPtr(8883)},
		WiFi: &WiFiConfiguration{Enable: BoolPtr(true)},
	})

	desired, desiredSources, err := svc.GetDesiredConfig(1)
	require.NoError(t, err)
	assert.Equal(t, 8883, *desired.MQTT.Port)
	assert.Equal(t, "device-override", desiredSources["mqtt.port"])

	inherited, sources, err := svc.GetInheritedConfig(1)
	require.NoError(t, err)
	require.NotNil(t, inherited.MQTT)
	assert.Equal(t, "global.broker", *inherited.MQTT.Server)
	assert.Equal(t, 1883, *inherited.MQTT.Port)
	assert.Equal(t, "Global", sources["mqtt.port"])
	assert.Equal(t, "Global", sources["mqtt.server"])
	// A field only the override sets has nothing to fall back to.
	assert.Nil(t, inherited.WiFi)
	for path, source := range sources {
		assert.NotEqual(t, "device-override", source, path)
	}
}

func TestConfigurationService_GetInheritedConfig_NoTemplatesIsEmpty(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)
	_ = svc.SetDeviceOverrides(1, &DeviceConfiguration{MQTT: &MQTTConfiguration{Port: IntPtr(8883)}})

	inherited, sources, err := svc.GetInheritedConfig(1)
	require.NoError(t, err)
	assert.Nil(t, inherited.MQTT)
	assert.Empty(t, sources)
}

func TestConfigurationService_GetConfigStatus(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	svc := NewConfigurationService(repo, Engine{}, nil)

	// Create and assign template
	template := &ServiceConfigTemplate{Name: "T", Scope: "global"}
	_ = svc.CreateTemplate(template)
	_ = svc.SetDeviceTemplates(1, []uint{template.ID})

	// Add override
	_ = svc.SetDeviceOverrides(1, &DeviceConfiguration{
		MQTT: &MQTTConfiguration{Server: StringPtr("test")},
	})

	status, err := svc.GetConfigStatus(1)
	require.NoError(t, err)
	assert.Equal(t, uint(1), status.DeviceID)
	assert.False(t, status.ConfigApplied)
	assert.True(t, status.HasOverrides)
	assert.Equal(t, 1, status.TemplateCount)
}

func TestConfigurationService_RecomputeAffectedDevices(t *testing.T) {
	repo := newMockRepository()
	repo.addDevice(1)
	repo.addDevice(2)
	repo.addDevice(3)
	svc := NewConfigurationService(repo, Engine{}, nil)

	// Create template
	template := &ServiceConfigTemplate{Name: "Shared", Scope: "global"}
	_ = svc.CreateTemplate(template)

	// Assign to devices 1 and 2
	_ = svc.SetDeviceTemplates(1, []uint{template.ID})
	_ = svc.SetDeviceTemplates(2, []uint{template.ID})

	// Get affected devices
	affected, err := svc.GetAffectedDevices(template.ID)
	require.NoError(t, err)
	assert.Len(t, affected, 2)
	assert.Contains(t, affected, uint(1))
	assert.Contains(t, affected, uint(2))
	assert.NotContains(t, affected, uint(3))

	// Recompute affected
	count, err := svc.RecomputeAffectedDevices(template.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, count)
}

func TestConfigurationService_RepositoryErrors(t *testing.T) {
	repo := newMockRepository()
	svc := NewConfigurationService(repo, Engine{}, nil)

	// Test create error
	repo.createErr = errors.New("db error")
	err := svc.CreateTemplate(&ServiceConfigTemplate{Name: "T", Scope: "global"})
	assert.Error(t, err)
	repo.createErr = nil

	// Test get error
	repo.getErr = errors.New("db error")
	_, err = svc.GetTemplate(1)
	assert.Error(t, err)
	repo.getErr = nil
}
