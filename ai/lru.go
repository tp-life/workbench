package ai

import (
	"container/list"
	"sync"
)

// lru is a byte-bounded cache of synthesized clips.
type lru struct {
	mu    sync.Mutex
	max   int
	size  int
	order *list.List
	items map[string]*list.Element
}

type lruEntry struct {
	key string
	val []byte
}

func newLRU(max int) *lru {
	return &lru{max: max, order: list.New(), items: map[string]*list.Element{}}
}

func (c *lru) get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*lruEntry).val, true
	}
	return nil, false
}

func (c *lru) put(k string, v []byte) {
	if len(v) > c.max/4 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[k]; ok {
		c.size -= len(el.Value.(*lruEntry).val)
		el.Value.(*lruEntry).val = v
		c.size += len(v)
		c.order.MoveToFront(el)
	} else {
		c.items[k] = c.order.PushFront(&lruEntry{k, v})
		c.size += len(v)
	}
	for c.size > c.max {
		el := c.order.Back()
		if el == nil {
			break
		}
		e := el.Value.(*lruEntry)
		c.order.Remove(el)
		delete(c.items, e.key)
		c.size -= len(e.val)
	}
}
