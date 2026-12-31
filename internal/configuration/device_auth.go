package configuration

import (
	"encoding/json"
	"strings"
)

// RemoveOlderPair removes the user name and password of the older "auth" pair, and "auth" itself
// when nothing is left in it. The true or false of a Gen1 reading is no pair and stays. It reports
// whether it changed the document.
func RemoveOlderPair(settings map[string]any) bool {
	changed := false
	// The client builders read all of these names in any case.
	for key, value := range settings {
		pair, ok := value.(map[string]any)
		if !ok || !strings.EqualFold(key, "auth") {
			continue
		}
		before := len(pair)
		for name := range pair {
			if strings.EqualFold(name, "username") || strings.EqualFold(name, "password") {
				delete(pair, name)
			}
		}
		changed = changed || len(pair) == 0 || len(pair) != before
		if len(pair) == 0 {
			delete(settings, key)
		}
	}
	return changed
}

// DropOlderLogin removes the older pair beside a complete flat login, which is the one in use, so
// that a login is held once (ginsys/shelly-manager#1210). Without one, the pair stays.
func DropOlderLogin(settings map[string]any) bool {
	user, _ := settings["auth_user"].(string)
	pass, _ := settings["auth_pass"].(string)
	return user != "" && pass != "" && RemoveOlderPair(settings)
}

// LegacyDeviceAuth returns the device credentials that an older UpdateDeviceAuth stored as
// settings.auth.{username,password}, a shape no client builder read. It reports ok only when the
// settings hold a complete legacy pair and no flat auth_user or auth_pass value, so credentials
// saved in the current shape always win. Discovery writes empty auth_user and auth_pass keys, so
// an empty flat value does not count as set.
func LegacyDeviceAuth(settings string) (user, pass string, ok bool) {
	if settings == "" {
		return "", "", false
	}
	var flat struct {
		AuthUser string          `json:"auth_user"`
		AuthPass string          `json:"auth_pass"`
		Auth     json.RawMessage `json:"auth"`
	}
	if err := json.Unmarshal([]byte(settings), &flat); err != nil {
		return "", "", false
	}
	if flat.AuthUser != "" || flat.AuthPass != "" || len(flat.Auth) == 0 {
		return "", "", false
	}
	var legacy struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	// Discovery stores "auth" as a boolean; that is not a credential pair.
	if err := json.Unmarshal(flat.Auth, &legacy); err != nil {
		return "", "", false
	}
	if legacy.Username == "" || legacy.Password == "" {
		return "", "", false
	}
	return legacy.Username, legacy.Password, true
}
