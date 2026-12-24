package bridge

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/engine"
	"github.com/eslizn/society/core/scope"
	"github.com/eslizn/society/core/seam/provider"
	societyv1 "github.com/eslizn/society/gen/go/society/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	defaultHeartbeatInterval = 15 * time.Second
	defaultLeaseTTL          = 45 * time.Second
	defaultCommandTimeout    = 30 * time.Second
	defaultResultRetention   = 10 * time.Minute
	defaultCommandQueueSize  = 128
)

// Dispatcher matches provider/remote.Dispatcher identically so *Hub can be
// passed directly to provider/remote.NewFactory without adapter boilerplate.
type Dispatcher interface {
	Dispatch(ctx context.Context, nodeID, accountID, method, payloadJSON string, timeout time.Duration) (resultJSON string, err error)
	IsNodeOnline(nodeID string) bool
	SubscribeNodeEvents(nodeID string) (events <-chan domain.EventEnvelope, unsubscribe func())
}

// FactoryBuilder constructs a provider.ProviderFactory for a platform announced
// by a remote worker node. Composition roots (cmd/society) inject
// provider/remote.NewFactory via WithFactoryBuilder.
type FactoryBuilder func(desc provider.ProviderDescriptor, disp Dispatcher) (provider.ProviderFactory, error)

// HubOption customizes a Hub instance.
type HubOption func(*hubConfig)

type hubConfig struct {
	now               func() time.Time
	heartbeatInterval time.Duration
	leaseTTL          time.Duration
	commandTimeout    time.Duration
	resultRetention   time.Duration
	factoryBuilder    FactoryBuilder
	scope             *scope.Scope
}

// WithClock overrides the clock used for heartbeat liveness, command timestamps,
// and result retention expiry (ideal for deterministic tests).
func WithClock(now func() time.Time) HubOption {
	return func(c *hubConfig) {
		if now != nil {
			c.now = now
		}
	}
}

// WithHeartbeatInterval configures the heartbeat cadence advertised to workers.
func WithHeartbeatInterval(d time.Duration) HubOption {
	return func(c *hubConfig) {
		if d > 0 {
			c.heartbeatInterval = d
		}
	}
}

// WithLeaseTTL configures how long a node stays online without a heartbeat.
func WithLeaseTTL(d time.Duration) HubOption {
	return func(c *hubConfig) {
		if d > 0 {
			c.leaseTTL = d
		}
	}
}

// WithCommandTimeout sets the default timeout for dispatched bridge commands.
func WithCommandTimeout(d time.Duration) HubOption {
	return func(c *hubConfig) {
		if d > 0 {
			c.commandTimeout = d
		}
	}
}

// WithResultRetention sets how long completed command_id results are retained
// for idempotent ReportResult deduplication.
func WithResultRetention(d time.Duration) HubOption {
	return func(c *hubConfig) {
		if d > 0 {
			c.resultRetention = d
		}
	}
}

// WithFactoryBuilder injects the ProviderFactory builder (e.g. provider/remote.NewFactory)
// used when remote worker nodes register platform providers.
func WithFactoryBuilder(fn FactoryBuilder) HubOption {
	return func(c *hubConfig) {
		c.factoryBuilder = fn
	}
}

// WithScope attaches Hub's provider registrations to a specific parent Scope.
func WithScope(sc *scope.Scope) HubOption {
	return func(c *hubConfig) {
		c.scope = sc
	}
}

type nodeStream struct {
	gen     uint64
	cmdCh   chan *societyv1.BridgeCommand
	replace chan struct{}
}

type nodeEntry struct {
	info            domain.RemoteNodeInfo
	providers       []provider.ProviderDescriptor
	providerByID    map[string]provider.ProviderDescriptor
	providerScope   *scope.Scope
	accountStatuses map[string]domain.AccountStatus
	stream          *nodeStream
	hasWatched      bool
}

type commandOutcome struct {
	resultJSON string
	err        error
	recordedAt time.Time
}

type pendingCommand struct {
	nodeID string
	ch     chan commandOutcome
}

