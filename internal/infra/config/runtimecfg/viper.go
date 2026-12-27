package runtimecfg

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	Search     SearchConfig     `toml:"search" mapstructure:"search" json:"search" yaml:"search"`
	HttpClient HttpClientConfig `toml:"http_client" mapstructure:"http_client" json:"http_client" yaml:"http_client"`

	Wsrv WsrvConfig `toml:"wsrv" mapstructure:"wsrv" json:"wsrv" yaml:"wsrv"`

	// interfaces
	Telegram TelegramConfig `toml:"telegram" mapstructure:"telegram" json:"telegram" yaml:"telegram"`
	Source   SourceConfig   `toml:"source" mapstructure:"source" json:"source" yaml:"source"`
	Tagging  TaggingConfig  `toml:"tagging" mapstructure:"tagging" json:"tagging" yaml:"tagging"`
	Vision   VisionConfig   `toml:"vision" mapstructure:"vision" json:"vision" yaml:"vision"`
	Database databaseConfig `toml:"database" mapstructure:"database" json:"database" yaml:"database"`
	// some common packages config
	Log  LogConfig  `toml:"log" mapstructure:"log" json:"log" yaml:"log"`
	Rest RestConfig `toml:"rest" mapstructure:"rest" json:"rest" yaml:"rest"`

	// infrastructures config
	KVDB      KVDBConfig      `toml:"kvdb" mapstructure:"kvdb" json:"kvdb" yaml:"kvdb"`
	Storage   StorageConfig   `toml:"storage" mapstructure:"storage" json:"storage" yaml:"storage"`
	Scheduler SchedulerConfig `toml:"scheduler" mapstructure:"scheduler" json:"scheduler" yaml:"scheduler"`
	Imseek    ImseekConfig    `toml:"imseek" mapstructure:"imseek" json:"imseek" yaml:"imseek"`
	App       AppConfig       `toml:"app" mapstructure:"app" json:"app" yaml:"app"`
	Internal  InternalConfig  `toml:"internal" mapstructure:"internal" json:"internal" yaml:"internal"`
}

type KVDBConfig struct {
	Type      string `toml:"type" mapstructure:"type" json:"type" yaml:"type"` // bbolt, redis
	Path      string `toml:"path" mapstructure:"path" json:"path" yaml:"path"`
	Bucket    string `toml:"bucket" mapstructure:"bucket" json:"bucket" yaml:"bucket"`
	TTLBucket string `toml:"ttl_bucket" mapstructure:"ttl_bucket" json:"ttl_bucket" yaml:"ttl_bucket"`

	Redis          RedisConfig `toml:"redis" mapstructure:"redis" json:"redis" yaml:"redis"`
	TTLBatchLimit  int         `toml:"ttl_batch_limit" mapstructure:"ttl_batch_limit" json:"ttl_batch_limit" yaml:"ttl_batch_limit"`
	TTLSweepPeriod uint        `toml:"ttl_sweep_period" mapstructure:"ttl_sweep_period" json:"ttl_sweep_period" yaml:"ttl_sweep_period"` // in seconds

}

func (c KVDBConfig) Validate() error {
	switch c.Type {
	case "bbolt":
		if c.Path == "" {
			return fmt.Errorf("kvdb.path is required for the bbolt backend")
		}
		if c.Bucket == "" || c.TTLBucket == "" {
			return fmt.Errorf("kvdb.bucket and kvdb.ttl_bucket are required for the bbolt backend")
		}
		if c.TTLSweepPeriod == 0 {
			return fmt.Errorf("kvdb.ttl_sweep_period must be greater than 0, expired entries are only swept periodically")
		}
		if c.TTLBatchLimit <= 0 {
			return fmt.Errorf("kvdb.ttl_batch_limit must be greater than 0")
		}
	case "redis":
		if c.Redis.URL == "" && len(c.Redis.Addrs) == 0 {
			return fmt.Errorf("kvdb.redis.url or kvdb.redis.addrs is required for the redis backend")
		}
	default:
		return fmt.Errorf("kvdb.type contains unknown type %q, valid values are bbolt, redis", c.Type)
	}
	return nil
}

type RedisConfig struct {
	// URL like redis://user:pass@host:port/db?addr=... for cluster/sentinel
	URL      string `toml:"url" mapstructure:"url" json:"url" yaml:"url"`
	Prefix   string `toml:"prefix" mapstructure:"prefix" json:"prefix" yaml:"prefix"`
	Username string `toml:"username" mapstructure:"username" json:"username" yaml:"username"`
	Password string `toml:"password" mapstructure:"password" json:"password" yaml:"password"`
	// Addrs for standalone or cluster
	Addrs       []string `toml:"addrs" mapstructure:"addrs" json:"addrs" yaml:"addrs"`
	DB          int      `toml:"db" mapstructure:"db" json:"db" yaml:"db"`
	TLS         bool     `toml:"tls" mapstructure:"tls" json:"tls" yaml:"tls"`
	TLSInsecure bool     `toml:"tls_insecure" mapstructure:"tls_insecure" json:"tls_insecure" yaml:"tls_insecure"`
}

