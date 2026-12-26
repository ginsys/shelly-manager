package api

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ginsys/shelly-manager/internal/configuration"
)

// notWhole lists the values an auto_on, auto_off or max_power read must treat as no value: a fraction,
// and a number no int holds exactly.
var notWhole = []struct {
	name  string
	value float64
}{
	{"fractional", 7.5},
	{"fractional below one", 0.5},
	{"out of range high", 1e300},
	{"out of range low", -1e300},
	{"one past the exact integers", 9007199254740992},
}

func intPtrValue(p *int) interface{} {
	if p == nil {
		return nil
	}
	return *p
}

// An imported relay's timers and max_power keep a whole number and drop a fraction, so a stored 7
// never stands for a device's 7.5.
func TestTypedRead_RelayNumbersReadAsWholeNumbersOnly(t *testing.T) {
	read := func(key string, v float64) interface{} {
		doc, err := json.Marshal(map[string]interface{}{"name": "Porch",
			"relays": []interface{}{map[string]interface{}{key: v}}})
		require.NoError(t, err)
		typed, _ := readTyped(t, "SHSW-25", string(doc))
		require.NotNil(t, typed.Relay)
		require.Len(t, typed.Relay.Relays, 1)
		channel := typed.Relay.Relays[0]
		return intPtrValue(map[string]*int{"auto_on": channel.AutoOn, "auto_off": channel.AutoOff,
			"max_power": channel.MaxPower}[key])
	}

	for _, key := range []string{"auto_on", "auto_off", "max_power"} {
		assert.Equal(t, 7, read(key, 7), key)
		assert.Equal(t, 0, read(key, 0), key)
		for _, tc := range notWhole {
			assert.Nil(t, read(key, tc.value), key+": "+tc.name)
		}
	}
}

// A normalized relay carries auto_on and auto_off as the device holds them: a fraction is no value (0),
// never its truncation, and the fraction stays visible to a comparison.
func TestNormalizeRawConfig_RelayAutoOnOffAndMaxPowerReadAsWholeNumbersOnly(t *testing.T) {
	n := NewConfigNormalizer()

	for _, key := range []string{"auto_on", "auto_off"} {
		t.Run(key, func(t *testing.T) {
			read := func(entry map[string]interface{}) int {
				got := n.NormalizeRawConfig(map[string]interface{}{"relays": []interface{}{entry}})
				require.NotNil(t, got.Relay)
				if key == "auto_on" {
					return got.Relay.AutoOn
				}
				return got.Relay.AutoOff
			}

			assert.Equal(t, 300, read(map[string]interface{}{key: float64(300)}))
			assert.Equal(t, 0, read(map[string]interface{}{key: float64(0)}))
			assert.Equal(t, 0, read(map[string]interface{}{"ison": true}))
			for _, tc := range notWhole {
				assert.Equal(t, 0, read(map[string]interface{}{key: tc.value}), tc.name)
			}
		})
	}

	t.Run("max_power", func(t *testing.T) {
		read := func(raw map[string]interface{}) (interface{}, interface{}) {
			got := n.NormalizeRawConfig(raw)
			return intPtrValue(got.Raw.MaxPower), got.Raw.Additional["max_power"]
		}

		whole, extra := read(map[string]interface{}{"max_power": float64(3500)})
		assert.Equal(t, 3500, whole)
		assert.Nil(t, extra)

		absent, extra := read(map[string]interface{}{})
		assert.Nil(t, absent)
		assert.Nil(t, extra)

		for _, tc := range notWhole {
			got, extra := read(map[string]interface{}{"max_power": tc.value})
			assert.Nil(t, got, tc.name)
			assert.Equal(t, tc.value, extra, tc.name+": the value stays in the raw remainder, so a comparison sees it")
		}
	})
}

// A relay timer that is not a whole number cannot be shown in NormalizedRelay (its zero means "disabled"),
// so it stays visible in the raw remainder under relay_<key>: a live 7.5 never compares equal to a stored 0.
func TestNormalizeRawConfig_RelayTimerNotWholeStaysVisible(t *testing.T) {
	n := NewConfigNormalizer()

	for _, key := range []string{"auto_on", "auto_off"} {
		t.Run(key, func(t *testing.T) {
			extraKey := "relay_" + key
			read := func(entry map[string]interface{}) (map[string]interface{}, bool) {
				got := n.NormalizeRawConfig(map[string]interface{}{"relays": []interface{}{entry}})
				v, present := got.Raw.Additional[extraKey]
				return map[string]interface{}{extraKey: v}, present
			}

			for _, tc := range notWhole {
				got, present := read(map[string]interface{}{key: tc.value})
				assert.True(t, present, tc.name+": the value is kept in the raw remainder")
				assert.Equal(t, tc.value, got[extraKey], tc.name)
			}

			_, present := read(map[string]interface{}{key: float64(300)})
			assert.False(t, present, "a whole number is shown in the relay only")
			_, present = read(map[string]interface{}{key: float64(0)})
			assert.False(t, present, "a whole zero is shown in the relay only")
			_, present = read(map[string]interface{}{"ison": true})
			assert.False(t, present, "an absent key adds nothing")
		})
	}
}

// The same holds for the normalized form of a stored typed configuration's raw document.
func TestNormalizeTypedConfig_RawMaxPowerReadsAsWholeNumberOnly(t *testing.T) {
	n := NewConfigNormalizer()
	read := func(raw map[string]interface{}) (interface{}, interface{}) {
		doc, err := json.Marshal(raw)
		require.NoError(t, err)
		got := n.NormalizeTypedConfig(&configuration.TypedConfiguration{Raw: doc})
		return intPtrValue(got.Raw.MaxPower), got.Raw.Additional["max_power"]
	}

	whole, extra := read(map[string]interface{}{"max_power": float64(3500)})
	assert.Equal(t, 3500, whole)
	assert.Nil(t, extra)

	absent, extra := read(map[string]interface{}{"name": "x"})
	assert.Nil(t, absent)
	assert.Nil(t, extra)

	for _, tc := range notWhole {
		got, extra := read(map[string]interface{}{"max_power": tc.value})
		assert.Nil(t, got, tc.name)
		assert.Equal(t, tc.value, extra, tc.name+": the value stays in the raw remainder, so a comparison sees it")
	}
}