// Hub coordinates connected remote bridge worker nodes, Scope-bound dynamic
// ProviderFactory registration into *engine.Engine, heartbeat liveness,
// WatchCommands command dispatch, command_id idempotent result deduplication,
// and inbound event ingestion.
type Hub struct {
	eng               *engine.Engine
	scope             *scope.Scope
	now               func() time.Time
	heartbeatInterval time.Duration
	leaseTTL          time.Duration
	commandTimeout    time.Duration
	resultRetention   time.Duration
	factoryBuilder    FactoryBuilder

	mu               sync.RWMutex
	draining         bool
	closed           bool
	nodes            map[string]*nodeEntry
	pending          map[string]*pendingCommand
	completedResults map[string]commandOutcome
	seenEvents       map[string]time.Time
	eventSubs        map[string][]chan domain.EventEnvelope

	shutdownOnce sync.Once
	shutdownCh   chan struct{}

	seq atomic.Uint64
}

var _ Dispatcher = (*Hub)(nil)

// NewHub constructs a Hub attached to eng (which may be nil for pure transport tests).
func NewHub(eng *engine.Engine, opts ...HubOption) (*Hub, error) {
	cfg := hubConfig{
		heartbeatInterval: defaultHeartbeatInterval,
		leaseTTL:          defaultLeaseTTL,
		commandTimeout:    defaultCommandTimeout,
		resultRetention:   defaultResultRetention,
		factoryBuilder:    defaultFactoryBuilder,
	}
	if eng != nil {
		cfg.now = eng.Now
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.factoryBuilder == nil {
		cfg.factoryBuilder = defaultFactoryBuilder
	}

	var hubScope *scope.Scope
	switch {
	case cfg.scope != nil:
		hubScope = cfg.scope.Child("bridge.hub")
	case eng != nil && eng.RootScope() != nil:
		hubScope = eng.RootScope().Child("bridge.hub")
	default:
		hubScope = scope.NewRoot("bridge.hub")
	}

	return &Hub{
		eng:               eng,
		scope:             hubScope,
		now:               cfg.now,
		heartbeatInterval: cfg.heartbeatInterval,
		leaseTTL:          cfg.leaseTTL,
		commandTimeout:    cfg.commandTimeout,
		resultRetention:   cfg.resultRetention,
		factoryBuilder:    cfg.factoryBuilder,
		nodes:             make(map[string]*nodeEntry),
		pending:           make(map[string]*pendingCommand),
		completedResults:  make(map[string]commandOutcome),
		seenEvents:        make(map[string]time.Time),
		eventSubs:         make(map[string][]chan domain.EventEnvelope),
		shutdownCh:        make(chan struct{}),
	}, nil
}

// HeartbeatInterval returns the configured worker heartbeat cadence.
func (h *Hub) HeartbeatInterval() time.Duration { return h.heartbeatInterval }

// CommandTimeout returns the configured default bridge command timeout.
func (h *Hub) CommandTimeout() time.Duration { return h.commandTimeout }

// BeginShutdown marks the Hub as draining, closes all active WatchCommands
// streams, and fails any pending dispatched commands so streaming RPC handlers
// exit promptly before transport drain. Safe to call multiple times.
func (h *Hub) BeginShutdown() {
	h.shutdownOnce.Do(func() {
		close(h.shutdownCh)
	})

	h.mu.Lock()
	h.draining = true
	var streams []*nodeStream
	for _, entry := range h.nodes {
		if entry.stream != nil {
			streams = append(streams, entry.stream)
			entry.stream = nil
		}
		entry.info.Status = domain.BridgeNodeStatusOffline
	}
	pending := h.pending
	h.pending = make(map[string]*pendingCommand)
	h.mu.Unlock()

	for _, st := range streams {
		close(st.replace)
	}
	for cmdID, p := range pending {
		select {
		case p.ch <- commandOutcome{
			err: domain.WrapError(
				domain.ErrRemoteNodeOffline,
				fmt.Sprintf("bridge hub closed while awaiting command %s", cmdID),
				domain.WithRetryable(true, time.Second),
			),
		}:
		default:
		}
		close(p.ch)
	}
}

// Close shuts down the Hub, fails all in-flight pending commands, closes all
// active WatchCommands streams, and closes the Hub Scope (LIFO-unregistering
// all dynamic ProviderFactory registrations from *engine.Engine).
func (h *Hub) Close() error {
	h.BeginShutdown()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	h.closed = true
	h.mu.Unlock()

	h.scope.Close()
	return nil
}

// RegisterNode registers or refreshes a remote worker node and dynamically
// registers its announced providers into *engine.Engine bound to a child Scope.
func (h *Hub) RegisterNode(
	ctx context.Context,
	nodeID, name, version string,
	providers []provider.ProviderDescriptor,
	labels map[string]string,
	extras domain.Extras,
) (domain.RemoteNodeInfo, error) {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return domain.RemoteNodeInfo{}, domain.WrapError(domain.ErrInvalidArgument, "node_id must not be empty")
	}

	now := h.now()
	provIDs := make([]string, 0, len(providers))
	platformSet := make(map[string]struct{}, len(providers))
	provMap := make(map[string]provider.ProviderDescriptor, len(providers))
	normalized := make([]provider.ProviderDescriptor, 0, len(providers))

	for _, desc := range providers {
		if err := provider.ValidateProviderType(desc.Type); err != nil {
			return domain.RemoteNodeInfo{}, err
		}
		desc.Remote = true
		desc.NodeID = nodeID
		if desc.Platform == "" {
			desc.Platform, _, _ = strings.Cut(desc.Type, ".")
		}
		if desc.DisplayName == "" {
			desc.DisplayName = desc.Type
		}
		normalized = append(normalized, desc)
		provIDs = append(provIDs, desc.Type)
		platformSet[desc.Platform] = struct{}{}
		provMap[desc.Type] = desc
	}
	slices.Sort(provIDs)
	platforms := make([]string, 0, len(platformSet))
	for p := range platformSet {
		platforms = append(platforms, p)
	}
	slices.Sort(platforms)

	// Build factories before acquiring lock and registering into engine.
	factories := make([]provider.ProviderFactory, 0, len(normalized))
	for _, desc := range normalized {
		f, err := h.factoryBuilder(desc, h)
		if err != nil {
			return domain.RemoteNodeInfo{}, err
		}
		factories = append(factories, f)
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return domain.RemoteNodeInfo{}, domain.WrapError(domain.ErrAccountNotReady, "bridge hub is closed")
	}
	existing := h.nodes[nodeID]
	var oldScope *scope.Scope
	var connectedAt time.Time
	var existingStream *nodeStream
	var hasWatched bool
	if existing != nil {
		oldScope = existing.providerScope
		connectedAt = existing.info.ConnectedAt
		existingStream = existing.stream
		hasWatched = existing.hasWatched
	}
	if connectedAt.IsZero() {
		connectedAt = now
	}
	h.mu.Unlock()

	// Unregister previous provider factories for this node before mounting updated ones.
	if oldScope != nil {
		oldScope.Close()
	}

	provScope := h.scope.Child("bridge.node:" + nodeID)
	if h.eng != nil {
		for _, f := range factories {
			if _, err := h.eng.RegisterProvider(provScope, f); err != nil {
				provScope.Close()
				return domain.RemoteNodeInfo{}, err
			}
		}
	}

	info := domain.RemoteNodeInfo{
		NodeID:          nodeID,
		Name:            name,
		Version:         version,
		Status:          domain.BridgeNodeStatusOnline,
		Platforms:       platforms,
		ProviderIDs:     provIDs,
		Labels:          maps.Clone(labels),
		ConnectedAt:     connectedAt,
		LastHeartbeatAt: now,
		Extras:          extras.Clone(),
	}

	h.mu.Lock()
	h.nodes[nodeID] = &nodeEntry{
		info:            info,
		providers:       normalized,
		providerByID:    provMap,
		providerScope:   provScope,
		accountStatuses: make(map[string]domain.AccountStatus),
		stream:          existingStream,
		hasWatched:      hasWatched,
	}
	h.mu.Unlock()

	if h.eng != nil && h.eng.Store() != nil {
		_ = h.eng.Store().UpsertRemoteNode(ctx, info)
	}
	return info, nil
}

