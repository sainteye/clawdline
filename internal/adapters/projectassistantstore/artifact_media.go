package projectassistantstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"regexp"
	"strings"
	"sync"
	"time"

	pa "github.com/sainteye/clawdline/internal/domain/projectassistant"
)

// ArtifactAssetPrefix marks a deferred embedded image inside an artifact-view
// HTML shell. The frontend replaces it with a local blob:/data: URL fetched on
// demand and cached across artifact revisions by asset SHA-256.
const ArtifactAssetPrefix = "clawdline-artifact-asset://"

const artifactDeferredMinBytes = 32 << 10

// ArtifactAssetMeta describes one embedded image extracted from an HTML artifact.
type ArtifactAssetMeta struct {
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type"`
	Bytes     int64  `json:"bytes"`
}

// ArtifactAssetData holds the immutable decoded bytes of one extracted image.
type ArtifactAssetData struct {
	MediaType string
	Data      []byte
}

// ArtifactMediaSplit is the deterministic separation of an HTML artifact into
// its lightweight HTML shell plus content-addressed embedded images.
type ArtifactMediaSplit struct {
	ShellHTML string
	Assets    []ArtifactAssetMeta
	BySHA256  map[string]ArtifactAssetData
	sizeBytes int
}

var artifactDataImagePattern = regexp.MustCompile(`data:(image/(?:png|jpeg|webp|gif));base64,([A-Za-z0-9+/=\r\n]+)`)

// SplitArtifactMedia extracts large inline data:image/...;base64 payloads from
// verified UTF-8 HTML bytes, replacing each with ArtifactAssetPrefix + sha256.
// Tiny inline assets (< 32 KiB), oversized assets (> MaxArtifactDeferredAssetBytes),
// or malformed base64 stay inline untouched so rendering never breaks.
func SplitArtifactMedia(htmlBytes []byte) ArtifactMediaSplit {
	matches := artifactDataImagePattern.FindAllSubmatchIndex(htmlBytes, -1)
	if len(matches) == 0 {
		s := string(htmlBytes)
		return ArtifactMediaSplit{ShellHTML: s, Assets: []ArtifactAssetMeta{}, BySHA256: map[string]ArtifactAssetData{}, sizeBytes: len(s)}
	}
	var out bytes.Buffer
	out.Grow(len(htmlBytes))
	assets := make([]ArtifactAssetMeta, 0, len(matches))
	bySHA := make(map[string]ArtifactAssetData, len(matches))
	totalData := 0
	cursor := 0
	for _, loc := range matches {
		fullStart, fullEnd := loc[0], loc[1]
		mimeStart, mimeEnd := loc[2], loc[3]
		b64Start, b64End := loc[4], loc[5]

		out.Write(htmlBytes[cursor:fullStart])
		cursor = fullEnd

		rawB64 := bytes.Map(func(r rune) rune {
			if r == '\r' || r == '\n' {
				return -1
			}
			return r
		}, htmlBytes[b64Start:b64End])

		// Fast pre-check before decoding: skip small or oversized payloads.
		estLen := base64.StdEncoding.DecodedLen(len(rawB64))
		if estLen < artifactDeferredMinBytes || estLen > pa.MaxArtifactDeferredAssetBytes+3 {
			out.Write(htmlBytes[fullStart:fullEnd])
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(string(rawB64))
		if err != nil || len(decoded) < artifactDeferredMinBytes || len(decoded) > pa.MaxArtifactDeferredAssetBytes {
			out.Write(htmlBytes[fullStart:fullEnd])
			continue
		}
		mediaType := strings.ToLower(string(htmlBytes[mimeStart:mimeEnd]))
		if !validArtifactImageMagic(mediaType, decoded) {
			out.Write(htmlBytes[fullStart:fullEnd])
			continue
		}
		sum := sha256.Sum256(decoded)
		digest := hex.EncodeToString(sum[:])
		if _, exists := bySHA[digest]; !exists {
			bySHA[digest] = ArtifactAssetData{MediaType: mediaType, Data: decoded}
			assets = append(assets, ArtifactAssetMeta{SHA256: digest, MediaType: mediaType, Bytes: int64(len(decoded))})
			totalData += len(decoded)
		}
		out.WriteString(ArtifactAssetPrefix)
		out.WriteString(digest)
	}
	out.Write(htmlBytes[cursor:])
	shell := out.String()
	return ArtifactMediaSplit{
		ShellHTML: shell,
		Assets:    assets,
		BySHA256:  bySHA,
		sizeBytes: len(shell) + totalData,
	}
}

func validArtifactImageMagic(mediaType string, b []byte) bool {
	switch mediaType {
	case "image/png":
		return len(b) >= 8 && b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G'
	case "image/jpeg":
		return len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff
	case "image/gif":
		return len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a")
	case "image/webp":
		return len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
	default:
		return false
	}
}

// ArtifactMediaCache holds parsed HTML artifact splits keyed by the verified
// artifact output SHA-256 so parallel artifact-asset fetches do not re-read or
// re-parse the HTML snapshot from disk.
type ArtifactMediaCache struct {
	mu      sync.Mutex
	limit   int
	held    int
	evicted int64
	lastAt  time.Time
	tick    uint64
	entries map[string]*artifactMediaEntry
}

type artifactMediaEntry struct {
	split ArtifactMediaSplit
	used  uint64
}

func NewArtifactMediaCache(limit int) *ArtifactMediaCache {
	if limit <= 0 {
		limit = pa.MaxArtifactAssetCacheBytes
	}
	return &ArtifactMediaCache{limit: limit, entries: map[string]*artifactMediaEntry{}}
}

func (c *ArtifactMediaCache) Get(outputSHA256 string) (ArtifactMediaSplit, bool) {
	if c == nil || outputSHA256 == "" {
		return ArtifactMediaSplit{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[outputSHA256]
	if !ok {
		return ArtifactMediaSplit{}, false
	}
	c.tick++
	e.used = c.tick
	return e.split, true
}

func (c *ArtifactMediaCache) Put(outputSHA256 string, split ArtifactMediaSplit) {
	if c == nil || outputSHA256 == "" || split.sizeBytes > c.limit {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prior, ok := c.entries[outputSHA256]; ok {
		c.held -= prior.split.sizeBytes
	}
	c.tick++
	c.entries[outputSHA256] = &artifactMediaEntry{split: split, used: c.tick}
	c.held += split.sizeBytes
	for c.held > c.limit {
		oldest, oldestUsed := "", uint64(0)
		for k, e := range c.entries {
			if oldest == "" || e.used < oldestUsed {
				oldest, oldestUsed = k, e.used
			}
		}
		if oldest == "" {
			break
		}
		c.held -= c.entries[oldest].split.sizeBytes
		delete(c.entries, oldest)
		c.evicted++
		c.lastAt = time.Now().UTC()
	}
}

// Reading reports the cache's live occupancy and eviction counters for capacity diagnostics.
func (c *ArtifactMediaCache) Reading() (held int64, entries int, evicted int64, lastAt time.Time) {
	if c == nil {
		return 0, 0, 0, time.Time{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return int64(c.held), len(c.entries), c.evicted, c.lastAt
}
