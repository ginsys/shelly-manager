package sync

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// LostPlace is one line of the list of passwords to enter again: what of one record has to be typed,
// on the page that Kind and ID name.
type LostPlace struct {
	Kind    string   `json:"kind"` // device_login, device_settings, template or channel
	ID      uint     `json:"id"`
	Name    string   `json:"name"`
	Missing []string `json:"missing"`
	// Fields are the places of Missing as they are stored, such as wifi.password: a form finds its
	// own boxes by them.
	Fields []string `json:"fields"`
}

// lostWords names a place of a column as a person knows it. A place without a word keeps its path.
var lostWords = map[string]string{
	"login password":        "login password",
	"auth_pass":             "login password",
	"auth_user":             "login user name",
	"auth.password":         "login password",
	"auth.username":         "login user name",
	"auth.pass":             "login password",
	"auth.user":             "login user name",
	"wifi.password":         "Wi-Fi password",
	"network.wifi.sta.pass": "Wi-Fi password",
	"wifi.ap.pass":          "access point password",
	"wifi.ap.key":           "access point password",
	"network.wifi.ap.pass":  "access point password",
	"mqtt.pass":             "MQTT password",
	"mqtt.user":             "MQTT user name",
	"mqtt.server":           "MQTT server",
	"actions.secret_urls":   "action address",
	"actions.urls":          "action address",
	"url":                   "address",
	"webhook_url":           "address",
	"recipients":            "address",
	"secret":                "signing secret",
	"headers":               "request headers",
}

// listNumber is the number by which a path names an entry of a list. The words for a place are without it.
var listNumber = regexp.MustCompile(`\.[0-9]+\b`)

// loginPlaces are the places of the settings that saving a login replaces.
var loginPlaces = map[string]bool{
	"login password": true, "auth_pass": true, "auth_user": true, "auth.password": true, "auth.username": true,
}

// lostRow is what the list reads of a row. A column that a table does not have stays "".
type lostRow struct {
	ID        uint
	Name      string
	MAC       string
	IP        string
	Settings  string
	Overrides string
	Config    string
}

// LostPlaces names each place that holds the mark of a lost password and that a page can type again.
// The mark is stored readable beside sealed values, so no value is opened and no key is needed.
// Not named: what no page changes (the variables of a template), what the next read of a device
// replaces (its stored configuration), what a save computes again (its desired configuration), and
// history.
func LostPlaces(ctx context.Context, db *gorm.DB) ([]LostPlace, error) {
	db = db.WithContext(ctx)
	var devices, templates, channels []lostRow
	// The rows are searched here: SQLite holds some of these texts as bytes, which LIKE does not match.
	for _, read := range []struct {
		table, columns string
		into           *[]lostRow
	}{
		{"devices", "id, name, mac, ip, settings, overrides", &devices},
		{"config_templates", "id, name, config", &templates},
		{"notification_channels", "id, name, config", &channels},
	} {
		if err := db.Table(read.table).Select(read.columns).Scan(read.into).Error; err != nil {
			return nil, fmt.Errorf("read %s: %w", read.table, err)
		}
	}
	list := []LostPlace{}
	add := func(kind string, id uint, name string, places map[string]bool) {
		words := map[string]bool{}
		for place := range places {
			place = listNumber.ReplaceAllString(place, "")
			if word, ok := lostWords[strings.ToLower(place)]; ok {
				place = word
			}
			words[place] = true
		}
		if len(words) > 0 {
			list = append(list, LostPlace{Kind: kind, ID: id, Name: name, Missing: slices.Sorted(maps.Keys(words)),
				Fields: slices.Sorted(maps.Keys(places))})
		}
	}
	// A device is shown, and so sorted, by its name and what tells it apart.
	for i, d := range devices {
		mac := d.MAC
		if mac == "" {
			mac = d.IP
		}
		devices[i].Name = knownAs(d.Name, mac)
	}
	sortByName(devices)
	sortByName(templates)
	sortByName(channels)
	for _, d := range devices {
		// The rest of the settings is what the device said about itself: only the login is typed, flat or
		// as the "auth" pair that older versions wrote.
		login := markedIn("settings", d.Settings)
		maps.DeleteFunc(login, func(place string, _ bool) bool { return !loginPlaces[strings.ToLower(place)] })
		add("device_login", d.ID, d.Name, login)
		add("device_settings", d.ID, d.Name, markedIn("overrides", d.Overrides))
	}
	for _, t := range templates {
		add("template", t.ID, t.Name, markedIn("config", t.Config))
	}
	for _, c := range channels {
		add("channel", c.ID, c.Name, markedIn("config", c.Config))
	}
	return list, nil
}

// sortByName orders rows by their name without regard to capitals, then by id. The databases order
// text each in their own way, so no query does this.
func sortByName(rows []lostRow) {
	slices.SortFunc(rows, func(a, b lostRow) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
}

// markedIn is markedPlaces of the text of a column, which names the column where it is no JSON.
func markedIn(column, text string) map[string]bool {
	places := map[string]bool{}
	if !strings.Contains(text, seal.Lost) {
		return places
	}
	if value, ok := redact.DecodeJSON([]byte(text)); ok {
		markedPlaces("", column, value, places, true)
	} else {
		places[column] = true
	}
	return places
}
