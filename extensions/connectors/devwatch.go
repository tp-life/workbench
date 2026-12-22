package connectors

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/workbench/connector"
)

/*
 * Development mode (local, per connector): UI assets are served no-store, and every devInterval
 * the manifest (with ETag) and every UI file this device has loaded are checked; any change bumps
 * ui_nonce, so open pages reload the connector UI by themselves. Only enabled, trusted connectors
 * with dev mode on are polled.
 */

const (
	devInterval   = 2 * time.Second
	maxDevWatched = 64
)

// noteServed remembers a UI file loaded in dev mode (the set the dev watcher hashes).
func (m *Module) noteServed(id, rel string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.devServed == nil {
		m.devServed = map[string]map[string]struct{}{}
	}
	set := m.devServed[id]
	if set == nil {
		set = map[string]struct{}{}
		m.devServed[id] = set
	}
	if len(set) < maxDevWatched {
		set[rel] = struct{}{}
	}
}

func (m *Module) forgetDev(id string) {
	m.mu.Lock()
	delete(m.devServed, id)
	delete(m.devHash, id)
	m.mu.Unlock()
}

func (m *Module) devLoop() {
	defer m.wg.Done()
	t := time.NewTicker(devInterval)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.devTick()
		}
	}
}

func (m *Module) devTick() {
	list, err := m.loadAll()
	if err != nil {
		return
	}
	watching := map[string]bool{}
	for _, e := range list {
		if e.l == nil || !e.l.DevMode || !m.active(e) || m.statusOf(e.c.ID).State != connector.StateOK {
			continue
		}
		watching[e.c.ID] = true
		ctx, cancel := context.WithTimeout(context.Background(), devInterval*2)
		m.devCheck(ctx, e)
		cancel()
	}
	m.mu.Lock()
	for id := range m.devHash {
		if !watching[id] {
			delete(m.devHash, id)
		}
	}
	m.mu.Unlock()
}

// devCheck refreshes the manifest (a new revision bumps the nonce there) and hashes the loaded UI
// files; a different hash than last time bumps the nonce.
func (m *Module) devCheck(ctx context.Context, e entry) {
	nonce := e.l.UINonce
	if err := m.refresh(ctx, e.c.ID, false); err != nil {
		return
	}
	ne, err := m.load(e.c.ID)
	if err != nil || ne.mf == nil || !m.active(*ne) || ne.mf.UI.Mode == "iframe" {
		return // embedded pages reload through the toolbar; only the manifest is watched for them
	}
	m.mu.Lock()
	rels := make([]string, 0, len(m.devServed[e.c.ID]))
	for rel := range m.devServed[e.c.ID] {
		rels = append(rels, rel)
	}
	prev := m.devHash[e.c.ID]
	m.mu.Unlock()
	if len(rels) == 0 {
		// Nothing loaded yet in dev mode: at least watch the entry and the style.
		rels = append(rels, ne.mf.UI.Entry)
		if ne.mf.UI.Style != "" {
			rels = append(rels, ne.mf.UI.Style)
		}
	}
	sort.Strings(rels)
	h := sha256.New()
	base := strings.TrimRight(ne.effectiveURL()+ne.mf.UI.BasePath, "/")
	for _, rel := range rels {
		h.Write([]byte(rel + "\x00"))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+rel, nil)
		if err != nil {
			continue
		}
		authorize(req, ne.c)
		resp, err := m.client(0).Do(req)
		if err != nil {
			return // offline mid-check: keep the old hash
		}
		h.Write([]byte(resp.Status + "\x00"))
		_, _ = io.Copy(h, io.LimitReader(resp.Body, maxAssetBytes))
		resp.Body.Close()
	}
	sum := hex.EncodeToString(h.Sum(nil))
	m.mu.Lock()
	if m.devHash == nil {
		m.devHash = map[string]string{}
	}
	m.devHash[e.c.ID] = sum
	m.mu.Unlock()
	if prev == "" || prev == sum || ne.l.UINonce != nonce {
		return // first look, unchanged, or the manifest refresh already reloaded it
	}
	m.bumpNonce(e.c.ID, title(*ne)+" 界面文件已变化，已重新加载")
}

// bumpNonce makes open pages reload the connector UI.
func (m *Module) bumpNonce(id, msg string) {
	unlock := m.lockRefresh(id)
	l, err := m.st.GetDynamicConnectorLocal(id)
	if err != nil {
		unlock()
		return
	}
	l.UINonce++
	err = m.st.SaveDynamicConnectorLocal(*l)
	unlock()
	if err == nil {
		m.changed(id, l.UINonce, msg)
	}
}
