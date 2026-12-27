package quay

import (
	"context"
	"fmt"
	"sync"

	"github.com/jetstack/version-checker/pkg/api"
)

const (
	// With limit=100 and onlyActiveTags=true, 30 pages covers up to 3,000
	// active tags (exceeding the prior 59*50 cap that included expired tags).
	maxPages = 30

	// Shared concurrency cap across all unique /manifest/ fallback lookups.
	maxConcurrentManifests = 5
)

// pager is used for implementing the paging mechanism for fetching image tags.
type pager struct {
	*Client

	repo, image string

	tags []api.ImageTag
	errs []error
	wg   sync.WaitGroup

	mu sync.Mutex
}

func (c *Client) newPager(repo, image string) *pager {
	return &pager{
		Client: c,
		repo:   repo,
		image:  image,
	}
}

func (p *pager) fetchTags(ctx context.Context) error {
	var (
		page          = 1
		hasAdditional = true
		rawTags       []responseTagItem
	)

	for hasAdditional && page <= maxPages {
		pageTags, more, err := p.fetchTagsPaged(ctx, page)
		if err != nil {
			return err
		}

		rawTags = append(rawTags, pageTags...)
		hasAdditional = more
		page++
	}

	manifests := p.fetchMissingManifests(ctx, rawTags)
	if err := ctx.Err(); err != nil {
		return err
	}

	p.tags = make([]api.ImageTag, 0, len(rawTags))
	for _, tag := range rawTags {
		imageTag, err := p.buildImageTag(tag, manifests)
		if err != nil {
			p.recordErr(err)
			continue
		}
		p.tags = append(p.tags, *imageTag)
	}

	return nil
}

// fetchTagsPaged returns the image tags from a given page number and whether
// additional pages remain.
func (p *pager) fetchTagsPaged(ctx context.Context, page int) ([]responseTagItem, bool, error) {
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	default:
	}

	url := fmt.Sprintf(tagURL, p.repo, p.image, page)
	var resp responseTag
	if err := p.makeRequest(ctx, url, &resp); err != nil {
		return nil, false, err
	}

	return resp.Tags, resp.HasAdditional, nil
}

// fetchMissingManifests fetches /manifest/<digest> once per unique digest for
// multi-arch tags whose tag listing did not include child_manifests_presence.
func (p *pager) fetchMissingManifests(ctx context.Context, rawTags []responseTagItem) map[string][]responseManifestDataItem {
	seen := make(map[string]struct{})
	var digests []string
	for _, tag := range rawTags {
		if !tag.IsManifestList || len(tag.ChildManifestsPresence) > 0 || tag.ManifestDigest == "" {
			continue
		}
		if _, exists := seen[tag.ManifestDigest]; exists {
			continue
		}
		seen[tag.ManifestDigest] = struct{}{}
		digests = append(digests, tag.ManifestDigest)
	}

	manifests := make(map[string][]responseManifestDataItem, len(digests))
	if len(digests) == 0 {
		return manifests
	}

	sem := make(chan struct{}, maxConcurrentManifests)
	p.wg.Add(len(digests))
	for _, digest := range digests {
		go func(digest string) {
			defer p.wg.Done()
			if err := ctx.Err(); err != nil {
				p.recordErr(err)
				return
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				p.recordErr(ctx.Err())
				return
			}

			items, err := p.fetchManifestData(ctx, p.repo, p.image, digest)
			if err != nil {
				p.recordErr(err)
				return
			}

			p.mu.Lock()
			manifests[digest] = items
			p.mu.Unlock()
		}(digest)
	}

	p.wg.Wait()
	return manifests
}

func (p *pager) recordErr(err error) {
	p.mu.Lock()
	p.errs = append(p.errs, err)
	p.mu.Unlock()
	if p.log != nil {
		p.log.Warnf("quay tag fetch warning for %s/%s: %s", p.repo, p.image, err)
	}
}
