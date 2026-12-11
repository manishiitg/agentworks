package server

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type directoryRegistryReadsKey struct{}
type directoryRegistryRead struct {
	raw      string
	document productConversationRegistryDocument
}
type directoryRegistryReads struct {
	mu            sync.Mutex
	documents     map[string]directoryRegistryRead
	hits, decodes int
}

var registryReadBatch = struct {
	readonlyLookups atomic.Int64
	resolveFastHits atomic.Int64
	fullClones      atomic.Int64
	decodes         atomic.Int64
	decodeHits      atomic.Int64
	lastLogNano     atomic.Int64
}{}

const registryReadLogInterval = time.Minute

func maybeLogRegistryReadBatch() {
	now := time.Now().UnixNano()
	last := registryReadBatch.lastLogNano.Load()
	if last != 0 && now-last < int64(registryReadLogInterval) {
		return
	}
	if !registryReadBatch.lastLogNano.CompareAndSwap(last, now) {
		return
	}
	if last == 0 {
		return
	}
	ro := registryReadBatch.readonlyLookups.Swap(0)
	rf := registryReadBatch.resolveFastHits.Swap(0)
	fc := registryReadBatch.fullClones.Swap(0)
	dc := registryReadBatch.decodes.Swap(0)
	dh := registryReadBatch.decodeHits.Swap(0)
	if ro == 0 && rf == 0 && fc == 0 && dc == 0 && dh == 0 {
		return
	}
	log.Printf("[REGISTRY_READ] event=batch readonly_lookups=%d resolve_fast_hits=%d full_clones=%d decodes=%d decode_hits=%d",
		ro, rf, fc, dc, dh)
}

// A scope lives for one list operation; reads outside a scope share the
// process-wide registryDocuments snapshot. Both cache decoded data, not read
// admission: every use still calls store.read and reuses a decode only for
// identical bytes.
func startDirectoryRegistryReads(ctx context.Context) (context.Context, func()) {
	if _, ok := ctx.Value(directoryRegistryReadsKey{}).(*directoryRegistryReads); ok {
		return ctx, func() {}
	}
	scope := &directoryRegistryReads{documents: map[string]directoryRegistryRead{}}
	start := time.Now()
	return context.WithValue(ctx, directoryRegistryReadsKey{}, scope), func() {
		scope.mu.Lock()
		defer scope.mu.Unlock()
		// One per list operation (~28/min on a busy server, PLAT-746-2041): only slow reads are worth a line.
		if elapsed := time.Since(start); elapsed >= 250*time.Millisecond {
			log.Printf("[AGENTBRIDGE] event=directory_registry_reads elapsed_ms=%d decodes=%d decode_hits=%d", elapsed.Milliseconds(), scope.decodes, scope.hits)
		}
	}
}

// Read-only registry readers may borrow this immutable document. Mutation
// loaders deliberately do not use it. Selected records/identities are copied
// before being returned, so callers cannot modify the scoped snapshot.
func (store productConversationRegistryStore) directoryReadDocument(ctx context.Context, path string) (productConversationRegistryDocument, error) {
	scope, ok := ctx.Value(directoryRegistryReadsKey{}).(*directoryRegistryReads)
	if !ok {
		return store.readDocument(ctx, path)
	}
	raw, exists, err := store.read(ctx, path)
	if err != nil {
		scope.mu.Lock()
		delete(scope.documents, path)
		scope.mu.Unlock()
		return productConversationRegistryDocument{}, fmt.Errorf("read product conversation registry: %w", err)
	}
	if !exists {
		raw = ""
	}
	scope.mu.Lock()
	if prior, found := scope.documents[path]; found && prior.raw == raw {
		scope.hits++
		scope.mu.Unlock()
		registryReadBatch.readonlyLookups.Add(1)
		registryReadBatch.decodeHits.Add(1)
		maybeLogRegistryReadBatch()
		return prior.document, nil
	}
	scope.mu.Unlock()

	document, hit, err := sharedDocumentFromRaw(path, raw)
	if err != nil {
		scope.mu.Lock()
		delete(scope.documents, path)
		scope.mu.Unlock()
		return document, err
	}
	scope.mu.Lock()
	if hit {
		scope.hits++
	} else {
		scope.decodes++
	}
	scope.documents[path] = directoryRegistryRead{raw: raw, document: document}
	scope.mu.Unlock()
	registryReadBatch.readonlyLookups.Add(1)
	maybeLogRegistryReadBatch()
	return document, nil
}

// readDocument returns the shared immutable decoded registry after validating
// the current file bytes via store.read (no full-document clone). Callers must
// not mutate any map or slice in the returned document.
func (store productConversationRegistryStore) readDocument(ctx context.Context, path string) (productConversationRegistryDocument, error) {
	document, err := store.sharedDocument(ctx, path)
	if err != nil {
		return document, err
	}
	registryReadBatch.readonlyLookups.Add(1)
	maybeLogRegistryReadBatch()
	return document, nil
}

