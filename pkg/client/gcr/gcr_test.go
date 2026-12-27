package gcr

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestTags(t *testing.T) {
	t.Run("empty repo builds root tags/list URL and parses response", func(t *testing.T) {
		var gotURL string
		c := New(Options{
			Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				gotURL = req.URL.String()
				return &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`{
						"manifest": {
							"sha256:aaa": {"timeCreatedMs": "1700000000000", "tag": ["v1.32.0", "latest"]},
							"sha256:bbb": {"timeCreatedMs": "0", "tag": []}
						},
						"tags": ["v1.32.0", "latest"]
					}`)),
					Header: make(http.Header),
				}, nil
			}),
		})

		tags, err := c.Tags(context.Background(), "registry.k8s.io", "", "kube-proxy")
		require.NoError(t, err)
		assert.Equal(t, "https://registry.k8s.io/v2/kube-proxy/tags/list", gotURL)
		assert.Len(t, tags, 3)

		byTag := make(map[string]time.Time, len(tags))
		for _, tag := range tags {
			if tag.Tag != "" {
				byTag[tag.Tag] = tag.Timestamp
			}
		}
		assert.Equal(t, time.UnixMilli(1700000000000), byTag["v1.32.0"])
		assert.Equal(t, time.UnixMilli(1700000000000), byTag["latest"])
	})

	t.Run("non-empty repo includes repo segment", func(t *testing.T) {
		var gotURL string
		c := New(Options{
			Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				gotURL = req.URL.String()
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"manifest":{},"tags":[]}`)),
					Header:     make(http.Header),
				}, nil
			}),
		})

		tags, err := c.Tags(context.Background(), "gcr.io", "google-containers", "kube-scheduler")
		require.NoError(t, err)
		assert.Equal(t, "https://gcr.io/v2/google-containers/kube-scheduler/tags/list", gotURL)
		assert.Empty(t, tags)
	})

	t.Run("non-2xx status returns status error instead of JSON unmarshal error", func(t *testing.T) {
		c := New(Options{
			Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("repository does not exist\n")),
					Header:     make(http.Header),
				}, nil
			}),
		})

		tags, err := c.Tags(context.Background(), "registry.k8s.io", "google-containers", "kube-proxy")
		assert.Nil(t, tags)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unexpected HTTP status 404")
		assert.Contains(t, err.Error(), "repository does not exist")
	})

	t.Run("non-2xx long body is truncated in error", func(t *testing.T) {
		longBody := strings.Repeat("x", 400)
		c := New(Options{
			Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Body:       io.NopCloser(strings.NewReader(longBody)),
					Header:     make(http.Header),
				}, nil
			}),
		})

		_, err := c.Tags(context.Background(), "mirror.gcr.io", "", "busybox")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unexpected HTTP status 500")
		assert.Contains(t, err.Error(), "...")
		assert.Less(t, len(err.Error()), 400)
	})

	t.Run("200 with invalid JSON returns wrapped unmarshal error", func(t *testing.T) {
		c := New(Options{
			Transporter: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("{bad json")),
					Header:     make(http.Header),
				}, nil
			}),
		})

		_, err := c.Tags(context.Background(), "mirror.gcr.io", "", "busybox")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to unmarshal")
	})
}
