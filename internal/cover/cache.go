package cover

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultCacheMaxBytes   = 128 << 20
	defaultCacheMaxEntries = 512
)

var safeCachePart = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// CacheMeta describes one cached image without reading its bytes. Width and
// Height come from the decoded image header, not the response body.
type CacheMeta struct {
	ContentType string    `json:"content_type"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	FetchedAt   time.Time `json:"fetched_at"`
	Size        int64     `json:"size"`
}

// MediaCache stores remote cover bytes on disk. The key contains the candidate
// identity (a hash of source and URL), so a replaced URL always receives a new
// cache entry and cannot be served an older image. The cache is bounded and
// prunes least-recently-used files instead of growing without limit.
type MediaCache struct {
	Dir        string
	MaxBytes   int64
	MaxEntries int

	mu     sync.Mutex
	loaded bool
	used   map[string]time.Time
	sizes  map[string]int64
	total  int64
}

func NewMediaCache(dir string) *MediaCache {
	return &MediaCache{
		Dir:        dir,
		MaxBytes:   defaultCacheMaxBytes,
		MaxEntries: defaultCacheMaxEntries,
		used:       map[string]time.Time{},
		sizes:      map[string]int64{},
	}
}

func (c *MediaCache) path(movieID, candidateID string) (string, string) {
	movie := safeCachePart.ReplaceAllString(movieID, "_")
	if movie == "" {
		movie = "movie"
	}
	candidate := safeCachePart.ReplaceAllString(candidateID, "_")
	if candidate == "" {
		candidate = "candidate"
	}
	base := filepath.Join(c.Dir, movie, candidate)
	return base + ".img", base + ".json"
}

func (c *MediaCache) Get(movieID, candidateID string) ([]byte, CacheMeta, bool) {
	if c == nil || strings.TrimSpace(c.Dir) == "" {
		return nil, CacheMeta{}, false
	}
	imagePath, metaPath := c.path(movieID, candidateID)
	meta, ok := c.readMeta(metaPath)
	if !ok {
		return nil, CacheMeta{}, false
	}
	data, err := os.ReadFile(imagePath)
	if err != nil || int64(len(data)) != meta.Size || len(data) == 0 {
		return nil, CacheMeta{}, false
	}
	now := time.Now()
	_ = os.Chtimes(imagePath, now, now)
	c.mu.Lock()
	c.ensureLoadedLocked()
	// A concurrent eviction may have removed the entry between the read and
	// this update; only refresh a path the index still knows about.
	if _, indexed := c.sizes[imagePath]; indexed {
		c.used[imagePath] = now
	}
	c.mu.Unlock()
	return data, meta, true
}

func (c *MediaCache) Info(movieID, candidateID string) (CacheMeta, bool) {
	if c == nil {
		return CacheMeta{}, false
	}
	_, metaPath := c.path(movieID, candidateID)
	return c.readMeta(metaPath)
}

func (c *MediaCache) readMeta(path string) (CacheMeta, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return CacheMeta{}, false
	}
	var meta CacheMeta
	if err := json.Unmarshal(raw, &meta); err != nil || meta.Size <= 0 {
		return CacheMeta{}, false
	}
	return meta, true
}

func (c *MediaCache) Put(movieID, candidateID, contentType string, width, height int, data []byte) (CacheMeta, error) {
	if c == nil || strings.TrimSpace(c.Dir) == "" {
		return CacheMeta{}, errors.New("cover cache directory is required")
	}
	if len(data) == 0 {
		return CacheMeta{}, errors.New("cover image is empty")
	}
	meta := CacheMeta{
		ContentType: contentType, Width: width, Height: height,
		FetchedAt: time.Now().UTC(), Size: int64(len(data)),
	}
	encoded, err := json.Marshal(meta)
	if err != nil {
		return CacheMeta{}, err
	}
	imagePath, metaPath := c.path(movieID, candidateID)
	if err := os.MkdirAll(filepath.Dir(imagePath), 0o700); err != nil {
		return CacheMeta{}, err
	}
	// Index the directory before writing. Loading afterwards would count the
	// file we just wrote once in ensureLoadedLocked and again in the delta
	// below.
	c.mu.Lock()
	c.ensureLoadedLocked()
	c.mu.Unlock()
	if err := writeAtomic(imagePath, data); err != nil {
		return CacheMeta{}, err
	}
	if err := writeAtomic(metaPath, encoded); err != nil {
		_ = os.Remove(imagePath)
		return CacheMeta{}, err
	}
	c.mu.Lock()
	c.ensureLoadedLocked()
	previous := c.sizes[imagePath]
	c.used[imagePath] = time.Now()
	c.sizes[imagePath] = meta.Size
	// Overwriting the same key adjusts the total instead of double counting.
	c.total += meta.Size - previous
	c.pruneLocked()
	c.mu.Unlock()
	return meta, nil
}

func writeAtomic(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".cover-cache-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func (c *MediaCache) ensureLoadedLocked() {
	if c.loaded {
		return
	}
	c.loaded = true
	if c.used == nil {
		c.used = map[string]time.Time{}
	}
	if c.sizes == nil {
		c.sizes = map[string]int64{}
	}
	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		return
	}
	for _, movie := range entries {
		if !movie.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(c.Dir, movie.Name()))
		if err != nil {
			continue
		}
		for _, file := range files {
			if file.IsDir() || !strings.HasSuffix(file.Name(), ".img") {
				continue
			}
			path := filepath.Join(c.Dir, movie.Name(), file.Name())
			info, err := file.Info()
			if err != nil {
				continue
			}
			c.used[path] = info.ModTime()
			c.sizes[path] = info.Size()
			c.total += info.Size()
		}
	}
}

func (c *MediaCache) pruneLocked() {
	maxEntries := c.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultCacheMaxEntries
	}
	maxBytes := c.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultCacheMaxBytes
	}
	if len(c.sizes) <= maxEntries && c.total <= maxBytes {
		return
	}
	type entry struct {
		path string
		used time.Time
	}
	all := make([]entry, 0, len(c.used))
	for path := range c.sizes {
		all = append(all, entry{path: path, used: c.used[path]})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].used.Before(all[j].used) })
	targetEntries := maxEntries * 4 / 5
	targetBytes := maxBytes * 4 / 5
	for _, item := range all {
		if len(c.sizes) <= targetEntries && c.total <= targetBytes {
			break
		}
		_ = os.Remove(item.path)
		_ = os.Remove(strings.TrimSuffix(item.path, ".img") + ".json")
		c.total -= c.sizes[item.path]
		delete(c.sizes, item.path)
		delete(c.used, item.path)
		_ = os.Remove(filepath.Dir(item.path))
	}
}
