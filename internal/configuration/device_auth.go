package configuration

import "encoding/json"

// NormalizeDeviceLogin moves the older "auth" pair of a settings document to the flat keys and
// removes it, so that a login is held once (ginsys/shelly-manager#1210). Beside a flat value the
// pair is only dropped: the flat keys are the ones in use. An "auth" that is no complete pair, such
// as the true or false of a Gen1 reading, stays.
func NormalizeDeviceLogin(settings map[string]any) {
	pair, _ := settings["auth"].(map[string]any)
	user, _ := pair["username"].(string)
	pass, _ := pair["password"].(string)
	if user == "" || pass == "" {
		return
	}
	unset := func(value any) bool { return value == nil || value == "" }
	if unset(settings["auth_user"]) && unset(settings["auth_pass"]) {
		settings["auth_enabled"], settings["auth_user"], settings["auth_pass"] = true, user, pass
	}
	delete(settings, "auth")
}

// NormalizeDeviceLoginText is NormalizeDeviceLogin for the Settings text of a record. A text with no
// pair to remove, or that is no JSON object, comes back as it is.
func NormalizeDeviceLoginText(settings string) string {
	var document map[string]any
	if json.Unmarshal([]byte(settings), &document) != nil || document["auth"] == nil {
		return settings
	}
	NormalizeDeviceLogin(document)
	if text, err := json.Marshal(document); err == nil && document["auth"] == nil {
		return string(text)
	}
	return settings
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
