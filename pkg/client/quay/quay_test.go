package quay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

func TestTags_ActiveOnlyLimitAndInlineChildDigests(t *testing.T) {
	var requestedURLs []string
	var manifestCalls int32

	c := New(Options{
		Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			requestedURLs = append(requestedURLs, req.URL.String())
			if strings.Contains(req.URL.Path, "/manifest/") {
				atomic.AddInt32(&manifestCalls, 1)
				return jsonResponse(http.StatusInternalServerError, "unexpected manifest call"), nil
			}
			return jsonResponse(http.StatusOK, `{
				"tags": [
					{
						"name": "6.0.4",
						"manifest_digest": "sha256:parent1",
						"last_modified": "Sun, 27 Dec 2026 21:19:57 -0000",
						"is_manifest_list": true,
						"child_manifests_presence": {
							"sha256:childB": true,
							"sha256:childA": true,
							"sha256:childAbsent": false
						}
					},
					{
						"name": "latest-amd64",
						"manifest_digest": "sha256:single1",
						"last_modified": "Sun, 27 Dec 2026 20:00:00 -0000",
						"is_manifest_list": false
					}
				],
				"has_additional": false,
				"page": 1
			}`), nil
		}),
	}, logrus.NewEntry(logrus.New()))
	c.RetryMax = 0

	tags, err := c.Tags(context.Background(), "quay.io", "linuxserver.io", "radarr")
	require.NoError(t, err)
	assert.Equal(t, int32(0), manifestCalls)
	require.Equal(t, []string{
		"https://quay.io/api/v1/repository/linuxserver.io/radarr/tag/?page=1&limit=100&onlyActiveTags=true",
	}, requestedURLs)

	require.Len(t, tags, 2)
	assert.Equal(t, "6.0.4", tags[0].Tag)
	assert.Equal(t, "sha256:parent1", tags[0].SHA)
	assert.True(t, tags[0].MatchesSHA("sha256:parent1"))
	assert.True(t, tags[0].MatchesSHA("sha256:childA"))
	assert.True(t, tags[0].MatchesSHA("sha256:childB"))
	assert.False(t, tags[0].MatchesSHA("sha256:childAbsent"))
	require.Len(t, tags[0].Children, 2)
	assert.Equal(t, "sha256:childA", tags[0].Children[0].SHA)
	assert.Equal(t, "sha256:childB", tags[0].Children[1].SHA)
	assert.Equal(t, api.OS("linux"), tags[1].OS)
	assert.Equal(t, api.Architecture("amd64"), tags[1].Architecture)
}

