package deploytest

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func with(key string, value any) map[string]any { return map[string]any{key: value} }

// without drops a top-level parameter.
func without(params map[string]any, key string) map[string]any {
	delete(params, key)
	return params
}

// Every refusal of a wrong value, a wrong combination, a missing value or a misspelled name, with the
// message the administrator reads.
func TestRefusals(t *testing.T) {
	pg := func(extra map[string]any) map[string]any {
		return merge(externalPG, extra)
	}
	gateway := func(extra map[string]any) map[string]any {
		return minimal(gatewayRoute, with("exposure", merge(gatewayRoute["exposure"].(map[string]any), extra)))
	}
	// agent is an installation with the agent, one of its values replaced; nil leaves the value out.
	agent := func(key string, value any) map[string]any {
		values := merge(agentOn["agent"].(map[string]any), with(key, value))
		if value == nil {
			delete(values, key)
		}
		return minimal(agentOn, with("agent", values))
	}
	cases := []struct {
		params map[string]any
		want   string
	}{
		// the router: its Secret and its four settings, or none of them
		{minimal(with("routerSecret", "router")), "settings.router.url: required with routerSecret"},
		{minimal(with("settings", routerSettings("network")), with("routerSecret", "router")), "settings.router.network: required with routerSecret"},
		{minimal(with("settings", routerSettings("range_start")), with("routerSecret", "router")), "settings.router.range_start: required with routerSecret"},
		{minimal(with("settings", routerSettings("range_end")), with("routerSecret", "router")), "settings.router.range_end: required with routerSecret"},
		{minimal(with("settings", routerSettings(""))), "routerSecret: required with settings.router"},
		{minimal(with("settings", map[string]any{"router": map[string]any{}})), "routerSecret: required with settings.router"},
		{minimal(with("routerSecret", "a b"), with("settings", routerSettings(""))), "routerSecret: not a valid object name"},
		{minimal(with("settings", map[string]any{"router": map[string]any{"api_key": "x"}})), "settings.router.api_key: unknown parameter"},
		{minimal(with("settings", map[string]any{"router": map[string]any{"ca_file": "/x"}})), "settings.router.ca_file: unknown parameter"},
		{minimal(with("settings", map[string]any{"router": map[string]any{"url": 1}})), "settings.router.url: must be text"},
		// nothing that could hold a password reaches the settings file
		{minimal(with("routerSecret", "router"), with("settings", routerAt("https://user:pw@router.example.test"))), "settings.router.url: must be https://host or https://host:port"},
		{minimal(with("routerSecret", "router"), with("settings", routerAt("https://router.example.test/?key=k"))), "settings.router.url: must be https://host or https://host:port"},
		{minimal(with("routerSecret", "router"), with("settings", routerAt("http://router.example.test"))), "settings.router.url: must be https://host or https://host:port"},
		{minimal(with("routerSecret", "router"), with("settings", routerAt("https://admin:sample-password"))), "settings.router.url: must be https://host or https://host:port"},

		// misspelled names, at each level
		{minimal(with("replicass", 2)), "replicass: unknown parameter"},
		{minimal(db(map[string]any{"tpye": "sqlite"})), "database.tpye: unknown parameter"},
		{minimal(db(merge(inCluster, with("backup", map[string]any{"objectstore": "x"})))), "database.backup.objectstore: unknown parameter"},
		{gateway(with("gateway", map[string]any{"name": "g", "namespace": "g", "sectionname": "https"})), "exposure.gateway.sectionname: unknown parameter"},
		{minimal(with("settings", map[string]any{"security": map[string]any{"managed_deployment": false}})), "settings.security: unknown parameter"},
		{minimal(with("settings", map[string]any{"notifications": map[string]any{"webhooks": []any{}}})), "settings.notifications.webhooks: unknown parameter"},
		{minimal(with("settings", map[string]any{"notifications": map[string]any{"email": map[string]any{"smtp_password": "x"}}})), "settings.notifications.email.smtp_password: unknown parameter"},
		// keys no server code reads
		{minimal(with("opnsenseSecret", "opnsense")), "opnsenseSecret: unknown parameter"},
		{minimal(with("settings", map[string]any{"opnsense": map[string]any{"host": "fw"}})), "settings.opnsense: unknown parameter"},
		{minimal(with("settings", map[string]any{"discovery": map[string]any{"enabled": false}})), "settings.discovery.enabled: unknown parameter"},
		{minimal(with("settings", map[string]any{"discovery": map[string]any{"interval": 600}})), "settings.discovery.interval: unknown parameter"},
		{minimal(with("settings", map[string]any{"discovery": map[string]any{"enable_ssdp": false}})), "settings.discovery.enable_ssdp: unknown parameter"},
		{minimal(with("settings", map[string]any{"discovery": map[string]any{"concurrent_scans": 1}})), "settings.discovery.concurrent_scans: unknown parameter"},
		{minimal(with("settings", map[string]any{"notifications": map[string]any{"enabled": false}})), "settings.notifications.enabled: unknown parameter"},
		{minimal(with("settings", map[string]any{"notifications": map[string]any{"email": map[string]any{"tls": true}}})), "settings.notifications.email.tls: unknown parameter"},
		{minimal(with("settings", map[string]any{"notifications": map[string]any{"thresholds": map[string]any{"max_per_hour": 5}}})), "settings.notifications.thresholds: unknown parameter"},
		{minimal(with("resources", map[string]any{"server": map[string]any{"limit": map[string]any{}}})), "resources.server.limit: unknown parameter"},
		{minimal(with("database", "sqlite")), "database: must be a set of parameters"},
		// a dotted name written flat would pass as a known name and then be ignored
		{minimal(with("database.type", "postgresql")), "database.type: write each part of the name as its own level"},
		{minimal(with("settings", with("discovery.timeout", 5))), "settings.discovery.timeout: write each part of the name as its own level"},
		{minimal(with("resources", with("server.limits", map[string]any{}))), "resources.server.limits: write each part of the name as its own level"},

		// the Wi-Fi agent: what it needs, and what it takes
		{without(minimal(agentOn), "agentKeySecret"), "agentKeySecret: required with agent.enabled"},
		{without(minimal(agentOn), "internalTLSSecret"), "agent.enabled: needs internalTLSSecret"},
		{without(minimal(agentOn), "internalTLSCAConfigMap"), "agent.enabled: needs internalTLSCAConfigMap"},
		{agent("nodeSelector", nil), "agent.nodeSelector: required with agent.enabled"},
		{agent("nodeSelector", map[string]any{}), "agent.nodeSelector: required with agent.enabled"},
		{agent("nodeSelector", "pi"), "agent.nodeSelector: must be a set of node labels"},
		{agent("nodeSelector", map[string]any{"wifi": true}), "agent.nodeSelector: every value must be text"},
		{agent("interface", nil), "agent.interface: required with agent.enabled"},
		{agent("interface", "-a"), "agent.interface: not a network interface name"},
		{agent("interface", "wlan 1"), "agent.interface: not a network interface name"},
		{agent("interface", "a234567890123456"), "agent.interface: not a network interface name"},
		{agent("seedSecret", nil), "agent.seedSecret: required with agent.enabled"},
		{agent("seedSecret", "a b"), "agent.seedSecret: not a valid object name"},
		{agent("enabled", "yes"), "agent.enabled: must be true or false"},
		{agent("interfce", "wlan1"), "agent.interfce: unknown parameter"},
		{minimal(agentOn, with("images", map[string]any{"agent": "a b"})), "images.agent: not an image reference"},
		{minimal(agentOn, with("resources", map[string]any{"agent": "1"})), "resources.agent: must be a set of parameters"},
		{minimal(agentOn, with("resources", map[string]any{"agent": map[string]any{"limit": map[string]any{}}})), "resources.agent.limit: unknown parameter"},
		{minimal(agentOn, with("resources", map[string]any{"agent": map[string]any{"limits": "1"}})), "resources.agent.limits: must be a set of values"},

		// missing
		{without(minimal(), "adminKeySecret"), "adminKeySecret: required"},
		{without(minimal(), "encryptionKeySecret"), "encryptionKeySecret: required"},
		{minimal(with("encryptionKeySecret", "a b")), "encryptionKeySecret: not a valid object name"},
		{minimal(with("encryptionKeySecret", "")), "encryptionKeySecret: must not be empty"},
		{without(minimal(), "discovery"), "discovery.networks: required"},
		{minimal(db(map[string]any{"type": "postgresql", "passwordSecret": "pg"})), "database.host: required"},
		{minimal(db(map[string]any{"type": "postgresql", "host": "pg"})), "database.passwordSecret: required"},
		{minimal(db(map[string]any{"type": "mysql"})), "database.dsnSecret: required"},
		{without(minimal(gatewayRoute), "hostname"), "hostname: required with a route"},
		{without(minimal(gatewayRoute), "internalTLSSecret"), "internalTLSSecret: required with a route"},
		{without(minimal(gatewayRoute), "internalTLSCAConfigMap"), "internalTLSCAConfigMap: required with exposure.type httproute"},
		{gateway(with("gateway", map[string]any{"namespace": "g", "sectionName": "s"})), "exposure.gateway.name: required with exposure.type httproute"},
		{gateway(with("gateway", map[string]any{"name": "g", "sectionName": "s"})), "exposure.gateway.namespace: required with exposure.type httproute"},
		{gateway(with("gateway", map[string]any{"name": "g", "namespace": "g"})), "exposure.gateway.sectionName: required with exposure.type httproute"},
		{minimal(ingressRoute, with("exposure", map[string]any{"type": "ingress"})), "exposure.tlsSecret: required with exposure.type ingress"},
		{minimal(with("hostname", "shelly.example.org"), with("exposure", map[string]any{"type": "ingress", "tlsSecret": "t"})), "internalTLSSecret: required with a route"},

		// wrong values
		{minimal(with("replicas", 0)), "replicas: must be a whole number of 1 or more"},
		{minimal(with("replicas", "two")), "replicas: must be a whole number of 1 or more"},
		{minimal(with("stopped", "yes")), "stopped: must be true or false"},
		{minimal(db(map[string]any{"type": "mariadb"})), "database.type: must be sqlite, postgresql or mysql"},
		{minimal(db(map[string]any{"type": "postgresql", "provisioning": "create"})), "database.provisioning: must be external or in-cluster"},
		{minimal(db(pg(with("sslMode", "on")))), "database.sslMode: must be disable, allow, prefer, require, verify-ca or verify-full"},
		{minimal(db(pg(with("host", "user:pw@pg")))), "database.host: not a host name"},
		{minimal(db(pg(with("name", "a/b")))), "database.name: may hold letters, digits, _ and - only"},
		{minimal(db(pg(with("port", 70000)))), "database.port: not a port"},
		{minimal(db(pg(with("maxOpenConns", 1)))), "database.maxOpenConns: must be a whole number of 2 or more"},
		{minimal(db(merge(inCluster, with("instances", 0)))), "database.instances: must be a whole number of 1 or more"},
		{minimal(db(merge(inCluster, with("backup", map[string]any{"objectStore": "o", "schedule": "0 2 * * *"})))), "database.backup.schedule: must have six fields, seconds first"},
		{minimal(with("discovery", map[string]any{"networks": []any{"192.168.1.0/24,10.0.0.0/8"}})), "discovery.networks: 192.168.1.0/24,10.0.0.0/8 is not a network such as 192.168.1.0/24"},
		{minimal(with("discovery", map[string]any{"networks": "192.168.1.0/24"})), "discovery.networks: must be a list of networks"},
		{gateway(with("trustedProxies", []any{"gateway.local"})), "exposure.trustedProxies: gateway.local is not an address or a network"},
		{gateway(with("type", "route")), "exposure.type: must be none, httproute or ingress"},
		{minimal(gatewayRoute, with("hostname", "https://shelly.example.org")), "hostname: not a host name"},
		{minimal(with("adminKeySecret", "a b")), "adminKeySecret: not a valid object name"},
		{minimal(with("settings", map[string]any{"notifications": map[string]any{"email": map[string]any{"smtp_host": "u:p@mail"}}})), "settings.notifications.email.smtp_host: not a host name"},
		{minimal(with("settings", map[string]any{"logging": map[string]any{"level": "trace"}})), "settings.logging.level: must be debug, info, warn or error"},

		// wrong combinations
		{minimal(with("replicas", 2)), "replicas: SQLite supports exactly 1"},
		{minimal(db(map[string]any{"host": "pg"})), "database.host: only with database.type postgresql and provisioning external"},
		{minimal(db(merge(inCluster, with("host", "pg")))), "database.host: only with database.type postgresql and provisioning external"},
		{minimal(db(merge(mysql, with("passwordSecret", "p")))), "database.passwordSecret: only with database.type postgresql and provisioning external"},
		{minimal(db(merge(mysql, with("provisioning", "in-cluster")))), "database.provisioning: MySQL must be external"},
		{minimal(db(map[string]any{"provisioning": "in-cluster"})), "database.provisioning: not with SQLite"},
		{minimal(db(pg(with("dsnSecret", "d")))), "database.dsnSecret: only with database.type mysql"},
		{minimal(db(map[string]any{"maxOpenConns": 4})), "database.maxOpenConns: not with SQLite"},
		{minimal(db(pg(with("instances", 3)))), "database.instances: only with provisioning in-cluster"},
		{minimal(db(pg(with("backup", map[string]any{"objectStore": "o", "schedule": "0 0 2 * * *"})))), "database.backup: only with provisioning in-cluster"},
		{minimal(db(merge(inCluster, with("backup", map[string]any{"objectStore": "o"})))), "database.backup: give objectStore and schedule, or neither"},
		{minimal(db(mysql), with("storage", map[string]any{"size": "1Gi"})), "storage: only with database.type sqlite"},
		{minimal(with("caBundleSecret", "ca")), "caBundleSecret: only with an external PostgreSQL"},
		{minimal(with("internalTLSCAConfigMap", "ca")), "internalTLSCAConfigMap: only with internalTLSSecret"},
		{minimal(with("internalTLSSecret", "pod-tls"), with("internalTLSCAConfigMap", "pod-ca")), "internalTLSCAConfigMap: only with exposure.type httproute, metrics.serviceMonitor or agent"},
		{minimal(db(with("provisioning", "external"))), "database.provisioning: not with SQLite"},
		{minimal(with("images", map[string]any{"postgres": "pg:16"})), "images.postgres: only with provisioning in-cluster"},
		{minimal(db(externalPG), with("images", map[string]any{"postgres": "pg:16"})), "images.postgres: only with provisioning in-cluster"},
		// addresses and prefixes the server cannot parse
		{minimal(with("discovery", map[string]any{"networks": []any{"192.168.1.0/33"}})), "discovery.networks: 192.168.1.0/33 is not a network such as 192.168.1.0/24"},
		{minimal(with("discovery", map[string]any{"networks": []any{"192.168.300.0/24"}})), "discovery.networks: 192.168.300.0/24 is not a network such as 192.168.1.0/24"},
		{minimal(with("discovery", map[string]any{"networks": []any{"192.168.01.0/24"}})), "discovery.networks: 192.168.01.0/24 is not a network such as 192.168.1.0/24"},
		{minimal(with("discovery", map[string]any{"networks": []any{"fd00::/129"}})), "discovery.networks: fd00::/129 is not a network such as 192.168.1.0/24"},
		{gateway(with("trustedProxies", []any{"999.1.1.1"})), "exposure.trustedProxies: 999.1.1.1 is not an address or a network"},
		{gateway(with("trustedProxies", []any{"fd00::1::2"})), "exposure.trustedProxies: fd00::1::2 is not an address or a network"},
		{gateway(with("trustedProxies", []any{"1:2:3:4::5:6:7:8"})), "exposure.trustedProxies: 1:2:3:4::5:6:7:8 is not an address or a network"},
		{gateway(with("trustedProxies", []any{"1:2:3::4:5:6:7:8/64"})), "exposure.trustedProxies: 1:2:3::4:5:6:7:8/64 is not an address or a network"},
		// the scanner builds its addresses without the brackets IPv6 needs
		{minimal(with("discovery", map[string]any{"networks": []any{"fd00::/64"}})), "discovery.networks: fd00::/64 is not a network such as 192.168.1.0/24"},
		// a CA the TLS mode never uses
		{minimal(db(pg(with("sslMode", "disable"))), with("caBundleSecret", "ca")), "caBundleSecret: not with database.sslMode disable"},
		{minimal(db(pg(with("sslMode", "allow"))), with("caBundleSecret", "ca")), "caBundleSecret: not with database.sslMode allow"},
		{minimal(db(pg(with("sslMode", "prefer"))), with("caBundleSecret", "ca")), "caBundleSecret: not with database.sslMode prefer"},
		// values inside a set
		{minimal(gatewayRoute, with("exposure", map[string]any{"type": "ingress", "tlsSecret": "t", "annotations": map[string]any{"a": true}})), "exposure.annotations: every value must be text"},
		{minimal(with("resources", map[string]any{"server": map[string]any{"limits": "1"}})), "resources.server.limits: must be a set of values"},
		{minimal(with("settings", map[string]any{"notifications": map[string]any{"email": map[string]any{"smtp_host": 123}}})), "settings.notifications.email.smtp_host: must be text"},
		{minimal(with("exposure", map[string]any{"gateway": map[string]any{"name": "g"}})), "exposure.gateway: only with exposure.type httproute"},
		{minimal(with("exposure", map[string]any{"tlsSecret": "t"})), "exposure.tlsSecret: only with exposure.type ingress"},
		{gateway(with("ingressClassName", "nginx")), "exposure.ingressClassName: only with exposure.type ingress"},
		{minimal(with("exposure", map[string]any{"trustedProxies": []any{"10.0.0.1"}})), "exposure.trustedProxies: only with a route"},
		{minimal(with("metrics", map[string]any{"serviceMonitor": true})), "metrics.serviceMonitor: needs metrics.keySecret"},
		{minimal(ingressRoute, metricsOn), "metrics.serviceMonitor: with internalTLSSecret it needs internalTLSCAConfigMap"},
	}
	for _, c := range cases {
		t.Run(c.want, func(t *testing.T) {
			said := strings.TrimSpace(Refusal(t, c.params))
			assert.True(t, strings.HasSuffix(said, "error calling fail: "+c.want), "got: %s", said)
		})
	}
}