// UnregisterNode permanently removes a worker node, fails any pending commands,
// closes its active WatchCommands stream, and closes its Scope (unregistering
// its providers from *engine.Engine).
func (h *Hub) UnregisterNode(ctx context.Context, nodeID string) error {
	h.mu.Lock()
	entry, ok := h.nodes[nodeID]
	if !ok {
		h.mu.Unlock()
		return domain.WrapError(domain.ErrNotFound, fmt.Sprintf("remote node %q not found", nodeID))
	}
	delete(h.nodes, nodeID)
	st := entry.stream
	entry.stream = nil
	provScope := entry.providerScope
	h.mu.Unlock()

	if st != nil {
		close(st.replace)
	}
	h.failPendingForNode(nodeID, fmt.Sprintf("remote node %q unregistered", nodeID))
	if provScope != nil {
		provScope.Close()
	}
	if h.eng != nil && h.eng.Store() != nil {
		_ = h.eng.Store().DeleteRemoteNode(ctx, nodeID)
	}
	return nil
}

// Heartbeat updates liveness and reported account statuses for nodeID.
// Returns reRegisterRequired=true when nodeID is unknown to this Hub.
func (h *Hub) Heartbeat(
	ctx context.Context,
	nodeID string,
	status domain.BridgeNodeStatus,
	accountStatuses map[string]domain.AccountStatus,
) (serverTime time.Time, reRegisterRequired bool, err error) {
	now := h.now()
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return now, false, domain.WrapError(domain.ErrInvalidArgument, "node_id must not be empty")
	}

	h.mu.Lock()
	entry, ok := h.nodes[nodeID]
	if !ok {
		h.mu.Unlock()
		return now, true, nil
	}
	entry.info.LastHeartbeatAt = now
	if status.Valid() {
		entry.info.Status = status
	} else if entry.info.Status == domain.BridgeNodeStatusOffline || entry.info.Status == domain.BridgeNodeStatusUnspecified {
		entry.info.Status = domain.BridgeNodeStatusOnline
	}
	if len(accountStatuses) > 0 {
		if entry.accountStatuses == nil {
			entry.accountStatuses = make(map[string]domain.AccountStatus, len(accountStatuses))
		}
		maps.Copy(entry.accountStatuses, accountStatuses)
	}
	infoCopy := cloneNodeInfo(entry.info)
	h.mu.Unlock()

	if h.eng != nil && h.eng.Store() != nil {
		_ = h.eng.Store().UpsertRemoteNode(ctx, infoCopy)
	}
	return now, false, nil
}