func TestTags_ManifestFallbackDeduplicatesAndBoundsConcurrency(t *testing.T) {
	var manifestCalls int32
	var inFlight int32
	var maxInFlight int32

	c := New(Options{
		Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "/manifest/") {
				atomic.AddInt32(&manifestCalls, 1)
				cur := atomic.AddInt32(&inFlight, 1)
				for {
					prev := atomic.LoadInt32(&maxInFlight)
					if cur <= prev || atomic.CompareAndSwapInt32(&maxInFlight, prev, cur) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
				atomic.AddInt32(&inFlight, -1)

				parts := strings.Split(req.URL.Path, "/")
				digest := parts[len(parts)-1]
				inner, _ := json.Marshal(responseManifestData{
					Manifests: []responseManifestDataItem{
						{
							Digest: digest + "-amd64",
							Platform: struct {
								Architecture api.Architecture `json:"architecture"`
								OS           api.OS           `json:"os"`
							}{Architecture: "amd64", OS: "linux"},
						},
					},
				})
				outer, _ := json.Marshal(responseManifest{ManifestData: string(inner)})
				return jsonResponse(http.StatusOK, string(outer)), nil
			}

			// 2 pages: duplicate digest across tags & pages, plus 8 unique digests total.
			if strings.Contains(req.URL.RawQuery, "page=1") {
				var items []responseTagItem
				for i := 0; i < 4; i++ {
					items = append(items, responseTagItem{
						Name:           fmt.Sprintf("v1.%d.0", i),
						ManifestDigest: fmt.Sprintf("sha256:d%d", i),
						LastModified:   "Sun, 27 Dec 2026 21:00:00 -0000",
						IsManifestList: true,
					})
					// Duplicate alias sharing the same digest.
					items = append(items, responseTagItem{
						Name:           fmt.Sprintf("alias-1.%d.0", i),
						ManifestDigest: fmt.Sprintf("sha256:d%d", i),
						LastModified:   "Sun, 27 Dec 2026 21:05:00 -0000",
						IsManifestList: true,
					})
				}
				body, _ := json.Marshal(responseTag{Tags: items, HasAdditional: true, Page: 1})
				return jsonResponse(http.StatusOK, string(body)), nil
			}

			var items []responseTagItem
			// Repeat d0 from page 1 to verify cross-page deduplication.
			items = append(items, responseTagItem{
				Name:           "page2-dup-d0",
				ManifestDigest: "sha256:d0",
				LastModified:   "Sun, 27 Dec 2026 21:10:00 -0000",
				IsManifestList: true,
			})
			for i := 4; i < 8; i++ {
				items = append(items, responseTagItem{
					Name:           fmt.Sprintf("v1.%d.0", i),
					ManifestDigest: fmt.Sprintf("sha256:d%d", i),
					LastModified:   "Sun, 27 Dec 2026 21:00:00 -0000",
					IsManifestList: true,
				})
			}
			body, _ := json.Marshal(responseTag{Tags: items, HasAdditional: false, Page: 2})
			return jsonResponse(http.StatusOK, string(body)), nil
		}),
	}, logrus.NewEntry(logrus.New()))
	c.RetryMax = 0

	tags, err := c.Tags(context.Background(), "quay.io", "org", "app")
	require.NoError(t, err)
	assert.Len(t, tags, 13)
	assert.Equal(t, int32(8), manifestCalls, "expected one manifest fetch per unique digest across pages")
	assert.LessOrEqual(t, maxInFlight, int32(maxConcurrentManifests))

	byName := make(map[string]*api.ImageTag, len(tags))
	for i := range tags {
		byName[tags[i].Tag] = &tags[i]
	}
	assert.True(t, byName["v1.0.0"].MatchesSHA("sha256:d0-amd64"))
	assert.True(t, byName["alias-1.0.0"].MatchesSHA("sha256:d0-amd64"))
	assert.True(t, byName["page2-dup-d0"].MatchesSHA("sha256:d0-amd64"))
	assert.Equal(t, "page2-dup-d0", byName["page2-dup-d0"].Children[0].Tag)
	assert.Equal(t, api.Architecture("amd64"), byName["page2-dup-d0"].Children[0].Architecture)
	assert.Equal(t, api.OS("linux"), byName["page2-dup-d0"].Children[0].OS)
	assert.NotEqual(t, byName["v1.0.0"].Timestamp, byName["page2-dup-d0"].Timestamp)
}

func TestTags_Non2xxReturnsStatusError(t *testing.T) {
	c := New(Options{
		Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusNotFound, `{"error_message":"not found"}`), nil
		}),
	}, logrus.NewEntry(logrus.New()))
	c.RetryMax = 0

	_, err := c.Tags(context.Background(), "quay.io", "org", "missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected HTTP status 404")
	assert.Contains(t, err.Error(), "not found")
}

func TestTags_StopsAtMaxPages(t *testing.T) {
	var pageCalls int32
	c := New(Options{
		Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			atomic.AddInt32(&pageCalls, 1)
			return jsonResponse(http.StatusOK, `{
				"tags": [],
				"has_additional": true
			}`), nil
		}),
	}, logrus.NewEntry(logrus.New()))
	c.RetryMax = 0

	tags, err := c.Tags(context.Background(), "quay.io", "org", "huge")
	require.NoError(t, err)
	assert.Empty(t, tags)
	assert.Equal(t, int32(maxPages), pageCalls)
}

func TestTags_ContextCancelDuringManifestFetchReturnsError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	c := New(Options{
		Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "/manifest/") {
				cancel()
				return nil, context.Canceled
			}
			return jsonResponse(http.StatusOK, `{
				"tags": [
					{
						"name": "v1.0.0",
						"manifest_digest": "sha256:d1",
						"last_modified": "Sun, 27 Dec 2026 21:00:00 -0000",
						"is_manifest_list": true
					}
				],
				"has_additional": false,
				"page": 1
			}`), nil
		}),
	}, logrus.NewEntry(logrus.New()))
	c.RetryMax = 0

	_, err := c.Tags(ctx, "quay.io", "org", "app")
	require.ErrorIs(t, err, context.Canceled)
}
