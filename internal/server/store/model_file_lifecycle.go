package store

import "sync"

func modelFileKeys(ref FileRef) []FileRef {
	if ref.NodeID == 0 {
		return []FileRef{ref}
	}
	shared := ref
	shared.NodeID = 0
	return []FileRef{ref, shared}
}

// tryPinModelFiles protects selected files through instance commit or a path
// registration. Shared keys aggregate readers on every node, including nodes
// that become applicable after a shared deletion starts.
func (s *Store) tryPinModelFiles(refs []FileRef) (func(), bool) {
	keys := make(map[FileRef]struct{}, 2*len(refs))
	for _, ref := range refs {
		for _, key := range modelFileKeys(ref) {
			keys[key] = struct{}{}
		}
	}
	g := &s.cacheLifecycle
	g.mu.Lock()
	defer g.mu.Unlock()
	for key := range keys {
		if g.files[key] < 0 {
			return nil, false
		}
	}
	if g.files == nil {
		g.files = make(map[FileRef]int)
	}
	for key := range keys {
		g.files[key]++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			for key := range keys {
				g.files[key]--
				if g.files[key] == 0 {
					delete(g.files, key)
				}
			}
		})
	}, true
}

// TryEvictModelFile reserves a local file or a shared model and all of its
// node caches. Hold through the remote deletion and final index transaction.
// It never waits for RPC or database work and does not enumerate fleet nodes.
func (s *Store) TryEvictModelFile(ref FileRef) (func(), bool) {
	g := &s.cacheLifecycle
	g.mu.Lock()
	defer g.mu.Unlock()
	shared := ref
	shared.NodeID = 0
	if g.files[ref] != 0 || g.files[shared] < 0 {
		return nil, false
	}
	if g.files == nil {
		g.files = make(map[FileRef]int)
	}
	g.files[ref] = -1
	if ref.NodeID != 0 {
		g.files[shared]++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			delete(g.files, ref)
			if ref.NodeID != 0 {
				g.files[shared]--
				if g.files[shared] == 0 {
					delete(g.files, shared)
				}
			}
		})
	}, true
}
