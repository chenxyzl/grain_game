package runner

import (
	"context"
	"fmt"
	"grain_game"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/metrics"
	"grain_game/apps/shared/traceid"
	"grain_game/apps/shared/utils"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/spf13/cobra"
	"gopkg.in/natefinch/lumberjack.v2"
)

const (
	defaultShutdownTimeout = 30 * time.Second
	defaultLogDir          = "./logs"
	defaultLogMaxSizeMB    = 100
	defaultLogMaxBackups   = 10
	defaultLogMaxAgeDays   = 14

	LogOutputStdout = "stdout"
	LogOutputFile   = "file"
	LogFormatJSON   = "json"
	LogFormatText   = "text"
)

var logLevelVar slog.LevelVar

func init() {
	logLevelVar.Set(slog.LevelInfo)
}

// ParseLogLevel parses a case-insensitive log level string ("debug", "info", "warn", "error").
func ParseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level %q (want debug|info|warn|error)", raw)
	}
}

// SetLogLevel dynamically updates the process-wide slog.LevelVar without restarting (lock-free).
func SetLogLevel(raw string) error {
	lvl, err := ParseLogLevel(raw)
	if err != nil {
		return err
	}
	logLevelVar.Set(lvl)
	return nil
}

// LogLevel returns the currently active dynamic log level name.
func LogLevel() string {
	return strings.ToLower(logLevelVar.Level().String())
}

// NewConfiguredLogger creates an *slog.Logger bound to the dynamic logLevelVar supporting
// container stdout JSON mode or rotated file logging in cfg.Dir.
func NewConfiguredLogger(cfg config.LogSettings) (*slog.Logger, io.Closer, error) {
	if strings.TrimSpace(cfg.Level) != "" {
		if err := SetLogLevel(cfg.Level); err != nil {
			return nil, nil, err
		}
	}
	var (
		writer io.Writer
		closer io.Closer
	)
	output := strings.ToLower(strings.TrimSpace(cfg.Output))
	if output == LogOutputStdout {
		writer = os.Stdout
	} else {
		dir := strings.TrimSpace(cfg.Dir)
		if dir == "" {
			dir = defaultLogDir
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, nil, err
		}
		lj := &lumberjack.Logger{
			Filename:   filepath.Join(dir, fmt.Sprintf("%s_%d.log", utils.GetExecName(), os.Getpid())),
			MaxSize:    defaultLogMaxSizeMB,
			MaxBackups: defaultLogMaxBackups,
			MaxAge:     defaultLogMaxAgeDays,
			LocalTime:  false,
			Compress:   false,
		}
		writer = lj
		closer = lj
	}

	opts := &slog.HandlerOptions{Level: &logLevelVar}
	var handler slog.Handler
	if strings.ToLower(strings.TrimSpace(cfg.Format)) == LogFormatJSON {
		handler = slog.NewJSONHandler(writer, opts)
	} else {
		handler = slog.NewTextHandler(writer, opts)
	}
	return slog.New(handler), closer, nil
}

func Run(f func(logger *slog.Logger)) {
	RunWithSetup(nil, f)
}

// RunWithSetup 启动标准服务命令行框架，并允许调用方通过 setup 回调注册额外 Cobra 参数或子命令（如 Admin Break-Glass CLI）。
func RunWithSetup(setup func(cmd *cobra.Command), f func(logger *slog.Logger)) {
	rootCmd := &cobra.Command{
		Use:   "run",
		Short: "grain game",
		Run: func(cmd *cobra.Command, args []string) {
			configs, err := cmd.Flags().GetStringSlice("configs")
			if err != nil {
				panic(fmt.Sprintf("param parse err: configs, err:%v", err))
			}
			if len(configs) == 0 {
				panic("param parse err: configs, len:0")
			}
			config.Init(configs...)
			if err := config.Reload(); err != nil {
				panic(err)
			}
			logger, logCloser, err := NewConfiguredLogger(config.Log())
			if err != nil {
				panic(err)
			}
			if logCloser != nil {
				defer func() { _ = logCloser.Close() }()
			}
			slog.SetDefault(logger)
			if telCfg := config.Telemetry(); strings.TrimSpace(telCfg.OTLPEndpoint) != "" {
				exp := traceid.NewOTLPExporter(traceid.OTLPExporterOptions{
					Endpoint:         telCfg.OTLPEndpoint,
					ServiceNamespace: telCfg.ServiceNamespace,
					SampleRate:       telCfg.SampleRate,
					SampleRateSet:    true,
					OnExported: func(count int) {
						metrics.OTLPSpansExported.Add(float64(count))
					},
				})
				traceid.SetSpanHook(exp.Hook())
				defer func() {
					traceid.SetSpanHook(nil)
					flushCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					exp.Shutdown(flushCtx)
					cancel()
				}()
			}
			f(logger)
		},
	}
	rootCmd.Flags().StringSliceP("configs", "c", nil, "配置,按顺序后覆盖前")
	if setup != nil {
		setup(rootCmd)
	}
	rootCmd.AddCommand(grain_game.VersionCmd())
	if err := rootCmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

func shutdownTimeout() time.Duration {
	return config.ParseDurationOr(os.Getenv("GRAIN_SHUTDOWN_TIMEOUT"), defaultShutdownTimeout)
}

// StartSystem creates and starts a Grain cluster System configured from layered app/version/etcd/lease config.
func StartSystem(logger *slog.Logger, extraOpts ...grain.Option) (*grain.System, error) {
	cfg := config.Get()
	baseOpts := make([]grain.Option, 0, 4+len(extraOpts))
	baseOpts = append(baseOpts,
		grain.WithLogger(logger),
		MemberLease(),
		grain.WithVersion(cfg.GetVersion()),
		grain.WithEtcdEndpoints(cfg.GetEtcd().ToList()...),
	)
	baseOpts = append(baseOpts, extraOpts...)
	system, err := grain.NewSystem(cfg.GetApp(), baseOpts...)
	if err != nil {
		return nil, err
	}
	system.Logger().Warn("system starting")
	if err := system.Start(context.Background()); err != nil {
		return nil, err
	}
	system.Logger().Warn("system started successfully")
	return system, nil
}

func WaitStop(system *grain.System) error {
	return WaitStopWithTimeout(system, shutdownTimeout())
}

// WaitStopWithTimeout waits for SIGINT/SIGTERM or system termination, then performs a bounded
// graceful Shutdown so hung actors or dependencies never force an unbounded stall before SIGKILL.
func WaitStopWithTimeout(system *grain.System, timeout time.Duration) error {
	signals, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	select {
	case <-signals.Done():
	case <-system.Done():
	}
	if timeout <= 0 {
		timeout = defaultShutdownTimeout
	}
	shutCtx, shutCancel := context.WithTimeout(context.Background(), timeout)
	defer shutCancel()
	err := system.Shutdown(shutCtx)
	if err != nil && system.Logger() != nil {
		system.Logger().Error("bounded graceful shutdown incomplete",
			"timeout", timeout,
			"remainingActors", system.ActorCount(),
			"pendingAsks", system.PendingAskCount(),
			"err", err,
		)
	}
	return err
}
