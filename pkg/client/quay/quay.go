package quay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/sirupsen/logrus"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/client/util"
	leveledlogger "github.com/jetstack/version-checker/pkg/leveledlogrus"
)

const (
	tagURL      = "https://quay.io/api/v1/repository/%s/%s/tag/?page=%d&limit=100&onlyActiveTags=true"
	manifestURL = "https://quay.io/api/v1/repository/%s/%s/manifest/%s"
)

type Options struct {
	Transporter http.RoundTripper
	Token       string
}

type Client struct {
	*retryablehttp.Client
	Options
	log *logrus.Entry
}

// Ensure that we are an ImageClient
var _ api.ImageClient = (*Client)(nil)

func New(opts Options, log *logrus.Entry) *Client {
	client := retryablehttp.NewClient()
	client.RetryMax = 10
	client.HTTPClient.Timeout = 30 * time.Second
	if opts.Transporter != nil {
		client.HTTPClient.Transport = opts.Transporter
	}
	clientLog := log.WithField("client", "quay")
	client.Logger = &leveledlogger.Logger{Entry: clientLog}

	return &Client{
		Options: opts,
		Client:  client,
		log:     clientLog,
	}
}

func (c *Client) Name() string {
	return "quay"
}

// Fetch the image tags from an upstream repository and image.
func (c *Client) Tags(ctx context.Context, _, repo, image string) ([]api.ImageTag, error) {
	p := c.newPager(repo, image)

	if err := p.fetchTags(ctx); err != nil {
		return nil, err
	}

	return p.tags, nil
}

// buildImageTag converts a Quay tag API item into an api.ImageTag.
// Multi-arch tags prefer inline child_manifests_presence digests from the tag
// listing (avoiding extra /manifest/ calls) and fall back to cached manifest
// endpoint data when child_manifests_presence is absent.
func (c *Client) buildImageTag(tag responseTagItem, cachedManifests map[string][]responseManifestDataItem) (*api.ImageTag, error) {
	timestamp, err := time.Parse(time.RFC1123Z, tag.LastModified)
	if err != nil {
		return nil, err
	}

	iTag := &api.ImageTag{
		Tag:       tag.Name,
		SHA:       tag.ManifestDigest,
		Timestamp: timestamp,
	}

	if tag.IsManifestList {
		if len(tag.ChildManifestsPresence) > 0 {
			digests := make([]string, 0, len(tag.ChildManifestsPresence))
			for digest, present := range tag.ChildManifestsPresence {
				if present {
					digests = append(digests, digest)
				}
			}
			sort.Strings(digests)
			for _, digest := range digests {
				iTag.Children = append(iTag.Children, &api.ImageTag{
					Tag:       tag.Name,
					SHA:       digest,
					Timestamp: timestamp,
				})
			}
			return iTag, nil
		}

		for _, manifest := range cachedManifests[tag.ManifestDigest] {
			iTag.Children = append(iTag.Children, &api.ImageTag{
				Tag:          tag.Name,
				SHA:          manifest.Digest,
				Timestamp:    timestamp,
				Architecture: manifest.Platform.Architecture,
				OS:           manifest.Platform.OS,
			})
		}
		return iTag, nil
	}

	// Fallback to not using multi-arch image
	iTag.OS, iTag.Architecture = util.OSArchFromTag(tag.Name)

	return iTag, nil
}

// fetchManifestData calls Quay's manifest endpoint for a single manifest-list digest.
func (c *Client) fetchManifestData(ctx context.Context, repo, image, digest string) ([]responseManifestDataItem, error) {
	url := fmt.Sprintf(manifestURL, repo, image, digest)
	var manifestResp responseManifest
	if err := c.makeRequest(ctx, url, &manifestResp); err != nil {
		return nil, err
	}

	// Got error payload on HTTP 200 for this manifest, ignore
	if manifestResp.Status != nil {
		return nil, nil
	}

	var manifestData responseManifestData
	if err := json.Unmarshal([]byte(manifestResp.ManifestData), &manifestData); err != nil {
		return nil, fmt.Errorf("failed to unmarshal manifest data %s: %#+v: %w",
			digest, manifestResp, err)
	}

	return manifestData.Manifests, nil
}

// makeRequest will make a call and write the response to the object.
// Implements backoff.
func (c *Client) makeRequest(ctx context.Context, url string, obj interface{}) error {
	req, err := retryablehttp.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	if len(c.Token) > 0 {
		req.Header.Add("Authorization", "Bearer "+c.Token)
	}

	req.URL.Scheme = "https"
	req = req.WithContext(ctx)

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("failed to make quay call %q: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 256 {
			snippet = snippet[:256] + "..."
		}
		return fmt.Errorf("unexpected HTTP status %d from %q for %q: %s",
			resp.StatusCode, c.Name(), url, snippet)
	}

	if err := json.Unmarshal(body, obj); err != nil {
		return fmt.Errorf("failed to unmarshal %q response from %q: %w", c.Name(), url, err)
	}

	return nil
}
