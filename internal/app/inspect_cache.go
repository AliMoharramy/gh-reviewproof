package app

import (
	"context"
	"fmt"
	"io"
	"math"
	"sync"
	"sync/atomic"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/patch"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

type comparisonKey struct {
	repository string
	original   domain.SHA
	head       domain.SHA
}

type fileKey struct {
	repository string
	commit     domain.SHA
	path       string
}

type patchKey struct {
	repository       string
	original         domain.SHA
	head             domain.SHA
	path             string
	algorithmVersion string
}

type comparisonCacheEntry struct {
	summary  ComparisonSummary
	selected map[string]comparisonSelection
	lease    ports.ReconciliationLease
}

type comparisonSelection struct {
	file       domain.FileComparisonObservation
	additions  domain.Observation[int64]
	deletions  domain.Observation[int64]
	changes    domain.Observation[int64]
	blobSHA    domain.Observation[domain.SHA]
	patchState patch.PatchInputState
	patchBytes []byte
	patchSize  int
}

type patchCacheEntry struct {
	result domain.PatchResult
	lease  ports.ReconciliationLease
}

type fileSnapshot struct {
	summary          FileEvidenceSummary
	content          []byte
	contentAvailable bool
	cacheable        bool
	resourceLimited  bool
	fatal            bool
	lease            ports.ReconciliationLease
	mu               *sync.Mutex
	released         bool
}

var fileSnapshotMutexInit sync.Mutex

func (snapshot *fileSnapshot) mutex() *sync.Mutex {
	fileSnapshotMutexInit.Lock()
	if snapshot.mu == nil {
		snapshot.mu = &sync.Mutex{}
	}
	mutex := snapshot.mu
	fileSnapshotMutexInit.Unlock()
	return mutex
}

func (snapshot *fileSnapshot) Release() {
	if snapshot == nil {
		return
	}
	mutex := snapshot.mutex()
	mutex.Lock()
	if snapshot.released {
		mutex.Unlock()
		return
	}
	clear(snapshot.content)
	snapshot.content = nil
	clear(snapshot.summary.Limitations)
	snapshot.summary.Limitations = nil
	snapshot.contentAvailable = false
	snapshot.released = true
	lease := snapshot.lease
	snapshot.lease = nil
	mutex.Unlock()
	if lease != nil {
		lease.Release()
	}
}

type fileFlight struct {
	done      chan struct{}
	snapshot  *fileSnapshot
	readers   int
	ephemeral bool
}

type inspectCache struct {
	mu          *sync.Mutex
	released    bool
	admission   ports.ReconciliationAdmission
	comparisons map[comparisonKey]comparisonCacheEntry
	files       map[fileKey]*fileSnapshot
	inflight    map[fileKey]*fileFlight
	patches     map[patchKey]patchCacheEntry
	leases      []ports.ReconciliationLease
	fileHits    *atomic.Uint64
	fileMisses  *atomic.Uint64
	fileWaits   *atomic.Uint64
	patchHits   *atomic.Uint64
	patchMisses *atomic.Uint64
}

type inspectCacheStats struct {
	FileHits    uint64
	FileMisses  uint64
	FileWaits   uint64
	PatchHits   uint64
	PatchMisses uint64
}

func (comparisonCacheEntry) String() string   { return "comparisonCacheEntry(<details omitted>)" }
func (comparisonCacheEntry) GoString() string { return "comparisonCacheEntry(<details omitted>)" }
func (comparisonCacheEntry) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "comparisonCacheEntry(<details omitted>)")
}

func (comparisonSelection) String() string   { return "comparisonSelection(<patch omitted>)" }
func (comparisonSelection) GoString() string { return "comparisonSelection(<patch omitted>)" }
func (comparisonSelection) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "comparisonSelection(<patch omitted>)")
}

func (patchCacheEntry) String() string   { return "patchCacheEntry(<verified facts omitted>)" }
func (patchCacheEntry) GoString() string { return "patchCacheEntry(<verified facts omitted>)" }
func (patchCacheEntry) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "patchCacheEntry(<verified facts omitted>)")
}

