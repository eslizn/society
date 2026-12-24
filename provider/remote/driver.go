package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/eslizn/society/core/capability"
	"github.com/eslizn/society/core/domain"
	"github.com/eslizn/society/core/i18n"
	"github.com/eslizn/society/core/seam/provider"
)

type portCapGroup struct {
	key   string
	label string
	caps  []capability.Cap
}

var portCapGroups = []portCapGroup{
	{
		key:   "port.auth",
		label: "Auth",
		caps:  []capability.Cap{capability.AuthQR, capability.AuthCode, capability.AuthOAuth},
	},
	{
		key:   "port.messaging",
		label: "Messaging",
		caps: []capability.Cap{
			capability.MessagingSend, capability.MessagingReply, capability.MessagingRecall,
			capability.MessagingEdit, capability.MessagingForward, capability.MessagingHistory,
			capability.MessagingMarkRead,
		},
	},
	{
		key:   "port.directory",
		label: "Directory",
		caps: []capability.Cap{
			capability.DirectoryTargets, capability.DirectoryContacts,
			capability.DirectoryAlias, capability.DirectorySync, capability.RoomFriendship,
		},
	},
	{
		key:   "port.room_moderation",
		label: "Room Moderation",
		caps: []capability.Cap{
			capability.RoomRead, capability.RoomMembers, capability.RoomTopic,
			capability.RoomAnnounce, capability.RoomModerate, capability.RoomPin,
		},
	},
	{
		key:   "port.publishing",
		label: "Publishing",
		caps: []capability.Cap{
			capability.PublishText, capability.PublishImage, capability.PublishGallery,
			capability.PublishVideo, capability.PublishArticleHTML, capability.PublishDraft,
			capability.PublishSchedule, capability.PublishDelete,
		},
	},
	{
		key:   "port.engagement",
		label: "Engagement",
		caps: []capability.Cap{
			capability.EngageCommentsRead, capability.EngageCommentsReply,
			capability.EngageCommentsDelete, capability.EngageCommentsPin,
			capability.EngageReaction,
		},
	},
	{
		key:   "port.media",
		label: "Media",
		caps:  []capability.Cap{capability.MediaUpload, capability.MediaDownload},
	},
	{
		key:   "port.analytics",
		label: "Analytics",
		caps:  []capability.Cap{capability.AnalyticsAccount, capability.AnalyticsContent},
	},
	{
		key:   "port.webhook_inbound",
		label: "Webhook Inbound",
		caps:  []capability.Cap{capability.WebhookInbound},
	},
}

// RemoteDriver projects an account hosted on a remote bridge worker as a
// standard Society v2 AccountDriver implementing all 9 optional ports.
// Capabilities are dynamically constrained by both the worker's declared
// StaticCaps and the worker node's live online status.
type RemoteDriver struct {
	mu sync.RWMutex

	desc           provider.ProviderDescriptor
	nodeID         string
	dispatcher     Dispatcher
	defaultTimeout time.Duration
	webhookSpec    provider.WebhookSpec
	cfg            provider.AccountConfig
	host           provider.HostServices
	now            func() time.Time

	started      bool
	events       chan domain.EventEnvelope
	eventsClosed bool

	stopCh     chan struct{}
	unsubNode  func()
	pumpWG     sync.WaitGroup
	authWatchM sync.Mutex
	authWatch  map[string][]chan domain.AuthChallenge
}

// Compile-time checks for AccountDriver and all 9 optional segregated ports.
var (
	_ provider.AccountDriver      = (*RemoteDriver)(nil)
	_ provider.AuthPort           = (*RemoteDriver)(nil)
	_ provider.MessagingPort      = (*RemoteDriver)(nil)
	_ provider.DirectoryPort      = (*RemoteDriver)(nil)
	_ provider.RoomModerationPort = (*RemoteDriver)(nil)
	_ provider.PublishingPort     = (*RemoteDriver)(nil)
	_ provider.EngagementPort     = (*RemoteDriver)(nil)
	_ provider.MediaPort          = (*RemoteDriver)(nil)
	_ provider.AnalyticsPort      = (*RemoteDriver)(nil)
	_ provider.WebhookInboundPort = (*RemoteDriver)(nil)
)

