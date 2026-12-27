package gcr

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsHost(t *testing.T) {
	tests := map[string]struct {
		host  string
		expIs bool
	}{
		"an empty host should be false": {
			host:  "",
			expIs: false,
		},
		"random string should be false": {
			host:  "foobar",
			expIs: false,
		},
		"random string with dots should be false": {
			host:  "foobar.foo",
			expIs: false,
		},
		"just gcr.io should be true": {
			host:  "gcr.io",
			expIs: true,
		},
		"gcr.io with random sub domains should be true": {
			host:  "k8s.gcr.io",
			expIs: true,
		},
		"foodgcr.io should be false": {
			host:  "foogcr.io",
			expIs: false,
		},
		"gcr.iofoo should be false": {
			host:  "gcr.iofoo",
			expIs: false,
		},
		"just pkg.dev should be false": {
			host:  "pkg.dev",
			expIs: false,
		},
		"docker.pkg.dev with random sub domains should be false": {
			host:  "docker.pkg.dev",
			expIs: false,
		},
		"eu-docker.pkg.dev with random sub domains should be true": {
			host:  "eu-docker.pkg.dev",
			expIs: true,
		},
		"k8s.io should be true": {
			host:  "k8s.io",
			expIs: true,
		},
		"registry.k8s.io should be true": {
			host:  "registry.k8s.io",
			expIs: true,
		},
	}

	handler := new(Client)
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.expIs,
				handler.IsHost(test.host),
			)
		})
	}
}

func TestRepoImage(t *testing.T) {
	tests := map[string]struct {
		path              string
		expRepo, expImage string
	}{
		"single image should return google-containers": {
			path:     "kube-scheduler",
			expRepo:  "google-containers",
			expImage: "kube-scheduler",
		},
		"two segments to path should return both": {
			path:     "jetstack-cre/version-checker",
			expRepo:  "jetstack-cre",
			expImage: "version-checker",
		},
		"multiple segments to path should return all in repo, last segment image": {
			path:     "k8s-artifacts-prod/ingress-nginx/nginx",
			expRepo:  "k8s-artifacts-prod/ingress-nginx",
			expImage: "nginx",
		},
	}

	handler := new(Client)
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			repo, image := handler.RepoImageFromPath(test.path)
			assert.Equal(t, test.expRepo, repo)
			assert.Equal(t, test.expImage, image)
		})
	}
}

func TestRepoImageFromHostPath(t *testing.T) {
	tests := map[string]struct {
		host              string
		path              string
		expRepo, expImage string
	}{
		"registry.k8s.io single segment uses empty repo": {
			host:     "registry.k8s.io",
			path:     "kube-proxy",
			expRepo:  "",
			expImage: "kube-proxy",
		},
		"k8s.io single segment uses empty repo": {
			host:     "k8s.io",
			path:     "kube-proxy",
			expRepo:  "",
			expImage: "kube-proxy",
		},
		"k8s.gcr.io single segment uses empty repo": {
			host:     "k8s.gcr.io",
			path:     "kube-scheduler",
			expRepo:  "",
			expImage: "kube-scheduler",
		},
		"mirror.gcr.io single segment uses empty repo": {
			host:     "mirror.gcr.io",
			path:     "busybox",
			expRepo:  "",
			expImage: "busybox",
		},
		"gcr.io single segment keeps google-containers": {
			host:     "gcr.io",
			path:     "kube-scheduler",
			expRepo:  "google-containers",
			expImage: "kube-scheduler",
		},
		"us.gcr.io single segment keeps google-containers": {
			host:     "us.gcr.io",
			path:     "kube-scheduler",
			expRepo:  "google-containers",
			expImage: "kube-scheduler",
		},
		"empty host single segment keeps google-containers": {
			host:     "",
			path:     "kube-scheduler",
			expRepo:  "google-containers",
			expImage: "kube-scheduler",
		},
		"explicit google-containers on registry.k8s.io is preserved": {
			host:     "registry.k8s.io",
			path:     "google-containers/kube-proxy",
			expRepo:  "google-containers",
			expImage: "kube-proxy",
		},
		"multi segment on mirror.gcr.io is preserved": {
			host:     "mirror.gcr.io",
			path:     "library/busybox",
			expRepo:  "library",
			expImage: "busybox",
		},
		"uppercase host with port normalizes for root repo check": {
			host:     "Registry.K8s.IO:443",
			path:     "kube-proxy",
			expRepo:  "",
			expImage: "kube-proxy",
		},
	}

	handler := new(Client)
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			repo, image := handler.RepoImageFromHostPath(test.host, test.path)
			assert.Equal(t, test.expRepo, repo)
			assert.Equal(t, test.expImage, image)
		})
	}
}
