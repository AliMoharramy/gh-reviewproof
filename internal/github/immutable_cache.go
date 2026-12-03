package github

import (
	"context"
	"sync"

	"github.com/AliMoharramy/gh-reviewproof/internal/domain"
	"github.com/AliMoharramy/gh-reviewproof/internal/ports"
)

const (
	// Covers the cache object, condition variable, and first bucket/header
	// slack for each lazily created typed map on the approved Go toolchain.
	immutableCacheBaseBytes      = int64(8 << 10)
	immutableCacheFlightBytes    = int64(512)
	immutableCommitEntryBytes    = int64(512)
	immutableTreeEntryBaseBytes  = int64(512)
	immutableTreeIndexEntryBytes = treeNameIndexEntryBytes
	maximumImmutableCacheFlights = 2
)

type immutableRepositoryKey struct {
	owner       [39]byte
	repository  [100]byte
	ownerLength uint8
	repoLength  uint8
}

type immutableObjectSHA [20]byte

type immutableCommitKey struct {
	repository immutableRepositoryKey
	commit     immutableObjectSHA
}

type immutableTreeKey struct {
	repository immutableRepositoryKey
	tree       immutableObjectSHA
}

type immutableCommitEntry struct {
	rootTreeSHA domain.SHA
	lease       *PayloadLease
}

type immutableTreeValue struct {
	mode      ports.GitFileMode
	object    ports.GitObjectType
	objectSHA domain.SHA
}

type immutableTreeEntry struct {
	index map[string]immutableTreeValue
	count int64
	lease *PayloadLease
}

type immutableCacheFlight struct {
	treeReadPermit chan struct{}

	done        chan struct{}
	cancel      context.CancelFunc
	failure     ports.BlobFailureKind
	finished    bool
	notified    bool
	flightKey   immutableCommitKey
	treeKey     immutableTreeKey
	commit      bool
	flightLease *PayloadLease
	entryLease  *PayloadLease
	treeWaiters int
	treePayload *Payload
}

type immutableCacheLookup struct {
	flight          *immutableCacheFlight
	producerContext context.Context
	bypass          bool
	failure         ports.BlobFailureKind
}

type immutableCommitLookup struct {
	immutableCacheLookup
	rootTreeSHA domain.SHA
	hit         bool
}

type immutableTreeLookup struct {
	immutableCacheLookup
	decoded    decodedTreeObject
	sharedTree *Payload
	hit        bool
}

type immutableCacheStats struct {
	commitHits             int64
	commitMisses           int64
	commitWaits            int64
	treeHits               int64
	treeMisses             int64
	treeWaits              int64
	producerCount          int64
	activeProducers        int
	maximumActiveProducers int
}

type immutableObjectCache struct {
	mu   sync.Mutex
	cond *sync.Cond

	invocation      *InvocationBudget
	budget          *PayloadBudget
	baseLease       *PayloadLease
	closed          bool
	releaseStarted  bool
	releaseComplete bool

	commits       map[immutableCommitKey]immutableCommitEntry
	trees         map[immutableTreeKey]immutableTreeEntry
	commitFlights map[immutableCommitKey]*immutableCacheFlight
	treeFlights   map[immutableTreeKey]*immutableCacheFlight
	treeWaiters   int
	stats         immutableCacheStats
}

func newImmutableObjectCache(invocation *InvocationBudget) (*immutableObjectCache, bool) {
	if invocation == nil || invocation.retained == nil {
		return nil, false
	}
	lease, err := invocation.retained.Reserve(immutableCacheBaseBytes)
	if err != nil {
		return nil, false
	}
	cache := &immutableObjectCache{invocation: invocation, budget: invocation.retained, baseLease: lease}
	cache.cond = sync.NewCond(&cache.mu)
	return cache, true
}

