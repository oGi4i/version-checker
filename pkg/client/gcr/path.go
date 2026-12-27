package gcr

import (
	"regexp"
	"strings"
)

var (
	reg = regexp.MustCompile(`(^(.*\.)?gcr\.io$|^(.*\.)?k8s\.io$|^(.+)-docker\.pkg\.dev$)`)
)

func (c *Client) IsHost(host string) bool {
	return reg.MatchString(host)
}

// RepoImageFromPath splits path into repo and image using legacy GCR defaults
// for single-segment paths when the host is unknown (e.g. gcr.io/kube-scheduler).
func (c *Client) RepoImageFromPath(path string) (string, string) {
	return c.RepoImageFromHostPath("", path)
}

// RepoImageFromHostPath splits path into repo and image using host-specific
// defaults for single-segment paths. Legacy gcr.io hosts store single-segment
// images under google-containers, whereas registry.k8s.io, k8s.gcr.io,
// *.k8s.io, and mirror.gcr.io serve them at the registry root.
func (c *Client) RepoImageFromHostPath(host, path string) (string, string) {
	split := strings.Split(path, "/")

	lenSplit := len(split)
	if lenSplit == 1 {
		if usesRootRepo(host) {
			return "", split[0]
		}
		return "google-containers", split[0]
	}

	if lenSplit > 1 {
		return strings.Join(split[:len(split)-1], "/"), split[lenSplit-1]
	}

	return path, ""
}

func usesRootRepo(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), "/")
	if h, _, found := strings.Cut(host, ":"); found {
		host = h
	}
	return host == "k8s.io" ||
		strings.HasSuffix(host, ".k8s.io") ||
		host == "k8s.gcr.io" ||
		host == "mirror.gcr.io"
}
