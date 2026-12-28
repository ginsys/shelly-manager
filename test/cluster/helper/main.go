// Command helper runs in the cluster of the test in ../, as a pod of its own.
//
//	helper hold-sqlite <file>          keeps the write lock of a SQLite database until it is stopped
//	helper load <url> keep|fresh <name>
//	                                   reads and writes through the API, on kept or on new connections, until
//	                                   it is stopped; every list of the devices has to hold the device <name>;
//	                                   the admin key is in API_KEY
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/glebarez/go-sqlite" // the server's own SQLite driver
)

const (
	// pace and most keep one address below the server's limit of 1000 requests an hour.
	pace = 500 * time.Millisecond
	most = 900
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	var err error
	switch {
	case len(os.Args) == 3 && os.Args[1] == "hold-sqlite":
		err = hold(ctx, os.Args[2])
	case len(os.Args) == 5 && os.Args[1] == "load" && (os.Args[3] == "keep" || os.Args[3] == "fresh"):
		err = load(ctx, os.Args[2], os.Args[3] == "keep", os.Args[4])
	default:
		fmt.Fprintln(os.Stderr, "usage: helper hold-sqlite <file> | helper load <url> keep|fresh <name>")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// hold starts a transaction that takes the write lock at once. Readers are not stopped by it.
func hold(ctx context.Context, file string) error {
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(60000)&_txlock=immediate")
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	fmt.Println("holding")
	<-ctx.Done()
	return tx.Rollback()
}

// loader counts what it sent. Its requests go one after another.
type loader struct {
	client                     *http.Client
	url, key                   string
	requests, failed, repeated int
}

// listed reports whether the answer is a list of devices that has one of this name.
func listed(content []byte, name string) bool {
	var answer struct {
		Data struct{ Devices []struct{ Name string } }
	}
	if json.Unmarshal(content, &answer) != nil {
		return false
	}
	for _, device := range answer.Data.Devices {
		if device.Name == name {
			return true
		}
	}
	return false
}

// send sends one request and reports the body of an answer with the wanted status, which for holds is a device
// list that has it. Every request prints the totals so far, so that the last line of the log holds them.
func (l *loader) send(ctx context.Context, method, path, body string, want int, holds string) ([]byte, bool) {
	connections := 0
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connections++ }}
	// A request that was sent is finished, also when the program is told to stop.
	request, err := http.NewRequestWithContext(httptrace.WithClientTrace(context.WithoutCancel(ctx), trace),
		method, l.url+path, strings.NewReader(body))
	if err != nil {
		panic(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-API-Key", l.key)
	var content []byte
	l.requests++
	response, err := l.client.Do(request)
	if err == nil {
		content, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
		_ = response.Body.Close()
		switch {
		case err != nil:
		case response.StatusCode == http.StatusTooManyRequests:
			err = fmt.Errorf("429: the server's rate limit refused the request")
		case response.StatusCode != want:
			err = fmt.Errorf("answered %d, not %d: %.200s", response.StatusCode, want, content)
		case holds != "" && !listed(content, holds):
			err = fmt.Errorf("answered %d without %q: %.200s", response.StatusCode, holds, content)
		}
	}
	// The client sends a request again by itself when a kept connection turns out to be closed.
	l.repeated += max(0, connections-1)
	if err != nil {
		l.failed++
		fmt.Printf("failed: %s %s %s: %v\n", time.Now().Format(time.TimeOnly), method, path, err)
	}
	fmt.Printf("totals requests=%d failed=%d repeated=%d\n", l.requests, l.failed, l.repeated)
	return content, err == nil
}

// load lists the devices, writes a configuration template and deletes it, again and again. After the last
// request it may send, it waits to be stopped.
func load(ctx context.Context, url string, keep bool, holds string) error {
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableKeepAlives = !keep
	l := &loader{client: &http.Client{Transport: transport, Timeout: 30 * time.Second}, url: url, key: os.Getenv("API_KEY")}
	tick := time.NewTicker(pace)
	defer tick.Stop()
	next := func() bool {
		if l.requests >= most {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
			return true
		}
	}
	// A pod of the same name ran before, and a dump taken under load holds templates that were not removed yet.
	started := time.Now().Unix()
	for n := 0; next(); n++ {
		l.send(ctx, http.MethodGet, "/api/v1/devices", "", http.StatusOK, holds)
		if !next() {
			break
		}
		content, ok := l.send(ctx, http.MethodPost, "/api/v1/config/templates/new",
			fmt.Sprintf(`{"name":"load-%s-%d-%d","scope":"global","config":{}}`, host, started, n), http.StatusCreated, "")
		if !ok {
			continue
		}
		var created struct {
			Data struct{ Template struct{ ID uint } }
		}
		if err = json.Unmarshal(content, &created); err != nil || created.Data.Template.ID == 0 {
			return fmt.Errorf("the answer to a new template has no id: %.200s", content)
		}
		if !next() {
			break
		}
		l.send(ctx, http.MethodDelete, fmt.Sprintf("/api/v1/config/templates/new/%d", created.Data.Template.ID), "",
			http.StatusNoContent, "")
	}
	fmt.Println("stopped")
	<-ctx.Done()
	return nil
}