// CheckLiveness sweeps all registered nodes against the injectable clock and
// leaseTTL, marking expired nodes Offline and failing their pending commands.
func (h *Hub) CheckLiveness(ctx context.Context) []string {
	now := h.now()
	var expired []domain.RemoteNodeInfo

	h.mu.Lock()
	for _, entry := range h.nodes {
		if entry.info.Status == domain.BridgeNodeStatusOffline {
			continue
		}
		if h.leaseTTL > 0 && now.Sub(entry.info.LastHeartbeatAt) > h.leaseTTL {
			entry.info.Status = domain.BridgeNodeStatusOffline
			expired = append(expired, cloneNodeInfo(entry.info))
		}
	}
	h.mu.Unlock()

	expiredIDs := make([]string, 0, len(expired))
	for _, info := range expired {
		expiredIDs = append(expiredIDs, info.NodeID)
		h.failPendingForNode(info.NodeID, fmt.Sprintf("remote node %q heartbeat lease expired", info.NodeID))
		if h.eng != nil && h.eng.Store() != nil {
			_ = h.eng.Store().UpsertRemoteNode(ctx, info)
		}
	}
	return expiredIDs
}

// IsNodeOnline reports whether nodeID is registered, not Offline/Draining, and
// within its heartbeat leaseTTL according to Hub's clock.
func (h *Hub) IsNodeOnline(nodeID string) bool {
	now := h.now()
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return false
	}
	entry, ok := h.nodes[nodeID]
	if !ok {
		return false
	}
	if entry.info.Status == domain.BridgeNodeStatusOffline || entry.info.Status == domain.BridgeNodeStatusDraining {
		return false
	}
	if h.leaseTTL > 0 && now.Sub(entry.info.LastHeartbeatAt) > h.leaseTTL {
		return false
	}
	return true
}

