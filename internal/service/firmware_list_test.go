package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// madeUpList serves a made-up list of firmware in place of Shelly's, and counts the reads of it.
func madeUpList(t *testing.T, handler http.HandlerFunc) *atomic.Int32 {
	t.Helper()
	reads := &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		handler(w, r)
	}))
	was := FirmwareListURL
	FirmwareListURL = server.URL
	t.Cleanup(func() {
		FirmwareListURL = was
		server.Close()
	})
	return reads
}

func listBody(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

const oneModelList = `{"isok":true,"data":{"SHPLG-S":{"url":"http://firmware.shelly.cloud/a.zip","version":"` +
	newVersion + `","beta_ver":"20990101-000000/v9.9.9","beta_url":"http://firmware.shelly.cloud/b.zip"}}}`

func TestReadFirmwareList(t *testing.T) {
	madeUpList(t, listBody(oneModelList))

	list, err := readFirmwareList(context.Background())

	require.NoError(t, err)
	assert.Equal(t, firmwareList{"SHPLG-S": {Version: newVersion, URL: "http://firmware.shelly.cloud/a.zip"}}, list)
}

func TestReadFirmwareList_Unread(t *testing.T) {
	elsewhere := httptest.NewServer(listBody(oneModelList))
	defer elsewhere.Close()
	for name, handler := range map[string]http.HandlerFunc{
		"an error status": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(oneModelList))
		},
		"a redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL, http.StatusFound)
		},
		"not ok":     listBody(strings.Replace(oneModelList, "true", "false", 1)),
		"not a list": listBody(`<html>`),
		"no models":  listBody(`{"isok":true,"data":{}}`),
		// The list is read whole or not at all: this one is a list up to the bound and beyond it.
		"too large": listBody(oneModelList + strings.Repeat(" ", firmwareListMaxBytes)),
	} {
		t.Run(name, func(t *testing.T) {
			madeUpList(t, handler)

			list, err := readFirmwareList(context.Background())

			assert.Error(t, err)
			assert.Nil(t, list)
		})
	}
}

// silentList never answers: the read ends where its context does.
type silentList struct{}

func (silentList) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// The list has 5 seconds, and less where the request has less left: 2 seconds stay for the answer.
func TestReadFirmwareList_GivesUp(t *testing.T) {
	was := firmwareListTransport
	firmwareListTransport = silentList{}
	t.Cleanup(func() { firmwareListTransport = was })
	for name, test := range map[string]struct{ left, waits time.Duration }{
		"no deadline":             {0, 5 * time.Second},
		"a whole request left":    {30 * time.Second, 5 * time.Second},
		"little of a request":     {3 * time.Second, time.Second},
		"less than the answering": {time.Second, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				if test.left > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, test.left)
					defer cancel()
				}
				began := time.Now()

				_, err := readFirmwareList(ctx)

				assert.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, test.waits, time.Since(began))
			})
		})
	}
}

func TestFirmwareList_Offer(t *testing.T) {
	const installed = "20190516-073020/v1.5.0-hotfix2@4a4ff8ba"
	const file = "http://firmware.shelly.cloud/gen1/a.zip"
	for name, test := range map[string]struct {
		model, installed, listed, url string
		offered                       bool
	}{
		"a newer minor":       {listed: "20230913-113421/v1.14.0-gcb84623", offered: true},
		"a newer patch":       {listed: "20200101-000000/v1.5.1@aaaaaaaa", offered: true},
		"a newer major":       {listed: "20240619-130804/v2.2.4@ee290818", offered: true},
		"numbers, not text":   {installed: "20210101-000000/v1.9.4", listed: "20210101-000000/v1.11.0", offered: true},
		"the installed one":   {installed: "20230913-000000/v1.14.0", listed: "20230913-000000/v1.14.0"},
		"the same numbers":    {listed: "20300101-000000/v1.5.0"},
		"an older one":        {listed: "20300101-000000/v1.4.9"},
		"no numbers":          {listed: "20300101-000000/newest"},
		"two numbers":         {listed: "20300101-000000/v1.6"},
		"no date":             {listed: "v1.14.0"},
		"installed not known": {installed: "custom", listed: "20230913-000000/v1.14.0"},
		"another model":       {model: "SHSW-1", listed: "20230913-000000/v1.14.0"},
		"https":               {listed: "20230913-000000/v1.14.0", url: "https://shelly-9-eu.shelly.cloud/a.gbl", offered: true},
		"the bare domain":     {listed: "20230913-000000/v1.14.0", url: "http://shelly.cloud/a.zip", offered: true},
		"a port":              {listed: "20230913-000000/v1.14.0", url: "http://firmware.shelly.cloud:8080/a.zip", offered: true},
		"another host":        {listed: "20230913-000000/v1.14.0", url: "http://firmware.example.com/a.zip"},
		"a look-alike host":   {listed: "20230913-000000/v1.14.0", url: "http://evilshelly.cloud/a.zip"},
		"a longer host":       {listed: "20230913-000000/v1.14.0", url: "http://shelly.cloud.example.com/a.zip"},
		"a login":             {listed: "20230913-000000/v1.14.0", url: "http://a:b@firmware.shelly.cloud/a.zip"},
		"another scheme":      {listed: "20230913-000000/v1.14.0", url: "ftp://firmware.shelly.cloud/a.zip"},
		"no host":             {listed: "20230913-000000/v1.14.0", url: "/a.zip"},
		// The zone of a scoped address can end like a name.
		"a scoped address":    {listed: "20230913-000000/v1.14.0", url: "http://[fe80::1%25x.shelly.cloud]/a.zip"},
		"a beta":              {listed: "20230913-113421/v1.14.0-beta1"},
		"a release candidate": {listed: "20230913-113421/v1.14.0-rc1@4a4ff8ba"},
		"a beta with no dash": {listed: "20230913-113421/v1.14.0beta1"},
	} {
		t.Run(name, func(t *testing.T) {
			if test.model == "" {
				test.model = "SHPLG-S"
			}
			if test.installed == "" {
				test.installed = installed
			}
			if test.url == "" {
				test.url = file
			}
			entry := listedFirmware{Version: test.listed, URL: test.url}

			got, offered := firmwareList{"SHPLG-S": entry}.offer(test.model, test.installed)

			assert.Equal(t, test.offered, offered)
			if test.offered {
				assert.Equal(t, entry, got)
			}
		})
	}
	t.Run("no model", func(t *testing.T) {
		entry := listedFirmware{Version: "20230913-000000/v1.14.0", URL: file}

		_, offered := firmwareList{"": entry}.offer("", installed)

		assert.False(t, offered)
	})
}