func (cache *immutableObjectCache) supports() bool {
	if cache == nil {
		return false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return !cache.closed && cache.budget != nil && cache.invocation != nil && !cache.invocation.isClosed() &&
		cache.budget == cache.invocation.RetainedPayloads()
}

func immutableRepository(repository ports.PublicRepositoryIdentity) (immutableRepositoryKey, bool) {
	if !repository.Valid() || repository.Visibility() != ports.VisibilityPublic {
		return immutableRepositoryKey{}, false
	}
	target := repository.Target()
	owner, name := target.Owner(), target.Repository()
	if len(owner) == 0 || len(owner) > 39 || len(name) == 0 || len(name) > 100 {
		return immutableRepositoryKey{}, false
	}
	var key immutableRepositoryKey
	key.ownerLength = uint8(len(owner))
	key.repoLength = uint8(len(name))
	for index := range owner {
		key.owner[index] = lowerASCIILetter(owner[index])
	}
	for index := range name {
		key.repository[index] = lowerASCIILetter(name[index])
	}
	return key, true
}

func lowerASCIILetter(value byte) byte {
	if value >= 'A' && value <= 'Z' {
		return value + ('a' - 'A')
	}
	return value
}

func immutableSHA(value domain.SHA) (immutableObjectSHA, bool) {
	text := value.String()
	if !value.Valid() || len(text) != 40 {
		return immutableObjectSHA{}, false
	}
	var result immutableObjectSHA
	for index := range result {
		high, highOK := hexNibble(text[index*2])
		low, lowOK := hexNibble(text[index*2+1])
		if !highOK || !lowOK {
			return immutableObjectSHA{}, false
		}
		result[index] = high<<4 | low
	}
	return result, true
}

func hexNibble(value byte) (byte, bool) {
	switch {
	case value >= '0' && value <= '9':
		return value - '0', true
	case value >= 'a' && value <= 'f':
		return value - 'a' + 10, true
	default:
		return 0, false
	}
}

func (cache *immutableObjectCache) contextFailure(ctx context.Context) ports.BlobFailureKind {
	if ctx == nil {
		return ports.BlobFailureInvalidContext
	}
	if kind := blobContextFailure(ctx.Err()); kind != "" {
		return kind
	}
	if cache == nil || cache.invocation == nil || cache.invocation.isClosed() {
		return ports.BlobFailureResourceLimit
	}
	if !cache.invocation.Deadline().After(cache.invocation.currentTime()) {
		return ports.BlobFailureDeadline
	}
	return ""
}

func (cache *immutableObjectCache) acquireCommit(ctx context.Context, key immutableCommitKey) immutableCommitLookup {
	for {
		if failure := cache.contextFailure(ctx); failure != "" {
			return immutableCommitLookup{immutableCacheLookup: immutableCacheLookup{failure: failure}}
		}
		cache.mu.Lock()
		if cache.closed || cache.invocation.isClosed() {
			cache.mu.Unlock()
			return immutableCommitLookup{immutableCacheLookup: immutableCacheLookup{failure: ports.BlobFailureResourceLimit}}
		}
		if entry, found := cache.commits[key]; found {
			cache.stats.commitHits++
			cache.mu.Unlock()
			if failure := cache.contextFailure(ctx); failure != "" {
				return immutableCommitLookup{immutableCacheLookup: immutableCacheLookup{failure: failure}}
			}
			return immutableCommitLookup{rootTreeSHA: entry.rootTreeSHA, hit: true}
		}
		if waiting, found := cache.commitFlights[key]; found {
			cache.stats.commitWaits++
			cache.mu.Unlock()
			if failure := waitImmutableFlight(cache, ctx, waiting); failure != "" {
				return immutableCommitLookup{immutableCacheLookup: immutableCacheLookup{failure: failure}}
			}
			continue
		}
		if cache.stats.activeProducers >= maximumImmutableCacheFlights {
			cache.stats.commitMisses++
			cache.mu.Unlock()
			return immutableCommitLookup{immutableCacheLookup: immutableCacheLookup{bypass: true}}
		}
		flight, producerContext, bypass := cache.newFlightLocked(ctx, true, key, immutableTreeKey{})
		if bypass {
			cache.stats.commitMisses++
			cache.mu.Unlock()
			return immutableCommitLookup{immutableCacheLookup: immutableCacheLookup{bypass: true}}
		}
		cache.stats.commitMisses++
		if cache.commitFlights == nil {
			cache.commitFlights = make(map[immutableCommitKey]*immutableCacheFlight)
		}
		cache.commitFlights[key] = flight
		cache.mu.Unlock()
		return immutableCommitLookup{immutableCacheLookup: immutableCacheLookup{
			flight: flight, producerContext: producerContext,
		}}
	}
}

func (cache *immutableObjectCache) acquireTree(
	ctx context.Context,
	key immutableTreeKey,
	requestedTree domain.SHA,
	segment string,
) immutableTreeLookup {
	for {
		if failure := cache.contextFailure(ctx); failure != "" {
			return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{failure: failure}}
		}
		cache.mu.Lock()
		if cache.closed || cache.invocation.isClosed() {
			cache.mu.Unlock()
			return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{failure: ports.BlobFailureResourceLimit}}
		}
		if entry, found := cache.trees[key]; found {
			cache.stats.treeHits++
			result := cachedTreeObservation(requestedTree, segment, entry)
			cache.mu.Unlock()
			if failure := cache.contextFailure(ctx); failure != "" {
				return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{failure: failure}}
			}
			return immutableTreeLookup{decoded: result, hit: true}
		}
		if waiting, found := cache.treeFlights[key]; found {
			cache.stats.treeWaits++
			waiting.treeWaiters++
			cache.treeWaiters++
			cache.mu.Unlock()
			lookup := waitImmutableTreeFlight(cache, ctx, waiting)
			if lookup.failure != "" || lookup.sharedTree != nil {
				return lookup
			}
			continue
		}
		if cache.stats.activeProducers >= maximumImmutableCacheFlights {
			cache.stats.treeMisses++
			cache.mu.Unlock()
			return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{bypass: true}}
		}
		flight, producerContext, bypass := cache.newFlightLocked(ctx, false, immutableCommitKey{}, key)
		if bypass {
			cache.stats.treeMisses++
			cache.mu.Unlock()
			return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{bypass: true}}
		}
		cache.stats.treeMisses++
		if cache.treeFlights == nil {
			cache.treeFlights = make(map[immutableTreeKey]*immutableCacheFlight)
		}
		cache.treeFlights[key] = flight
		cache.mu.Unlock()
		return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{
			flight: flight, producerContext: producerContext,
		}}
	}
}

