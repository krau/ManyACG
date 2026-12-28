package service

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/krau/ManyACG/internal/common/httpclient"
	"github.com/krau/ManyACG/internal/infra/config/runtimecfg"
	"github.com/krau/ManyACG/internal/infra/imseek"
	"github.com/krau/ManyACG/internal/infra/search"
	"github.com/krau/ManyACG/internal/infra/source"
	"github.com/krau/ManyACG/internal/infra/storage"
	"github.com/krau/ManyACG/internal/infra/tagging"
	"github.com/krau/ManyACG/internal/infra/vision"
	"github.com/krau/ManyACG/internal/infra/visionqueue"
	"github.com/krau/ManyACG/internal/repo"
	"github.com/krau/ManyACG/internal/shared"
)

type Service struct {
	repos                 repo.Repositories
	searcher              search.Searcher
	indexer               search.Indexer
	tagger                tagging.Tagger
	vision                vision.Engine
	visionQueue           *visionqueue.Queue
	visionMaxSourcePixels uint64
	storages              map[shared.StorageType]storage.Storage
	namers                map[shared.SourceType]source.ArtworkNamer
	pollers               map[shared.SourceType]source.ArtworkPoller
	fetcher               source.ArtworkFetcher
	downloader            httpclient.Fetcher
	storCfg               runtimecfg.StorageConfig
	imseek                imseek.Engine

	channelPublisherMu sync.RWMutex
	channelPublisher   ChannelPublisher
	publishSem         chan struct{}

	uploadMu          sync.Mutex
	claimedUploads    map[string]string
	importURLInFlight map[string]struct{}
	lastUploadSweep   time.Time
	artistUpsertMu    sync.Mutex

	indexRepairMu       sync.Mutex
	indexRepairProgress ArtworkIndexProgress
}

type Option func(*Service)

func WithImseek(e imseek.Engine) Option {
	return func(s *Service) { s.imseek = e }
}

func WithIndexer(indexer search.Indexer) Option {
	return func(s *Service) { s.indexer = indexer }
}

func WithVision(engine vision.Engine, maxSourcePixels uint64) Option {
	return func(s *Service) {
		if engine != nil {
			s.vision = engine
		} else {
			s.vision = vision.Disabled()
		}
		s.visionMaxSourcePixels = maxSourcePixels
	}
}

func WithVisionQueue(queue *visionqueue.Queue) Option {
	return func(s *Service) { s.visionQueue = queue }
}

func WithSourcePollers(pollers map[shared.SourceType]source.ArtworkPoller) Option {
	return func(s *Service) { s.pollers = pollers }
}

// WithArtworkFetcher sets the artwork detail fetcher, which may delegate to other nodes.
func WithArtworkFetcher(fetcher source.ArtworkFetcher) Option {
	return func(s *Service) { s.fetcher = fetcher }
}

const defaultMaxConcurrentPublishes = 3

func WithChannelPublisher(pub ChannelPublisher) Option {
	return func(s *Service) { s.channelPublisher = pub }
}

func WithDownloader(downloader httpclient.Fetcher) Option {
	return func(s *Service) { s.downloader = downloader }
}

func NewService(
	repos repo.Repositories,
	searcher search.Searcher,
	tagger tagging.Tagger,
	storageMap map[shared.StorageType]storage.Storage,
	namers map[shared.SourceType]source.ArtworkNamer,
	storCfg runtimecfg.StorageConfig,
	opts ...Option,
) *Service {
	s := &Service{
		repos:             repos,
		tagger:            tagger,
		searcher:          searcher,
		storages:          storageMap,
		namers:            namers,
		storCfg:           storCfg,
		publishSem:        make(chan struct{}, defaultMaxConcurrentPublishes),
		claimedUploads:    make(map[string]string),
		importURLInFlight: make(map[string]struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Service) SetChannelPublisher(pub ChannelPublisher) {
	s.channelPublisherMu.Lock()
	defer s.channelPublisherMu.Unlock()
	s.channelPublisher = pub
}

func (s *Service) ChannelPublisher() ChannelPublisher {
	s.channelPublisherMu.RLock()
	defer s.channelPublisherMu.RUnlock()
	return s.channelPublisher
}

func (s *Service) ChannelPublisherAvailable() bool {
	pub := s.ChannelPublisher()
	return pub != nil && pub.Available()
}

func (s *Service) SearchIndexerAvailable() bool {
	return s.indexer != nil
}

// Imseek returns the feature search engine (may be nil or disabled).
func (s *Service) Imseek() imseek.Engine { return s.imseek }

type serviceCtxKey struct{}

var contextKey = serviceCtxKey{}

func WithContext(ctx context.Context, serv *Service) context.Context {
	return context.WithValue(ctx, contextKey, serv)
}

func FromContext(ctx context.Context) *Service {
	if serv, ok := ctx.Value(contextKey).(*Service); ok {
		return serv
	}
	return nil
}

func MustFromContext(ctx context.Context) *Service {
	serv := FromContext(ctx)
	if serv == nil {
		panic(fmt.Sprintf("service: missing service in context (%T)", ctx))
	}
	return serv
}