func newRemoteDriver(
	desc provider.ProviderDescriptor,
	dispatcher Dispatcher,
	defaultTimeout time.Duration,
	webhookSpec provider.WebhookSpec,
	cfg provider.AccountConfig,
	host provider.HostServices,
) *RemoteDriver {
	nowFn := host.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	if cfg.Platform == "" {
		cfg.Platform = desc.Platform
	}
	if cfg.ProviderType == "" {
		cfg.ProviderType = desc.Type
	}
	cfg.Labels = maps.Clone(cfg.Labels)
	cfg.Config = maps.Clone(cfg.Config)
	cfg.Extras = cfg.Extras.Clone()

	return &RemoteDriver{
		desc:           desc,
		nodeID:         desc.NodeID,
		dispatcher:     dispatcher,
		defaultTimeout: defaultTimeout,
		webhookSpec:    webhookSpec,
		cfg:            cfg,
		host:           host,
		now:            nowFn,
		events:         make(chan domain.EventEnvelope, 128),
		authWatch:      make(map[string][]chan domain.AuthChallenge),
	}
}

// Descriptor returns a defensive copy of the remote provider's descriptor.
func (d *RemoteDriver) Descriptor() provider.ProviderDescriptor {
	out := d.desc
	out.StaticCaps = d.desc.StaticCaps.Clone()
	if len(d.desc.ConfigSchema) > 0 {
		out.ConfigSchema = slices.Clone(d.desc.ConfigSchema)
	}
	if len(d.desc.ExtraSchemas) > 0 {
		out.ExtraSchemas = slices.Clone(d.desc.ExtraSchemas)
	}
	if len(d.desc.Extras) > 0 {
		out.Extras = d.desc.Extras.Clone()
	}
	return out
}

// Start activates the remote account driver, subscribing to inbound events from
// the worker node and notifying the worker via account.start when online.
// Start is idempotent.
func (d *RemoteDriver) Start(ctx context.Context) error {
	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return nil
	}
	if !d.dispatcher.IsNodeOnline(d.nodeID) {
		d.mu.Unlock()
		return d.offlineError()
	}
	if d.eventsClosed {
		d.events = make(chan domain.EventEnvelope, 128)
		d.eventsClosed = false
	}
	stopCh := make(chan struct{})
	d.stopCh = stopCh
	nodeEvents, unsub := d.dispatcher.SubscribeNodeEvents(d.nodeID)
	d.unsubNode = unsub
	d.started = true
	if nodeEvents != nil {
		d.pumpWG.Add(1)
		go d.pumpNodeEvents(nodeEvents, stopCh)
	}
	d.mu.Unlock()

	// Notify remote worker to initialize account runtime. Workers that do not
	// explicitly implement account.start may return ErrUnsupportedCapability,
	// which is treated as a soft no-op.
	if _, err := d.dispatchRaw(ctx, MethodAccountStart, d.cfg); err != nil && !errors.Is(err, domain.ErrUnsupportedCapability) {
		_ = d.Stop(context.Background())
		return err
	}
	return nil
}

// Stop gracefully tears down the remote account driver, unsubscribing from node
// events, closing the Events() channel, and notifying the worker via account.stop.
// Stop is idempotent.
func (d *RemoteDriver) Stop(ctx context.Context) error {
	d.mu.Lock()
	if !d.started {
		d.mu.Unlock()
		return nil
	}
	d.started = false
	stopCh := d.stopCh
	d.stopCh = nil
	unsub := d.unsubNode
	d.unsubNode = nil
	d.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if unsub != nil {
		unsub()
	}
	d.pumpWG.Wait()

	// Notify remote worker if still online; ignore soft/offline errors on shutdown.
	if d.dispatcher.IsNodeOnline(d.nodeID) {
		stopCtx := ctx
		if stopCtx == nil {
			stopCtx = context.Background()
		}
		_, _ = d.dispatchRaw(stopCtx, MethodAccountStop, map[string]string{
			"account_id": d.cfg.AccountID,
		})
	}

	d.closeAuthWatchers()

	d.mu.Lock()
	if !d.eventsClosed {
		close(d.events)
		d.eventsClosed = true
	}
	d.mu.Unlock()
	return nil
}