func waitImmutableTreeFlight(
	cache *immutableObjectCache,
	ctx context.Context,
	flight *immutableCacheFlight,
) immutableTreeLookup {
	select {
	case <-ctx.Done():
		cache.finishTreeWait(flight)
		return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{failure: blobContextFailure(ctx.Err())}}
	case <-flight.done:
	}
	if failure := cache.contextFailure(ctx); failure != "" {
		cache.finishTreeWait(flight)
		return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{failure: failure}}
	}
	cache.mu.Lock()
	if flight.failure != "" {
		failure := flight.failure
		cache.mu.Unlock()
		cache.finishTreeWait(flight)
		return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{failure: failure}}
	}
	if flight.treePayload != nil {
		payload := flight.treePayload
		cache.mu.Unlock()
		return immutableTreeLookup{immutableCacheLookup: immutableCacheLookup{
			flight: flight,
		}, sharedTree: payload}
	}
	cache.mu.Unlock()
	cache.finishTreeWait(flight)
	return immutableTreeLookup{}
}

// newFlightLocked gives the first caller synchronous producer ownership. Its
// child context lets invocation release cancel that work; waiter cancellation
// only ends that wait. Producer failure wakes current waiters and removes the
// flight so a later caller can retry.
func (cache *immutableObjectCache) newFlightLocked(
	ctx context.Context,
	commit bool,
	commitKey immutableCommitKey,
	treeKey immutableTreeKey,
) (*immutableCacheFlight, context.Context, bool) {
	flightLease, err := cache.budget.Reserve(immutableCacheFlightBytes)
	if err != nil {
		return nil, nil, true
	}
	entryBytes := immutableCommitEntryBytes
	if !commit {
		entryBytes = immutableTreeEntryBaseBytes
	}
	entryLease, err := cache.budget.Reserve(entryBytes)
	if err != nil {
		flightLease.Release()
		return nil, nil, true
	}
	producerContext, cancel := context.WithCancel(ctx)
	flight := &immutableCacheFlight{
		done: make(chan struct{}), cancel: cancel, commit: commit,
		flightKey: commitKey, treeKey: treeKey,
		flightLease: flightLease, entryLease: entryLease,
	}
	if !commit {
		flight.treeReadPermit = make(chan struct{}, 1)
	}
	cache.stats.producerCount++
	cache.stats.activeProducers++
	if cache.stats.activeProducers > cache.stats.maximumActiveProducers {
		cache.stats.maximumActiveProducers = cache.stats.activeProducers
	}
	return flight, producerContext, false
}

func waitImmutableFlight(cache *immutableObjectCache, ctx context.Context, flight *immutableCacheFlight) ports.BlobFailureKind {
	if flight == nil || flight.done == nil {
		return ports.BlobFailureResourceLimit
	}
	select {
	case <-ctx.Done():
		return blobContextFailure(ctx.Err())
	case <-flight.done:
		if failure := cache.contextFailure(ctx); failure != "" {
			return failure
		}
		return flight.failure
	}
}