// Every key settings accepts is one the server reads: a registered name is no proof. Each row names the
// file and the expression that reads the key, so a new key needs a reader here.
func TestSettingsKeysHaveAReader(t *testing.T) {
	readers := map[string][2]string{
		"settings.discovery.timeout":                {"internal/service/page_settings.go", "Config.Discovery.Timeout"},
		"settings.discovery.automatic":              {"internal/service/search.go", "Config.Discovery.Automatic"},
		"settings.logging.level":                    {"cmd/shelly-manager/main.go", "cfg.Logging.Level"},
		"settings.logging.format":                   {"cmd/shelly-manager/main.go", "cfg.Logging.Format"},
		"settings.drift.scheduler_enabled":          {"cmd/shelly-manager/drift_scheduler.go", "cfg.Drift.SchedulerEnabled"},
		"settings.router.url":                       {"internal/router/router.go", "s.URL"},
		"settings.router.network":                   {"internal/router/router.go", "s.Network"},
		"settings.router.range_start":               {"internal/router/router.go", "s.RangeStart"},
		"settings.router.range_end":                 {"internal/router/router.go", "s.RangeEnd"},
		"settings.notifications.email.smtp_host":    {"cmd/shelly-manager/main.go", "cfg.Notifications.Email.SMTPHost"},
		"settings.notifications.email.smtp_port":    {"cmd/shelly-manager/main.go", "cfg.Notifications.Email.SMTPPort"},
		"settings.notifications.email.smtp_user":    {"cmd/shelly-manager/main.go", "cfg.Notifications.Email.SMTPUser"},
		"settings.notifications.email.from_address": {"cmd/shelly-manager/main.go", "cfg.Notifications.Email.FromAddress"},
	}

	rs, err := os.ReadFile(filepath.Join(Dir(), "install", "resourceset.yaml"))
	require.NoError(t, err)
	m := regexp.MustCompile(`(?s)\$settingKinds := dict(.*?)>>`).FindSubmatch(rs)
	require.NotNil(t, m, "resourceset.yaml has no $settingKinds dict")
	var accepted []string
	for _, pair := range regexp.MustCompile(`"([^"]+)" "[^"]+"`).FindAllStringSubmatch(string(m[1]), -1) {
		accepted = append(accepted, pair[1])
	}
	slices.Sort(accepted)
	assert.Equal(t, slices.Sorted(maps.Keys(readers)), accepted)

	for key, reader := range readers {
		source, err := os.ReadFile(filepath.Join(Dir(), "..", "..", filepath.FromSlash(reader[0])))
		require.NoError(t, err)
		assert.Contains(t, string(source), reader[1], "%s has lost its reader", key)
	}
}