type SchedulerConfig struct {
	Enable           bool   `toml:"enable" mapstructure:"enable" json:"enable" yaml:"enable"`
	Interval         uint   `toml:"interval" mapstructure:"interval" json:"interval" yaml:"interval"`
	Limit            int    `toml:"limit" mapstructure:"limit" json:"limit" yaml:"limit"` // 0 or negative means no limit
	DedupPolicy      string `toml:"dedup_policy" mapstructure:"dedup_policy" json:"dedup_policy" yaml:"dedup_policy"`
	AutoExcludePromo bool   `toml:"auto_exclude_promo" mapstructure:"auto_exclude_promo" json:"auto_exclude_promo" yaml:"auto_exclude_promo"`
	SkipTelegram     bool   `toml:"skip_telegram" mapstructure:"skip_telegram" json:"skip_telegram" yaml:"skip_telegram"`
}

func (c SchedulerConfig) Validate() error {
	if !c.Enable {
		return nil
	}
	if c.Interval <= 10 {
		// The fetch timeout is derived from the interval, a shorter interval would underflow it.
		return fmt.Errorf("scheduler.interval must be greater than 10 seconds")
	}
	switch strings.ToLower(strings.TrimSpace(c.DedupPolicy)) {
	case "", "warn", "ignore", "reject":
	default:
		return fmt.Errorf("scheduler.dedup_policy contains unknown value %q, valid values are warn, ignore, reject", c.DedupPolicy)
	}
	return nil
}

type NodeRole string

const (
	RoleMain   NodeRole = "main"
	RoleWorker NodeRole = "worker"
)

const defaultShutdownTimeoutSeconds = 8

type AppConfig struct {
	Role            NodeRole     `toml:"role" mapstructure:"role" json:"role" yaml:"role"`
	Capabilities    Capabilities `toml:"capabilities" mapstructure:"capabilities" json:"capabilities" yaml:"capabilities"`
	Debug           bool         `toml:"debug" mapstructure:"debug" json:"debug" yaml:"debug"`
	ShutdownTimeout uint         `toml:"shutdown_timeout" mapstructure:"shutdown_timeout" json:"shutdown_timeout" yaml:"shutdown_timeout"`
}

func (c AppConfig) IsMain() bool {
	return c.Role == RoleMain
}

func (c AppConfig) ShutdownDuration() time.Duration {
	seconds := c.ShutdownTimeout
	if seconds == 0 {
		seconds = defaultShutdownTimeoutSeconds
	}
	return time.Duration(seconds) * time.Second
}

func (c AppConfig) Validate() error {
	switch c.Role {
	case RoleMain, RoleWorker:
	default:
		return fmt.Errorf("app.role contains unknown role %q, valid values are main, worker", c.Role)
	}
	if uint64(c.ShutdownTimeout) > maxDurationSeconds-1 {
		return fmt.Errorf("app.shutdown_timeout is too large to fit a duration in seconds")
	}
	return c.Capabilities.Validate()
}

func (c Config) Validate() error {
	if err := c.App.Validate(); err != nil {
		return err
	}
	caps := c.App.Capabilities
	mainNode := c.App.IsMain()
	readable := caps.Has(CapabilityRead)
	if !c.Rest.Enable && readable && !mainNode {
		return fmt.Errorf("rest.enable is required for the read capability on a worker node")
	}
	if err := c.Rest.Validate(mainNode); err != nil {
		return err
	}
	servesAgent := caps.Has(CapabilityFetch) || caps.Has(CapabilityDownload)
	if servesAgent && c.Internal.Agent.Gateway == "" {
		return fmt.Errorf("internal.agent.gateway is required for the fetch or download capability")
	}
	if c.Internal.Agent.Gateway != "" && !servesAgent {
		return fmt.Errorf("internal.agent.gateway requires the fetch or download capability")
	}
	if c.Internal.Gateway.Addr != "" && !readable && !mainNode {
		return fmt.Errorf("internal.gateway.addr requires app.role = main or the read capability")
	}
	if mainNode {
		// The key-value store is only opened by the main node, the other roles never read this section.
		if err := c.KVDB.Validate(); err != nil {
			return err
		}
	}
	if err := c.Scheduler.Validate(); err != nil {
		return err
	}
	if err := c.Vision.Validate(); err != nil {
		return err
	}
	if err := c.Imseek.Validate(); err != nil {
		return err
	}
	if err := c.Internal.Gateway.Validate(); err != nil {
		return err
	}
	if err := c.Internal.Dispatch.Validate(); err != nil {
		return err
	}
	return c.Internal.Agent.Validate()
}

var (
	cfg      Config
	loadOnce sync.Once
)

func Get() Config {
	loadOnce.Do(func() {
		cfg = loadConfig()
	})
	return cfg
}