func (cache *immutableObjectCache) completeCommit(
	flight *immutableCacheFlight,
	rootTreeSHA domain.SHA,
	failure ports.BlobFailureKind,
) bool {
	if cache == nil || flight == nil {
		return false
	}
	var releaseFlight, releaseEntry *PayloadLease
	cache.mu.Lock()
	if !flight.finished {
		if failure == "" && (!rootTreeSHA.Valid() || cache.closed || cache.invocation.isClosed()) {
			failure = ports.BlobFailureResourceLimit
		}
		published := false
		if failure == "" {
			if cache.commits == nil {
				cache.commits = make(map[immutableCommitKey]immutableCommitEntry)
			}
			cache.commits[flight.flightKey] = immutableCommitEntry{rootTreeSHA: rootTreeSHA, lease: flight.entryLease}
			flight.entryLease = nil
			published = true
		}
		cache.removeCommitFlightLocked(flight)
		flight.finished = true
		if !flight.notified {
			flight.failure = failure
			close(flight.done)
			flight.notified = true
		}
		if flight.cancel != nil {
			flight.cancel()
			flight.cancel = nil
		}
		releaseFlight, flight.flightLease = flight.flightLease, nil
		releaseEntry, flight.entryLease = flight.entryLease, nil
		if releaseFlight != nil {
			releaseFlight.Release()
			releaseFlight = nil
		}
		if releaseEntry != nil {
			releaseEntry.Release()
			releaseEntry = nil
		}
		if cache.stats.activeProducers > 0 {
			cache.stats.activeProducers--
		}
		if cache.cond != nil {
			cache.cond.Broadcast()
		}
		cache.mu.Unlock()
		return published
	}
	cache.mu.Unlock()
	return false
}

func (cache *immutableObjectCache) completeTree(
	flight *immutableCacheFlight,
	index *map[string]immutableTreeValue,
	count int64,
	sharedPayload *Payload,
	failure ports.BlobFailureKind,
) bool {
	if cache == nil || flight == nil {
		return false
	}
	var releaseFlight, releaseEntry *PayloadLease
	retainPayload := false
	cache.mu.Lock()
	if !flight.finished {
		if failure == "" && (count < 0 || cache.closed || cache.invocation.isClosed()) {
			failure = ports.BlobFailureResourceLimit
		}
		published := false
		canPublish := index != nil || flight.entryLease != nil
		if failure == "" && !canPublish && sharedPayload == nil {
			failure = ports.BlobFailureResourceLimit
		}
		if failure == "" && canPublish {
			if cache.trees == nil {
				cache.trees = make(map[immutableTreeKey]immutableTreeEntry)
			}
			var ownedIndex map[string]immutableTreeValue
			if index != nil {
				ownedIndex = *index
				*index = nil
			}
			cache.trees[flight.treeKey] = immutableTreeEntry{index: ownedIndex, count: count, lease: flight.entryLease}
			flight.entryLease = nil
			published = true
		} else if index != nil {
			*index = nil
		}
		if failure == "" && !published && sharedPayload != nil && flight.treeWaiters > 0 {
			flight.treePayload = sharedPayload
			retainPayload = true
		}
		if !retainPayload {
			cache.removeTreeFlightLocked(flight)
		}
		flight.finished = true
		if !flight.notified {
			flight.failure = failure
			close(flight.done)
			flight.notified = true
		}
		if flight.cancel != nil {
			flight.cancel()
			flight.cancel = nil
		}
		if !retainPayload {
			releaseFlight, flight.flightLease = flight.flightLease, nil
		}
		releaseEntry, flight.entryLease = flight.entryLease, nil
		if releaseFlight != nil {
			releaseFlight.Release()
			releaseFlight = nil
		}
		if releaseEntry != nil {
			releaseEntry.Release()
			releaseEntry = nil
		}
		if cache.stats.activeProducers > 0 {
			cache.stats.activeProducers--
		}
		if cache.cond != nil {
			cache.cond.Broadcast()
		}
		cache.mu.Unlock()
		return retainPayload
	}
	cache.mu.Unlock()
	if index != nil {
		*index = nil
	}
	return false
}

func (cache *immutableObjectCache) removeCommitFlightLocked(flight *immutableCacheFlight) {
	if cache.commitFlights != nil && cache.commitFlights[flight.flightKey] == flight {
		delete(cache.commitFlights, flight.flightKey)
	}
}

func (cache *immutableObjectCache) removeTreeFlightLocked(flight *immutableCacheFlight) {
	if cache.treeFlights != nil && cache.treeFlights[flight.treeKey] == flight {
		delete(cache.treeFlights, flight.treeKey)
	}
}