// A parameter that holds text takes text only: a number as a host name renders as "%!s(int64=123)", and
// "true" as a Secret name renders as a YAML boolean. Every name of the design's table is here or listed
// as holding something else.
func TestTextParametersTakeTextOnly(t *testing.T) {
	notText := []string{
		"replicas", "stopped", "database.port", "database.maxOpenConns", "database.instances", "discovery.networks",
		"discovery.mdns", "exposure.annotations", "exposure.trustedProxies", "metrics.serviceMonitor", "settings",
		"source.verify", "resources.server", "resources.agent",
		"agent.enabled", "agent.nodeSelector", "agentPort.enabled", "agentPort.annotations",
	}
	for _, name := range tableNames(t) {
		if slices.Contains(notText, name) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			for _, value := range []any{true, 123, []any{"a"}, map[string]any{"a": "b"}, ""} {
				levels := strings.Split(name, ".")
				for i := len(levels) - 1; i > 0; i-- {
					value = map[string]any{levels[i]: value}
				}
				want := "must be text"
				if nested(value) == "" {
					want = "must not be empty"
				}
				said := strings.TrimSpace(Refusal(t, minimal(with(levels[0], value))))
				assert.True(t, strings.HasSuffix(said, "error calling fail: "+name+": "+want), "%v got: %s", value, said)
			}
		})
	}
}