func loadConfig() Config {

	viper.SetConfigName("config")
	viper.AddConfigPath(".")
	viper.AddConfigPath("/etc/manyacg/")
	viper.SetConfigType("toml")
	viper.SetEnvPrefix("manyacg")
	viper.AutomaticEnv()
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))

	defaults := map[string]any{
		"app.role":             string(RoleMain),
		"app.capabilities":     []string{"read"},
		"app.shutdown_timeout": defaultShutdownTimeoutSeconds,

		"log.file_path":  "logs/manyacg.log",
		"log.backup_num": 7,

		"wsrv.url": "https://wsrv.nl",

		"telegram.api_url":             "https://api.telegram.org",
		"telegram.retry.max_attempts":  50,
		"telegram.retry.exponent_base": 1.5,
		"telegram.retry.start_delay":   3,
		"telegram.retry.max_delay":     600,

		"rest.admin_addr":        "",
		"rest.site.title":        "ManyACG - Kawaii is all you need",
		"rest.site.desc":         "ACG Image Collector and Gallery Server",
		"rest.site.name":         "ManyACG",
		"rest.cache.default_ttl": 600, // 10 minutes

		"scheduler.dedup_policy":       "warn",
		"scheduler.auto_exclude_promo": false,
		"scheduler.skip_telegram":      false,

		"storage.telegram.api_url":             "https://api.telegram.org",
		"storage.telegram.retry.max_attempts":  50,
		"storage.telegram.retry.exponent_base": 1.5,
		"storage.telegram.retry.start_delay":   3,
		"storage.telegram.retry.max_delay":     600,
		"storage.regular_length":               2560,
		"storage.regular_format":               "webp",
		"storage.thumb_length":                 500,
		"storage.thumb_format":                 "avif",
		"storage.cache_dir":                    "./imgcache",
		"storage.cache_ttl":                    60 * 60 * 4, // in seconds

		"source.pixiv.img_proxy":             "pximg.manyacg.top",
		"source.twitter.fx_twitter_domain":   "fxtwitter.com",
		"source.twitter.vx_twitter_domain":   "vxtwitter.com",
		"internal.gateway.addr":              "",
		"internal.gateway.authorized_keys":   "",
		"internal.gateway.ssh":               false,
		"internal.gateway.host_key":          "",
		"internal.dispatch.fetch_timeout":    uint(30),
		"internal.dispatch.download_timeout": uint(300),
		"internal.agent.gateway":             "",
		"internal.agent.name":                "",
		"internal.agent.concurrency":         uint(1),
		"internal.agent.private_key":         "",
		"internal.agent.ssh":                 false,
		"internal.agent.known_hosts":         "",

		"database.type":         "sqlite",
		"database.dsn":          `file:manyacg.db?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_txlock=deferred`,
		"database.auto_migrate": true,

		"kvdb.type":             "bbolt",
		"kvdb.path":             "data/kvdb.bbolt",
		"kvdb.bucket":           "manyacg",
		"kvdb.ttl_bucket":       "manyacg_ttl",
		"kvdb.ttl_batch_limit":  1024,
		"kvdb.ttl_sweep_period": 60, // in seconds
		"kvdb.redis.prefix":     "manyacg:",

		"imseek.enable":              false,
		"imseek.preset":              "sscd",
		"imseek.model_path":          DefaultImseekModelPath,
		"imseek.model_version":       "",
		"imseek.sha256":              "",
		"imseek.runtime_path":        "",
		"imseek.execution_provider":  "cpu",
		"imseek.device_id":           0,
		"imseek.intra_op_threads":    2,
		"imseek.cpu_mem_arena":       false,
		"imseek.idle_unload_seconds": 600,
		"imseek.input_size":          0,
		"imseek.dim":                 0,
		"imseek.pooling":             "",
		"imseek.count":               10,
		"imseek.min_score":           float32(0.55),
		"imseek.coarse_candidates":   128,
		"imseek.search_mode":         "bq",

		"vision.enable":                false,
		"vision.engine":                VisionEngineManyACG,
		"vision.runtime_path":          "",
		"vision.execution_provider":    "cpu",
		"vision.device_id":             0,
		"vision.pipeline_version":      "",
		"vision.manyacg.model_path":    DefaultVisionModelPath,
		"vision.manyacg.sha256":        "",
		"vision.manyacg.threshold":     0.25,
		"vision.manyacg.iou_threshold": 0.7,
		"vision.manyacg.max_det":       300,
		"vision.workers":               1,
		"vision.max_attempts":          5,
		"vision.timeout_seconds":       120,
		"vision.idle_unload_seconds":   600,
		"vision.max_source_pixels":     uint64(50_000_000),
		"vision.intra_op_threads":      2,
		"vision.cpu_mem_arena":         false,
		"vision.enqueue_batch_size":    200,
	}

	for key, value := range defaults {
		viper.SetDefault(key, value)
	}

	if err := viper.ReadInConfig(); err != nil {
		fmt.Printf("error when reading config: %s\n", err)
		os.Exit(1)
	}
	c := Config{}
	if err := viper.Unmarshal(&c); err != nil {
		fmt.Printf("error when unmarshal config: %s\n", err)
		os.Exit(1)
	}
	if err := c.Validate(); err != nil {
		fmt.Printf("invalid config: %s\n", err)
		os.Exit(1)
	}
	return c
}
