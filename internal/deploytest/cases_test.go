package deploytest

import "maps"

// The smallest installation, and what a route needs.
func minimal(extra ...map[string]any) map[string]any {
	params := map[string]any{
		"adminKeySecret":      "keys",
		"encryptionKeySecret": "encryption",
		"discovery":           map[string]any{"networks": []any{"192.168.1.0/24", "10.20.0.0/16"}},
	}
	for _, e := range extra {
		maps.Copy(params, e)
	}
	return params
}

func db(kv map[string]any) map[string]any { return map[string]any{"database": kv} }

var (
	externalPG = map[string]any{"type": "postgresql", "host": "pg.example.org", "passwordSecret": "pg"}
	inCluster  = map[string]any{"type": "postgresql", "provisioning": "in-cluster"}
	mysql      = map[string]any{"type": "mysql", "dsnSecret": "mysql"}

	gatewayRoute = map[string]any{
		"hostname":               "shelly.example.org",
		"internalTLSSecret":      "pod-tls",
		"internalTLSCAConfigMap": "pod-ca",
		"exposure": map[string]any{
			"type":    "httproute",
			"gateway": map[string]any{"name": "internal", "namespace": "gateway", "sectionName": "https"},
		},
	}
	ingressRoute = map[string]any{
		"hostname":          "shelly.example.org",
		"internalTLSSecret": "pod-tls",
		"exposure": map[string]any{
			"type": "ingress", "tlsSecret": "public-tls", "ingressClassName": "nginx",
			"annotations": map[string]any{"nginx.ingress.kubernetes.io/backend-protocol": "HTTPS"},
		},
	}
	metricsOn = map[string]any{"metrics": map[string]any{"keySecret": "metrics", "serviceMonitor": true}}
	// agentOn is what the Wi-Fi agent in the cluster needs.
	agentOn = map[string]any{
		"internalTLSSecret":      "pod-tls",
		"internalTLSCAConfigMap": "pod-ca",
		"agentKeySecret":         "agent-key",
		"agent": map[string]any{
			"enabled": true, "nodeSelector": map[string]any{"kubernetes.io/hostname": "pi"},
			"interface": "wlan1", "seedSecret": "agent-seed",
		},
	}
)

// installation is one accepted set of parameters and what it must render.
type installation struct {
	name     string
	params   map[string]any
	parts    []string // the Flux Kustomizations, without the "shelly-manager-" prefix
	replicas int
	strategy string
	volume   string // what /data is: "claim" or "temporary"
	pdb      bool
	monitor  bool
}

const (
	recreate = "Recreate"
	rolling  = "RollingUpdate"
)

func installations() []installation {
	everything := minimal(db(map[string]any{
		"type": "postgresql", "provisioning": "in-cluster", "instances": 3, "maxOpenConns": 4,
		"storage": map[string]any{"size": "20Gi", "class": "fast"},
		"backup":  map[string]any{"objectStore": "backups", "schedule": "0 0 2 * * *"},
	}), ingressRoute, map[string]any{
		"replicas":        3,
		"imagePullSecret": "registry",
		"images": map[string]any{
			"server":   "registry.local/sm@sha256:1111111111111111111111111111111111111111111111111111111111111111",
			"postgres": "registry.local/pg:16",
		},
		"source":    map[string]any{"url": "oci://registry.local/sm/deploy", "verify": false},
		"resources": map[string]any{"server": map[string]any{"limits": map[string]any{"memory": "1Gi"}}},
	})
	// The ingress route with TLS has no CA ConfigMap, so no ServiceMonitor goes with it.
	integrations := minimal(map[string]any{
		"agentKeySecret": "agent", "smtpSecret": "smtp", "routerSecret": "router",
		"settings": map[string]any{
			"router":    routerSettings("")["router"],
			"discovery": map[string]any{"timeout": 5, "automatic": false},
			"logging":   map[string]any{"level": "debug", "format": "json"},
			"drift":     map[string]any{"scheduler_enabled": true},
			"notifications": map[string]any{
				"email": map[string]any{"smtp_host": "mail.example.org", "smtp_port": 587, "smtp_user": "shelly", "from_address": "shelly@example.org"},
			},
		},
	})
	privateCA := map[string]any{"caBundleSecret": "pg-ca"}

	return []installation{
		{"sqlite, the smallest", minimal(), []string{"app", "storage"}, 1, recreate, "claim", false, false},
		{"sqlite, stopped", minimal(map[string]any{"stopped": true}), []string{"app", "storage"}, 0, recreate, "claim", false, false},
		{"sqlite, gateway and metrics", minimal(gatewayRoute, metricsOn, map[string]any{
			"exposure": map[string]any{
				"type":           "httproute",
				"gateway":        map[string]any{"name": "internal", "namespace": "gateway", "sectionName": "https"},
				"trustedProxies": []any{"10.0.0.0/8", "192.0.2.1", "255.255.255.255/32", "fd00::/8", "2001:db8::1", "::1", "2001:db8:0:0:0:0:0:1/128", "1:2:3:4:5:6:7::"},
			},
			"storage": map[string]any{"size": "5Gi", "class": "local"},
		}), []string{"app", "route", "storage"}, 1, recreate, "claim", false, true},
		{"sqlite, metrics without a route", minimal(metricsOn), []string{"app", "storage"}, 1, recreate, "claim", false, true},
		{"postgresql, external with a private CA", minimal(db(externalPG), privateCA), []string{"app"}, 1, rolling, "temporary", false, false},
		{"postgresql, external, 3 pods, gateway", minimal(db(externalPG), gatewayRoute, metricsOn, map[string]any{"replicas": 3}), []string{"app", "route"}, 3, rolling, "temporary", true, true},
		{"postgresql, created, 1 pod", minimal(db(inCluster)), []string{"app", "database"}, 1, rolling, "temporary", false, false},
		{"postgresql, created, everything", everything, []string{"app", "database", "route"}, 3, rolling, "temporary", true, false},
		{"mysql, 1 pod", minimal(db(mysql)), []string{"app"}, 1, rolling, "temporary", false, false},
		{"mysql, 3 pods, stopped", minimal(db(mysql), map[string]any{"replicas": 3, "stopped": true}), []string{"app"}, 0, rolling, "temporary", false, false},
		{"agent key and integrations", integrations, []string{"app", "storage"}, 1, recreate, "claim", false, false},
		{"sqlite, an agent", minimal(agentOn), []string{"agent", "app", "storage"}, 1, recreate, "claim", false, false},
		{"postgresql, stopped, gateway and an agent", minimal(db(externalPG), gatewayRoute, agentOn, map[string]any{"stopped": true}), []string{"agent", "app", "route"}, 0, rolling, "temporary", false, false},
	}
}
