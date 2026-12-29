package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/netguard"
)

// FirmwareListURL is Shelly's list of the newest first-generation firmware of each model. A variable so
// that a test can serve a made-up list.
var FirmwareListURL = "https://api.shelly.cloud/files/firmware"

const (
	firmwareListTimeout = 5 * time.Second
	// What is left of a request after the list, to answer what the device said.
	firmwareListMargin   = 2 * time.Second
	firmwareListMaxBytes = 64 << 10
)

var firmwareListTransport http.RoundTripper = &http.Transport{
	Proxy:             http.ProxyFromEnvironment,
	DialContext:       netguard.DialContext,
	DisableKeepAlives: true,
}

// listedFirmware is what the list says for one model. Its beta version is not read.
type listedFirmware struct {
	Version string `json:"version"`
	URL     string `json:"url"`
}

type firmwareList map[string]listedFirmware

// readFirmwareList reads the list with one request. It takes 5 seconds at most, and less where the
// request that waits for it has less left.
func readFirmwareList(ctx context.Context) (firmwareList, error) {
	limit := time.Now().Add(firmwareListTimeout)
	if end, ok := ctx.Deadline(); ok && end.Add(-firmwareListMargin).Before(limit) {
		limit = end.Add(-firmwareListMargin)
	}
	ctx, cancel := context.WithDeadline(ctx, limit)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, FirmwareListURL, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport:     firmwareListTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the list answered with status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, firmwareListMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > firmwareListMaxBytes {
		return nil, errors.New("the list is too large")
	}
	var answer struct {
		OK   bool         `json:"isok"`
		Data firmwareList `json:"data"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, err
	}
	if !answer.OK || len(answer.Data) == 0 {
		return nil, errors.New("the list names no firmware")
	}
	return answer.Data, nil
}

// offer is the list's firmware for a model that has installed, where it is a release, newer, and its
// file is on a Shelly server.
func (l firmwareList) offer(model, installed string) (listedFirmware, bool) {
	entry := l[model]
	listed, known := release(entry.Version)
	now, knownNow := release(installed)
	if model == "" || !known || !knownNow || slices.Compare(listed[:], now[:]) <= 0 ||
		preRelease.MatchString(entry.Version) || !onShellyServer(entry.URL) {
		return listedFirmware{}, false
	}
	return entry, true
}

var (
	releaseName = regexp.MustCompile(`^\d{8}-\d+/v(\d+)\.(\d+)\.(\d+)`)
	preRelease  = regexp.MustCompile(`(?i)[-_.](alpha|beta|rc)`)
)

// release reads the three numbers of a first-generation version name, such as
// "20230913-113421/v1.14.0-gcb84623". What follows them does not make a version newer.
func release(name string) (numbers [3]int, ok bool) {
	found := releaseName.FindStringSubmatch(name)
	if found == nil {
		return numbers, false
	}
	for i := range numbers {
		n, err := strconv.Atoi(found[i+1])
		if err != nil {
			return numbers, false
		}
		numbers[i] = n
	}
	return numbers, true
}

func onShellyServer(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	// A colon makes it an address, not a name, whatever its zone ends in.
	return !strings.Contains(host, ":") && (host == "shelly.cloud" || strings.HasSuffix(host, ".shelly.cloud"))
}