// These have a default, which must not stand in for a wrong value. An empty YAML value reads as not set.
func TestWrongValuesAreNotTakenAsNotSet(t *testing.T) {
	cases := []struct {
		name, want string
		params     func(value any) map[string]any
	}{
		{"exposure.trustedProxies", "must be a list of addresses", func(v any) map[string]any {
			return ingressWith("trustedProxies", v)
		}},
		{"exposure.annotations", "must be a set of annotations", func(v any) map[string]any {
			return ingressWith("annotations", v)
		}},
		{"resources.server", "must be a set of parameters", func(v any) map[string]any {
			return minimal(with("resources", map[string]any{"server": v}))
		}},
		{"resources.agent", "must be a set of parameters", func(v any) map[string]any {
			return minimal(with("resources", map[string]any{"agent": v}))
		}},
		{"agent.nodeSelector", "must be a set of node labels", func(v any) map[string]any {
			return minimal(with("agent", map[string]any{"nodeSelector": v}))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, value := range []any{false, 0, ""} {
				said := strings.TrimSpace(Refusal(t, c.params(value)))
				assert.True(t, strings.HasSuffix(said, "error calling fail: "+c.name+": "+c.want), "%#v got: %s", value, said)
			}
			Render(t, c.params(nil))
		})
	}
}