// GetNode returns a snapshot of nodeID's RemoteNodeInfo with live status.
func (h *Hub) GetNode(nodeID string) (domain.RemoteNodeInfo, bool) {
	now := h.now()
	h.mu.RLock()
	defer h.mu.RUnlock()
	entry, ok := h.nodes[nodeID]
	if !ok {
		return domain.RemoteNodeInfo{}, false
	}
	info := cloneNodeInfo(entry.info)
	if info.Status != domain.BridgeNodeStatusOffline && h.leaseTTL > 0 && now.Sub(info.LastHeartbeatAt) > h.leaseTTL {
		info.Status = domain.BridgeNodeStatusOffline
	}
	return info, true
}

// ListNodes returns snapshots of all known remote bridge nodes sorted by NodeID.
func (h *Hub) ListNodes() []domain.RemoteNodeInfo {
	now := h.now()
	h.mu.RLock()
	out := make([]domain.RemoteNodeInfo, 0, len(h.nodes))
	for _, entry := range h.nodes {
		info := cloneNodeInfo(entry.info)
		if info.Status != domain.BridgeNodeStatusOffline && h.leaseTTL > 0 && now.Sub(info.LastHeartbeatAt) > h.leaseTTL {
			info.Status = domain.BridgeNodeStatusOffline
		}
		out = append(out, info)
	}
	h.mu.RUnlock()
	slices.SortFunc(out, func(a, b domain.RemoteNodeInfo) int {
		return strings.Compare(a.NodeID, b.NodeID)
	})
	return out
}

// attachStream attaches a new WatchCommands stream for nodeID and returns a
// detach callback that marks the node Offline if no newer stream replaced it.
func (h *Hub) attachStream(ctx context.Context, nodeID string) (*nodeStream, func(), error) {
	h.mu.Lock()
	if h.closed || h.draining {
		h.mu.Unlock()
		return nil, nil, domain.WrapError(domain.ErrAccountNotReady, "bridge hub is closed")
	}
	entry, ok := h.nodes[nodeID]
	if !ok {
		h.mu.Unlock()
		return nil, nil, domain.WrapError(
			domain.ErrNotFound,
			fmt.Sprintf("remote node %q is not registered; call RegisterNode first", nodeID),
			domain.WithRemediation("Call BridgeService.RegisterNode before WatchCommands"),
		)
	}

	prev := entry.stream
	st := &nodeStream{
		gen:     h.seq.Add(1),
		cmdCh:   make(chan *societyv1.BridgeCommand, defaultCommandQueueSize),
		replace: make(chan struct{}),
	}
	entry.stream = st
	entry.hasWatched = true
	entry.info.Status = domain.BridgeNodeStatusOnline
	entry.info.LastHeartbeatAt = h.now()
	infoCopy := cloneNodeInfo(entry.info)
	h.mu.Unlock()

	if prev != nil {
		close(prev.replace)
	}
	if h.eng != nil && h.eng.Store() != nil {
		_ = h.eng.Store().UpsertRemoteNode(ctx, infoCopy)
	}

	var once sync.Once
	detach := func() {
		once.Do(func() {
			var wentOffline *domain.RemoteNodeInfo
			h.mu.Lock()
			if cur, exists := h.nodes[nodeID]; exists && cur.stream == st {
				cur.stream = nil
				cur.info.Status = domain.BridgeNodeStatusOffline
				cp := cloneNodeInfo(cur.info)
				wentOffline = &cp
			}
			h.mu.Unlock()

			if wentOffline != nil {
				h.failPendingForNode(nodeID, fmt.Sprintf("remote node %q WatchCommands stream disconnected", nodeID))
				if h.eng != nil && h.eng.Store() != nil {
					_ = h.eng.Store().UpsertRemoteNode(context.Background(), *wentOffline)
				}
			}
		})
	}
	return st, detach, nil
}

