package updater

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

var errAtomUnavailable = errors.New("releases Atom feed has no usable release")

func (c *httpClient) manifestURL(repo string) string {
	return c.webBaseURL + "/" + repo + "/releases/latest/download/" + ManifestAsset
}

func (c *httpClient) fetchManifest(ctx context.Context, repo string, pubKey ed25519.PublicKey) (*githubRelease, error) {
	rawURL := c.manifestURL(repo)
	data, err := c.fetchBytes(ctx, rawURL, MaxManifestBytes)
	if err != nil {
		return nil, err
	}
	sig, err := c.fetchBytes(ctx, rawURL+".sig", MaxManifestBytes)
	if err != nil {
		if isStatusError(err, http.StatusNotFound) {
			return nil, fmt.Errorf("%w: manifest signature missing", ErrMissingSignature)
		}
		return nil, err
	}
	if err := VerifySignature(data, sig, pubKey); err != nil {
		return nil, err
	}
	var rel githubRelease
	if err := json.Unmarshal(data, &rel); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrManifestInvalid, err)
	}
	if err := c.validateManifest(&rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

func (c *httpClient) validateManifest(rel *githubRelease) error {
	if rel.Schema != ManifestSchema {
		return fmt.Errorf("%w: unsupported schema %d", ErrManifestInvalid, rel.Schema)
	}
	if _, ok := ParseReleaseTag(rel.TagName); !ok {
		return fmt.Errorf("%w: invalid tag %q", ErrManifestInvalid, rel.TagName)
	}
	if rel.Draft || rel.Prerelease {
		return fmt.Errorf("%w: latest release must not be draft or prerelease", ErrManifestInvalid)
	}
	if len(rel.Assets) == 0 {
		return fmt.Errorf("%w: no assets", ErrManifestInvalid)
	}
	seen := map[string]bool{}
	for _, a := range rel.Assets {
		if a.Name == "" || strings.ContainsAny(a.Name, `/\`) || seen[a.Name] {
			return fmt.Errorf("%w: invalid or duplicate asset %q", ErrManifestInvalid, a.Name)
		}
		seen[a.Name] = true
		if a.Size <= 0 || a.Size > MaxDownloadBytes {
			return fmt.Errorf("%w: invalid size %d for %s", ErrManifestInvalid, a.Size, a.Name)
		}
		u, err := url.Parse(a.BrowserDownloadURL)
		if err != nil {
			return fmt.Errorf("%w: bad URL for %s", ErrManifestInvalid, a.Name)
		}
		if err := c.validateURL(u); err != nil {
			return fmt.Errorf("%w: %v", ErrManifestInvalid, err)
		}
	}
	for _, required := range []string{ChecksumsAsset, SignatureAsset} {
		if !seen[required] {
			return fmt.Errorf("%w: missing %s", ErrManifestInvalid, required)
		}
	}
	return nil
}

func canFallbackFromManifest(err error) bool {
	var rl *rateLimitError
	if errors.As(err, &rl) {
		return false
	}
	for _, fatal := range []error{ErrSignature, ErrMissingSignature, ErrNoPublicKey, ErrManifestInvalid, ErrHostNotAllowed, ErrNotHTTPS, ErrBlockedAddress} {
		if errors.Is(err, fatal) {
			return false
		}
	}
	return true
}

type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	Title   string `xml:"title"`
	Updated string `xml:"updated"`
}

func (c *httpClient) fetchAtom(ctx context.Context, repo string) (*githubRelease, error) {
	rawURL := c.webBaseURL + "/" + repo + "/releases.atom"
	data, err := c.fetchBytes(ctx, rawURL, MaxAtomBytes)
	if err != nil {
		return nil, err
	}
	var feed atomFeed
	if err := xml.Unmarshal(data, &feed); err != nil {
		return nil, fmt.Errorf("%w: %v", errAtomUnavailable, err)
	}
	for _, entry := range feed.Entries {
		tag := strings.TrimSpace(entry.Title)
		if _, ok := ParseReleaseTag(tag); !ok {
			continue
		}
		return c.atomRelease(repo, tag, strings.TrimSpace(entry.Updated)), nil
	}
	return nil, errAtomUnavailable
}

func (c *httpClient) atomRelease(repo, tag, publishedAt string) *githubRelease {
	base := c.webBaseURL + "/" + repo
	assets := make([]githubAsset, 0, len(ReleaseAssetNames())+1)
	for _, name := range ReleaseAssetNames() {
		assets = append(assets, githubAsset{
			Name:               name,
			BrowserDownloadURL: base + "/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(name),
		})
	}
	return &githubRelease{
		TagName:     tag,
		Name:        tag,
		HTMLURL:     base + "/releases/tag/" + url.PathEscape(tag),
		PublishedAt: publishedAt,
		Assets:      assets,
	}
}

func (m *Manager) discover(ctx context.Context) (*githubRelease, string, error) {
	if len(m.pubKey) == ed25519.PublicKeySize {
		rel, err := m.metaClient.fetchManifest(ctx, m.repo, m.pubKey)
		if err == nil {
			return rel, "", nil
		}
		if !canFallbackFromManifest(err) {
			return nil, "", err
		}
	}

	// Accepted risk (Task 25): Atom fallback runs only when the signed
	// manifest is missing (e.g. older releases). Invalid manifest
	// signatures already fail closed above via !canFallbackFromManifest.
	rel, err := m.metaClient.fetchAtom(ctx, m.repo)
	if err == nil {
		return rel, "", nil
	}
	var rl *rateLimitError
	if errors.As(err, &rl) {
		return nil, "", err
	}

	m.mu.RLock()
	etag := m.etag
	cached := m.latest
	m.mu.RUnlock()
	rel, newETag, notModified, err := m.metaClient.fetchLatest(ctx, m.repo, etag)
	if err != nil {
		return nil, "", err
	}
	if notModified {
		if cached != nil {
			return cached, etag, nil
		}
		rel, newETag, notModified, err = m.metaClient.fetchLatest(ctx, m.repo, "")
		if err != nil {
			return nil, "", err
		}
		if notModified || rel == nil {
			return nil, "", errors.New("github releases API returned no release")
		}
	}
	if rel.Draft || rel.Prerelease {
		return nil, "", errors.New("latest release is a draft or prerelease")
	}
	return rel, newETag, nil
}
