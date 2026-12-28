package config

import (
	"os"
	"path/filepath"
	"testing"
)

func adminAuthConfig(auth, admin string, managed bool, enrolment string, origins ...string) *Config {
	c := managedConfig(managed, admin, "", "")
	c.Security.AdminAuth = auth
	c.Security.AgentEnrolment = enrolment
	c.Security.CORS.AllowedOrigins = origins
	return c
}

func TestValidateAdminAuth(t *testing.T) {
	for name, c := range map[string]struct {
		config   *Config
		testMode string
		want     []string // empty: the start goes on
	}{
		"key":               {config: adminAuthConfig(AdminAuthKey, "k3y-admin", false, "open")},
		"key without a key": {config: adminAuthConfig(AdminAuthKey, "", false, "open")},
		"key with a star":   {config: adminAuthConfig(AdminAuthKey, "k3y-admin", false, "open", "*")},
		"none":              {config: adminAuthConfig(AdminAuthNone, "", false, "open")},
		"none with origins": {config: adminAuthConfig(AdminAuthNone, "", false, "open", "https://ui.example.org", "http://localhost:5173")},
		"empty word":        {config: adminAuthConfig("", "", false, "open"), want: []string{"security.admin_auth", `"key"`, `"none"`}},
		"misspelled":        {config: adminAuthConfig("off", "", false, "open"), want: []string{"security.admin_auth", `"key"`, `"none"`}},
		// No refusal repeats the written value: it can be a key put in the wrong place.
		"a key as the word":     {config: adminAuthConfig("k3y-admin", "", false, "open"), want: []string{"security.admin_auth"}},
		"a key as an origin":    {config: adminAuthConfig(AdminAuthNone, "", false, "open", "https://a.example.org", "k3y-admin"), want: []string{"security.cors.allowed_origins entry 2"}},
		"other case":            {config: adminAuthConfig("None", "", false, "open"), want: []string{"security.admin_auth"}},
		"none with a key":       {config: adminAuthConfig(AdminAuthNone, "k3y-admin", false, "open"), want: []string{"security.admin_auth", "security.admin_api_key"}},
		"none with a blank key": {config: adminAuthConfig(AdminAuthNone, " ", false, "open"), want: []string{"security.admin_api_key"}},
		"none with a star":      {config: adminAuthConfig(AdminAuthNone, "", false, "open", "*"), want: []string{"security.cors.allowed_origins entry 1"}},
		"none with a path":      {config: adminAuthConfig(AdminAuthNone, "", false, "open", "https://ui.example.org/"), want: []string{"security.cors.allowed_origins"}},
		"none in test mode":     {config: adminAuthConfig(AdminAuthNone, "", false, "open"), testMode: "true", want: []string{"security.admin_auth", "SHELLY_SECURITY_VALIDATION_TEST_MODE"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", c.testMode)
			checkRefusal(t, c.config.ValidateAdminAuth(), c.want, "k3y-")
		})
	}
}

// Only the word "none" lifts the two checks that refuse an empty key.
func TestAdminAuthNone_LiftsTheEmptyKeyChecks(t *testing.T) {
	for _, auth := range []string{AdminAuthNone, AdminAuthKey, ""} {
		c := adminAuthConfig(auth, "", true, EnrolmentStrict)
		var want []string
		if auth != AdminAuthNone {
			want = []string{"security.managed_deployment", "security.admin_api_key", `"none"`}
		}
		t.Setenv("SHELLY_SECURITY_VALIDATION_TEST_MODE", "")
		checkRefusal(t, c.ValidateManagedDeployment(), want)
		if want != nil {
			want = []string{"security.agent_enrolment", "security.admin_api_key", `"none"`}
		}
		checkRefusal(t, c.ValidateAgentEnrolment(), want)
	}

	// Nothing else in them is lifted.
	c := adminAuthConfig(AdminAuthNone, "", true, "strikt")
	c.Security.MetricsAPIKey = " "
	checkRefusal(t, c.ValidateManagedDeployment(), []string{"security.metrics_api_key"})
	checkRefusal(t, c.ValidateAgentEnrolment(), []string{"security.agent_enrolment"})
}

func TestLoad_AdminAuth(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shelly-manager.yaml")
	if err := os.WriteFile(path, []byte("server:\n  port: 8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for value, want := range map[string]string{"": AdminAuthKey, "key": AdminAuthKey, "none": AdminAuthNone, "nope": "nope"} {
		t.Setenv("SHELLY_SECURITY_ADMIN_AUTH", value)
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		if cfg.Security.AdminAuth != want {
			t.Errorf("%q: admin_auth=%q, want %q", value, cfg.Security.AdminAuth, want)
		}
	}
}