// Health returns live driver health reflecting both lifecycle state and remote
// node connectivity.
func (d *RemoteDriver) Health(_ context.Context) provider.HealthReport {
	now := d.now()
	d.mu.RLock()
	started := d.started
	d.mu.RUnlock()

	if !started {
		return provider.HealthReport{
			Status:    domain.AccountStatusStopped,
			Message:   "stopped",
			CheckedAt: now,
			Details: map[string]any{
				"node_id": d.nodeID,
				"online":  d.dispatcher.IsNodeOnline(d.nodeID),
			},
		}
	}
	if !d.dispatcher.IsNodeOnline(d.nodeID) {
		return provider.HealthReport{
			Status:    domain.AccountStatusDegraded,
			Message:   fmt.Sprintf("remote bridge node %q is offline", d.nodeID),
			CheckedAt: now,
			Details: map[string]any{
				"node_id": d.nodeID,
				"online":  false,
				"error":   domain.ErrRemoteNodeOffline.Error(),
			},
		}
	}
	return provider.HealthReport{
		Status:    domain.AccountStatusOnline,
		Message:   "online",
		CheckedAt: now,
		Details: map[string]any{
			"node_id": d.nodeID,
			"online":  true,
		},
	}
}

// ResolveCapabilities computes the dual-layer CapabilityReport:
//   - When stopped, all StaticCaps are disabled with account_stopped reason.
//   - When the remote worker node is offline (IsNodeOnline == false), ALL
//     runtime capabilities are disabled with domain.ErrRemoteNodeOffline reason
//     and a warning SummaryChip ("remote.node_offline").
//   - When online, ActiveCaps reflects declared StaticCaps, undeclared port
//     capabilities are marked in DisabledReasons, and SummaryChips expose both
//     node connectivity and per-port availability.
func (d *RemoteDriver) ResolveCapabilities(_ context.Context) capability.Report {
	d.mu.RLock()
	started := d.started
	d.mu.RUnlock()

	staticCaps := d.desc.StaticCaps.Clone()
	rep := capability.Report{
		StaticCaps:      staticCaps,
		ActiveCaps:      capability.NewSet(),
		DisabledReasons: make(map[capability.Cap]i18n.Text),
	}

	if !started {
		reason := i18n.Text{
			Key:     "capability.disabled.account_stopped",
			Literal: "Account is stopped",
		}
		for _, c := range staticCaps.Slice() {
			rep.Disable(c, reason)
		}
		rep.Notes = append(rep.Notes, reason)
		rep.SummaryChips = append(rep.SummaryChips, capability.SummaryChip{
			Key:      "remote.account_stopped",
			Label:    i18n.Text{Key: "capability.chip.stopped", Literal: "Stopped"},
			Enabled:  false,
			Tone:     "neutral",
			Reason:   reason,
			Category: "runtime",
		})
		return rep
	}

	if !d.dispatcher.IsNodeOnline(d.nodeID) {
		reason := i18n.Text{
			Key:     "capability.disabled.remote_node_offline",
			Literal: "Remote bridge node {{node_id}} is offline ({{error}})",
			Args: map[string]any{
				"node_id": d.nodeID,
				"error":   domain.ErrRemoteNodeOffline.Error(),
			},
		}
		for _, c := range staticCaps.Slice() {
			rep.Disable(c, reason)
		}
		rep.Notes = append(rep.Notes, reason)
		rep.SummaryChips = append(rep.SummaryChips, capability.SummaryChip{
			Key:      "remote.node_offline",
			Label:    i18n.Text{Key: "capability.chip.remote_offline", Literal: "Remote Node Offline"},
			Enabled:  false,
			Tone:     "warning",
			Reason:   reason,
			Category: "runtime",
		})
		return rep
	}

	// Online: activate all declared static capabilities and explain undeclared ports/caps.
	rep.ActiveCaps = staticCaps.Clone()
	rep.SummaryChips = append(rep.SummaryChips, capability.SummaryChip{
		Key: "remote.node_online",
		Label: i18n.Text{
			Key:     "capability.chip.remote_online",
			Literal: "Remote Node Online ({{node_id}})",
			Args:    map[string]any{"node_id": d.nodeID},
		},
		Enabled:  true,
		Tone:     "success",
		Category: "runtime",
	})

	for _, grp := range portCapGroups {
		enabled := false
		for _, c := range grp.caps {
			if staticCaps.Has(c) {
				enabled = true
			} else {
				rep.DisabledReasons[c] = i18n.Text{
					Key:     "capability.disabled.remote_undeclared",
					Literal: "Remote worker node {{node_id}} does not declare capability {{capability}}",
					Args: map[string]any{
						"node_id":    d.nodeID,
						"capability": string(c),
					},
				}
			}
		}
		chip := capability.SummaryChip{
			Key:      grp.key,
			Label:    i18n.Text{Key: "capability.chip." + grp.key, Literal: grp.label},
			Enabled:  enabled,
			Category: "port",
		}
		if enabled {
			chip.Tone = "info"
		} else {
			chip.Tone = "neutral"
			chip.Reason = i18n.Text{
				Key:     "capability.disabled.remote_port_unsupported",
				Literal: "Remote worker node {{node_id}} does not declare {{port}} capabilities",
				Args: map[string]any{
					"node_id": d.nodeID,
					"port":    grp.label,
				},
			}
		}
		rep.SummaryChips = append(rep.SummaryChips, chip)
	}

	return rep
}

