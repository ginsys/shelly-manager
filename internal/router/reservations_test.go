package router

import (
	"context"
	"net/http"
	"net/netip"
	"reflect"
	"testing"
)

func TestReservations(t *testing.T) {
	const (
		ours  = `{"uuid":"net-1","subnet":"192.0.2.0/24","pools":"192.0.2.10-192.0.2.20"}`
		also  = `{"uuid":"net-3","subnet":"192.0.2.9/24","pools":""}`
		other = `{"uuid":"net-2","subnet":"198.51.100.0/24","pools":""}`
	)
	row := func(subnet, mac, ip, hostname string) string {
		return `{"subnet":"` + subnet + `","hw_address":"` + mac + `","ip_address":"` + ip + `","hostname":"` + hostname + `"}`
	}
	one := Reservation{MAC: "02:00:00:00:00:01", IP: netip.MustParseAddr("192.0.2.11"), Hostname: "plug-one"}
	two := Reservation{MAC: "02-00-00-00-00-02", IP: netip.MustParseAddr("192.0.2.12")}
	first := row("net-1", one.MAC, "192.0.2.11", "plug-one")
	second := row("net-1", two.MAC, "192.0.2.12", "")
	tests := []struct {
		name                  string
		subnets, reservations string
		want                  []Reservation
		result                Result
	}{
		{"the rows of the set network, a pool in the range or not", ours + "," + other,
			first + "," + row("net-2", "02:00:00:00:00:03", "198.51.100.3", "far") + "," +
				row("net-2", "02:00:00:00:00:07", "192.0.2.30", "of another subnet") + "," + second,
			[]Reservation{one, two}, OK},
		{"every subnet row of the set network", ours + "," + also,
			first + "," + row("net-3", two.MAC, "192.0.2.12", ""), []Reservation{one, two}, OK},
		{"rows that hold no IPv4 address for a hardware address", ours,
			`7,{"subnet":5},` + row("net-1", "", "192.0.2.13", "by-client-id") + "," +
				row("net-1", "unknown", "192.0.2.14", "no-hardware-address") + "," +
				row("net-1", "02:00:00:00:00:04", "", "") + "," + row("net-1", "02:00:00:00:00:05", "2001:db8::5", "") + "," +
				row("net-1", "02:00:00:00:00:06", "198.51.100.8", "outside") + "," + first,
			[]Reservation{one}, OK},
		{"none", ours, "", nil, OK},
		{"no row that can be read", ours, `7,{"subnet":5},null,{}`, nil, Unreadable},
		{"no such network", other, first, nil, NoNetwork},
		{"a set network without an id", `{"subnet":"192.0.2.0/24"}`, first, nil, Unreadable},
		{"a set network with an empty id", `{"uuid":"","subnet":"192.0.2.0/24"}`, first, nil, Unreadable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ca := newAuthority(t)
			server := ca.serve(t, standIn(t, `{"rows":[`+tt.subnets+`]}`, `{"rows":[`+tt.reservations+`]}`))
			client, err := New(settings(t, server.URL, ca.pem()))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			got, result, err := client.Reservations(context.Background())
			noSecrets(t, err)
			if result != tt.result || (err == nil) != (tt.result == OK) {
				t.Fatalf("Reservations() = %q (%v), want %q", result, err, tt.result)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Reservations() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Test counts the pools of every row of the set network, whatever its id looks like, and does not pass
// a reservation list that the reading of the reservations refuses.
func TestTestOfOddRows(t *testing.T) {
	free := `{"uuid":"net-1","subnet":"192.0.2.0/24","pools":""}`
	for _, tt := range []struct {
		name, subnets, reservations string
		result                      Result
	}{
		{"a number for an id", free + `,{"uuid":7,"subnet":"192.0.2.0/24","pools":"192.0.2.0/24"}`, "", PoolOverlap},
		{"a number too large to read for an id", free + `,{"uuid":1e400,"subnet":"192.0.2.0/24","pools":"192.0.2.0/24"}`, "", PoolOverlap},
		{"no reservation that can be read", free, "7,null", Unreadable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ca := newAuthority(t)
			server := ca.serve(t, standIn(t, `{"rows":[`+tt.subnets+`]}`, `{"rows":[`+tt.reservations+`]}`))
			client, err := New(settings(t, server.URL, ca.pem()))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if result, err := client.Test(context.Background()); result != tt.result {
				t.Errorf("Test() = %q (%v), want %q", result, err, tt.result)
			}
		})
	}
}

func TestReservationsOfARefusedRead(t *testing.T) {
	for _, path := range []string{subnetPath, reservationPath} {
		ca := newAuthority(t)
		server := ca.serve(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == path {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{"rows":[{"uuid":"net-1","subnet":"192.0.2.0/24"}]}`))
		})
		client, err := New(settings(t, server.URL, ca.pem()))
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		got, result, err := client.Reservations(context.Background())
		noSecrets(t, err)
		if got != nil || result != NoRight || err == nil {
			t.Errorf("%s refused: Reservations() = %v, %q, %v, want nothing and %q", path, got, result, err, NoRight)
		}
	}
}
