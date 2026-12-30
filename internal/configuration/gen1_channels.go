package configuration

import (
	"reflect"
	"slices"
)

// A Gen1 relay, input or light entry stands for the channel its id names, where the ids of the list
// all differ, the model has each of those channels and no entry after the first has id 0. Any other
// list is taken by place, and the refusal check then holds every id to its place and every place to
// the channels of the model. The rule on 0 is there because an id left out decodes as 0 and cannot
// be told from a stated 0.

// gen1RelayCount, gen1InputCount and gen1LightCount are how many channels of each list a model has.
// A count of 0 means no channel is addressed by id, as for a model that is not known here.
func gen1RelayCount(deviceType string) int {
	row, _ := gen1ActionTable(deviceType)
	return row.indexes
}

func gen1InputCount(deviceType string) int {
	switch {
	case deviceType == "SHIX3-1":
		return 3
	case inputsLiveInRelays(deviceType):
		return gen1RelayCount(deviceType)
	default:
		return 0
	}
}

func gen1LightCount(deviceType string) int {
	if hasColorWhiteChannels(deviceType) {
		return gen1RGBW2WhiteChannels
	}
	return 0
}

// gen1LightOutputs is how many lights a model has. gen1LightCount stays 0 for a model with one, so
// that its list is still taken by place.
func gen1LightOutputs(deviceType string) int {
	if count := gen1LightCount(deviceType); count > 0 || !(&Gen1Converter{}).hasLight(deviceType) {
		return count
	}
	return 1
}

// lacksChannel says that the model does not have the channel. A count of 0 says nothing of a model.
func lacksChannel(channel, count int) bool { return count > 0 && channel >= count }

// gen1Channels gives the channel of each entry of a list of relays, inputs or lights, in list order.
func gen1Channels(list any, count int) []int {
	ids, ok := channelIDs(reflect.ValueOf(list))
	laterZero := len(ids) > 1 && slices.Contains(ids[1:], 0)
	if !ok || laterZero || slices.ContainsFunc(ids, func(id int) bool { return id < 0 || id >= count }) {
		ids = make([]int, reflect.ValueOf(list).Len())
		for i := range ids {
			ids[i] = i
		}
	}
	return ids
}

// gen1ByChannel puts each converted entry at its channel. The converted document carries no id, so
// the place in it is the channel that apply writes; a channel no entry names gets an empty one,
// which holds no key and causes no write. entries must not be empty.
func gen1ByChannel(entries []map[string]interface{}, channels []int) []map[string]interface{} {
	placed := make([]map[string]interface{}, slices.Max(channels)+1)
	for i := range placed {
		placed[i] = map[string]interface{}{}
	}
	for i, channel := range channels {
		placed[channel] = entries[i]
	}
	return placed
}

// gen1InListOrder puts what the round trip read back, which is in channel order, into the order of
// the desired lists, so that each entry is compared with its own channel and a difference names the
// entry's place in the desired list.
func gen1InListOrder(back, desired *DeviceConfiguration, deviceType string) {
	if back.Relay != nil && desired.Relay != nil {
		back.Relay.Relays = pickChannels(back.Relay.Relays, gen1Channels(desired.Relay.Relays, gen1RelayCount(deviceType)))
	}
	if back.Input != nil && desired.Input != nil {
		back.Input.Inputs = pickChannels(back.Input.Inputs, gen1Channels(desired.Input.Inputs, gen1InputCount(deviceType)))
	}
	if back.Light != nil && desired.Light != nil {
		back.Light.Lights = pickChannels(back.Light.Lights, gen1Channels(desired.Light.Lights, gen1LightCount(deviceType)))
	}
}

func pickChannels[T any](read []T, channels []int) []T {
	picked := make([]T, 0, len(channels))
	for _, channel := range channels {
		if channel < len(read) {
			picked = append(picked, read[channel])
		}
	}
	return picked
}
