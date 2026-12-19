package cmd

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/krau/ManyACG/internal/infra"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/database"
	"github.com/krau/ManyACG/internal/infra/imseek"
	"github.com/krau/ManyACG/internal/infra/storage"
	"github.com/krau/ManyACG/internal/infra/tagging"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/service"
	"github.com/krau/ManyACG/pkg/log"
	"github.com/spf13/cobra"
	"github.com/unvgo/ouid"
)

var imseekCmd = &cobra.Command{
	Use:         "imseek",
	Short:       "Manage PostgreSQL pgvector visual image search index",
	Annotations: map[string]string{mainCommandAnnotation: "true"},
}

var (
	imseekBackfillLimit int
	imseekBackfillBatch int
)

var imseekBackfillCmd = &cobra.Command{
	Use:   "backfill",
	Short: "Extract and upsert embeddings for pictures missing the active model version",
	Run: func(cmd *cobra.Command, args []string) {
		exitOnErr(runImseekBackfill(cmd.Context()))
	},
}

var imseekStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show visual search embedding coverage and active model status",
	Run: func(cmd *cobra.Command, args []string) {
		exitOnErr(runImseekStatus(cmd.Context()))
	},
}

func init() {
	rootCmd.AddCommand(imseekCmd)
	imseekCmd.AddCommand(imseekBackfillCmd, imseekStatusCmd)

	imseekBackfillCmd.Flags().IntVarP(&imseekBackfillLimit, "limit", "n", 0, "Max pictures to process (0=all missing)")
	imseekBackfillCmd.Flags().IntVar(&imseekBackfillBatch, "batch", 200, "Cursor batch size")
}

func exitOnErr(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type imseekRuntime struct {
	cfg  runtimecfg.Config
	eng  imseek.Engine
	serv *service.Service
	stop func() error
}

func openImseekRuntime(ctx context.Context) (*imseekRuntime, error) {
	cfg := runtimecfg.Get()
	if !cfg.Imseek.Enable {
		return nil, fmt.Errorf("imseek is disabled: set [imseek] enable = true in config.toml")
	}
	log.SetDefault(log.New(log.Config{LogFile: cfg.Log.FilePath, MaxBackups: int(cfg.Log.BackupNum)}))

	resources, err := infra.Init(ctx, cfg)
	if err != nil {
		return nil, err
	}

	imCfg := cfg.Imseek
	eng, err := imseek.Init(ctx, database.Default().Gorm(), imseek.Config{
		Enable:            true,
		Preset:            imCfg.Preset,
		ModelPath:         imCfg.ModelPath,
		ModelVersion:      imCfg.ModelVersion,
		SHA256:            imCfg.SHA256,
		RuntimePath:       imCfg.RuntimePath,
		ExecutionProvider: imCfg.ExecutionProvider,
		DeviceID:          imCfg.DeviceID,
		IntraOpThreads:    imCfg.IntraOpThreads,
		CPUMemArena:       imCfg.CPUMemArena,
		IdleUnloadSeconds: imCfg.IdleUnloadSeconds,
		InputSize:         imCfg.InputSize,
		Dim:               imCfg.Dim,
		Pooling:           imCfg.Pooling,
		Mean:              imCfg.MeanTriplet(),
		Std:               imCfg.StdTriplet(),
		Count:             imCfg.Count,
		MinScore:          imCfg.MinScore,
		CoarseCandidates:  imCfg.CoarseCandidates,
		SearchMode:        imCfg.SearchMode,
	})
	if err != nil {
		_ = resources.Close()
		return nil, err
	}

	serv := service.NewService(
		repo.Repositories(database.Default()),
		nil,
		tagging.Default(),
		storage.Storages(),
		resources.SourceNamers,
		cfg.Storage,
		service.WithImseek(eng),
		service.WithDownloader(resources.Dispatcher),
	)

	return &imseekRuntime{
		cfg:  cfg,
		eng:  eng,
		serv: serv,
		stop: func() error {
			_ = eng.Close()
			return resources.Close()
		},
	}, nil
}

func runImseekBackfill(ctx context.Context) error {
	ctx, stopSig := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	rt, err := openImseekRuntime(ctx)
	if err != nil {
		return err
	}
	defer rt.stop()

	t0 := time.Now()
	var after ouid.OUID
	var indexed, failed int
	batch := imseekBackfillBatch
	if batch <= 0 {
		batch = 200
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ids, nextAfter, err := rt.eng.ListMissingPictures(ctx, after, batch)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return err
			}
			if imseekBackfillLimit > 0 && indexed+failed >= imseekBackfillLimit {
				log.Info("imseek backfill reached limit", "limit", imseekBackfillLimit, "indexed", indexed, "failed", failed, "dur", time.Since(t0))
				return nil
			}
			pic, err := rt.serv.GetPictureByID(ctx, id)
			if err != nil {
				log.Warn("imseek backfill load picture failed", "id", id, "err", err)
				failed++
				continue
			}
			if err := rt.serv.IndexPictureForImseek(ctx, pic); err != nil {
				log.Warn("imseek backfill index picture failed", "id", id, "err", err)
				failed++
				continue
			}
			indexed++
			if indexed%100 == 0 {
				log.Info("imseek backfill progress", "indexed", indexed, "failed", failed, "dur", time.Since(t0))
			}
		}
		after = nextAfter
		if len(ids) < batch {
			break
		}
	}

	log.Info("imseek backfill complete", "indexed", indexed, "failed", failed, "dur", time.Since(t0))
	st, err := rt.eng.Status(ctx)
	if err == nil {
		log.Info("imseek status", "model_version", st.ModelVersion, "dim", st.Dim, "indexed", st.Indexed, "missing", st.Missing, "total", st.TotalPictures)
	}
	return nil
}

func runImseekStatus(ctx context.Context) error {
	rt, err := openImseekRuntime(ctx)
	if err != nil {
		return err
	}
	defer rt.stop()

	st, err := rt.eng.Status(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("model_version: %s\n", st.ModelVersion)
	fmt.Printf("dim:           %d\n", st.Dim)
	fmt.Printf("indexed:       %d\n", st.Indexed)
	fmt.Printf("missing:       %d\n", st.Missing)
	fmt.Printf("total:         %d\n", st.TotalPictures)
	return nil
}
