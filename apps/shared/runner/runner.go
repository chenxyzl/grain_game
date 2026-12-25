package runner

import (
	"context"
	"fmt"
	"grain_game"
	"grain_game/apps/shared/config"
	"grain_game/apps/shared/utils"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/chenxyzl/grain"
	"github.com/spf13/cobra"
)

func Run(f func(logger *slog.Logger)) {
	RunWithSetup(nil, f)
}

// RunWithSetup 启动标准服务命令行框架，并允许调用方通过 setup 回调注册额外 Cobra 参数或子命令（如 Admin Break-Glass CLI）。
func RunWithSetup(setup func(cmd *cobra.Command), f func(logger *slog.Logger)) {
	//log
	logger, logCloser := grain.NewLogger(fmt.Sprintf("./%v_%v.%v.log", utils.GetExecName(), time.Now().Format("20060102150405"), os.Getpid()), slog.LevelInfo)
	defer func() { _ = logCloser.Close() }()
	slog.SetDefault(logger)
	//command
	rootCmd := &cobra.Command{
		Use:   "run",
		Short: "grain game",
		Run: func(cmd *cobra.Command, args []string) {
			//parse dir
			configs, err := cmd.Flags().GetStringSlice("configs")
			if err != nil {
				panic(fmt.Sprintf("param parse err: configs, err:%v", err))
			}
			if len(configs) == 0 {
				panic("param parse err: configs, len:0")
			}
			config.Init(configs...)
			err = config.Reload()
			if err != nil {
				panic(err)
			}
			f(logger)
		},
	}
	//增加默认命令
	rootCmd.Flags().StringSliceP("configs", "c", nil, "配置,按顺序后覆盖前")
	if setup != nil {
		setup(rootCmd)
	}
	//添加命令
	rootCmd.AddCommand(grain_game.VersionCmd())
	//执行
	if err := rootCmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}

const defaultShutdownTimeout = 30 * time.Second

func shutdownTimeout() time.Duration {
	if raw := os.Getenv("GRAIN_SHUTDOWN_TIMEOUT"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
	}
	return defaultShutdownTimeout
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
