package torrstor

import "server/settings"

// UpdatePolicy synchronizes with eviction: once Keep has been enabled and this
// call returns, an already-running cleanup cannot evict any more pieces.
func (c *Cache) UpdatePolicy(p settings.TorrentCachePolicy) {
	c.muRemove.Lock()
	defer c.muRemove.Unlock()
	c.policy.Store(&p)
}

func (c *Cache) Policy() settings.TorrentCachePolicy {
	if p := c.policy.Load(); p != nil {
		return *p
	}
	return settings.TorrentCachePolicy{}
}

func (c *Cache) Capacity() int64 {
	if p := c.Policy(); p.CacheSize > 0 {
		return p.CacheSize
	}
	return c.capacity
}

func (c *Cache) ReadAhead() int64 {
	if p := c.Policy(); p.ReadAhead != nil {
		return int64(*p.ReadAhead)
	}
	return int64(settings.BTsets.ReaderReadAHead)
}

func (c *Cache) DiskPath() string { return c.diskPath }