// Dispatch enqueues a BridgeCommand onto nodeID's active WatchCommands stream
// and blocks until the worker calls ReportResult(command_id), the node goes
// offline, or ctx/timeout expires.
func (h *Hub) Dispatch(
	ctx context.Context,
	nodeID, accountID, method, payloadJSON string,
	timeout time.Duration,
) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = h.commandTimeout
	}
	now := h.now()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return "", domain.WrapError(domain.ErrRemoteNodeOffline, "bridge hub is closed")
	}
	entry, ok := h.nodes[nodeID]
	if !ok {
		h.mu.Unlock()
		return "", domain.WrapError(
			domain.ErrRemoteNodeOffline,
			fmt.Sprintf("remote node %q is not registered", nodeID),
			domain.WithRetryable(true, 5*time.Second),
		)
	}
	if entry.info.Status == domain.BridgeNodeStatusOffline ||
		entry.info.Status == domain.BridgeNodeStatusDraining ||
		(h.leaseTTL > 0 && now.Sub(entry.info.LastHeartbeatAt) > h.leaseTTL) {
		h.mu.Unlock()
		return "", domain.WrapError(
			domain.ErrRemoteNodeOffline,
			fmt.Sprintf("remote node %q is offline", nodeID),
			domain.WithRetryable(true, 5*time.Second),
		)
	}
	st := entry.stream
	if st == nil {
		h.mu.Unlock()
		return "", domain.WrapError(
			domain.ErrRemoteNodeOffline,
			fmt.Sprintf("remote node %q has no active WatchCommands stream", nodeID),
			domain.WithRetryable(true, 2*time.Second),
			domain.WithRemediation("Wait for remote worker to open BridgeService.WatchCommands"),
		)
	}

	var providerID string
	if len(entry.info.ProviderIDs) == 1 {
		providerID = entry.info.ProviderIDs[0]
	}

	cmdID := fmt.Sprintf("cmd-%d-%d", now.UnixNano(), h.seq.Add(1))
	waiter := &pendingCommand{
		nodeID: nodeID,
		ch:     make(chan commandOutcome, 1),
	}
	h.pending[cmdID] = waiter
	h.mu.Unlock()

	deadline := now.Add(timeout)
	cmd := &societyv1.BridgeCommand{
		CommandId:   cmdID,
		AccountId:   accountID,
		ProviderId:  providerID,
		Method:      method,
		PayloadJson: payloadJSON,
		TimeoutMs:   timeout.Milliseconds(),
		IssuedAt:    timestamppb.New(now),
		Deadline:    timestamppb.New(deadline),
	}

	// Enqueue onto stream without holding hub lock.
	select {
	case st.cmdCh <- cmd:
	case <-st.replace:
		h.removePending(cmdID)
		return "", domain.WrapError(domain.ErrRemoteNodeOffline, fmt.Sprintf("remote node %q stream replaced", nodeID), domain.WithRetryable(true, time.Second))
	case <-ctx.Done():
		h.removePending(cmdID)
		return "", domain.WrapError(domain.ErrUpstreamTemporary, "command dispatch canceled: "+ctx.Err().Error(), domain.WithRetryable(true, time.Second))
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case outcome, ok := <-waiter.ch:
		if !ok {
			return "", domain.WrapError(domain.ErrRemoteNodeOffline, fmt.Sprintf("remote node %q disconnected", nodeID), domain.WithRetryable(true, 2*time.Second))
		}
		return outcome.resultJSON, outcome.err
	case <-timer.C:
		h.removePending(cmdID)
		return "", domain.WrapError(
			domain.ErrUpstreamTemporary,
			fmt.Sprintf("command %s (%s) on node %q timed out after %s", cmdID, method, nodeID, timeout),
			domain.WithRetryable(true, 2*time.Second),
			domain.WithDetail("command_id", cmdID),
			domain.WithDetail("node_id", nodeID),
			domain.WithDetail("method", method),
		)
	case <-ctx.Done():
		h.removePending(cmdID)
		return "", domain.WrapError(
			domain.ErrUpstreamTemporary,
			fmt.Sprintf("command %s (%s) canceled: %v", cmdID, method, ctx.Err()),
			domain.WithRetryable(true, time.Second),
		)
	}
}