// Events returns the account's inbound event stream.
func (d *RemoteDriver) Events() <-chan domain.EventEnvelope {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.events
}

func (d *RemoteDriver) pumpNodeEvents(nodeEvents <-chan domain.EventEnvelope, stopCh <-chan struct{}) {
	defer d.pumpWG.Done()
	for {
		select {
		case <-stopCh:
			return
		case ev, ok := <-nodeEvents:
			if !ok {
				return
			}
			if ev.AccountID != "" && ev.AccountID != d.cfg.AccountID {
				continue
			}
			if ev.AccountID == "" && ev.Platform != "" && ev.Platform != d.cfg.Platform {
				continue
			}
			if ev.AccountID == "" {
				ev.AccountID = d.cfg.AccountID
			}
			if ev.Platform == "" {
				ev.Platform = d.cfg.Platform
			}

			// Forward auth challenge events to any active WatchAuth subscribers.
			if ev.Topic == "event.auth.challenge" && ev.PayloadJSON != "" {
				var ch domain.AuthChallenge
				if err := json.Unmarshal([]byte(ev.PayloadJSON), &ch); err == nil && ch.SessionID != "" {
					d.notifyAuthChallenge(ch)
				}
			}

			// Events with Cursor > 0 were already persisted and broadcast by the
			// engine (e.g. via Hub.PushEvents); avoid re-emitting into d.events so
			// engine.pumpDriverEvents does not double-ingest them.
			if ev.Cursor > 0 {
				continue
			}

			select {
			case d.events <- ev:
			case <-stopCh:
				return
			default:
				// Non-blocking drop when consumer lags so node hub is never stalled.
			}
		}
	}
}

func (d *RemoteDriver) notifyAuthChallenge(ch domain.AuthChallenge) {
	d.authWatchM.Lock()
	watchers := slices.Clone(d.authWatch[ch.SessionID])
	d.authWatchM.Unlock()
	for _, w := range watchers {
		select {
		case w <- ch:
		default:
		}
	}
}

func (d *RemoteDriver) closeAuthWatchers() {
	d.authWatchM.Lock()
	all := d.authWatch
	d.authWatch = make(map[string][]chan domain.AuthChallenge)
	d.authWatchM.Unlock()
	for _, list := range all {
		for _, ch := range list {
			close(ch)
		}
	}
}

func (d *RemoteDriver) isStarted() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.started
}

func (d *RemoteDriver) offlineError() error {
	return domain.WrapError(
		domain.ErrRemoteNodeOffline,
		fmt.Sprintf("remote bridge node %q is offline", d.nodeID),
		domain.WithRetryable(true, 5*time.Second),
		domain.WithRemediation(fmt.Sprintf("Reconnect remote bridge worker node %q via BridgeService before retrying", d.nodeID)),
		domain.WithDetail("node_id", d.nodeID),
		domain.WithDetail("provider", d.desc.Type),
	)
}

func (d *RemoteDriver) unsupportedError(portName string, requiredCaps ...capability.Cap) error {
	capNames := make([]string, len(requiredCaps))
	for i, c := range requiredCaps {
		capNames[i] = string(c)
	}
	return domain.WrapError(
		domain.ErrUnsupportedCapability,
		fmt.Sprintf("remote provider %q on node %q does not support %s (%v)", d.desc.Type, d.nodeID, portName, capNames),
		domain.WithRemediation(fmt.Sprintf("Declare required %s capabilities in RegisterNode on worker %q or inspect GetCapabilities before invoking", portName, d.nodeID)),
		domain.WithDetail("node_id", d.nodeID),
		domain.WithDetail("provider", d.desc.Type),
		domain.WithDetail("port", portName),
		domain.WithDetail("required_caps", capNames),
	)
}

