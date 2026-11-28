package thumbnail

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"
)

const (
	cacheByteLimit  = 64 << 20
	cacheEntryLimit = 2048
	maxWorkers      = 2
	maxPending      = 24
	workTimeout     = 20 * time.Second
)

// ErrBusy 表示等待生成缩略图的独立文件已达到上限。
var ErrBusy = errors.New("thumbnail generation busy")

var errGenerationFailed = errors.New("thumbnail generation failed")

// Key 标识资料库中文件的对象版本及缩略图规格。
type Key struct {
	LibraryID  uint64
	NodeID     uint64
	Provider   string
	Bucket     string
	StorageKey string
	Variant    Variant
}

type cacheEntry struct {
	key   Key
	image Rendition
}

type pendingWork struct {
	done  chan struct{}
	image Rendition
	err   error
}

// Cache 在后端进程内共享缩略图，按最近使用顺序回收。
type Cache struct {
	mutex   sync.Mutex
	entries map[Key]*list.Element
	order   list.List
	bytes   int
	pending map[Key]*pendingWork
	workers chan struct{}
}

// NewCache 建立有界的缩略图缓存及生成队列。
func NewCache() *Cache {
	return &Cache{
		entries: make(map[Key]*list.Element),
		pending: make(map[Key]*pendingWork),
		workers: make(chan struct{}, maxWorkers),
	}
}

// Get 返回已有缩略图或合并同版本、同规格的生成。调用方不得修改返回的图片字节。
func (c *Cache) Get(
	ctx context.Context,
	key Key,
	generate func(context.Context) (Rendition, error),
) (Rendition, error) {
	if err := ctx.Err(); err != nil {
		return Rendition{}, err
	}
	c.mutex.Lock()
	if entry := c.entries[key]; entry != nil {
		c.order.MoveToFront(entry)
		image := entry.Value.(cacheEntry).image
		c.mutex.Unlock()
		return image, nil
	}
	work := c.pending[key]
	if work == nil {
		if len(c.pending) >= maxPending {
			c.mutex.Unlock()
			return Rendition{}, ErrBusy
		}
		work = &pendingWork{done: make(chan struct{})}
		c.pending[key] = work
		// 有界任务独立于单个请求。滚动退出的请求不会中断其他设备正在等待的相同图片。
		go c.complete(context.WithoutCancel(ctx), key, work, generate)
	}
	c.mutex.Unlock()

	select {
	case <-ctx.Done():
		return Rendition{}, ctx.Err()
	case <-work.done:
		return work.image, work.err
	}
}

func (c *Cache) complete(
	parent context.Context,
	key Key,
	work *pendingWork,
	generate func(context.Context) (Rendition, error),
) {
	ctx, cancel := context.WithTimeout(parent, workTimeout)
	defer cancel()
	work.image, work.err = c.run(ctx, generate)

	c.mutex.Lock()
	defer c.mutex.Unlock()
	if work.err == nil {
		c.insert(key, work.image)
	}
	delete(c.pending, key)
	close(work.done)
}

func (c *Cache) run(
	ctx context.Context,
	generate func(context.Context) (Rendition, error),
) (image Rendition, err error) {
	select {
	case c.workers <- struct{}{}:
	case <-ctx.Done():
		return Rendition{}, ctx.Err()
	}
	defer func() {
		<-c.workers
		// 独立生成任务不会经过 HTTP panic recovery。
		if recover() != nil {
			image, err = Rendition{}, errGenerationFailed
		}
	}()
	if err := ctx.Err(); err != nil {
		return Rendition{}, err
	}
	return generate(ctx)
}

func (c *Cache) insert(key Key, image Rendition) {
	c.bytes += len(image.Bytes)
	c.entries[key] = c.order.PushFront(cacheEntry{key: key, image: image})
	for c.bytes > cacheByteLimit || c.order.Len() > cacheEntryLimit {
		oldest := c.order.Back()
		entry := oldest.Value.(cacheEntry)
		c.bytes -= len(entry.image.Bytes)
		delete(c.entries, entry.key)
		c.order.Remove(oldest)
	}
}