func copyDirectoryConversation(record ProductConversationRecord) ProductConversationRecord {
	record.agentExamples = slices.Clone(record.agentExamples)
	record.EnabledServers = slices.Clone(record.EnabledServers)
	record.SelectedSkills = slices.Clone(record.SelectedSkills)
	record.WorkflowContextPaths = slices.Clone(record.WorkflowContextPaths)
	if record.CurrentWorkflowRun != nil {
		run := *record.CurrentWorkflowRun
		record.CurrentWorkflowRun = &run
	}
	return record
}

// registryDocuments remembers each registry's last decoded document against
// the exact bytes it came from. The bytes are read on every use (the hot
// document cache makes that cheap), so a change by anyone is seen at once;
// only an unchanged document skips the decode, which on a busy laptop was
// most of the server's CPU (status checks decoded the whole registry each time).
var registryDocuments = struct {
	sync.Mutex
	entries map[string]directoryRegistryRead
	bytes   int
}{entries: map[string]directoryRegistryRead{}}

const registryDocumentsBudget = 64 << 20

func sharedDocumentFromRaw(path, raw string) (productConversationRegistryDocument, bool, error) {
	registryDocuments.Lock()
	if prior, found := registryDocuments.entries[path]; found && prior.raw == raw {
		registryDocuments.Unlock()
		registryReadBatch.decodeHits.Add(1)
		return prior.document, true, nil
	}
	registryDocuments.Unlock()
	document, err := decodeProductConversationRegistry(raw)
	registryDocuments.Lock()
	defer registryDocuments.Unlock()
	forgetRegistryDocumentLocked(path)
	if err != nil {
		return document, false, err
	}
	registryReadBatch.decodes.Add(1)
	if registryDocuments.bytes+len(raw) > registryDocumentsBudget {
		registryDocuments.entries, registryDocuments.bytes = map[string]directoryRegistryRead{}, 0
	}
	registryDocuments.entries[path] = directoryRegistryRead{raw: raw, document: document}
	registryDocuments.bytes += len(raw)
	return document, false, nil
}

// sharedDocument returns the remembered decoded registry. It is immutable:
// mutation callers use loadDocument (which clones it), while read-only lookups
// borrow it and copy only the matched entry.
func (store productConversationRegistryStore) sharedDocument(ctx context.Context, path string) (productConversationRegistryDocument, error) {
	raw, exists, err := store.read(ctx, path)
	if err != nil {
		registryDocuments.Lock()
		forgetRegistryDocumentLocked(path)
		registryDocuments.Unlock()
		return emptyProductConversationRegistry(), fmt.Errorf("read product conversation registry: %w", err)
	}
	if !exists {
		raw = ""
	}
	document, _, err := sharedDocumentFromRaw(path, raw)
	return document, err
}

func forgetRegistryDocumentLocked(path string) {
	if prior, found := registryDocuments.entries[path]; found {
		registryDocuments.bytes -= len(prior.raw)
		delete(registryDocuments.entries, path)
	}
}

// copyDirectoryIdentity returns a shallow-cloned identity with its own Examples slice.
func copyDirectoryIdentity(identity ProductAgentIdentity) ProductAgentIdentity {
	identity.Examples = slices.Clone(identity.Examples)
	return identity
}

// cloneProductConversationRegistry is a copy a caller may change and save.
func cloneProductConversationRegistry(document productConversationRegistryDocument) productConversationRegistryDocument {
	out := productConversationRegistryDocument{Version: document.Version, Entries: make(map[string]ProductConversationRecord, len(document.Entries))}
	for key, record := range document.Entries {
		out.Entries[key] = copyDirectoryConversation(record)
	}
	if document.Previous != nil {
		out.Previous = make(map[string][]ProductConversationRecord, len(document.Previous))
		for key, records := range document.Previous {
			copied := make([]ProductConversationRecord, len(records))
			for i, record := range records {
				copied[i] = copyDirectoryConversation(record)
			}
			out.Previous[key] = copied
		}
	}
	if document.Agents != nil {
		out.Agents = make(map[string]ProductAgentIdentity, len(document.Agents))
		for key, identity := range document.Agents {
			identity.Examples = slices.Clone(identity.Examples)
			out.Agents[key] = identity
		}
	}
	if document.AgentGroups != nil {
		out.AgentGroups = make(map[string]map[string]string, len(document.AgentGroups))
		for project, members := range document.AgentGroups {
			out.AgentGroups[project] = maps.Clone(members)
		}
	}
	if document.SidebarOrder != nil {
		out.SidebarOrder = make(map[string][]string, len(document.SidebarOrder))
		for project, order := range document.SidebarOrder {
			out.SidebarOrder[project] = slices.Clone(order)
		}
	}
	return out
}