func (fileSnapshot) String() string   { return "fileSnapshot(<source bytes omitted>)" }
func (fileSnapshot) GoString() string { return "fileSnapshot(<source bytes omitted>)" }
func (fileSnapshot) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "fileSnapshot(<source bytes omitted>)")
}

func (fileFlight) String() string   { return "fileFlight(<snapshot omitted>)" }
func (fileFlight) GoString() string { return "fileFlight(<snapshot omitted>)" }
func (fileFlight) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "fileFlight(<snapshot omitted>)")
}

func (inspectCache) String() string   { return "inspectCache(<cached data omitted>)" }
func (inspectCache) GoString() string { return "inspectCache(<cached data omitted>)" }
func (inspectCache) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "inspectCache(<cached data omitted>)")
}

func (cache *inspectCache) stats() inspectCacheStats {
	if cache == nil {
		return inspectCacheStats{}
	}
	return inspectCacheStats{FileHits: cache.fileHits.Load(), FileMisses: cache.fileMisses.Load(),
		FileWaits: cache.fileWaits.Load(), PatchHits: cache.patchHits.Load(), PatchMisses: cache.patchMisses.Load()}
}

func newInspectCache(admission ports.ReconciliationAdmission) *inspectCache {
	return &inspectCache{
		mu:          &sync.Mutex{},
		admission:   admission,
		comparisons: make(map[comparisonKey]comparisonCacheEntry),
		files:       make(map[fileKey]*fileSnapshot),
		inflight:    make(map[fileKey]*fileFlight),
		patches:     make(map[patchKey]patchCacheEntry),
		fileHits:    &atomic.Uint64{},
		fileMisses:  &atomic.Uint64{},
		fileWaits:   &atomic.Uint64{},
		patchHits:   &atomic.Uint64{},
		patchMisses: &atomic.Uint64{},
	}
}

func (cache *inspectCache) reserve(bytes int64) (ports.ReconciliationLease, bool) {
	if cache == nil || cache.admission == nil || bytes < 0 {
		return nil, false
	}
	lease, err := cache.admission.Reserve(bytes)
	if err != nil || lease == nil {
		if lease != nil {
			lease.Release()
		}
		return nil, false
	}
	return lease, true
}

func (cache *inspectCache) addLease(lease ports.ReconciliationLease) bool {
	if cache == nil || lease == nil {
		return false
	}
	cache.mu.Lock()
	if cache.released {
		cache.mu.Unlock()
		lease.Release()
		return false
	}
	cache.leases = append(cache.leases, lease)
	cache.mu.Unlock()
	return true
}

