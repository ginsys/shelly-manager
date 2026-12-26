package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An imported Gen1 relay entry keeps its appliance type, schedule rules and max power per channel,
// and the appliance type is never taken for the relay name.
func TestTypedReadKeepsApplianceTypeScheduleRulesAndMaxPower(t *testing.T) {
	t.Run("relays array", func(t *testing.T) {
		typed, _ := readTyped(t, "SHSW-25", `{"name":"Porch","relays":[
			{"appliance_type":"Heater","schedule_rules":["0700-0123456-on","2200-0123456-off"],"max_power":1200},
			{"name":"Pump","appliance_type":"Pump","schedule_rules":[],"max_power":0}]}`)

		require.NotNil(t, typed.Relay)
		require.Len(t, typed.Relay.Relays, 2)
		first, second := typed.Relay.Relays[0], typed.Relay.Relays[1]

		assert.Nil(t, first.Name, "the appliance type is not a name")
		require.NotNil(t, first.ApplianceType)
		assert.Equal(t, "Heater", *first.ApplianceType)
		require.NotNil(t, first.ScheduleRules)
		assert.Equal(t, []string{"0700-0123456-on", "2200-0123456-off"}, *first.ScheduleRules)
		require.NotNil(t, first.MaxPower)
		assert.Equal(t, 1200, *first.MaxPower)

		require.NotNil(t, second.Name)
		assert.Equal(t, "Pump", *second.Name)
		require.NotNil(t, second.ApplianceType)
		assert.Equal(t, "Pump", *second.ApplianceType)
		require.NotNil(t, second.ScheduleRules, "an empty list is kept, it means no rules")
		assert.Empty(t, *second.ScheduleRules)
		require.NotNil(t, second.MaxPower)
		assert.Equal(t, 0, *second.MaxPower)
	})

	t.Run("an entry that states none of the three leaves them unset", func(t *testing.T) {
		typed, _ := readTyped(t, "SHSW-1", `{"name":"Porch","relays":[{"name":"Lamp"}]}`)

		require.NotNil(t, typed.Relay)
		require.Len(t, typed.Relay.Relays, 1)
		assert.Nil(t, typed.Relay.Relays[0].ApplianceType)
		assert.Nil(t, typed.Relay.Relays[0].ScheduleRules)
		assert.Nil(t, typed.Relay.Relays[0].MaxPower)
	})
}
