package idgen

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

const (
	defaultWatermarkPeriod = 1 * time.Second
	defaultWatermarkLead   = 3 * time.Second
	defaultEtcdOpTimeout   = 3 * time.Second
)

// EtcdWatermarkConfig configures restart-safe timestamp watermark persistence for a
// Grain node's 8-bit NodeID (1..255), eliminating duplicate WorkerID leasing while
// preventing clock-rollback ID collisions across restarts and NodeID reuse.
type EtcdWatermarkConfig struct {
	Endpoints       []string
	Prefix          string // e.g. cluster app name ("grain_game")
	ZoneID          uint64 // 0..31
	NodeID          uint64 // 1..255 directly from grain.System.NodeID()
	WatermarkPeriod time.Duration
	WatermarkLead   time.Duration // crash-safe lookahead persisted to etcd
	Logger          *slog.Logger
}

// WatermarkTracker maintains a persistent timestamp watermark in etcd for one (ZoneID, NodeID) generator.
type WatermarkTracker struct {
	client       *clientv3.Client
	watermarkKey string
	leadMs       int64
	period       time.Duration
	gen          *Generator
	logger       *slog.Logger

	cancelBg context.CancelFunc
	doneBg   chan struct{}
	closeMu  sync.Mutex
	closed   bool
}

// StartEtcdWatermark restores the persisted timestamp watermark for (ZoneID, NodeID) from etcd,
// constructs the 63-bit Generator strictly past that watermark, persists an initial crash-safe
// lead watermark before returning, and starts periodic background watermark persistence.
func StartEtcdWatermark(ctx context.Context, cfg EtcdWatermarkConfig) (*WatermarkTracker, error) {
	if len(cfg.Endpoints) == 0 {
		return nil, errors.New("idgen: etcd endpoints required")
	}
	if cfg.ZoneID > ZoneMax {
		return nil, fmt.Errorf("idgen: zoneID %d exceeds max %d", cfg.ZoneID, ZoneMax)
	}
	if cfg.NodeID == 0 || cfg.NodeID > NodeMax {
		return nil, fmt.Errorf("idgen: nodeID %d must be in [1..%d]", cfg.NodeID, NodeMax)
	}
	prefix := strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
	if prefix == "" {
		prefix = "grain_game"
	}
	period := cfg.WatermarkPeriod
	if period <= 0 {
		period = defaultWatermarkPeriod
	}
	lead := cfg.WatermarkLead
	if lead <= 0 {
		lead = defaultWatermarkLead
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   cfg.Endpoints,
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, fmt.Errorf("idgen: dial etcd: %w", err)
	}
	cleanupClient := true
	defer func() {
		if cleanupClient {
			_ = cli.Close()
		}
	}()

	watermarkKey := fmt.Sprintf("/%s/idgen/z%d/watermarks/%d", prefix, cfg.ZoneID, cfg.NodeID)
	storedWatermark, err := readWatermark(ctx, cli, watermarkKey)
	if err != nil {
		return nil, fmt.Errorf("idgen: read watermark %s: %w", watermarkKey, err)
	}
	gen, err := New(cfg.ZoneID, cfg.NodeID, storedWatermark)
	if err != nil {
		return nil, err
	}

	leadMs := lead.Milliseconds()
	initMark := gen.CurrentWatermarkMs() + leadMs
	if err := writeWatermark(ctx, cli, watermarkKey, initMark); err != nil {
		return nil, fmt.Errorf("idgen: persist initial watermark %s: %w", watermarkKey, err)
	}

	bgCtx, cancelBg := context.WithCancel(context.Background())
	cleanupClient = false
	wt := &WatermarkTracker{
		client:       cli,
		watermarkKey: watermarkKey,
		leadMs:       leadMs,
		period:       period,
		gen:          gen,
		logger:       logger,
		cancelBg:     cancelBg,
		doneBg:       make(chan struct{}),
	}
	go wt.runBackground(bgCtx, initMark)
	logger.Info("idgen initialized on grain node", "zoneId", cfg.ZoneID, "nodeId", cfg.NodeID, "restoredWatermarkMs", storedWatermark, "initialWatermarkMs", initMark)
	return wt, nil
}

func readWatermark(ctx context.Context, cli *clientv3.Client, key string) (int64, error) {
	opCtx, cancel := context.WithTimeout(ctx, defaultEtcdOpTimeout)
	defer cancel()
	resp, err := cli.Get(opCtx, key)
	if err != nil {
		return 0, err
	}
	if len(resp.Kvs) == 0 {
		return 0, nil
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(resp.Kvs[0].Value)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid watermark value %q: %w", string(resp.Kvs[0].Value), err)
	}
	return v, nil
}

func writeWatermark(ctx context.Context, cli *clientv3.Client, key string, tsMs int64) error {
	opCtx, cancel := context.WithTimeout(ctx, defaultEtcdOpTimeout)
	defer cancel()
	_, err := cli.Put(opCtx, key, strconv.FormatInt(tsMs, 10))
	return err
}

func (w *WatermarkTracker) runBackground(ctx context.Context, lastPersisted int64) {
	defer close(w.doneBg)
	ticker := time.NewTicker(w.period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			target := w.gen.CurrentWatermarkMs() + w.leadMs
			if target <= lastPersisted {
				continue
			}
			if err := writeWatermark(ctx, w.client, w.watermarkKey, target); err != nil {
				w.logger.Warn("idgen watermark update failed", "key", w.watermarkKey, "err", err)
			} else {
				lastPersisted = target
			}
		}
	}
}

// Generator returns the initialized 63-bit Snowflake generator.
func (w *WatermarkTracker) Generator() *Generator { return w.gen }

// ZoneID returns the configured zone ID.
func (w *WatermarkTracker) ZoneID() uint64 { return w.gen.ZoneID() }

// NodeID returns the bound Grain NodeID.
func (w *WatermarkTracker) NodeID() uint64 { return w.gen.NodeID() }

// Close stops periodic flushing, persists the final safe watermark to etcd, and closes etcd.
func (w *WatermarkTracker) Close(ctx context.Context) error {
	if w == nil {
		return nil
	}
	w.closeMu.Lock()
	if w.closed {
		w.closeMu.Unlock()
		return nil
	}
	w.closed = true
	w.closeMu.Unlock()

	w.cancelBg()
	<-w.doneBg

	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
	}
	finalMark := w.gen.CurrentWatermarkMs() + w.leadMs
	_ = writeWatermark(ctx, w.client, w.watermarkKey, finalMark)
	return w.client.Close()
}