func (cache *immutableObjectCache) finishTreeWait(flight *immutableCacheFlight) {
	if cache == nil || flight == nil {
		return
	}
	var payload *Payload
	var lease *PayloadLease
	cache.mu.Lock()
	if flight.treeWaiters > 0 {
		flight.treeWaiters--
	}
	if flight.finished && flight.treeWaiters == 0 {
		payload, flight.treePayload = flight.treePayload, nil
		lease, flight.flightLease = flight.flightLease, nil
		cache.removeTreeFlightLocked(flight)
	}
	if cache.cond != nil {
		cache.cond.Broadcast()
	}
	cache.mu.Unlock()
	if payload != nil {
		payload.Release()
	}
	if lease != nil {
		lease.Release()
	}
	cache.mu.Lock()
	if cache.treeWaiters > 0 {
		cache.treeWaiters--
	}
	if cache.cond != nil {
		cache.cond.Broadcast()
	}
	cache.mu.Unlock()
}

func (cache *immutableObjectCache) dropTreeCandidate(flight *immutableCacheFlight) {
	if cache == nil || flight == nil {
		return
	}
	cache.mu.Lock()
	var lease *PayloadLease
	if !flight.finished {
		lease, flight.entryLease = flight.entryLease, nil
	}
	cache.mu.Unlock()
	if lease != nil {
		lease.Release()
	}
}

func cachedTreeObservation(requestedTree domain.SHA, segment string, entry immutableTreeEntry) decodedTreeObject {
	result := decodedTreeObject{observation: ports.FileTreeTraversalObservation{
		RequestedTreeSHA: requestedTree,
		ReturnedTreeSHA:  domain.KnownObservation(requestedTree),
		Truncated:        domain.KnownObservation(false),
		PathSegment:      segment,
		EntryCount:       domain.KnownObservation(entry.count),
		Entry:            domain.MissingObservation[ports.FileTreeEntry](),
	}}
	if cached, found := entry.index[segment]; found {
		result.observation.Entry = domain.KnownObservation(ports.FileTreeEntry{
			PathSegment: segment, Mode: cached.mode, Type: cached.object, ObjectSHA: cached.objectSHA,
		})
	}
	return result
}

func (cache *immutableObjectCache) statsSnapshot() immutableCacheStats {
	if cache == nil {
		return immutableCacheStats{}
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.stats
}

// release closes admission, cancels producers, joins shared-response readers,
// and releases completed entries. C19 must call this only after invocation
// workers have been joined; cancellation here is a final safety net.
func (cache *immutableObjectCache) release() {
	if cache == nil {
		return
	}
	var leases []*PayloadLease
	cache.mu.Lock()
	if cache.releaseStarted {
		for !cache.releaseComplete && cache.cond != nil {
			cache.cond.Wait()
		}
		cache.mu.Unlock()
		return
	}
	cache.releaseStarted = true
	if !cache.closed {
		cache.closed = true
		for _, entry := range cache.commits {
			leases = append(leases, entry.lease)
		}
		for _, entry := range cache.trees {
			leases = append(leases, entry.lease)
		}
		cache.commits = nil
		cache.trees = nil
		for _, flight := range cache.commitFlights {
			cache.notifyClosingFlightLocked(flight)
		}
		for _, flight := range cache.treeFlights {
			cache.notifyClosingFlightLocked(flight)
		}
		cache.commitFlights = nil
		cache.treeFlights = nil
	}
	cache.mu.Unlock()
	for _, lease := range leases {
		if lease != nil {
			lease.Release()
		}
	}
	cache.mu.Lock()
	for (cache.stats.activeProducers > 0 || cache.treeWaiters > 0) && cache.cond != nil {
		cache.cond.Wait()
	}
	baseLease := cache.baseLease
	cache.baseLease = nil
	cache.mu.Unlock()
	if baseLease != nil {
		baseLease.Release()
	}
	cache.mu.Lock()
	cache.releaseComplete = true
	if cache.cond != nil {
		cache.cond.Broadcast()
	}
	cache.mu.Unlock()
}

func (cache *immutableObjectCache) notifyClosingFlightLocked(flight *immutableCacheFlight) {
	if flight == nil {
		return
	}
	flight.failure = ports.BlobFailureResourceLimit
	if flight.cancel != nil {
		flight.cancel()
	}
	if !flight.notified {
		close(flight.done)
		flight.notified = true
	}
}