func (h *Hub) removePending(cmdID string) {
	h.mu.Lock()
	delete(h.pending, cmdID)
	h.mu.Unlock()
}

func (h *Hub) failPendingForNode(nodeID, reason string) {
	h.mu.Lock()
	var failed []*pendingCommand
	for id, p := range h.pending {
		if p.nodeID == nodeID {
			failed = append(failed, p)
			delete(h.pending, id)
		}
	}
	h.mu.Unlock()

	err := domain.WrapError(
		domain.ErrRemoteNodeOffline,
		reason,
		domain.WithRetryable(true, 2*time.Second),
		domain.WithDetail("node_id", nodeID),
	)
	for _, p := range failed {
		select {
		case p.ch <- commandOutcome{err: err}:
		default:
		}
		close(p.ch)
	}
}

// ReportResult records the execution result for commandID with idempotent
// deduplication by command_id and wakes the waiting Dispatch caller.
func (h *Hub) ReportResult(
	nodeID, commandID string,
	ok bool,
	payloadJSON string,
	errorCode, errorMessage string,
	retryable bool,
) (accepted bool, duplicate bool, err error) {
	if strings.TrimSpace(commandID) == "" {
		return false, false, domain.WrapError(domain.ErrInvalidArgument, "command_id must not be empty")
	}

	now := h.now()
	var outcomeErr error
	if !ok {
		outcomeErr = mapWorkerError(errorCode, errorMessage, retryable, nodeID, commandID)
	}
	outcome := commandOutcome{
		resultJSON: payloadJSON,
		err:        outcomeErr,
		recordedAt: now,
	}

	h.mu.Lock()
	h.pruneExpiredResultsLocked(now)
	if _, already := h.completedResults[commandID]; already {
		h.mu.Unlock()
		return true, true, nil
	}
	h.completedResults[commandID] = outcome

	if entry, exists := h.nodes[nodeID]; exists {
		entry.info.LastHeartbeatAt = now
	}
	waiter := h.pending[commandID]
	if waiter != nil {
		delete(h.pending, commandID)
	}
	h.mu.Unlock()

	if waiter != nil {
		select {
		case waiter.ch <- outcome:
		default:
		}
		close(waiter.ch)
	}
	return true, false, nil
}

func (h *Hub) pruneExpiredResultsLocked(now time.Time) {
	if h.resultRetention <= 0 {
		return
	}
	for id, rec := range h.completedResults {
		if now.Sub(rec.recordedAt) > h.resultRetention {
			delete(h.completedResults, id)
		}
	}
	for evID, ts := range h.seenEvents {
		if now.Sub(ts) > h.resultRetention {
			delete(h.seenEvents, evID)
		}
	}
}