// requireCapAndOnline enforces:
//  1. Remote node statically declared at least one of requiredCaps (else ErrUnsupportedCapability with Remediation).
//  2. Remote node is currently online (else ErrRemoteNodeOffline with Retryable + Remediation).
//  3. Local driver instance is started (else ErrAccountNotReady).
func (d *RemoteDriver) requireCapAndOnline(portName string, requiredCaps ...capability.Cap) error {
	if len(requiredCaps) > 0 && !d.desc.StaticCaps.HasAny(requiredCaps...) {
		return d.unsupportedError(portName, requiredCaps...)
	}
	if !d.dispatcher.IsNodeOnline(d.nodeID) {
		return d.offlineError()
	}
	if !d.isStarted() {
		return domain.WrapError(
			domain.ErrAccountNotReady,
			fmt.Sprintf("remote account %q is not started", d.cfg.AccountID),
			domain.WithRemediation("Call StartAccount before invoking remote operations"),
			domain.WithDetail("account_id", d.cfg.AccountID),
			domain.WithDetail("node_id", d.nodeID),
		)
	}
	return nil
}

func (d *RemoteDriver) dispatchRaw(ctx context.Context, method string, payload any) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var payloadJSON string
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return "", domain.WrapError(
				domain.ErrInvalidArgument,
				fmt.Sprintf("encode %s request: %v", method, err),
				domain.WithDetail("method", method),
			)
		}
		payloadJSON = string(raw)
	}

	timeout := d.defaultTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem > 0 && (timeout <= 0 || rem < timeout) {
			timeout = rem
		}
	}

	resJSON, err := d.dispatcher.Dispatch(ctx, d.nodeID, d.cfg.AccountID, method, payloadJSON, timeout)
	if err != nil {
		return "", normalizeDispatchError(err, d.nodeID, method)
	}
	return resJSON, nil
}

func dispatchJSON[Req, Resp any](ctx context.Context, d *RemoteDriver, method string, req Req) (Resp, error) {
	var out Resp
	resJSON, err := d.dispatchRaw(ctx, method, req)
	if err != nil {
		return out, err
	}
	if resJSON == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(resJSON), &out); err != nil {
		return out, domain.WrapError(
			domain.ErrUpstreamTemporary,
			fmt.Sprintf("decode remote response for %s: %v", method, err),
			domain.WithRetryable(false, 0),
			domain.WithDetail("node_id", d.nodeID),
			domain.WithDetail("method", method),
		)
	}
	return out, nil
}

var knownDomainSentinels = []error{
	domain.ErrUnsupportedCapability,
	domain.ErrAccountNotReady,
	domain.ErrWriteDisabled,
	domain.ErrCooldownActive,
	domain.ErrAuthRequired,
	domain.ErrIdempotencyConflict,
	domain.ErrCursorExpired,
	domain.ErrPermissionDenied,
	domain.ErrNotFound,
	domain.ErrAlreadyExists,
	domain.ErrInvalidArgument,
	domain.ErrRateLimited,
	domain.ErrUpstreamTemporary,
	domain.ErrPayloadTooLarge,
	domain.ErrMaxReentrancyDepth,
	domain.ErrRemoteNodeOffline,
	domain.ErrPluginValidationFailed,
	domain.ErrSSRFBlocked,
}

// normalizeDispatchError enforces Iron Rule 3: provider boundaries only surface
// core/domain sentinel errors (never raw transport or worker errors).
func normalizeDispatchError(err error, nodeID, method string) error {
	if err == nil {
		return nil
	}
	if _, ok := domain.AsDomainError(err); ok {
		return err
	}
	for _, s := range knownDomainSentinels {
		if errors.Is(err, s) {
			return err
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return domain.WrapError(
			domain.ErrUpstreamTemporary,
			fmt.Sprintf("remote worker %q timed out executing %s", nodeID, method),
			domain.WithRetryable(true, 2*time.Second),
			domain.WithRemediation("Check remote worker health or increase command timeout"),
			domain.WithDetail("node_id", nodeID),
			domain.WithDetail("method", method),
		)
	}
	return domain.WrapError(
		domain.ErrUpstreamTemporary,
		fmt.Sprintf("remote worker %q failed executing %s: %v", nodeID, method, err),
		domain.WithRetryable(true, 2*time.Second),
		domain.WithDetail("node_id", nodeID),
		domain.WithDetail("method", method),
	)
}