func (cache *inspectCache) comparison(key comparisonKey) (comparisonCacheEntry, bool) {
	if cache == nil {
		return comparisonCacheEntry{}, false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, ok := cache.comparisons[key]
	return entry, ok
}

func (cache *inspectCache) putComparison(key comparisonKey, entry comparisonCacheEntry) bool {
	if cache == nil {
		if entry.lease != nil {
			entry.lease.Release()
		}
		return false
	}
	cache.mu.Lock()
	if cache.released {
		cache.mu.Unlock()
		if entry.lease != nil {
			entry.lease.Release()
		}
		return false
	}
	if _, exists := cache.comparisons[key]; exists {
		cache.mu.Unlock()
		if entry.lease != nil {
			entry.lease.Release()
		}
		return false
	}
	cache.comparisons[key] = entry
	cache.mu.Unlock()
	return true
}

func (cache *inspectCache) patch(key patchKey) (patchCacheEntry, bool) {
	if cache == nil {
		return patchCacheEntry{}, false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, ok := cache.patches[key]
	if ok {
		cache.patchHits.Add(1)
	} else {
		cache.patchMisses.Add(1)
	}
	return entry, ok
}

func (cache *inspectCache) putPatch(key patchKey, entry patchCacheEntry) bool {
	if cache == nil || !entry.result.HasVerifiedFacts() || entry.lease == nil {
		if entry.lease != nil {
			entry.lease.Release()
		}
		return false
	}
	cache.mu.Lock()
	if cache.released {
		cache.mu.Unlock()
		entry.lease.Release()
		return false
	}
	if _, exists := cache.patches[key]; exists {
		cache.mu.Unlock()
		entry.lease.Release()
		return false
	}
	cache.patches[key] = entry
	cache.mu.Unlock()
	return true
}

// discardAttemptStructural drops comparisons, patch facts and raw patch bytes
// after a pinned head changes while retaining only exact immutable file
// snapshots eligible for the next attempt's commit/path keys. Inspect joins
// all workers before this method is called, so no reader may borrow these maps.
func (cache *inspectCache) discardAttemptStructural() bool {
	if cache == nil {
		return false
	}
	cache.mu.Lock()
	if cache.released {
		cache.mu.Unlock()
		return true
	}
	if len(cache.inflight) != 0 {
		cache.mu.Unlock()
		return false
	}
	leases := append([]ports.ReconciliationLease(nil), cache.leases...)
	for key, entry := range cache.comparisons {
		if entry.lease != nil {
			leases = append(leases, entry.lease)
		}
		clear(entry.summary.Issues)
		for path, selected := range entry.selected {
			clear(selected.patchBytes)
			selected.patchBytes = nil
			entry.selected[path] = selected
		}
		clear(entry.selected)
		delete(cache.comparisons, key)
	}
	for key, entry := range cache.patches {
		if entry.lease != nil {
			leases = append(leases, entry.lease)
		}
		delete(cache.patches, key)
	}
	clear(cache.leases)
	cache.leases = nil
	cache.mu.Unlock()
	for _, lease := range leases {
		if lease != nil {
			lease.Release()
		}
	}
	return true
}

// file obtains an immutable per-attempt snapshot. Successful verified facts
// stay cached until attempt release. Failed or incomplete acquisitions are
// shared only with callers already waiting on that producer.
func (cache *inspectCache) file(
	ctx context.Context,
	key fileKey,
	load func(context.Context) (*fileSnapshot, bool),
) (*fileSnapshot, func(), bool) {
	if cache == nil || ctx == nil || load == nil {
		return nil, nil, false
	}
	if ctx.Err() != nil {
		return nil, nil, false
	}
	cache.mu.Lock()
	if cache.released {
		cache.mu.Unlock()
		return nil, nil, false
	}
	if snapshot := cache.files[key]; snapshot != nil {
		if ctx.Err() != nil {
			cache.mu.Unlock()
			return nil, nil, false
		}
		cache.mu.Unlock()
		cache.fileHits.Add(1)
		return snapshot, func() {}, true
	}
	if flight := cache.inflight[key]; flight != nil {
		if ctx.Err() != nil {
			cache.mu.Unlock()
			return nil, nil, false
		}
		flight.readers++
		cache.mu.Unlock()
		cache.fileWaits.Add(1)
		select {
		case <-ctx.Done():
			cache.releaseFlightReader(key, flight)
			return nil, nil, false
		case <-flight.done:
			if flight.snapshot == nil {
				cache.releaseFlightReader(key, flight)
				return nil, nil, false
			}
			if !flight.ephemeral {
				return flight.snapshot, func() {}, true
			}
			return flight.snapshot, func() { cache.releaseFlightReader(key, flight) }, true
		}
	}
	flight := &fileFlight{done: make(chan struct{}), readers: 1}
	cache.inflight[key] = flight
	cache.mu.Unlock()
	cache.fileMisses.Add(1)

	snapshot, cacheable := load(ctx)
	cache.mu.Lock()
	flight.snapshot = snapshot
	flight.ephemeral = !cacheable
	if cacheable && snapshot != nil && !cache.released {
		snapshot.cacheable = true
		cache.files[key] = snapshot
		// The snapshot is now the source of truth for later callers. Existing
		// waiters retain their local flight pointer, so completed cacheable loads
		// no longer belong in the active-reader set used during C17 invalidation.
		delete(cache.inflight, key)
		flight.ephemeral = false
	} else {
		delete(cache.inflight, key)
	}
	close(flight.done)
	readersRemain := flight.ephemeral && flight.readers > 0
	if flight.ephemeral && !readersRemain && snapshot != nil {
		flight.snapshot = nil
	}
	cache.mu.Unlock()
	if flight.ephemeral && !readersRemain && snapshot != nil {
		snapshot.Release()
		return nil, nil, false
	}
	if snapshot == nil {
		return nil, nil, false
	}
	if flight.ephemeral {
		return snapshot, func() { cache.releaseFlightReader(key, flight) }, true
	}
	return snapshot, func() {}, true
}

func (cache *inspectCache) releaseFlightReader(key fileKey, flight *fileFlight) {
	if cache == nil || flight == nil {
		return
	}
	cache.mu.Lock()
	if flight.readers > 0 {
		flight.readers--
	}
	var release *fileSnapshot
	if flight.ephemeral && flight.readers == 0 {
		release = flight.snapshot
		flight.snapshot = nil
		if cache.inflight[key] == flight {
			delete(cache.inflight, key)
		}
	}
	cache.mu.Unlock()
	if release != nil {
		release.Release()
	}
}

func (cache *inspectCache) Release() {
	if cache == nil {
		return
	}
	cache.mu.Lock()
	if cache.released {
		cache.mu.Unlock()
		return
	}
	cache.released = true
	files := make([]*fileSnapshot, 0, len(cache.files))
	for _, snapshot := range cache.files {
		files = append(files, snapshot)
	}
	leases := append([]ports.ReconciliationLease(nil), cache.leases...)
	for _, entry := range cache.comparisons {
		if entry.lease != nil {
			leases = append(leases, entry.lease)
		}
		clear(entry.summary.Issues)
		for path, selected := range entry.selected {
			clear(selected.patchBytes)
			selected.patchBytes = nil
			entry.selected[path] = selected
		}
		clear(entry.selected)
	}
	for _, entry := range cache.patches {
		if entry.lease != nil {
			leases = append(leases, entry.lease)
		}
	}
	flights := make([]*fileFlight, 0, len(cache.inflight))
	for _, flight := range cache.inflight {
		flights = append(flights, flight)
	}
	cache.files = nil
	cache.comparisons = nil
	cache.patches = nil
	cache.inflight = nil
	cache.leases = nil
	cache.mu.Unlock()
	for _, snapshot := range files {
		snapshot.Release()
	}
	for _, lease := range leases {
		lease.Release()
	}
	for _, flight := range flights {
		cache.mu.Lock()
		if flight.ephemeral && flight.readers == 0 {
			snapshot := flight.snapshot
			flight.snapshot = nil
			cache.mu.Unlock()
			if snapshot != nil {
				snapshot.Release()
			}
		} else {
			cache.mu.Unlock()
		}
	}
}

func estimateCacheEntryBytes(key fileKey) (int64, bool) {
	const base = int64(512)
	keyBytes := int64(len(key.repository)) + int64(len(key.path))
	if keyBytes < 0 || keyBytes > math.MaxInt64-base {
		return 0, false
	}
	return base + keyBytes, true
}

func estimateComparisonEntryBytes(key comparisonKey, patchBytes int) (int64, bool) {
	const base = int64(768)
	keyBytes := int64(len(key.repository))
	if keyBytes < 0 || keyBytes > math.MaxInt64-base || patchBytes < 0 || int64(patchBytes) > math.MaxInt64-base-keyBytes {
		return 0, false
	}
	return base + keyBytes + int64(patchBytes), true
}

func estimatePatchReplayBytes(patchBytes int) (int64, bool) {
	estimate, ok := patch.ReplayMemoryEstimateBytes(patchBytes)
	if !ok || estimate > uint64(math.MaxInt64) {
		return 0, false
	}
	return int64(estimate), true
}