// PushEvents ingests normalized inbound events from nodeID into *engine.Engine
// (deduplicating by event_id) and fans them out to SubscribeNodeEvents listeners.
func (h *Hub) PushEvents(ctx context.Context, nodeID string, events []domain.EventEnvelope) (accepted int32, latestCursor int64, dupIDs []string, err error) {
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		return 0, 0, nil, domain.WrapError(domain.ErrInvalidArgument, "node_id must not be empty")
	}

	now := h.now()
	h.mu.Lock()
	entry, ok := h.nodes[nodeID]
	if !ok {
		h.mu.Unlock()
		return 0, 0, nil, domain.WrapError(domain.ErrNotFound, fmt.Sprintf("remote node %q is not registered", nodeID))
	}
	entry.info.LastHeartbeatAt = now
	h.pruneExpiredResultsLocked(now)
	h.mu.Unlock()

	for _, ev := range events {
		if ev.EventID != "" {
			h.mu.Lock()
			if _, seen := h.seenEvents[ev.EventID]; seen {
				h.mu.Unlock()
				dupIDs = append(dupIDs, ev.EventID)
				continue
			}
			h.seenEvents[ev.EventID] = now
			h.mu.Unlock()
		}

		stored := ev
		if h.eng != nil {
			var ingestErr error
			stored, ingestErr = h.eng.IngestEvent(ctx, ev)
			if ingestErr != nil {
				return accepted, latestCursor, dupIDs, ingestErr
			}
			if stored.Cursor > latestCursor {
				latestCursor = stored.Cursor
			}
		}
		accepted++
		h.broadcastNodeEvent(nodeID, stored)
	}
	return accepted, latestCursor, dupIDs, nil
}

// SubscribeNodeEvents subscribes to domain events pushed by nodeID.
func (h *Hub) SubscribeNodeEvents(nodeID string) (<-chan domain.EventEnvelope, func()) {
	ch := make(chan domain.EventEnvelope, 64)
	h.mu.Lock()
	h.eventSubs[nodeID] = append(h.eventSubs[nodeID], ch)
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			list := h.eventSubs[nodeID]
			for i, c := range list {
				if c == ch {
					h.eventSubs[nodeID] = append(list[:i], list[i+1:]...)
					break
				}
			}
			if len(h.eventSubs[nodeID]) == 0 {
				delete(h.eventSubs, nodeID)
			}
			h.mu.Unlock()
			close(ch)
		})
	}
	return ch, unsub
}

func (h *Hub) broadcastNodeEvent(nodeID string, ev domain.EventEnvelope) {
	h.mu.RLock()
	subs := slices.Clone(h.eventSubs[nodeID])
	h.mu.RUnlock()
	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func cloneNodeInfo(n domain.RemoteNodeInfo) domain.RemoteNodeInfo {
	n.Platforms = slices.Clone(n.Platforms)
	n.ProviderIDs = slices.Clone(n.ProviderIDs)
	n.Labels = maps.Clone(n.Labels)
	n.Extras = n.Extras.Clone()
	return n
}

func mapWorkerError(code, message string, retryable bool, nodeID, cmdID string) error {
	var sentinel error
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "errunsupportedcapability", "unsupported_capability", "unimplemented":
		sentinel = domain.ErrUnsupportedCapability
	case "errnotfound", "not_found":
		sentinel = domain.ErrNotFound
	case "errinvalidargument", "invalid_argument":
		sentinel = domain.ErrInvalidArgument
	case "errpermissiondenied", "permission_denied":
		sentinel = domain.ErrPermissionDenied
	case "errauthrequired", "auth_required":
		sentinel = domain.ErrAuthRequired
	case "errratelimited", "rate_limited", "resource_exhausted":
		sentinel = domain.ErrRateLimited
		retryable = true
	case "erraccountnotready", "account_not_ready", "failed_precondition":
		sentinel = domain.ErrAccountNotReady
	case "errremotenodeoffline", "remote_node_offline":
		sentinel = domain.ErrRemoteNodeOffline
		retryable = true
	case "erralreadyexists", "already_exists":
		sentinel = domain.ErrAlreadyExists
	case "errpayloadtoolarge", "payload_too_large":
		sentinel = domain.ErrPayloadTooLarge
	default:
		sentinel = domain.ErrUpstreamTemporary
	}
	if message == "" {
		message = fmt.Sprintf("remote worker %q reported failure (%s)", nodeID, code)
	}
	opts := []domain.ErrorOption{
		domain.WithRetryable(retryable, 0),
		domain.WithDetail("node_id", nodeID),
		domain.WithDetail("command_id", cmdID),
	}
	if sentinel == domain.ErrUnsupportedCapability {
		opts = append(opts, domain.WithRemediation("Verify remote worker supports the requested method and capabilities"))
	}
	return domain.WrapError(sentinel, message, opts...)
}
