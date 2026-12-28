package config

import (
	"os"
	"path/filepath"
	"testing"
)

func agentPortConfig(port int, admin, agent, auth, enrolment string) *Config {
	c := managedConfig(false, admin, agent, "")
	c.Server.Port, c.Server.AgentPort = 8080, port
	c.Security.AdminAuth, c.Security.AgentEnrolment = auth, enrolment
	return c
}

func TestValidateAgentPort(t *testing.T) {
	for name, c := range map[string]struct {
		config *Config
		want   []string // empty: the start goes on
	}{
		// Without a port nothing is checked: a server that starts today keeps starting.
		"no port":                  {config: agentPortConfig(0, "k3y-admin", "", AdminAuthKey, "open")},
		"no port, equal keys":      {config: agentPortConfig(0, "k3y-same", "k3y-same", AdminAuthKey, "open")},
		"no port, none, open":      {config: agentPortConfig(0, "", "", AdminAuthNone, "open")},
		"port":                     {config: agentPortConfig(8081, "k3y-admin", "k3y-agent", AdminAuthKey, "open")},
		"port, no admin key set":   {config: agentPortConfig(8081, "", "k3y-agent", AdminAuthKey, "open")},
		"port, none, strict":       {config: agentPortConfig(8081, "", "k3y-agent", AdminAuthNone, "strict")},
		"port too high":            {config: agentPortConfig(65536, "k3y-admin", "k3y-agent", AdminAuthKey, "open"), want: []string{"server.agent_port", "65535"}},
		"port below zero":          {config: agentPortConfig(-1, "k3y-admin", "k3y-agent", AdminAuthKey, "open"), want: []string{"server.agent_port", "65535"}},
		"the server's port":        {config: agentPortConfig(8080, "k3y-admin", "k3y-agent", AdminAuthKey, "open"), want: []string{"server.agent_port", "server.port"}},
		"no agent key":             {config: agentPortConfig(8081, "k3y-admin", "", AdminAuthKey, "open"), want: []string{"server.agent_port", "security.agent_api_key"}},
		"a blank agent key":        {config: agentPortConfig(8081, "k3y-admin", "  ", AdminAuthKey, "open"), want: []string{"server.agent_port", "security.agent_api_key"}},
		"an agent key with a CR":   {config: agentPortConfig(8081, "k3y-admin", "k3y-agent\r", AdminAuthKey, "open"), want: []string{"server.agent_port", "security.agent_api_key", "control character"}},
		"an agent key with blanks": {config: agentPortConfig(8081, "k3y-admin", " k3y-agent", AdminAuthKey, "open"), want: []string{"security.agent_api_key", "starts or ends with a blank"}},
		"the admin key":            {config: agentPortConfig(8081, "k3y-same", "k3y-same", AdminAuthKey, "open"), want: []string{"security.agent_api_key", "security.admin_api_key"}},
		"none, open":               {config: agentPortConfig(8081, "", "k3y-agent", AdminAuthNone, "open"), want: []string{"server.agent_port", "security.admin_auth", "security.agent_enrolment", `"strict"`}},
	} {
		t.Run(name, func(t *testing.T) {
			checkRefusal(t, c.config.ValidateAgentPort(), c.want, "k3y-")
		})
	}
}

// A key wired to the wrong variable must not reach the log through the start message.
func TestEnrolmentRefusalsQuoteNoValue(t *testing.T) {
	const misplaced = "k3y-in-the-wrong-place"
	c := agentPortConfig(0, "k3y-admin", "k3y-agent", AdminAuthKey, misplaced)
	checkRefusal(t, c.ValidateAgentEnrolment(), []string{"security.agent_enrolment", `"open"`, `"strict"`}, "k3y-")
	c.Provisioning.Enrolment = misplaced
	checkRefusal(t, c.ValidateProvisioningEnrolment(), []string{"provisioning.enrolment", `"open"`, `"strict"`}, "k3y-")
}

func TestLoad_AgentPortFromTheEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shelly-manager.yaml")
	if err := os.WriteFile(path, []byte("logging:\n  level: info\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELLY_SERVER_AGENT_PORT", "8081")
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.AgentPort != 8081 {
		t.Errorf("server.agent_port is %d, want 8081", c.Server.AgentPort)
	}
}