// ingressWith is a smallest installation behind an Ingress, with one more exposure parameter.
func ingressWith(key string, value any) map[string]any {
	return minimal(map[string]any{
		"hostname":          "shelly.example.org",
		"internalTLSSecret": "pod-tls",
		"exposure":          map[string]any{"type": "ingress", "tlsSecret": "tls", key: value},
	})
}

// routerSettings are the router's four settings, but the one named.
func routerSettings(leftOut string) map[string]any {
	router := map[string]any{"url": "https://router.example.test", "network": "192.0.2.0/24", "range_start": "192.0.2.10", "range_end": "192.0.2.20"}
	delete(router, leftOut)
	return map[string]any{"router": router}
}

// routerAt are the router's settings with another address of the router.
func routerAt(url string) map[string]any {
	settings := routerSettings("")
	settings["router"].(map[string]any)["url"] = url
	return settings
}

// nested is the value at the end of a chain of one-key maps.
func nested(value any) any {
	for {
		m, ok := value.(map[string]any)
		if !ok || len(m) != 1 {
			return value
		}
		for _, v := range m {
			value = v
		}
	}
}

func merge(base, extra map[string]any) map[string]any {
	out := map[string]any{}
	for _, m := range []map[string]any{base, extra} {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

var code = regexp.MustCompile("`([^`]+)`")

// tableNames are the parameter names of the table in the parameter guide. A name without a dot after a
// dotted one in the same cell shares its prefix: "`database.host`, `port`".
func tableNames(t *testing.T) []string {
	t.Helper()
	_, section, found := strings.Cut(guide(t, "kubernetes-parameters.md"), "\n## All parameters\n")
	require.True(t, found)
	section, _, found = strings.Cut(section, "\n## ")
	require.True(t, found)
	var names []string
	for _, line := range strings.Split(section, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 4 {
			continue
		}
		prefix := ""
		for i, m := range code.FindAllStringSubmatch(cells[1], -1) {
			name := m[1]
			if dot := strings.LastIndex(name, "."); i == 0 && dot >= 0 {
				prefix = name[:dot+1]
			} else if dot < 0 {
				name = prefix + name
			}
			names = append(names, name)
		}
	}
	return names
}

// The template holds the list of names, because Flux has none; it must be the parameter guide's table.
func TestParameterNamesAreTheGuideTable(t *testing.T) {
	rs, err := os.ReadFile(filepath.Join(Dir(), "install", "resourceset.yaml"))
	require.NoError(t, err)
	m := regexp.MustCompile(`(?s)\$params := list(.*?)>>`).FindSubmatch(rs)
	require.NotNil(t, m, "resourceset.yaml has no $params list")
	var listed []string
	for _, name := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(string(m[1]), -1) {
		listed = append(listed, name[1])
	}
	want := tableNames(t)
	require.Greater(t, len(want), 40, "read too few names from the table; the reader is broken")
	slices.Sort(listed)
	slices.Sort(want)
	assert.Equal(t, want, listed)
}
